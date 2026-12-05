package websocket

import (
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Scale-robustness fix (2026-12-05): SetupInformerHandlers previously
// broadcast every single informer event individually and immediately,
// which could overflow the Hub's bounded send buffers and disconnect
// clients during high-churn bursts (e.g. a flapping pod repeatedly
// transitioning status during a rolling deploy on a large cluster). These
// tests exercise resourceEventDebouncer directly — the coalescing layer
// now sitting between informer events and the Hub.

func TestResourceEventDebouncer_CoalescesRapidEventsForSameObject(t *testing.T) {
	orig := wsResourceEventDebounceWindow
	wsResourceEventDebounceWindow = 10 * time.Millisecond
	defer func() { wsResourceEventDebounceWindow = orig }()

	var mu sync.Mutex
	var flushes []pendingResourceEvent
	d := newResourceEventDebouncer(func(resourceType, eventType string, obj interface{}) {
		mu.Lock()
		flushes = append(flushes, pendingResourceEvent{resourceType: resourceType, eventType: eventType, obj: obj})
		mu.Unlock()
	})

	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "default"}}

	// Five rapid-fire events for the SAME object within one window.
	d.Add("Pod", "ADDED", pod)
	d.Add("Pod", "MODIFIED", pod)
	d.Add("Pod", "MODIFIED", pod)
	d.Add("Pod", "MODIFIED", pod)
	d.Add("Pod", "DELETED", pod)

	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if len(flushes) != 1 {
		t.Fatalf("got %d flushes, want exactly 1 (five rapid events on the same object must coalesce into one broadcast): %+v", len(flushes), flushes)
	}
	if flushes[0].eventType != "DELETED" {
		t.Errorf("flushed eventType = %q, want %q (latest state wins)", flushes[0].eventType, "DELETED")
	}
}

func TestResourceEventDebouncer_DistinctObjectsNotCoalesced(t *testing.T) {
	orig := wsResourceEventDebounceWindow
	wsResourceEventDebounceWindow = 10 * time.Millisecond
	defer func() { wsResourceEventDebounceWindow = orig }()

	var mu sync.Mutex
	var flushes []string
	d := newResourceEventDebouncer(func(resourceType, eventType string, obj interface{}) {
		accessor, _ := obj.(*corev1.Pod)
		mu.Lock()
		flushes = append(flushes, accessor.Name)
		mu.Unlock()
	})

	for _, name := range []string{"p1", "p2", "p3"} {
		d.Add("Pod", "ADDED", &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}})
	}

	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if len(flushes) != 3 {
		t.Fatalf("got %d flushes, want 3 — distinct objects must each still be delivered, not dropped: %v", len(flushes), flushes)
	}
}

func TestResourceEventDebouncer_SameNameDifferentNamespaceNotCoalesced(t *testing.T) {
	orig := wsResourceEventDebounceWindow
	wsResourceEventDebounceWindow = 10 * time.Millisecond
	defer func() { wsResourceEventDebounceWindow = orig }()

	var mu sync.Mutex
	count := 0
	d := newResourceEventDebouncer(func(resourceType, eventType string, obj interface{}) {
		mu.Lock()
		count++
		mu.Unlock()
	})

	d.Add("Pod", "ADDED", &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "ns-a"}})
	d.Add("Pod", "ADDED", &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "ns-b"}})

	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if count != 2 {
		t.Fatalf("got %d flushes, want 2 — same name in different namespaces are different objects", count)
	}
}

func TestResourceEventDebouncer_SecondBurstAfterWindowGetsItsOwnFlush(t *testing.T) {
	orig := wsResourceEventDebounceWindow
	wsResourceEventDebounceWindow = 10 * time.Millisecond
	defer func() { wsResourceEventDebounceWindow = orig }()

	var mu sync.Mutex
	count := 0
	d := newResourceEventDebouncer(func(resourceType, eventType string, obj interface{}) {
		mu.Lock()
		count++
		mu.Unlock()
	})

	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "default"}}
	d.Add("Pod", "MODIFIED", pod)
	time.Sleep(30 * time.Millisecond) // let the first window flush

	d.Add("Pod", "MODIFIED", pod)
	time.Sleep(30 * time.Millisecond) // let the second window flush

	mu.Lock()
	defer mu.Unlock()
	if count != 2 {
		t.Fatalf("got %d flushes, want 2 — a second burst after the first window closed must not be swallowed", count)
	}
}
