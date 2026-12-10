package preflight

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestClassify(t *testing.T) {
	gr := schema.GroupResource{Resource: "selfsubjectreviews"}
	tests := []struct {
		name      string
		err       error
		hasCreds  bool
		wantState State
		reasonHas string
	}{
		{"401", apierrors.NewUnauthorized("token expired"), true, StateLoginRequired, "login"},
		{"x509", &url.Error{Op: "Get", URL: "https://x", Err: x509.UnknownAuthorityError{}}, true, StateUnreachable, "certificate"},
		{"dns", &net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}, true, StateUnreachable, "DNS"},
		{"deadline", context.DeadlineExceeded, true, StateUnreachable, "timed out"},
		{"refused", fmt.Errorf("dial: %w", syscall.ECONNREFUSED), true, StateUnreachable, "refused"},
		{"exec missing", fmt.Errorf("exec: executable aws not found: %w", exec.ErrNotFound), true, StatePluginMissing, "aws"},
		{"client-go exec not found", errors.New("exec: executable aws not found"), true, StatePluginMissing, "aws"},
		{"context missing", errors.New(`context "nope" does not exist`), true, StateInvalidConfig, "kubeconfig"},
		{"non-k8s 200", fmt.Errorf("/version: %w", ErrUnexpectedResponse), true, StateUnreachable, "unexpected response"},
		{"exec fails", errors.New("getting credentials: exec: executable oc failed with exit code 1"), true, StatePluginFailed, "oc"},
		{"missing file", fmt.Errorf("loading kubeconfig: %w", os.ErrNotExist), true, StateInvalidConfig, "kubeconfig"},
		{"forbidden with creds is ready", apierrors.NewForbidden(gr, "", errors.New("no")), true, StateReady, ""},
		{"forbidden without creds is login", apierrors.NewForbidden(gr, "", errors.New("no")), false, StateLoginRequired, "login"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state, reason := Classify(tt.err, tt.hasCreds)
			if state != tt.wantState {
				t.Fatalf("state = %q, want %q (reason %q)", state, tt.wantState, reason)
			}
			if !strings.Contains(strings.ToLower(reason), strings.ToLower(tt.reasonHas)) {
				t.Fatalf("reason %q does not contain %q", reason, tt.reasonHas)
			}
		})
	}
}

func TestReasonNeverContainsToken(t *testing.T) {
	errs := []error{
		errors.New("Authorization: Bearer sha256~SECRETTOKEN"),
		fmt.Errorf("Get https://x: %w", errors.New("token SECRETTOKEN rejected")),
		apierrors.NewUnauthorized("Bearer SECRETTOKEN"),
	}
	for _, e := range errs {
		_, reason := Classify(e, true)
		if strings.Contains(reason, "SECRETTOKEN") {
			t.Fatalf("reason leaks token: %q", reason)
		}
	}
}

func TestHealsOnlyReadyAndUnreachable(t *testing.T) {
	for _, s := range []State{StateReady, StateUnreachable} {
		if !s.Heals() {
			t.Errorf("%s should heal on a timer", s)
		}
	}
	for _, s := range []State{StateLoginRequired, StatePluginMissing, StatePluginFailed, StateInvalidConfig, StateChecking} {
		if s.Heals() {
			t.Errorf("%s must not be re-probed on a timer", s)
		}
	}
}

func TestHintFor(t *testing.T) {
	if h := HintFor(StateLoginRequired, "openshift", "https://api.x:6443", "ctx"); !strings.Contains(h, "oc login") || !strings.Contains(h, "https://api.x:6443") {
		t.Errorf("openshift hint: %q", h)
	}
	if h := HintFor(StateLoginRequired, "eks", "", "ctx"); !strings.Contains(h, "aws sso login") {
		t.Errorf("eks hint: %q", h)
	}
	if h := HintFor(StateLoginRequired, "gke", "", "ctx"); !strings.Contains(h, "gcloud auth login") {
		t.Errorf("gke hint: %q", h)
	}
	if h := HintFor(StateLoginRequired, "", "", "my-ctx"); !strings.Contains(h, "my-ctx") {
		t.Errorf("generic hint: %q", h)
	}
	if h := HintFor(StateReady, "", "", "ctx"); h != "" {
		t.Errorf("ready needs no hint, got %q", h)
	}
}
