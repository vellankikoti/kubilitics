package rest

// Follow-up to handler_summary_fanout_test.go's Phase A fix
// (clusterSummaryTimeout bounding the WHOLE ~26-way fan-out so one hung
// resource type can't block forever). That fix leaves a distinct, more
// common case unbounded: a resource type that's merely SLOW over a
// high-latency link (never hangs forever, just takes a while — e.g. a
// large List response through an IBM Cloud Private Access Gateway
// connection), not hung. Before liveListTimeout, every live-fallback List
// call inherited whatever was LEFT of the shared ctx directly, so one slow
// kind could consume most of the whole request's budget — and because the
// frontend polls on an interval, every poll re-paid close to the same cost
// for as long as the cluster's informer caches were still warming up. See
// docs/ai/KNOWN-ISSUES.md's "why first connect to a PAG-style cluster
// takes minutes" entry for the full user report this addresses.
//
// This test proves liveListTimeout is a REAL, independent, much shorter
// bound than clusterSummaryTimeout — not a renamed version of the same
// thing. clusterSummaryTimeout is set generously long here specifically so
// a passing test can only mean liveListTimeout (not the outer bound) is
// what stopped the request from waiting on the permanently-blocked call.

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/google/uuid"
	"github.com/kubilitics/kubilitics-backend/internal/k8s"
)

func TestBuildClusterSummary_LiveListTimeoutBoundsOneSlowKindIndependentlyOfClusterSummaryTimeout(t *testing.T) {
	oldSummary := clusterSummaryTimeout
	oldLiveList := liveListTimeout
	clusterSummaryTimeout = 5 * time.Second   // generous — must NOT be what bounds this request
	liveListTimeout = 50 * time.Millisecond   // the bound actually under test
	defer func() {
		clusterSummaryTimeout = oldSummary
		liveListTimeout = oldLiveList
	}()

	clusterID := uuid.New().String()
	inner := k8sfake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns1"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc1", Namespace: "ns1"}},
	)
	// Never unblocked for the lifetime of this test — this is deliberately
	// indistinguishable, from the pods List call's point of view, from a
	// genuinely hung API server. If liveListTimeout is doing its job, that
	// shouldn't matter: its own short per-call context cancels regardless
	// of how long clusterSummaryTimeout would otherwise allow.
	blocking := newBlockingPodsClientset(inner)
	client := k8s.NewClientForTest(blocking)

	_, router := newSummaryTestHandlerWithClient(t, clusterID, client)

	start := time.Now()
	rec := doSummaryRequest(router, clusterID)
	elapsed := time.Since(start)

	// Generous slack over liveListTimeout for scheduling noise, but tight
	// enough that passing this bound is only possible if liveListTimeout —
	// not clusterSummaryTimeout — is what actually stopped the wait.
	if elapsed > 1*time.Second {
		t.Fatalf("summary request took %v — expected close to liveListTimeout (%v), not anywhere near clusterSummaryTimeout (%v); one slow (not hung-forever-checked) resource type held up the whole request", elapsed, liveListTimeout, clusterSummaryTimeout)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 (partial-result degrade, not a hard failure), got %d: %s", rec.Code, rec.Body.String())
	}

	var env summaryEnvelope
	if err := json.NewDecoder(rec.Body).Decode(&env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data == nil {
		t.Fatal("expected a data payload even with one slow resource type")
	}
	if env.Data.NodeCount != 1 {
		t.Errorf("NodeCount = %d, want 1 (a concurrent, non-blocked call must not be affected)", env.Data.NodeCount)
	}
	if env.Data.ServiceCount != 1 {
		t.Errorf("ServiceCount = %d, want 1 (a concurrent, non-blocked call must not be affected)", env.Data.ServiceCount)
	}
	if env.Data.PodCount != 0 {
		t.Errorf("PodCount = %d, want 0 (the slow call never produced data within liveListTimeout)", env.Data.PodCount)
	}

	pods, _ := blocking.CoreV1().Pods("").(*blockingPods)
	if err := pods.observedErr(); err != context.DeadlineExceeded {
		t.Fatalf("expected the slow List call's observed ctx error to be context.DeadlineExceeded (from liveListTimeout's own context, not the request's), got %v", err)
	}
}
