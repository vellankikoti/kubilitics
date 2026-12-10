package preflight

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/pkg/safego"
)

// Target is one context to keep a verdict for. Key is the cluster's logical
// identity key (identity.LogicalIdentity.Key()), shared with the presence API
// so the frontend can join the two by key.
type Target struct {
	Key            string
	KubeconfigPath string
	Context        string
	Provider       string
}

// ProbeFunc is Probe's shape, injectable for tests.
type ProbeFunc func(context.Context, ProbeInput) Result

// Options tunes the Service; zero values mean the defaults noted.
type Options struct {
	Concurrency    int           // 4
	ReadyTTL       time.Duration // 30s
	UnreachableTTL time.Duration // 10s
	Now            func() time.Time
	// KubeconfigPaths lists the kubeconfig files to watch. When one changes
	// (the user ran `oc login`, `aws sso login`, ...), verdicts that cannot
	// heal on a timer are re-probed. Optional.
	KubeconfigPaths func() []string
}

// Service keeps the latest verdict per target. Snapshot never blocks on a
// probe: targets without a result yet are reported as StateChecking.
type Service struct {
	targets func() []Target
	probe   ProbeFunc
	opt     Options
	sem     chan struct{}

	mu       sync.Mutex
	results  map[string]Result
	inflight map[string]bool
	rerun    map[string]bool // Recheck arrived while a probe was running
	fileSigs map[string]string
}

func NewService(targets func() []Target, probe ProbeFunc, opt Options) *Service {
	if opt.Concurrency <= 0 {
		opt.Concurrency = 4
	}
	if opt.ReadyTTL <= 0 {
		opt.ReadyTTL = 30 * time.Second
	}
	if opt.UnreachableTTL <= 0 {
		opt.UnreachableTTL = 10 * time.Second
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	return &Service{
		targets:  targets,
		probe:    probe,
		opt:      opt,
		sem:      make(chan struct{}, opt.Concurrency),
		results:  map[string]Result{},
		inflight: map[string]bool{},
		rerun:    map[string]bool{},
		fileSigs: map[string]string{},
	}
}

// Snapshot returns the current verdict for every current target and forgets
// verdicts of targets that no longer exist.
func (s *Service) Snapshot() map[string]Result {
	ts := s.targets()
	s.mu.Lock()
	defer s.mu.Unlock()
	live := make(map[string]bool, len(ts))
	out := make(map[string]Result, len(ts))
	for _, t := range ts {
		live[t.Key] = true
		if r, ok := s.results[t.Key]; ok {
			out[t.Key] = r
		} else {
			out[t.Key] = Result{State: StateChecking}
		}
	}
	for k := range s.results {
		if !live[k] {
			delete(s.results, k)
		}
	}
	return out
}

// Refresh schedules probes for targets that have no verdict yet or whose
// verdict is allowed to go stale on a timer (see State.Heals): ready after
// ReadyTTL, unreachable after UnreachableTTL. Login/plugin/config failures
// are never re-probed here — they cannot heal without the user acting, and
// re-probing an expired token only sends the cluster repeated 401s.
func (s *Service) Refresh() {
	for _, t := range s.targets() {
		if s.stale(t.Key) {
			s.schedule(t)
		}
	}
}

// Recheck discards the verdicts for keys (all targets when keys is empty) and
// probes them again — the explicit "Recheck" button and kubeconfig changes.
func (s *Service) Recheck(keys []string) {
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	for _, t := range s.targets() {
		if len(want) > 0 && !want[t.Key] {
			continue
		}
		s.mu.Lock()
		delete(s.results, t.Key)
		if s.inflight[t.Key] {
			// The running probe used the old credentials; run once more after it.
			s.rerun[t.Key] = true
		}
		s.mu.Unlock()
		s.schedule(t)
	}
}

// Start runs Refresh now and every 5s until ctx is done.
func (s *Service) Start(ctx context.Context) {
	safego.Go("preflight-refresh-loop", func() {
		s.checkKubeconfigFiles()
		s.Refresh()
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				s.checkKubeconfigFiles()
				s.Refresh()
			}
		}
	})
}

// checkKubeconfigFiles notices a kubeconfig edit and re-probes every target
// whose verdict cannot heal on its own (login/plugin/config problems) — the
// one moment such a verdict can change. The old verdict stays visible until
// the new probe replaces it, so the row does not flicker. The first sighting
// of a file only records its signature.
func (s *Service) checkKubeconfigFiles() {
	if s.opt.KubeconfigPaths == nil {
		return
	}
	changed := false
	s.mu.Lock()
	for _, p := range s.opt.KubeconfigPaths() {
		sig := "missing"
		if fi, err := os.Stat(p); err == nil {
			sig = fmt.Sprintf("%d|%d", fi.ModTime().UnixNano(), fi.Size())
		}
		if prev, seen := s.fileSigs[p]; seen && prev != sig {
			changed = true
		}
		s.fileSigs[p] = sig
	}
	s.mu.Unlock()
	if !changed {
		return
	}
	for _, t := range s.targets() {
		s.mu.Lock()
		r, ok := s.results[t.Key]
		if s.inflight[t.Key] {
			s.rerun[t.Key] = true
		}
		s.mu.Unlock()
		if ok && !r.State.Heals() {
			s.schedule(t)
		}
	}
}

func (s *Service) stale(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.results[key]
	if !ok {
		return true
	}
	if !r.State.Heals() {
		return false
	}
	ttl := s.opt.ReadyTTL
	if r.State == StateUnreachable {
		ttl = s.opt.UnreachableTTL
	}
	return s.opt.Now().Sub(r.CheckedAt) >= ttl
}

// schedule starts one probe for t unless one is already running (per-key
// singleflight). The goroutine waits for a concurrency slot, so scheduling
// 40 targets returns immediately and at most Concurrency probes run at once.
func (s *Service) schedule(t Target) {
	s.mu.Lock()
	if s.inflight[t.Key] {
		s.mu.Unlock()
		return
	}
	s.inflight[t.Key] = true
	s.mu.Unlock()

	safego.Go("preflight-probe-job", func() {
		s.sem <- struct{}{}
		res := s.probe(context.Background(), ProbeInput{KubeconfigPath: t.KubeconfigPath, Context: t.Context, Provider: t.Provider})
		<-s.sem
		res.CheckedAt = s.opt.Now()

		s.mu.Lock()
		again := s.rerun[t.Key]
		delete(s.rerun, t.Key)
		delete(s.inflight, t.Key)
		if !again {
			s.results[t.Key] = res
		}
		s.mu.Unlock()
		if again {
			s.schedule(t)
		}
	})
}
