package websocket

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"

	"github.com/kubilitics/kubilitics-backend/internal/auth"
	"github.com/kubilitics/kubilitics-backend/internal/config"
	"github.com/kubilitics/kubilitics-backend/internal/k8s"
	"github.com/kubilitics/kubilitics-backend/internal/pkg/metrics"
	"github.com/kubilitics/kubilitics-backend/internal/pkg/safego"
	"github.com/kubilitics/kubilitics-backend/internal/repository"
)

// wsResourceEventDebounceWindow bounds the broadcast rate for repeated
// informer events on the SAME object (type+namespace+name) to at most one
// outgoing message per window. A `var`, not a `const`, so tests can shrink
// it for determinism — same pattern as internal/api/rest/handler.go's
// liveListTimeout.
//
// Root cause this addresses: SetupInformerHandlers previously broadcast
// every single informer Add/Update/Delete event individually and
// immediately, for all 26 registered resource kinds. Hub.broadcast is a
// 256-slot channel and a client whose own send buffer stays full past
// broadcastSendTimeout gets disconnected (hub.go) — exactly what a burst
// of rapid-fire events on a handful of flapping/thrashing objects (a
// crash-looping pod's repeated status transitions is the common real-world
// case, not just a synthetic worst case) can trigger, at precisely the
// moment — high churn, e.g. a rolling deploy — a client most needs to stay
// connected. This does not reduce the total number of DISTINCT objects
// that change during a burst (that volume is real and must be delivered),
// only the redundant repeat traffic for an object that changes multiple
// times inside one short window — only the latest state is broadcast once
// the window elapses, which is exactly the information clients care about.
var wsResourceEventDebounceWindow = 50 * time.Millisecond

// pendingResourceEvent is the latest-wins event held for a given
// resourceType+namespace+name key while its debounce window is open.
type pendingResourceEvent struct {
	resourceType string
	eventType    string
	obj          interface{}
}

// resourceEventDebouncer coalesces rapid repeated events for the same
// object into a single broadcast per wsResourceEventDebounceWindow. Safe
// for concurrent use — informer event callbacks fire from client-go's own
// goroutines, potentially for many kinds concurrently.
type resourceEventDebouncer struct {
	mu      sync.Mutex
	pending map[string]*pendingResourceEvent
	flush   func(resourceType, eventType string, obj interface{})
}

func newResourceEventDebouncer(flush func(resourceType, eventType string, obj interface{})) *resourceEventDebouncer {
	return &resourceEventDebouncer{
		pending: make(map[string]*pendingResourceEvent),
		flush:   flush,
	}
}

// debouncedEventKey identifies "the same object" across repeated events.
// Falls back to a type+eventType-only key (no per-object coalescing, but
// still correct — just not debounced) if the object doesn't carry
// standard K8s metadata, which should never happen for real informer
// objects but must not panic or drop an event if it somehow did.
func debouncedEventKey(resourceType string, obj interface{}) string {
	accessor, err := meta.Accessor(obj)
	if err != nil {
		return fmt.Sprintf("%s//no-meta", resourceType)
	}
	return fmt.Sprintf("%s/%s/%s", resourceType, accessor.GetNamespace(), accessor.GetName())
}

// Add records eventType/obj as the latest state for this object. If no
// window is already open for this object, one is started: it fires once,
// wsResourceEventDebounceWindow after the FIRST event in the window (not
// reset on every subsequent event), so a continuously-flapping object still
// gets a bounded maximum broadcast latency rather than being starved
// indefinitely by its own churn.
func (d *resourceEventDebouncer) Add(resourceType, eventType string, obj interface{}) {
	key := debouncedEventKey(resourceType, obj)

	d.mu.Lock()
	if existing, ok := d.pending[key]; ok {
		// Window already open for this object — just update to the latest
		// state; the already-scheduled timer will pick it up.
		existing.eventType = eventType
		existing.obj = obj
		d.mu.Unlock()
		return
	}
	d.pending[key] = &pendingResourceEvent{resourceType: resourceType, eventType: eventType, obj: obj}
	d.mu.Unlock()

	time.AfterFunc(wsResourceEventDebounceWindow, func() {
		d.mu.Lock()
		entry, ok := d.pending[key]
		if ok {
			delete(d.pending, key)
		}
		d.mu.Unlock()
		if !ok {
			return
		}
		// REL-3: a panic in a timer goroutine would take down the whole
		// process; contain it and keep the pipeline alive.
		defer func() {
			if r := recover(); r != nil {
				log.Printf("ws debouncer: recovered panic flushing %s/%s: %v", entry.resourceType, entry.eventType, r)
			}
		}()
		d.flush(entry.resourceType, entry.eventType, entry.obj)
	})
}

// Handler handles WebSocket connections
type Handler struct {
	hub         *Hub
	informerMgr *k8s.InformerManager
	ctx         context.Context
	cfg         *config.Config
	repo        *repository.SQLiteRepository
	upgrader    websocket.Upgrader
	// clusterID is the authoritative identity of the cluster this Handler's
	// informerMgr belongs to (each Handler/InformerManager pair is meant to
	// be per-cluster — see NewHandler's informerMgr comment). CONTAM-1
	// (docs/PRODUCTION-RELIABILITY-AUDIT.md, Phase 11
	// docs/PRODUCTION-HARDENING-ROADMAP.md): SetupInformerHandlers previously
	// hardcoded an empty clusterID on every broadcast because this identity
	// was never threaded through anywhere. Set via SetClusterID, the same
	// setter pattern internal/k8s.Client.SetClusterID already uses.
	clusterID string

	// eventDebouncer coalesces rapid repeated informer events for the same
	// object — see wsResourceEventDebounceWindow's doc comment. Lazily
	// constructed in SetupInformerHandlers (NewHandler's signature is
	// public API already relied on by informer_broadcast_test.go; adding a
	// constructor parameter is avoidable).
	eventDebouncer *resourceEventDebouncer
}

// SetClusterID sets the authoritative cluster identity this handler's
// informer-sourced broadcasts belong to. Must be called (with the real
// cluster ID) before SetupInformerHandlers for broadcasts to carry correct
// scoping — see CONTAM-1.
func (h *Handler) SetClusterID(clusterID string) {
	h.clusterID = clusterID
}

// NewHandler creates a new WebSocket handler
func NewHandler(ctx context.Context, hub *Hub, informerMgr *k8s.InformerManager, cfg *config.Config, repo *repository.SQLiteRepository) *Handler {
	allowedOrigins := cfg.AllowedOrigins
	if len(allowedOrigins) == 0 {
		allowedOrigins = []string{"http://localhost:5173", "http://localhost:8190"}
	}

	originMap := make(map[string]bool)
	for _, origin := range allowedOrigins {
		originMap[strings.ToLower(origin)] = true
	}

	return &Handler{
		hub:         hub,
		informerMgr: informerMgr,
		ctx:         ctx,
		cfg:         cfg,
		repo:        repo,
		upgrader: websocket.Upgrader{
			ReadBufferSize:  1024,
			WriteBufferSize: 1024,
			CheckOrigin: func(r *http.Request) bool {
				origin := r.Header.Get("Origin")
				if origin == "" {
					// No Origin header: allow only if request carries authentication
					// (API key or Bearer token), which proves it's not a CSRF attack.
					if r.Header.Get("X-API-Key") != "" || r.Header.Get("Authorization") != "" {
						return true
					}
					// In disabled auth mode, allow native clients without Origin
					if strings.ToLower(strings.TrimSpace(cfg.AuthMode)) == "disabled" {
						return true
					}
					log.Printf("WebSocket connection rejected: no Origin header and no auth credentials")
					return false
				}
				originLower := strings.ToLower(origin)
				allowed := originMap[originLower]
				if !allowed {
					log.Printf("WebSocket connection rejected from unauthorized origin: %s", origin)
				}
				return allowed
			},
		},
	}
}

// ServeWS handles websocket requests from clients
func (h *Handler) ServeWS(w http.ResponseWriter, r *http.Request) {
	// Authenticate before upgrading connection
	var claims *auth.Claims
	mode := strings.ToLower(strings.TrimSpace(h.cfg.AuthMode))
	if mode == "" {
		mode = "disabled"
	}

	if mode != "disabled" {
		// Try API key first
		apiKey := r.Header.Get("X-API-Key")
		if apiKey != "" && h.repo != nil {
			var err error
			claims, err = h.validateAPIKey(r.Context(), apiKey)
			if err != nil {
				if mode == "required" {
					h.rejectConnection(w, "Invalid or expired API key")
					return
				}
				// optional mode: continue without auth
			}
		}

		// Try Bearer token if API key didn't work
		if claims == nil {
			token := h.extractBearer(r)
			if token != "" {
				var err error
				claims, err = auth.ValidateToken(h.cfg.AuthJWTSecret, token)
				if err != nil {
					if mode == "required" {
						h.rejectConnection(w, "Invalid or expired token")
						return
					}
					// optional mode: continue without auth
				} else if claims.Refresh {
					if mode == "required" {
						h.rejectConnection(w, "Use access token for this request")
						return
					}
					claims = nil // Don't use refresh token
				}
			} else if mode == "required" {
				h.rejectConnection(w, "Authentication required")
				return
			}
		}
	}

	// Upgrade connection
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("WebSocket upgrade error: %v", err)
		return
	}

	clientID := uuid.New().String()
	client := NewClient(h.ctx, h.hub, conn, clientID, claims)

	// Register client
	h.hub.register <- client

	// Start client goroutines
	safego.Go("websocket-client-write-pump", client.WritePump)
	safego.Go("websocket-client-read-pump", client.ReadPump)

	if claims != nil {
		log.Printf("New authenticated WebSocket client connected: %s (user: %s)", clientID, claims.Username)
	} else {
		log.Printf("New WebSocket client connected: %s (unauthenticated)", clientID)
	}
}

// rejectConnection sends an HTTP error response and closes the connection
func (h *Handler) rejectConnection(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("WWW-Authenticate", "Bearer")
	w.WriteHeader(http.StatusUnauthorized)
	b, _ := json.Marshal(map[string]string{"error": message})
	// nosemgrep: go.lang.security.audit.xss.no-direct-write-to-responsewriter.no-direct-write-to-responsewriter
	_, _ = w.Write(b) // Content-Type: application/json — not HTML
}

// validateAPIKey validates an API key and returns claims
func (h *Handler) validateAPIKey(ctx context.Context, plaintextKey string) (*auth.Claims, error) {
	apiKey, err := h.repo.FindAPIKeyByPlaintext(ctx, plaintextKey)
	if err != nil || apiKey == nil {
		return nil, err
	}

	// Check if expired
	if apiKey.IsExpired() {
		return nil, auth.ErrExpiredToken
	}

	// Get user to build claims
	user, err := h.repo.GetUserByID(ctx, apiKey.UserID)
	if err != nil || user == nil {
		return nil, err
	}

	// Update last used
	_ = h.repo.UpdateAPIKeyLastUsed(ctx, apiKey.ID)

	// Build claims
	claims := &auth.Claims{
		UserID:   user.ID,
		Username: user.Username,
		Role:     user.Role,
		Refresh:  false,
	}
	return claims, nil
}

// extractBearer extracts Bearer token from request.
// Falls back to ?token= query parameter (DEPRECATED — will be removed in a future version).
func (h *Handler) extractBearer(r *http.Request) string {
	s := r.Header.Get("Authorization")
	if s == "" {
		token := r.URL.Query().Get("token")
		if token != "" {
			log.Printf("[ws-auth] DEPRECATED: ?token= query parameter used from %s for WebSocket %s — migrate to Authorization header",
				r.RemoteAddr, r.URL.Path)
			metrics.AuthDeprecatedTokenQueryTotal.Inc()
		}
		return token
	}
	const prefix = "Bearer "
	if len(s) > len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return strings.TrimSpace(s[len(prefix):])
	}
	return ""
}

// broadcastResourceTypes are the informer kinds whose changes are pushed to
// WebSocket subscribers (the frontend invalidates the matching list queries).
var broadcastResourceTypes = []string{
	"Pod", "Service", "Deployment", "ReplicaSet", "StatefulSet", "DaemonSet",
	"ConfigMap", "Secret", "Node", "Namespace",
	"PersistentVolume", "PersistentVolumeClaim",
	"Job", "CronJob",
	"Ingress", "IngressClass", "NetworkPolicy",
	"Role", "RoleBinding", "ClusterRole", "ClusterRoleBinding",
	"ServiceAccount", "Endpoints", "Event",
	"StorageClass", "HorizontalPodAutoscaler", "PodDisruptionBudget",
}

// SetupInformerHandlers connects K8s informers to WebSocket broadcasts
func (h *Handler) SetupInformerHandlers() {
	// Register handlers for all resource types
	resourceTypes := broadcastResourceTypes

	h.eventDebouncer = newResourceEventDebouncer(func(resourceType, eventType string, obj interface{}) {
		// CONTAM-1: h.clusterID (set via SetClusterID) is this handler's
		// informerMgr's real originating cluster — no longer hardcoded
		// empty. BroadcastResourceEvent itself now refuses to broadcast
		// (fails closed) if this is ever empty, so a caller that forgets
		// to call SetClusterID cannot silently leak events unscoped.
		broadcastInformerEvent(h.hub, h.clusterID, resourceType, eventType, obj)
	})

	for _, resourceType := range resourceTypes {
		rt := resourceType // Capture for closure
		h.informerMgr.RegisterHandler(rt, func(eventType string, obj interface{}) {
			h.eventDebouncer.Add(rt, eventType, obj)
		})
	}
}

// AttachInformerManager is the production wiring between a cluster's
// InformerManager and this hub: informer ADDED/MODIFIED/DELETED events are
// debounced and broadcast scoped to clusterID, so the UI sees pod/deployment
// changes immediately instead of waiting for its 5-minute poll. It uses
// AddHandler so handlers already registered on im (e.g. the overview cache's)
// keep working. Must be called before im.Start.
func (hub *Hub) AttachInformerManager(clusterID string, im *k8s.InformerManager) {
	if hub == nil || im == nil || clusterID == "" {
		return
	}
	deb := newResourceEventDebouncer(func(resourceType, eventType string, obj interface{}) {
		broadcastInformerEvent(hub, clusterID, resourceType, eventType, obj)
	})
	for _, rt := range broadcastResourceTypes {
		kind := rt
		im.AddHandler(kind, func(eventType string, obj interface{}) {
			deb.Add(kind, eventType, obj)
		})
	}
}

// slimResource reduces a full Kubernetes object to the few fields clients
// need to decide what to refetch: identity, resourceVersion, and (for pods)
// phase. REL-3: the previous code marshalled whole objects (managedFields,
// specs, and Secret/ConfigMap data) for every event of 27 kinds, which burned
// CPU/GC on large clusters and pushed secret contents over the socket.
func slimResource(obj interface{}) (map[string]interface{}, string) {
	acc, err := meta.Accessor(obj)
	if err != nil {
		return map[string]interface{}{}, ""
	}
	out := map[string]interface{}{
		"uid":             string(acc.GetUID()),
		"name":            acc.GetName(),
		"namespace":       acc.GetNamespace(),
		"resourceVersion": acc.GetResourceVersion(),
	}
	if ts := acc.GetDeletionTimestamp(); ts != nil {
		out["deleting"] = true
	}
	if pod, ok := obj.(*corev1.Pod); ok {
		out["phase"] = string(pod.Status.Phase)
	}
	return out, acc.GetNamespace()
}

// broadcastInformerEvent publishes one informer event as a slim,
// namespace-scoped resource_update. Namespace is passed through so the
// topology cache invalidates only the affected views (REL-2).
func broadcastInformerEvent(hub *Hub, clusterID, resourceType, eventType string, obj interface{}) {
	slim, ns := slimResource(obj)
	if err := hub.BroadcastResourceEvent(clusterID, ns, eventType, resourceType, slim); err != nil {
		log.Printf("Failed to broadcast %s event for %s: %v", eventType, resourceType, err)
	}
}
