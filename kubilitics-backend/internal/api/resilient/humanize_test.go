package resilient

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// assertNoRawGoInternals is the real point of every test in this file: the
// exact bug reported was a raw client-go/network error string reaching the
// user verbatim (`Cluster unreachable — connection "https://<pag-
// endpoint>...": context deadline exceeded`). It's not enough for
// HumanizeClusterError to return SOME string — it must not leak the shapes
// raw Go errors take.
func assertNoRawGoInternals(t *testing.T, got string) {
	t.Helper()
	if got == "" {
		t.Fatal("expected a non-empty human message")
	}
	lower := strings.ToLower(got)
	for _, leak := range []string{"context deadline exceeded", "dial tcp", "lookup apiserver", "lookup api", "x509:", "tls:", "\"https://", "\"http://"} {
		if strings.Contains(lower, leak) {
			t.Errorf("message leaks raw Go/network internals (%q): %q", leak, got)
		}
	}
}

func TestHumanizeClusterError_NilIsEmpty(t *testing.T) {
	if got := HumanizeClusterError(nil); got != "" {
		t.Fatalf("want empty string for nil error, got %q", got)
	}
}

func TestHumanizeClusterError_ContextDeadlineExceeded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Nanosecond)
	defer cancel()
	time.Sleep(2 * time.Nanosecond)
	got := HumanizeClusterError(ctx.Err())
	assertNoRawGoInternals(t, got)
	if !strings.Contains(strings.ToLower(got), "timed out") {
		t.Errorf("want a timeout message, got %q", got)
	}
}

// This is the literal reported case: a url.Error (what client-go's HTTP
// transport returns) wrapping a dial-string and context.DeadlineExceeded —
// its Error() string is exactly the raw text the user saw in the banner.
func TestHumanizeClusterError_URLErrorWrappingDeadlineExceeded(t *testing.T) {
	raw := &url.Error{
		Op:  "Get",
		URL: "https://1457a9b2-d5ff-4df2-8643-b1976d4fe80e-1.us-south.pag.appdomain.cloud:7202/api/v1/nodes?limit=1",
		Err: context.DeadlineExceeded,
	}
	got := HumanizeClusterError(raw)
	assertNoRawGoInternals(t, got)
	if !strings.Contains(strings.ToLower(got), "timed out") {
		t.Errorf("want a timeout message for the wrapped deadline-exceeded cause, got %q", got)
	}
}

func TestHumanizeClusterError_ConnectionRefused(t *testing.T) {
	err := &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	got := HumanizeClusterError(err)
	assertNoRawGoInternals(t, got)
	if !strings.Contains(strings.ToLower(got), "refused") {
		t.Errorf("want a refused-connection message, got %q", got)
	}
}

func TestHumanizeClusterError_DNSFailure(t *testing.T) {
	err := &net.DNSError{Err: "no such host", Name: "apiserver.example.com", IsNotFound: true}
	got := HumanizeClusterError(err)
	assertNoRawGoInternals(t, got)
	if !strings.Contains(strings.ToLower(got), "resolve") {
		t.Errorf("want a DNS-resolution message, got %q", got)
	}
}

func TestHumanizeClusterError_TLSCertVerification(t *testing.T) {
	err := &tls.CertificateVerificationError{Err: fmt.Errorf("x509: certificate has expired")}
	got := HumanizeClusterError(err)
	assertNoRawGoInternals(t, got)
	if !strings.Contains(strings.ToLower(got), "certificate") {
		t.Errorf("want a certificate message, got %q", got)
	}
}

func TestHumanizeClusterError_Unauthorized(t *testing.T) {
	err := apierrors.NewUnauthorized("token expired")
	got := HumanizeClusterError(err)
	assertNoRawGoInternals(t, got)
	if !strings.Contains(strings.ToLower(got), "authentication") {
		t.Errorf("want an authentication message, got %q", got)
	}
}

func TestHumanizeClusterError_ServiceUnavailable(t *testing.T) {
	err := apierrors.NewServiceUnavailable("apiserver down")
	got := HumanizeClusterError(err)
	assertNoRawGoInternals(t, got)
}

func TestHumanizeClusterError_NotFoundOnResourceIsNotClusterUnreachable(t *testing.T) {
	// Sanity: this isn't a case HumanizeClusterError is meant to handle well
	// (IsTransientClusterError already says this is NOT a cluster-unreachable
	// case), but it still must never leak raw internals if ever called on one.
	err := apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "mypod")
	got := HumanizeClusterError(err)
	assertNoRawGoInternals(t, got)
}

func TestHumanizeClusterError_UnrecognizedErrorStillHumanized(t *testing.T) {
	got := HumanizeClusterError(fmt.Errorf("dial tcp 10.0.0.5:6443: connect: connection timed out"))
	assertNoRawGoInternals(t, got)
}

func TestHumanizeClusterError_ClusterNotFound(t *testing.T) {
	got := HumanizeClusterError(fmt.Errorf("cluster not found: abc-123"))
	assertNoRawGoInternals(t, got)
	if !strings.Contains(strings.ToLower(got), "registered") {
		t.Errorf("want a not-registered message, got %q", got)
	}
}
