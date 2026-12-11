package k8s

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"
)

// The caller abandoning a request (React Query abort, navigation, a client
// timeout upstream of us) says nothing about the cluster. Recording it as a
// health failure flipped a healthy cluster to "Cluster unreachable" with the
// message `Get ".../api/v1/nodes?limit=500": context canceled` — the
// circuit breaker already ignored these (REL-5) but updateHealth did not.
func TestUpdateHealth_CallerCancellationDoesNotMarkClusterUnhealthy(t *testing.T) {
	cases := map[string]error{
		"bare":              context.Canceled,
		"url error wrapped": &url.Error{Op: "Get", URL: "https://x/api/v1/nodes?limit=500", Err: context.Canceled},
		"rate limiter wait": fmt.Errorf("client rate limiter Wait returned an error: %w", context.Canceled),
		"flattened string":  errors.New(`Get "https://x/api/v1/nodes?limit=500": context canceled`),
	}
	for name, cancelErr := range cases {
		t.Run(name, func(t *testing.T) {
			c := NewClientForTest(nil)
			c.updateHealth(nil, time.Millisecond) // healthy
			checked := c.LastCheckedAt()
			c.updateHealth(cancelErr, time.Millisecond)
			healthy, _, lastErr, _ := c.HealthStatus()
			if !healthy || lastErr != nil {
				t.Fatalf("cancellation must not mark cluster unhealthy (healthy=%v lastErr=%v)", healthy, lastErr)
			}
			if !c.LastCheckedAt().Equal(checked) {
				t.Fatalf("cancellation is not a health check; LastCheckedAt must not move")
			}
		})
	}
}

// A cancellation must not erase a REAL earlier failure either: only a
// success (or API-server answer) proves recovery.
func TestUpdateHealth_CancellationDoesNotMaskRealFailure(t *testing.T) {
	c := NewClientForTest(nil)
	c.updateHealth(errors.New("dial tcp: connection refused"), time.Millisecond)
	c.updateHealth(context.Canceled, time.Millisecond)
	healthy, _, lastErr, _ := c.HealthStatus()
	if healthy || lastErr == nil {
		t.Fatalf("real failure must persist across a cancelled call (healthy=%v)", healthy)
	}
}
