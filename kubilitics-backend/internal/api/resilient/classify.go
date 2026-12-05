package resilient

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/url"
	"strings"
	"syscall"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// IsTransientClusterError reports whether err indicates the *cluster*
// is temporarily unreachable or misconfigured, as opposed to a real
// server bug or a genuine 4xx about a specific resource. Transient
// errors MUST produce HTTP 200 + Reachable:false, never 5xx.
//
// Conservative default: unknown errors return false so they surface
// as 5xx and get investigated.
func IsTransientClusterError(err error) bool {
	if err == nil {
		return false
	}

	// context.DeadlineExceeded / Canceled — request timed out talking to apiserver.
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}

	// Network errors: connection refused, reset, no route, DNS lookup failures.
	var netErr *net.OpError
	if errors.As(err, &netErr) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.EHOSTUNREACH,
			syscall.ENETUNREACH, syscall.ETIMEDOUT:
			return true
		}
	}

	// TLS handshake failures — rotated certs, clock skew, unknown CA.
	var tlsErr *tls.CertificateVerificationError
	if errors.As(err, &tlsErr) {
		return true
	}
	if strings.Contains(err.Error(), "tls: ") || strings.Contains(err.Error(), "x509:") {
		return true
	}

	// url.Error wraps many of the above; check the inner cause.
	var uerr *url.Error
	if errors.As(err, &uerr) && uerr.Err != nil && uerr.Err != err && IsTransientClusterError(uerr.Err) {
		return true
	}

	// Kubernetes API: unauthorized (expired token), service unavailable.
	// NotFound/Conflict/BadRequest are NOT transient — they're about specific resources.
	if apierrors.IsUnauthorized(err) || apierrors.IsServiceUnavailable(err) ||
		apierrors.IsServerTimeout(err) || apierrors.IsTooManyRequests(err) ||
		apierrors.IsInternalError(err) {
		return true
	}

	// Cluster registration errors from resolveClusterID / GetOrReconnectClient.
	// These are not server bugs — the cluster ID is unknown or reconnect failed.
	// Return 200+reachable:false rather than 500 so the frontend sees a clean
	// "unreachable" state instead of an opaque internal error.
	msg := err.Error()
	if strings.Contains(msg, "cluster not found") ||
		strings.Contains(msg, "failed to create client") ||
		strings.Contains(msg, "failed to reconnect") {
		return true
	}

	return false
}

// HumanizeClusterError turns a raw client-go/network error into a short,
// non-technical sentence suitable for direct display in the UI — never the
// raw error text. Before this existed, WrapClusterHandler (wrap.go) put
// err.Error() straight into the API response's ErrorMessage field, and
// ClusterUnreachableBoundary (kubilitics-frontend) rendered it verbatim —
// a real user report called this out directly: a banner reading
// `Cluster unreachable — connection "https://<pag-endpoint>:7202...
// limit=1": context deadline exceeded` is meaningless to anyone who isn't
// reading client-go source. Every branch here mirrors a classification
// IsTransientClusterError above already makes (so "is this transient" and
// "how do I describe it" can never disagree), in the same priority order,
// plus a generic fallback for anything neither function has seen yet — the
// fallback is deliberately still plain English, never the raw error, so a
// new error shape can't regress back to showing Go internals before
// someone gets around to classifying it.
func HumanizeClusterError(err error) string {
	if err == nil {
		return ""
	}

	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "Connection to the cluster timed out. This is common over a slow or private network link."
	}

	// Check the specific syscall errno BEFORE the generic *net.OpError/
	// *net.DNSError wrappers below: both of those types commonly wrap one
	// of these errnos directly (errors.As unwraps through them), and the
	// specific case ("connection refused") is always more useful to show
	// than the generic one ("could not reach the network address").
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.ECONNREFUSED:
			return "The cluster refused the connection. It may be down or the API server port is wrong."
		case syscall.ECONNRESET:
			return "The connection to the cluster was reset partway through."
		case syscall.EHOSTUNREACH, syscall.ENETUNREACH:
			return "The cluster's network is unreachable from here."
		case syscall.ETIMEDOUT:
			return "Connection to the cluster timed out."
		}
	}
	var netErr *net.OpError
	if errors.As(err, &netErr) {
		return "Could not reach the cluster's network address. The cluster may be offline, or a firewall/VPN/private endpoint is blocking the connection."
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "Could not resolve the cluster's address (DNS lookup failed)."
	}

	var tlsErr *tls.CertificateVerificationError
	if errors.As(err, &tlsErr) {
		return "The cluster's TLS certificate could not be verified (expired cert, wrong CA, or clock skew)."
	}
	if strings.Contains(err.Error(), "tls: ") || strings.Contains(err.Error(), "x509:") {
		return "A TLS/certificate problem is blocking the connection to the cluster."
	}

	var uerr *url.Error
	if errors.As(err, &uerr) && uerr.Err != nil && uerr.Err != err {
		if inner := HumanizeClusterError(uerr.Err); inner != "" {
			return inner
		}
	}

	if apierrors.IsUnauthorized(err) {
		return "Authentication to the cluster was rejected — the credentials in its kubeconfig may have expired or been revoked."
	}
	if apierrors.IsServiceUnavailable(err) || apierrors.IsServerTimeout(err) {
		return "The cluster's API server is temporarily unavailable."
	}
	if apierrors.IsTooManyRequests(err) {
		return "The cluster's API server is rate-limiting requests right now."
	}
	if apierrors.IsInternalError(err) {
		return "The cluster's API server reported an internal error."
	}

	msg := err.Error()
	if strings.Contains(msg, "cluster not found") {
		return "This cluster is no longer registered."
	}
	if strings.Contains(msg, "failed to create client") || strings.Contains(msg, "failed to reconnect") {
		return "Could not establish a connection to the cluster."
	}

	return "The cluster could not be reached for an unrecognized reason. Check the backend logs for details."
}
