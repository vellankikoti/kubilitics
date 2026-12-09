package preflight

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const (
	versionPath = "/version"
	reviewPath  = "/apis/authentication.k8s.io/v1/selfsubjectreviews"
)

func writeKubeconfig(t *testing.T, serverURL, userYAML string) string {
	t.Helper()
	cfg := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: %s
    insecure-skip-tls-verify: true
users:
- name: u
  user:
%s
contexts:
- name: ctx
  context:
    cluster: c
    user: u
current-context: ctx
`, serverURL, userYAML)
	p := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(p, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const tokenUser = "    token: test-token-123"

func k8sServer(t *testing.T, version, review http.HandlerFunc) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(versionPath, version)
	mux.HandleFunc(reviewPath, review)
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return srv
}

func okVersion(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"major":"1","minor":"34","gitVersion":"v1.34.9"}`))
}

func reviewAs(user string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"apiVersion":"authentication.k8s.io/v1","kind":"SelfSubjectReview","status":{"userInfo":{"username":%q}}}`, user)
	}
}

func unauthorized(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "Unauthorized", http.StatusUnauthorized)
}

func probeOf(path string) Result {
	return Probe(context.Background(), ProbeInput{KubeconfigPath: path, Context: "ctx"})
}

func TestProbe_Ready(t *testing.T) {
	srv := k8sServer(t, okVersion, reviewAs("alice"))
	r := probeOf(writeKubeconfig(t, srv.URL, tokenUser))
	if r.State != StateReady {
		t.Fatalf("state = %q (%s), want ready", r.State, r.Reason)
	}
	if r.ServerVersion != "v1.34.9" || r.User != "alice" {
		t.Fatalf("version/user = %q/%q", r.ServerVersion, r.User)
	}
	if r.CheckedAt.IsZero() {
		t.Fatal("CheckedAt must always be set")
	}
}

func TestProbe_AnonymousVersionIsNotReady(t *testing.T) {
	srv := k8sServer(t, okVersion, reviewAs("system:anonymous"))
	r := probeOf(writeKubeconfig(t, srv.URL, tokenUser))
	if r.State != StateLoginRequired {
		t.Fatalf("state = %q, want login_required: /version alone must never mean Ready", r.State)
	}
}

func TestProbe_Expired401(t *testing.T) {
	srv := k8sServer(t, unauthorized, unauthorized)
	r := probeOf(writeKubeconfig(t, srv.URL, tokenUser))
	if r.State != StateLoginRequired {
		t.Fatalf("state = %q (%s), want login_required", r.State, r.Reason)
	}
	if r.Hint == "" {
		t.Fatal("login_required must carry a hint")
	}
	if strings.Contains(r.Reason+r.Hint, "test-token-123") {
		t.Fatal("token leaked into result")
	}
}

func TestProbe_HTMLOn200IsUnreachable(t *testing.T) {
	html := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>Sign in to the guest wifi</body></html>"))
	}
	srv := k8sServer(t, html, html)
	r := probeOf(writeKubeconfig(t, srv.URL, tokenUser))
	if r.State != StateUnreachable || !strings.Contains(strings.ToLower(r.Reason), "unexpected response") {
		t.Fatalf("got %q / %q, want unreachable + 'unexpected response'", r.State, r.Reason)
	}
}

func TestProbe_SlowServerTimesOut(t *testing.T) {
	t.Parallel()
	slow := func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(15 * time.Second):
		}
	}
	srv := k8sServer(t, slow, slow)
	start := time.Now()
	r := probeOf(writeKubeconfig(t, srv.URL, tokenUser))
	if d := time.Since(start); d > 6*time.Second {
		t.Fatalf("probe took %s, want <= 6s", d)
	}
	if r.State != StateUnreachable {
		t.Fatalf("state = %q (%s), want unreachable", r.State, r.Reason)
	}
}

func execUser(command string, args ...string) string {
	var sb strings.Builder
	sb.WriteString("    exec:\n      apiVersion: client.authentication.k8s.io/v1\n      command: " + command + "\n      interactiveMode: IfAvailable\n      args:\n")
	for _, a := range args {
		sb.WriteString("      - \"" + a + "\"\n")
	}
	return sb.String()
}

func TestProbe_ExecPluginHangsIsBounded(t *testing.T) {
	t.Parallel()
	srv := k8sServer(t, okVersion, reviewAs("alice"))
	start := time.Now()
	r := probeOf(writeKubeconfig(t, srv.URL, execUser("sleep", "30")))
	if d := time.Since(start); d > 6*time.Second {
		t.Fatalf("probe took %s with a hung exec plugin, want <= 6s", d)
	}
	if r.State != StatePluginFailed {
		t.Fatalf("state = %q (%s), want plugin_failed", r.State, r.Reason)
	}
}

func TestProbe_ExecMissing(t *testing.T) {
	srv := k8sServer(t, okVersion, reviewAs("alice"))
	r := probeOf(writeKubeconfig(t, srv.URL, execUser("definitely-not-installed-xyz")))
	if r.State != StatePluginMissing {
		t.Fatalf("state = %q (%s), want plugin_missing", r.State, r.Reason)
	}
	if !strings.Contains(r.Reason, "definitely-not-installed-xyz") {
		t.Fatalf("reason should name the missing binary: %q", r.Reason)
	}
}

func TestProbe_ExecInteractiveModeNever(t *testing.T) {
	srv := k8sServer(t, okVersion, reviewAs("alice"))
	cfg, err := buildConfig(ProbeInput{KubeconfigPath: writeKubeconfig(t, srv.URL, execUser("aws")), Context: "ctx"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ExecProvider == nil || cfg.ExecProvider.InteractiveMode != clientcmdapi.NeverExecInteractiveMode {
		t.Fatalf("exec provider must be forced non-interactive, got %+v", cfg.ExecProvider)
	}
}

func TestProbe_MissingContext(t *testing.T) {
	srv := k8sServer(t, okVersion, reviewAs("alice"))
	r := Probe(context.Background(), ProbeInput{KubeconfigPath: writeKubeconfig(t, srv.URL, tokenUser), Context: "nope"})
	if r.State != StateInvalidConfig {
		t.Fatalf("state = %q (%s), want invalid_config", r.State, r.Reason)
	}
}
