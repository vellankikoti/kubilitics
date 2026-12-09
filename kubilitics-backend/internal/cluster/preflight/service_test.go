package preflight

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)} }
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func targetsN(n int) func() []Target {
	ts := make([]Target, n)
	for i := range ts {
		ts[i] = Target{Key: fmt.Sprintf("ctx-%d|https://c%d", i, i), KubeconfigPath: "/k", Context: fmt.Sprintf("ctx-%d", i)}
	}
	return func() []Target { return ts }
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func noneChecking(s *Service) func() bool {
	return func() bool {
		for _, r := range s.Snapshot() {
			if r.State == StateChecking {
				return false
			}
		}
		return true
	}
}

func stateProbe(state State, count *int32) ProbeFunc {
	return func(context.Context, ProbeInput) Result {
		atomic.AddInt32(count, 1)
		return Result{State: state}
	}
}

func TestSnapshot_ReturnsCheckingImmediately_With40Targets(t *testing.T) {
	release := make(chan struct{})
	s := NewService(targetsN(40), func(context.Context, ProbeInput) Result {
		<-release
		return Result{State: StateReady}
	}, Options{})
	s.Refresh()

	start := time.Now()
	snap := s.Snapshot()
	if d := time.Since(start); d > 50*time.Millisecond {
		t.Fatalf("Snapshot blocked for %s", d)
	}
	if len(snap) != 40 {
		t.Fatalf("len = %d, want 40", len(snap))
	}
	for k, r := range snap {
		if r.State != StateChecking {
			t.Fatalf("%s = %q, want checking", k, r.State)
		}
	}
	close(release)
	waitFor(t, "all probes", noneChecking(s))
}

func TestConcurrencyBoundedToFour(t *testing.T) {
	var cur, max int32
	s := NewService(targetsN(20), func(context.Context, ProbeInput) Result {
		n := atomic.AddInt32(&cur, 1)
		for {
			m := atomic.LoadInt32(&max)
			if n <= m || atomic.CompareAndSwapInt32(&max, m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&cur, -1)
		return Result{State: StateReady}
	}, Options{})
	s.Refresh()
	waitFor(t, "all probes", noneChecking(s))
	if got := atomic.LoadInt32(&max); got > 4 || got < 2 {
		t.Fatalf("max in-flight = %d, want 2..4", got)
	}
}

func TestSingleflightPerKey(t *testing.T) {
	var count int32
	release := make(chan struct{})
	s := NewService(targetsN(1), func(context.Context, ProbeInput) Result {
		atomic.AddInt32(&count, 1)
		<-release
		return Result{State: StateReady}
	}, Options{})
	for i := 0; i < 10; i++ {
		s.Refresh()
	}
	time.Sleep(30 * time.Millisecond)
	close(release)
	waitFor(t, "probe", noneChecking(s))
	if got := atomic.LoadInt32(&count); got != 1 {
		t.Fatalf("probe ran %d times, want 1", got)
	}
}

// A burst of rechecks while a probe runs must coalesce into ONE follow-up
// probe, not one per call.
func TestRecheckBurstCoalescesToOneRerun(t *testing.T) {
	var count int32
	release := make(chan struct{})
	s := NewService(targetsN(1), func(context.Context, ProbeInput) Result {
		atomic.AddInt32(&count, 1)
		select {
		case <-release:
		case <-time.After(2 * time.Second):
		}
		return Result{State: StateReady}
	}, Options{})
	for i := 0; i < 10; i++ {
		s.Recheck(nil)
	}
	time.Sleep(30 * time.Millisecond)
	close(release)
	waitFor(t, "probes", func() bool { return noneChecking(s)() && atomic.LoadInt32(&count) >= 2 })
	time.Sleep(50 * time.Millisecond)
	if got := atomic.LoadInt32(&count); got != 2 {
		t.Fatalf("probe ran %d times, want 2 (one in flight + one coalesced rerun)", got)
	}
}

func TestReadyReprobedAfterTTL(t *testing.T) {
	var count int32
	clk := newClock()
	s := NewService(targetsN(1), stateProbe(StateReady, &count), Options{Now: clk.Now})
	s.Refresh()
	waitFor(t, "first probe", noneChecking(s))
	clk.Advance(29 * time.Second)
	s.Refresh()
	time.Sleep(30 * time.Millisecond)
	if got := atomic.LoadInt32(&count); got != 1 {
		t.Fatalf("re-probed before TTL: %d", got)
	}
	clk.Advance(2 * time.Second)
	s.Refresh()
	waitFor(t, "second probe", func() bool { return atomic.LoadInt32(&count) == 2 })
}

func TestUnreachableReprobedAfter10s(t *testing.T) {
	var count int32
	clk := newClock()
	s := NewService(targetsN(1), stateProbe(StateUnreachable, &count), Options{Now: clk.Now})
	s.Refresh()
	waitFor(t, "first probe", noneChecking(s))
	clk.Advance(9 * time.Second)
	s.Refresh()
	time.Sleep(30 * time.Millisecond)
	if got := atomic.LoadInt32(&count); got != 1 {
		t.Fatalf("re-probed before 10s: %d", got)
	}
	clk.Advance(2 * time.Second)
	s.Refresh()
	waitFor(t, "second probe", func() bool { return atomic.LoadInt32(&count) == 2 })
}

func TestLoginRequiredNeverReprobedOnTimer(t *testing.T) {
	for _, st := range []State{StateLoginRequired, StatePluginMissing, StatePluginFailed, StateInvalidConfig} {
		var count int32
		clk := newClock()
		s := NewService(targetsN(1), stateProbe(st, &count), Options{Now: clk.Now})
		s.Refresh()
		waitFor(t, "first probe", noneChecking(s))
		clk.Advance(10 * time.Minute)
		s.Refresh()
		time.Sleep(30 * time.Millisecond)
		if got := atomic.LoadInt32(&count); got != 1 {
			t.Fatalf("%s re-probed on a timer: %d probes", st, got)
		}
	}
}

func TestRecheckClearsLoginRequired(t *testing.T) {
	var count int32
	s := NewService(targetsN(1), stateProbe(StateLoginRequired, &count), Options{})
	s.Refresh()
	waitFor(t, "first probe", noneChecking(s))
	s.Recheck(nil)
	waitFor(t, "second probe", func() bool { return atomic.LoadInt32(&count) == 2 })
}

func TestRecheckSpecificKeysOnly(t *testing.T) {
	var count int32
	s := NewService(targetsN(3), stateProbe(StateLoginRequired, &count), Options{})
	s.Refresh()
	waitFor(t, "first probes", noneChecking(s))
	s.Recheck([]string{"ctx-1|https://c1"})
	waitFor(t, "one extra probe", func() bool { return atomic.LoadInt32(&count) == 4 })
	time.Sleep(30 * time.Millisecond)
	if got := atomic.LoadInt32(&count); got != 4 {
		t.Fatalf("probes = %d, want exactly 4", got)
	}
}

func TestRemovedTargetsDroppedFromSnapshot(t *testing.T) {
	var count int32
	all := targetsN(3)()
	var mu sync.Mutex
	current := all
	s := NewService(func() []Target { mu.Lock(); defer mu.Unlock(); return current }, stateProbe(StateReady, &count), Options{})
	s.Refresh()
	waitFor(t, "probes", noneChecking(s))
	mu.Lock()
	current = all[:1]
	mu.Unlock()
	if n := len(s.Snapshot()); n != 1 {
		t.Fatalf("snapshot has %d entries, want 1", n)
	}
}

// A kubeconfig change (user ran `oc login`) can land while an older probe is
// still running; that probe's verdict reflects the OLD credentials and must
// not be the last word.
func TestRecheckDuringInFlightProbeProbesAgain(t *testing.T) {
	var count int32
	release := make(chan struct{})
	s := NewService(targetsN(1), func(context.Context, ProbeInput) Result {
		n := atomic.AddInt32(&count, 1)
		if n == 1 {
			<-release
			return Result{State: StateLoginRequired}
		}
		return Result{State: StateReady}
	}, Options{})
	s.Refresh()
	waitFor(t, "first probe started", func() bool { return atomic.LoadInt32(&count) == 1 })
	s.Recheck(nil) // arrives while probe #1 is still running
	close(release)
	waitFor(t, "second probe", func() bool { return atomic.LoadInt32(&count) == 2 })
	waitFor(t, "ready verdict", func() bool {
		for _, r := range s.Snapshot() {
			return r.State == StateReady
		}
		return false
	})
}

func TestKubeconfigChangeReprobesStuckVerdictsOnly(t *testing.T) {
	dir := t.TempDir()
	kc := dir + "/config"
	if err := os.WriteFile(kc, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stuck, healthy int32
	targets := []Target{{Key: "stuck|https://s", KubeconfigPath: kc, Context: "s"}, {Key: "ok|https://o", KubeconfigPath: kc, Context: "o"}}
	s := NewService(func() []Target { return targets }, func(_ context.Context, in ProbeInput) Result {
		if in.Context == "s" {
			atomic.AddInt32(&stuck, 1)
			return Result{State: StateLoginRequired}
		}
		atomic.AddInt32(&healthy, 1)
		return Result{State: StateReady}
	}, Options{KubeconfigPaths: func() []string { return []string{kc} }})
	s.Refresh()
	waitFor(t, "first probes", noneChecking(s))

	s.checkKubeconfigFiles() // first sighting only records the signature
	time.Sleep(30 * time.Millisecond)
	if atomic.LoadInt32(&stuck) != 1 {
		t.Fatalf("unchanged file must not re-probe: stuck probes = %d", stuck)
	}

	// `oc login` rewrites the file.
	if err := os.WriteFile(kc, []byte("v2-new-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(kc, future, future)
	s.checkKubeconfigFiles()
	waitFor(t, "stuck cluster re-probed", func() bool { return atomic.LoadInt32(&stuck) == 2 })
	if got := atomic.LoadInt32(&healthy); got != 1 {
		t.Fatalf("healthy cluster re-probed on file change: %d probes, want 1", got)
	}
	if r := s.Snapshot()["stuck|https://s"]; r.State != StateLoginRequired {
		t.Fatalf("old verdict must stay visible until replaced, got %q", r.State)
	}
}
