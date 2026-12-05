package main

import (
	"errors"
	"testing"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/k8s"
)

type fakeClientGetter struct {
	client *k8s.Client
	err    error
}

func (f *fakeClientGetter) GetClient(id string) (*k8s.Client, error) {
	return f.client, f.err
}

// User-reported bug: a cluster whose kubeconfig context no longer exists
// never gets a live client, so GetClient always errors — before this fix,
// that produced a zero-value LastCheckedAt, which the frontend reads as
// "never checked" and shows "Checking connection…" forever. "No client"
// is itself a real, timestamped check result, not an absence of one.
func TestNewReachabilityChecker_NoClientGetsRealTimestampNotZeroValue(t *testing.T) {
	getter := &fakeClientGetter{err: errors.New("client not found for cluster abc123")}
	checker := newReachabilityChecker(getter)

	before := time.Now()
	status := checker("abc123")
	after := time.Now()

	if status.Reachable {
		t.Error("Reachable = true, want false — no live client exists")
	}
	if status.LastCheckedAt.IsZero() {
		t.Fatal("LastCheckedAt is zero — this is exactly the bug: the frontend treats a zero LastCheckedAt as " +
			"'never checked' and shows an infinite 'Checking connection…' spinner instead of Unreachable")
	}
	if status.LastCheckedAt.Before(before) || status.LastCheckedAt.After(after) {
		t.Errorf("LastCheckedAt = %v, want a timestamp between %v and %v", status.LastCheckedAt, before, after)
	}
	if status.LastError == "" {
		t.Error("LastError is empty, want the GetClient error surfaced so the UI/logs can explain why")
	}
}
