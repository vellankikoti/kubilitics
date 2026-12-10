package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/gorilla/websocket"
	"github.com/kubilitics/kubilitics-backend/internal/models"
	"github.com/kubilitics/kubilitics-backend/internal/pkg/metrics"
	"github.com/kubilitics/kubilitics-backend/internal/pkg/safego"
)

var topologyNeutralKinds = map[string]bool{"Event": true, "Endpoints": true}

// droppedBroadcasts counts events dropped because the hub queue was full (REL-1).
var droppedBroadcasts atomic.Uint64

// DroppedBroadcasts returns how many broadcast messages were dropped under backpressure.
func DroppedBroadcasts() uint64 { return droppedBroadcasts.Load() }

// enqueue puts a message on the hub queue without ever blocking the caller.
// Informer handlers and debounce timers call into the hub; blocking them on a
// saturated queue would stall every cluster's event pipeline.
func (h *Hub) enqueue(m broadcastMessage) error {
	select {
	case h.broadcast <- m:
		return nil
	case <-h.ctx.Done():
		return h.ctx.Err()
	default:
		if n := droppedBroadcasts.Add(1); n == 1 || n%100 == 0 {
			log.Printf("ws hub: broadcast queue full, dropped %d message(s) so far", n)
		}
		return nil
	}
}

// broadcastMessage wraps the raw message bytes with optional cluster scope for filtering.
type broadcastMessage struct {
	data      []byte
	clusterID string // empty = send to all clients (unscoped)
}

// Hub maintains active WebSocket connections and broadcasts messages
type Hub struct {
	// Registered clients
	clients map[*Client]bool

	// Inbound messages from clients
	broadcast chan broadcastMessage

	// Register requests from clients
	register chan *Client

	// Unregister requests from clients
	unregister chan *Client

	// Mutex for thread-safe operations
	mu sync.RWMutex

	// Context for cancellation
	ctx    context.Context
	cancel context.CancelFunc

	// Optional: invalidate topology cache when resource events are broadcast (C1.3)
	invalidateTopology func(clusterID, namespace string)

	// activateCluster makes sure the cluster's informers are running and not
	// idle-evicted (REL-4). Optional; set by the server at startup.
	activateCluster func(clusterID string)
}

// keepAliveInterval is how often subscribed clusters are touched so the
// lifecycle manager's idle TTL (default 10m, measured from REST access only)
// cannot stop the informers feeding a connected UI.
var keepAliveInterval = 60 * time.Second

// SetClusterActivator wires the callback that (re)activates a cluster's
// informers. It is invoked when a client subscribes and periodically while
// any client stays subscribed (REL-4).
func (h *Hub) SetClusterActivator(fn func(clusterID string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.activateCluster = fn
}

// activateAsync runs the activator off the hub/read-pump goroutines: activation
// may do discovery calls against an unreachable cluster and must never stall
// message delivery.
func (h *Hub) activateAsync(clusterIDs []string) {
	if h == nil || len(clusterIDs) == 0 {
		return
	}
	h.mu.RLock()
	fn := h.activateCluster
	h.mu.RUnlock()
	if fn == nil {
		return
	}
	ids := append([]string(nil), clusterIDs...)
	safego.Go("websocket-activate-clusters", func() {
		for _, id := range ids {
			if id != "" {
				fn(id)
			}
		}
	})
}

// subscribedClusters returns the distinct clusters any client explicitly subscribed to.
func (h *Hub) subscribedClusters() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	seen := map[string]struct{}{}
	for c := range h.clients {
		c.clustersMu.RLock()
		for id := range c.clustersSubs {
			seen[id] = struct{}{}
		}
		c.clustersMu.RUnlock()
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	return out
}

// NewHub creates a new WebSocket hub
func NewHub(ctx context.Context) *Hub {
	hubCtx, cancel := context.WithCancel(ctx)
	return &Hub{
		broadcast:  make(chan broadcastMessage, 256),
		register:   make(chan *Client),
		unregister: make(chan *Client),
		clients:    make(map[*Client]bool),
		ctx:        hubCtx,
		cancel:     cancel,
	}
}

// Run starts the hub
func (h *Hub) Run() {
	keepAlive := time.NewTicker(keepAliveInterval)
	defer keepAlive.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return

		case <-keepAlive.C:
			h.activateAsync(h.subscribedClusters())

		case client := <-h.register:
			h.mu.Lock()
			h.clients[client] = true
			metrics.WebSocketConnectionsActive.Set(float64(len(h.clients)))
			h.mu.Unlock()

		case client := <-h.unregister:
			h.mu.Lock()
			if _, ok := h.clients[client]; ok {
				delete(h.clients, client)
				close(client.send)
			}
			metrics.WebSocketConnectionsActive.Set(float64(len(h.clients)))
			h.mu.Unlock()

		case msg := <-h.broadcast:
			h.mu.RLock()
			messageSize := float64(len(msg.data))
			var deadClients []*Client
			sentCount := 0
			for client := range h.clients {
				// Cluster-scoped filtering: if the message has a clusterID and the
				// client has subscribed to specific clusters, only send if matched.
				if msg.clusterID != "" && !client.AcceptsCluster(msg.clusterID) {
					continue
				}
				// Non-blocking delivery (REL-1): the hub goroutine serves every
				// cluster, so it must never wait on one slow consumer. A client
				// whose buffer is full is evicted immediately; the frontend
				// reconnects and reconciles its state on reopen.
				select {
				case client.send <- msg.data:
					metrics.WebSocketMessageSizeBytes.WithLabelValues("sent").Observe(messageSize)
					sentCount++
				default:
					log.Printf("ws hub: client %s send buffer full, evicting slow client", client.id)
					deadClients = append(deadClients, client)
				}
			}
			h.mu.RUnlock()

			// Remove dead clients under write lock (fixes RLock mutation bug)
			if len(deadClients) > 0 {
				h.mu.Lock()
				for _, client := range deadClients {
					if _, ok := h.clients[client]; ok {
						close(client.send)
						delete(h.clients, client)
					}
				}
				metrics.WebSocketConnectionsActive.Set(float64(len(h.clients)))
				h.mu.Unlock()
			}

			if sentCount > 0 {
				metrics.WebSocketMessagesSentTotal.Add(float64(sentCount))
			}
		}
	}
}

// Stop stops the hub
func (h *Hub) Stop() {
	h.cancel()
	h.mu.Lock()
	defer h.mu.Unlock()

	// Close all client connections
	for client := range h.clients {
		close(client.send)
		delete(h.clients, client)
	}
}

// SetTopologyInvalidator sets the callback invoked when a resource event is broadcast with a cluster scope (C1.3).
// When BroadcastResourceEvent is called with non-empty clusterID, this is called so topology cache can be invalidated.
func (h *Hub) SetTopologyInvalidator(fn func(clusterID, namespace string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.invalidateTopology = fn
}

// ErrMissingClusterID is returned by BroadcastResourceEvent when called with
// an empty clusterID. CONTAM-1 (docs/PRODUCTION-RELIABILITY-AUDIT.md, Phase
// 11 docs/PRODUCTION-HARDENING-ROADMAP.md): the Hub's per-cluster
// subscription filter (see Run()'s broadcast case) only engages when
// msg.clusterID is non-empty — a resource event broadcast with no cluster
// identity previously reached every connected client regardless of their
// subscription, silently bypassing cluster isolation entirely (fail open).
// Resource events are inherently cluster-scoped data; refusing to enqueue
// one with no identity (fail closed) is strictly safer than guessing or
// broadcasting unscoped, and callers can now cheaply enforce it was given
// identity instead of failing much later in a security-relevant way.
var ErrMissingClusterID = errors.New("websocket: refusing to broadcast a resource event with no cluster identity (fail-closed)")

// BroadcastResourceEvent broadcasts a resource event to clients subscribed to
// clusterID. If clusterID is non-empty and a topology invalidator is set,
// the cache for that scope is invalidated (C1.3). clusterID MUST be
// non-empty — see ErrMissingClusterID.
func (h *Hub) BroadcastResourceEvent(clusterID, namespace, eventType string, resourceType string, obj interface{}) error {
	if clusterID == "" {
		return ErrMissingClusterID
	}

	h.mu.RLock()
	inv := h.invalidateTopology
	h.mu.RUnlock()
	// Event and Endpoints churn constantly and never change the shape of the
	// topology graph on their own (the Pod/Service events that cause them
	// already invalidate); invalidating on them keeps the cache permanently
	// cold on busy clusters (REL-2).
	if inv != nil && !topologyNeutralKinds[resourceType] {
		inv(clusterID, namespace)
	}

	wsMsg := models.WebSocketMessage{
		Type:      "resource_update",
		Event:     eventType,
		ClusterID: clusterID,
		Resource:  map[string]interface{}{"type": resourceType, "data": obj},
		Timestamp: time.Now(),
	}

	data, err := json.Marshal(wsMsg)
	if err != nil {
		return err
	}

	return h.enqueue(broadcastMessage{data: data, clusterID: clusterID})
}

// BroadcastTopologyUpdate broadcasts a topology update
func (h *Hub) BroadcastTopologyUpdate(topology *models.TopologyGraph) error {
	wsMsg := models.WebSocketMessage{
		Type:      "topology_update",
		Event:     "updated",
		Resource:  map[string]interface{}{"topology": topology},
		Timestamp: time.Now(),
	}

	data, err := json.Marshal(wsMsg)
	if err != nil {
		return err
	}

	return h.enqueue(broadcastMessage{data: data})
}

// GetClientCount returns the number of connected clients
func (h *Hub) GetClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}
