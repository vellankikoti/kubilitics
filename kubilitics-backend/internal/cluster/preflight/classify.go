package preflight

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// ErrUnexpectedResponse marks a 200 that is not a Kubernetes API answer
// (captive portal, corporate proxy login page, wrong port).
var ErrUnexpectedResponse = errors.New("unexpected response")

var (
	execNameRe = regexp.MustCompile(`executable (\S+)`)
	safeNameRe = regexp.MustCompile(`^[A-Za-z0-9._+/-]{1,64}$`)
)

// Classify maps a failure to a verdict and a fixed, human-readable reason.
// Reasons are built from constants (plus a sanitized executable name) and
// never echo err.Error(), so a token that ended up in an error string cannot
// reach the UI. hasCredentials says whether the kubeconfig user entry carries
// any credential at all (token, client cert, exec, auth-provider); it settles
// the ambiguous 403 case.
func Classify(err error, hasCredentials bool) (State, string) {
	if err == nil {
		return StateReady, ""
	}
	msg := err.Error()

	// Credential plugin problems come first: they surface as wrapped errors
	// whose text also mentions network/auth words.
	if errors.Is(err, exec.ErrNotFound) ||
		(strings.Contains(msg, "exec: executable") && strings.Contains(msg, "not found")) { // client-go's own wording
		return StatePluginMissing, fmt.Sprintf("Credential plugin %q is not installed or not on PATH", execName(msg))
	}
	if strings.Contains(msg, "exec: executable") || strings.Contains(msg, "getting credentials") {
		return StatePluginFailed, fmt.Sprintf("Credential plugin %q failed — your login may have expired", execName(msg))
	}

	if errors.Is(err, ErrUnexpectedResponse) {
		return StateUnreachable, "Unexpected response from the server (not a Kubernetes API) — a proxy or login page may be in the way"
	}

	if errors.Is(err, os.ErrNotExist) || strings.Contains(msg, "context was not found") ||
		(strings.Contains(msg, "context") && strings.Contains(msg, "does not exist")) ||
		strings.Contains(msg, "no context exists") || strings.Contains(msg, "invalid configuration") {
		return StateInvalidConfig, "kubeconfig is invalid or references a missing file or context"
	}

	if apierrors.IsUnauthorized(err) {
		return StateLoginRequired, "Login expired or missing — the cluster rejected the credentials"
	}
	if apierrors.IsForbidden(err) {
		if hasCredentials {
			return StateReady, "Connected, but this user has limited permissions"
		}
		return StateLoginRequired, "Login missing — the cluster treats this connection as anonymous"
	}

	var unknownAuth x509.UnknownAuthorityError
	var certInvalid x509.CertificateInvalidError
	var hostErr x509.HostnameError
	var certVerify *tls.CertificateVerificationError
	if errors.As(err, &unknownAuth) || errors.As(err, &certInvalid) || errors.As(err, &hostErr) ||
		errors.As(err, &certVerify) || strings.Contains(msg, "x509:") || strings.Contains(msg, "tls:") {
		return StateUnreachable, "TLS certificate could not be verified"
	}

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return StateUnreachable, "DNS lookup failed — check the hostname and your network/VPN"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return StateUnreachable, "Connection timed out"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return StateUnreachable, "Connection timed out"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return StateUnreachable, "Connection refused"
	}
	if errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
		return StateUnreachable, "Network unreachable — check your VPN or network"
	}

	return StateUnreachable, "Could not reach the cluster"
}

func execName(msg string) string {
	if m := execNameRe.FindStringSubmatch(msg); len(m) == 2 && safeNameRe.MatchString(m[1]) {
		return m[1]
	}
	return "unknown"
}

// HintFor returns a copyable, static fix suggestion. It is text only:
// Kubilitics never runs it.
func HintFor(state State, provider, serverURL, contextName string) string {
	switch state {
	case StateLoginRequired, StatePluginFailed:
		switch strings.ToLower(provider) {
		case "openshift":
			if serverURL != "" {
				return "oc login " + serverURL
			}
			return "oc login <server-url>"
		case "eks":
			return "aws sso login   (or: aws eks update-kubeconfig --name <cluster>)"
		case "gke":
			return "gcloud auth login"
		case "aks":
			return "az login"
		}
		return fmt.Sprintf("Refresh the credentials for context %q, then press Recheck", contextName)
	case StatePluginMissing:
		return "Install the credential plugin named above and make sure it is on your PATH, then press Recheck"
	case StateUnreachable:
		if serverURL != "" {
			return "Check VPN / network access to " + serverURL
		}
		return "Check VPN / network access to the cluster"
	case StateInvalidConfig:
		return fmt.Sprintf("Fix or remove context %q in your kubeconfig", contextName)
	}
	return ""
}
