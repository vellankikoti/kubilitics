package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/models"
)

// REL-2: N concurrent identical builds collapse to one; a cancelled caller
// doesn't fail the others.
func TestBuildShared_CoalescesAndIsolatesCancellation(t *testing.T) {
	s := &topologyService{}
	var runs atomic.Int32
	release := make(chan struct{})
	build := func(ctx context.Context) (*models.TopologyGraph, error) {
		runs.Add(1)
		<-release
		return &models.TopologyGraph{}, nil
	}

	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := context.Background()
			if i == 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 30*time.Millisecond)
				defer cancel()
			}
			_, errs[i] = s.buildShared(ctx, "k", build)
		}(i)
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()

	if runs.Load() != 1 {
		t.Fatalf("expected 1 build, got %d", runs.Load())
	}
	if errs[0] == nil {
		t.Fatal("impatient caller should observe its own deadline")
	}
	for i := 1; i < 5; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d must not be failed by caller 0's cancellation: %v", i, errs[i])
		}
	}
}
