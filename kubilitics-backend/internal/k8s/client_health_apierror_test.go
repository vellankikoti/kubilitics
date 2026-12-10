package k8s

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// A 4xx answer from the API server about one specific object (NotFound,
// AlreadyExists, Conflict, Invalid, Forbidden) proves the cluster is
// reachable. Recording it as a health failure made one missing pod or one
// uninstalled CRD flip the whole cluster to "Cluster unreachable" in the UI
// (reproduced live: GET of a nonexistent pod -> presence reachable=false).
func TestUpdateHealth_APIServerAnswersDoNotMarkClusterUnhealthy(t *testing.T) {
	gr := schema.GroupResource{Resource: "pods"}
	cases := map[string]error{
		"not found":      apierrors.NewNotFound(gr, "does-not-exist"),
		"already exists": apierrors.NewAlreadyExists(gr, "dup"),
		"conflict":       apierrors.NewConflict(gr, "x", errors.New("changed")),
		"forbidden":      apierrors.NewForbidden(gr, "x", errors.New("rbac")),
		"invalid":        apierrors.NewBadRequest("bad"),
		"wrapped 404":    errors.Join(errors.New("ctx"), apierrors.NewNotFound(gr, "w")),
	}
	for name, apiErr := range cases {
		t.Run(name, func(t *testing.T) {
			c := NewClientForTest(nil)
			c.updateHealth(nil, time.Millisecond) // start healthy
			c.updateHealth(apiErr, time.Millisecond)

			healthy, _, lastErr, _ := c.HealthStatus()
			if !healthy || lastErr != nil {
				t.Fatalf("API-server answer %v must not mark cluster unhealthy (healthy=%v lastErr=%v)", apiErr, healthy, lastErr)
			}
		})
	}
}

// Real connectivity / auth failures must still mark the cluster unhealthy.
func TestUpdateHealth_ConnectivityAndAuthFailuresStillUnhealthy(t *testing.T) {
	gr := schema.GroupResource{Resource: "pods"}
	cases := map[string]error{
		"deadline":      context.DeadlineExceeded,
		"net op error":  &net.OpError{Op: "dial", Err: errors.New("connection refused")},
		"unauthorized":  apierrors.NewUnauthorized("expired token"),
		"unavailable":   apierrors.NewServiceUnavailable("down"),
		"timeout":       apierrors.NewTimeoutError("slow", 1),
		"too many":      apierrors.NewTooManyRequests("slow down", 1),
		"internal":      apierrors.NewInternalError(errors.New("boom")),
		"plain unknown": errors.New("something odd"),
	}
	_ = gr
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			c := NewClientForTest(nil)
			c.updateHealth(err, time.Millisecond)
			healthy, _, lastErr, _ := c.HealthStatus()
			if healthy || lastErr == nil {
				t.Fatalf("%v must mark cluster unhealthy (healthy=%v)", err, healthy)
			}
		})
	}
}

// A real failure followed by an API-server answer proves recovery.
func TestUpdateHealth_APIAnswerClearsPriorConnectivityError(t *testing.T) {
	c := NewClientForTest(nil)
	c.updateHealth(context.DeadlineExceeded, time.Millisecond)
	c.updateHealth(apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "x"), time.Millisecond)
	healthy, _, lastErr, _ := c.HealthStatus()
	if !healthy || lastErr != nil {
		t.Fatalf("a 404 reply proves the API server is reachable; want healthy, got healthy=%v lastErr=%v", healthy, lastErr)
	}
}
