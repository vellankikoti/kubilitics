package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/kubilitics/kubilitics-backend/internal/k8s"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// Reachability must be driven by the monitor's own probes, not by whichever
// user request ran last: a cluster flagged down recovers (and a dead one is
// flagged) with zero user traffic.
func TestProbeAllClusters_FlagsDownAndRecoversWithoutUserTraffic(t *testing.T) {
	var down atomic.Bool
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("list", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
		if down.Load() {
			return true, nil, errors.New("dial tcp: connection refused")
		}
		return false, nil, nil
	})
	c := k8s.NewClientForTest(cs)
	s := &clusterService{clients: map[string]*k8s.Client{"c1": c}}

	down.Store(true)
	s.probeAllClusters(context.Background())
	if healthy, _, err, _ := c.HealthStatus(); healthy || err == nil {
		t.Fatalf("monitor must flag a dead cluster (healthy=%v err=%v)", healthy, err)
	}

	down.Store(false)
	s.probeAllClusters(context.Background())
	if healthy, _, err, _ := c.HealthStatus(); !healthy || err != nil {
		t.Fatalf("monitor must clear the flag once the cluster answers (healthy=%v err=%v)", healthy, err)
	}
}
