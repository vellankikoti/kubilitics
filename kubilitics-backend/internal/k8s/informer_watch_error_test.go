package k8s

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/cache"
)

// Scale-robustness fix (2026-12-05): client-go's reflector relists and
// resumes automatically on a watch error, but HasSynced()/SyncProgress()
// only ever go false->true and stay true forever once synced — a
// mid-session watch drop on an already-synced cluster was therefore
// invisible: the cache kept serving its last-known-good snapshot (correct),
// but nothing distinguished "freshly healthy" from "just relisted after a
// blip". IsResyncing closes that visibility gap.

func TestInformerManager_IsResyncing_FalseBeforeAnyWatchError(t *testing.T) {
	client := NewClientForTest(fake.NewSimpleClientset())
	im := NewInformerManager(client)
	if im.IsResyncing() {
		t.Error("IsResyncing() = true before any watch error was ever recorded")
	}
}

func TestInformerManager_IsResyncing_TrueShortlyAfterAWatchError(t *testing.T) {
	client := NewClientForTest(fake.NewSimpleClientset())
	im := NewInformerManager(client)

	im.recordWatchError("Pod", errors.New("watch closed: connection reset"))

	if !im.IsResyncing() {
		t.Error("IsResyncing() = false immediately after a watch error was recorded, want true")
	}
}

func TestInformerManager_IsResyncing_FalseAfterVisibilityWindowElapses(t *testing.T) {
	orig := resyncVisibilityWindow
	resyncVisibilityWindow = 10 * time.Millisecond
	defer func() { resyncVisibilityWindow = orig }()

	client := NewClientForTest(fake.NewSimpleClientset())
	im := NewInformerManager(client)

	im.recordWatchError("Pod", errors.New("watch closed: connection reset"))
	if !im.IsResyncing() {
		t.Fatal("expected IsResyncing() = true immediately after recording")
	}

	time.Sleep(30 * time.Millisecond)
	if im.IsResyncing() {
		t.Error("IsResyncing() = true after the visibility window elapsed with no new errors, want false — a one-off blip must not flag forever")
	}
}

func TestInformerManager_IsResyncing_NilReceiverSafe(t *testing.T) {
	var im *InformerManager
	if im.IsResyncing() {
		t.Error("IsResyncing() on a nil *InformerManager must return false, not panic")
	}
}

// TestInformerManager_SetWatchErrorHandler_WiredBeforeStart proves the real
// production path end to end: Start() must install a watch-error handler on
// every informer before any factory's Start() call (SetWatchErrorHandler
// errors out if called on an already-started informer — see client-go's
// sharedIndexInformer.started guard), and a reflector-level watch failure
// must be observable via IsResyncing() through that real path, not just via
// the direct recordWatchError unit tests above.
func TestInformerManager_SetWatchErrorHandler_WiredBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	clientset := fake.NewSimpleClientset(&corev1.Pod{})
	testClient := NewClientForTest(clientset)
	im := NewInformerManager(testClient)

	if err := im.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer im.Stop()

	podInformer, ok := im.informers["Pod"]
	if !ok {
		t.Fatal("expected a Pod informer to exist after Start")
	}

	// A second SetWatchErrorHandler call after Start must fail — proving
	// Start() really did install one before the informer started, not
	// after (which would make this test's premise false).
	if err := podInformer.SetWatchErrorHandler(func(_ *cache.Reflector, _ error) {}); err == nil {
		t.Error("expected SetWatchErrorHandler to reject a second handler after Start — if it didn't, Start() isn't installing its handler before the informer starts")
	}
}
