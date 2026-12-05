package main

import (
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/cluster/discovery"
	"github.com/kubilitics/kubilitics-backend/internal/k8s"
)

// clientGetter is the one method newReachabilityChecker needs from
// service.ClusterService — narrowed so it can be faked in tests without
// implementing that interface's entire surface.
type clientGetter interface {
	GetClient(id string) (*k8s.Client, error)
}

// newReachabilityChecker reports live reachability for a registered
// cluster by its backend session ID.
//
// Bug fixed here (user-reported, multiple Mac users): a cluster whose
// kubeconfig context no longer exists (LoadClustersFromRepo skips
// creating a client for it at startup) has GetClient fail forever —
// previously this returned a bare Reachable:false with a zero-value
// LastCheckedAt, which ClusterPickerPage.tsx's `!last_checked_at ?
// 'checking' : ...` reads as "never checked yet," not "checked, no
// client exists." The cluster picker showed "Checking connection…"
// forever for any such cluster, with no competitor tool having an
// equivalent indefinite spinner for this case. "No live client" is
// itself a definitive, real-time reachability result — it now gets a
// real LastCheckedAt (and the GetClient error as LastError) so the
// frontend correctly settles to "Unreachable" instead of spinning
// forever.
func newReachabilityChecker(clusterService clientGetter) discovery.ReachabilityChecker {
	return func(sessionID string) discovery.ReachabilityStatus {
		client, err := clusterService.GetClient(sessionID)
		if err != nil {
			return discovery.ReachabilityStatus{Reachable: false, LastCheckedAt: time.Now(), LastError: err.Error()}
		}
		isHealthy, lastSuccess, lastErr, _ := client.HealthStatus()
		lastErrStr := ""
		if lastErr != nil {
			lastErrStr = lastErr.Error()
		}
		return discovery.ReachabilityStatus{
			Reachable:     isHealthy,
			LastCheckedAt: client.LastCheckedAt(),
			LastSuccessAt: lastSuccess,
			LastError:     lastErrStr,
		}
	}
}
