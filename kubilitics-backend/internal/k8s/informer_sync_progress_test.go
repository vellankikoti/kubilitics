package k8s

import (
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"
)

// SyncProgress exists so the UI can show real warm-up progress ("18/26
// resource caches ready") instead of an undifferentiated spinner — see its
// doc comment and docs/ai/KNOWN-ISSUES.md's slow-connect entry for the full
// user report. These tests prove `total` always reflects every registered
// informer (not just the ones that happen to be synced) and `synced` tracks
// real per-informer HasSynced() state, not the single all-or-nothing
// `synced` flag HasSynced() reports.

func TestSyncProgress_NilManagerReturnsZeroZero(t *testing.T) {
	var im *InformerManager
	synced, total := im.SyncProgress()
	if synced != 0 || total != 0 {
		t.Fatalf("got (%d, %d), want (0, 0) for a nil manager", synced, total)
	}
}

func TestSyncProgress_BeforeStartReportsZeroOfRegistered(t *testing.T) {
	client := NewClientForTest(fake.NewSimpleClientset())
	im := NewInformerManager(client)
	defer im.Stop()

	im.setupPodInformer()
	im.setupServiceInformer()
	im.setupDeploymentInformer()

	synced, total := im.SyncProgress()
	if total != 3 {
		t.Fatalf("total = %d, want 3 (one per setupXInformer call, regardless of registration style)", total)
	}
	if synced != 0 {
		t.Fatalf("synced = %d, want 0 — factory.Start was never called", synced)
	}
}

func TestSyncProgress_AfterStartAndWaitReportsAllSynced(t *testing.T) {
	client := NewClientForTest(fake.NewSimpleClientset())
	im := NewInformerManager(client)
	defer im.Stop()

	im.setupPodInformer()
	im.setupServiceInformer()
	im.setupDeploymentInformer()
	im.factory.Start(im.stopCh)

	mainSynced, _ := im.waitForSync(5 * time.Second)
	if !mainSynced {
		t.Fatal("expected waitForSync to succeed against a fake (near-instant) clientset")
	}

	synced, total := im.SyncProgress()
	if total != 3 {
		t.Fatalf("total = %d, want 3", total)
	}
	if synced != 3 {
		t.Fatalf("synced = %d, want 3 (all registered informers finished their initial sync)", synced)
	}
}

// Confirms the fix for the actual bug: most setupXInformer functions
// register their store directly (im.stores["Kind"] = informer.GetIndexer())
// rather than through the shared setupInformer helper — both styles must
// count equally here. setupServiceAccountInformer is one of the direct-style
// ones; setupPodInformer is too (neither goes through setupInformer).
func TestSyncProgress_CountsBothRegistrationStyles(t *testing.T) {
	client := NewClientForTest(fake.NewSimpleClientset())
	im := NewInformerManager(client)
	defer im.Stop()

	im.setupServiceAccountInformer()
	_, total := im.SyncProgress()
	if total != 1 {
		t.Fatalf("total = %d, want 1 — a directly-registered informer (not via the shared setupInformer helper) must still be tracked", total)
	}
}
