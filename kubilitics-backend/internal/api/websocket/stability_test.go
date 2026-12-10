package websocket

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// REL-1: a client that never drains its buffer must be evicted without
// delaying delivery to healthy clients.
func TestHub_SlowClientEvictedWithoutBlockingOthers(t *testing.T) {
	hub := NewHub(context.Background())
	go hub.Run()
	defer hub.Stop()

	slow := &Client{id: "slow", send: make(chan []byte, 1), filters: map[string]interface{}{}}
	fast := &Client{id: "fast", send: make(chan []byte, 256), filters: map[string]interface{}{}}
	hub.register <- slow
	hub.register <- fast
	time.Sleep(20 * time.Millisecond)

	start := time.Now()
	for i := 0; i < 5; i++ {
		if err := hub.BroadcastResourceEvent("c1", "ns", "MODIFIED", "Pod", map[string]interface{}{"name": "p"}); err != nil {
			t.Fatalf("broadcast: %v", err)
		}
	}
	deadline := time.After(2 * time.Second)
	for got := 0; got < 5; {
		select {
		case <-fast.send:
			got++
		case <-deadline:
			t.Fatalf("healthy client starved; got %d/5 after %v", got, time.Since(start))
		}
	}
	if time.Since(start) > 1*time.Second {
		t.Fatalf("delivery took %v; slow client must not stall the hub", time.Since(start))
	}
	time.Sleep(20 * time.Millisecond)
	if hub.GetClientCount() != 1 {
		t.Fatalf("slow client should be evicted, clients=%d", hub.GetClientCount())
	}
}

// REL-1: enqueue must never block the caller when the hub queue is saturated.
func TestHub_EnqueueNeverBlocksWhenQueueFull(t *testing.T) {
	hub := NewHub(context.Background()) // Run() deliberately not started: queue never drains
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			_ = hub.BroadcastResourceEvent("c1", "ns", "ADDED", "Pod", map[string]interface{}{})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("BroadcastResourceEvent blocked on a full queue")
	}
	if DroppedBroadcasts() == 0 {
		t.Fatal("expected dropped-broadcast counter to advance")
	}
}

// REL-2: namespace must reach the topology invalidator; chatty kinds must not invalidate.
func TestHub_InvalidatorGetsNamespaceAndSkipsNeutralKinds(t *testing.T) {
	hub := NewHub(context.Background())
	var calls []string
	hub.SetTopologyInvalidator(func(c, ns string) { calls = append(calls, c+"/"+ns) })
	_ = hub.BroadcastResourceEvent("c1", "prod", "MODIFIED", "Pod", map[string]interface{}{})
	_ = hub.BroadcastResourceEvent("c1", "prod", "ADDED", "Event", map[string]interface{}{})
	_ = hub.BroadcastResourceEvent("c1", "prod", "MODIFIED", "Endpoints", map[string]interface{}{})
	if len(calls) != 1 || calls[0] != "c1/prod" {
		t.Fatalf("unexpected invalidations: %v", calls)
	}
}

// REL-3: a panic in the flush callback is contained; secret data is never serialised.
func TestDebouncer_RecoversFromFlushPanic(t *testing.T) {
	old := wsResourceEventDebounceWindow
	wsResourceEventDebounceWindow = time.Millisecond
	defer func() { wsResourceEventDebounceWindow = old }()

	fired := make(chan struct{}, 2)
	d := newResourceEventDebouncer(func(string, string, interface{}) {
		fired <- struct{}{}
		panic("boom")
	})
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "n"}}
	d.Add("Pod", "ADDED", pod)
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("flush never ran")
	}
	time.Sleep(20 * time.Millisecond) // process still alive == recovered
	d.Add("Pod", "ADDED", pod)
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("debouncer dead after panic")
	}
}

func TestSlimResource_NeverIncludesSecretData(t *testing.T) {
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "n", UID: "u1", ResourceVersion: "7"},
		Data:       map[string][]byte{"password": []byte("hunter2")},
	}
	slim, ns := slimResource(sec)
	b, _ := json.Marshal(slim)
	if strings.Contains(string(b), "hunter2") || strings.Contains(string(b), "password") {
		t.Fatalf("secret data leaked into broadcast payload: %s", b)
	}
	if ns != "n" || slim["uid"] != "u1" || slim["resourceVersion"] != "7" {
		t.Fatalf("identity fields missing: %v ns=%s", slim, ns)
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	if s, _ := slimResource(pod); s["phase"] != "Running" {
		t.Fatalf("pod phase missing: %v", s)
	}
}
