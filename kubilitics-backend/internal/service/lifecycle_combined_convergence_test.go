package service_test

// Regression guard for docs/ENGINE-LIFECYCLE-SOAK-INVESTIGATION.md: proves
// the exact question that investigation was built to answer — after
// registration, activation, idle teardown, removal, and reactivation, do
// ClusterLifecycleManager and graph.EngineLifecycleManager TOGETHER return
// the system to a bounded, explainable steady state at N=26, deterministically
// (no sleep-based TTL waiting, no real API server)?
//
// External test package (service_test) because internal/graph transitively
// imports internal/service (graph -> otel -> events -> service), so this
// file cannot live inside package `service` itself without an import cycle.
// Uses only exported APIs, including the two ForceIdleAndSweepForTest test
// helpers added to ClusterLifecycleManager and graph.EngineLifecycleManager
// specifically to make this deterministic.

import (
	"bytes"
	"context"
	"fmt"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/graph"
	"github.com/kubilitics/kubilitics-backend/internal/k8s"
	"github.com/kubilitics/kubilitics-backend/internal/service"
	k8sfake "k8s.io/client-go/kubernetes/fake"
)

func TestCombinedLifecycle_N26_RegisterActivateSweepRemove_ConvergesDeterministically(t *testing.T) {
	const n = 26
	const ttl = time.Hour // never reached by real time — forced via ForceIdleAndSweepForTest

	cache := service.NewOverviewCache()
	lifecycle := service.NewClusterLifecycleManager(cache, ttl)
	engineMgr := graph.NewEngineLifecycleManager(ttl, nil)
	defer lifecycle.Shutdown()
	defer engineMgr.Shutdown()

	clients := make(map[string]*k8s.Client, n)
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("combined-conv-cluster-%d", i)
		ids = append(ids, id)
		clients[id] = k8s.NewClientForTest(k8sfake.NewSimpleClientset())
	}

	before := labeledGoroutines(t)

	// Activate all 26 through BOTH lifecycle managers simultaneously —
	// mirrors a request that triggers both informers (Dashboard) and the
	// graph engine (Blast Radius) for the same cluster.
	pprof.Do(context.Background(), pprof.Labels(convLabelKey, convLabelVal), func(ctx context.Context) {
		for _, id := range ids {
			client := clients[id]
			if _, err := lifecycle.EnsureActive(ctx, id, client); err != nil {
				t.Fatalf("lifecycle.EnsureActive(%s): %v", id, err)
			}
			if _, err := engineMgr.EnsureActive(ctx, id, client.Clientset, nil); err != nil {
				t.Fatalf("engineMgr.EnsureActive(%s): %v", id, err)
			}
		}
	})
	active := labeledGoroutines(t)
	if active <= before {
		t.Fatalf("expected activation to raise goroutine count (before=%d, active=%d) — EnsureActive may not be starting anything", before, active)
	}

	// Deterministic idle release (no sleeping for the real TTL).
	lifecycle.ForceIdleAndSweepForTest(ttl)
	engineMgr.ForceIdleAndSweepForTest(ttl)
	afterSweep1 := labeledGoroutines(t)

	// Idempotent re-sweep with nothing reactivated in between must be a
	// total no-op — any difference here would mean non-deterministic
	// behavior inside our own lifecycle code, with no real API server or
	// network involved to blame.
	lifecycle.ForceIdleAndSweepForTest(ttl)
	engineMgr.ForceIdleAndSweepForTest(ttl)
	afterSweep2 := labeledGoroutines(t)
	if afterSweep2 != afterSweep1 {
		t.Fatalf("idempotent re-sweep changed goroutine count: sweep1=%d sweep2=%d (expected identical — no reactivation happened between them)", afterSweep1, afterSweep2)
	}

	// Full removal must return to (at most) the pre-activation baseline.
	for _, id := range ids {
		lifecycle.Remove(id)
		engineMgr.OnClusterDisconnected(id)
	}
	afterRemove := labeledGoroutines(t)
	if afterRemove > before+5 { // small slack for test-runtime scheduling noise
		t.Fatalf("goroutines did not return to baseline after removing all %d clusters: before=%d afterRemove=%d (delta=%d)", n, before, afterRemove, afterRemove-before)
	}

	t.Logf("before=%d active=%d afterSweep1=%d afterSweep2=%d afterRemove=%d", before, active, afterSweep1, afterSweep2, afterRemove)
}

const (
	convLabelKey = "lifecycle_conv_test"
	convLabelVal = "n26"
)

// labeledGoroutines counts only goroutines started (directly or transitively)
// inside this test's pprof.Do block. Goroutines inherit their parent's labels,
// so this isolates the goroutines the lifecycle managers create from the
// ~6000 unrelated goroutines other tests in this package leave running (the
// process-wide count fluctuates by ~270 between runs, which made the previous
// NumGoroutine comparison flaky in CI). It settles scheduler noise before
// sampling.
func labeledGoroutines(t *testing.T) int {
	t.Helper()
	// Informer/engine goroutines exit asynchronously after a sweep or removal,
	// and a loaded CI runner (-race, coverage) needs far longer than a fixed
	// pause: CI observed 3146 still alive right after the sweep, 0 a moment
	// later. Sample until the count has been identical for several consecutive
	// reads (bounded), so "settled" is measured, not assumed.
	const (
		interval  = 100 * time.Millisecond
		stableFor = 5
		maxWait   = 20 * time.Second
	)
	prev, same := -1, 0
	for deadline := time.Now().Add(maxWait); time.Now().Before(deadline); time.Sleep(interval) {
		n := countLabeledOnce(t)
		if n == prev {
			same++
			if same >= stableFor {
				return n
			}
		} else {
			prev, same = n, 0
		}
	}
	return prev
}

func countLabeledOnce(t *testing.T) int {
	t.Helper()
	var buf bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&buf, 1); err != nil {
		t.Fatalf("goroutine profile: %v", err)
	}
	// debug=1 groups identical stacks: "<n> @ 0x..." then, if labeled,
	// "# labels: {...}".
	want := fmt.Sprintf("%q:%q", convLabelKey, convLabelVal)
	lines := strings.Split(buf.String(), "\n")
	total := 0
	for i := 0; i < len(lines); i++ {
		var n int
		if _, err := fmt.Sscanf(lines[i], "%d @", &n); err != nil || n == 0 {
			continue
		}
		if i+1 < len(lines) && strings.HasPrefix(lines[i+1], "# labels:") && strings.Contains(lines[i+1], want) {
			total += n
		}
	}
	return total
}
