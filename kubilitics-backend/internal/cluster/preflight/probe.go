package preflight

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	authv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/kubilitics/kubilitics-backend/internal/pkg/safego"
)

const (
	// probeTimeout bounds each HTTP call.
	probeTimeout = 4 * time.Second
	// hardDeadline bounds the whole probe, including a credential plugin that
	// ignores every context (client-go runs exec plugins outside the request
	// context, so only an outer watchdog can contain a hung one).
	hardDeadline = 5 * time.Second

	anonymousUser = "system:anonymous"
)

// ProbeInput identifies one kubeconfig context to check.
type ProbeInput struct {
	KubeconfigPath string
	Context        string
	Provider       string // optional; only used to pick a fix hint
}

// buildConfig loads the context without ever prompting and forces any exec
// credential plugin into non-interactive mode, so a probe can never open a
// browser or ask for input.
func buildConfig(in ProbeInput) (*rest.Config, error) {
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: in.KubeconfigPath},
		&clientcmd.ConfigOverrides{CurrentContext: in.Context},
	).ClientConfig()
	if err != nil {
		return nil, err
	}
	cfg.Timeout = probeTimeout
	if cfg.ExecProvider != nil {
		cfg.ExecProvider.InteractiveMode = clientcmdapi.NeverExecInteractiveMode
	}
	return cfg, nil
}

func hasCredentials(cfg *rest.Config) bool {
	return cfg.BearerToken != "" || cfg.BearerTokenFile != "" || cfg.Username != "" ||
		len(cfg.CertData) > 0 || cfg.CertFile != "" ||
		cfg.ExecProvider != nil || cfg.AuthProvider != nil
}

// Probe checks one context and always returns a verdict (never an error).
// It makes one /version call and one authenticated SelfSubjectReview on a
// short-lived client: no informers, no list calls.
func Probe(ctx context.Context, in ProbeInput) Result {
	cfg, err := buildConfig(in)
	if err != nil {
		state, reason := Classify(err, false)
		return finish(Result{State: state, Reason: reason}, in, "")
	}

	done := make(chan Result, 1)
	safego.Go("preflight-probe", func() { done <- run(ctx, cfg) })

	select {
	case r := <-done:
		return finish(r, in, cfg.Host)
	case <-time.After(hardDeadline):
		if cfg.ExecProvider != nil {
			return finish(Result{State: StatePluginFailed, Reason: "Credential plugin did not respond in time — your login may have expired"}, in, cfg.Host)
		}
		return finish(Result{State: StateUnreachable, Reason: "Connection timed out"}, in, cfg.Host)
	case <-ctx.Done():
		return finish(Result{State: StateUnreachable, Reason: "Check was cancelled"}, in, cfg.Host)
	}
}

func finish(r Result, in ProbeInput, serverURL string) Result {
	r.CheckedAt = time.Now()
	if r.State != StateReady {
		r.Hint = HintFor(r.State, in.Provider, serverURL, in.Context)
	}
	return r
}

func run(ctx context.Context, cfg *rest.Config) Result {
	reqCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	creds := hasCredentials(cfg)

	disco, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		state, reason := Classify(err, creds)
		return Result{State: state, Reason: reason}
	}
	started := time.Now()
	raw, err := disco.RESTClient().Get().AbsPath("/version").Do(reqCtx).Raw()
	latency := time.Since(started).Milliseconds()
	if err != nil {
		state, reason := Classify(err, creds)
		return Result{State: state, Reason: reason}
	}
	var v struct {
		GitVersion string `json:"gitVersion"`
	}
	if json.Unmarshal(raw, &v) != nil || v.GitVersion == "" {
		state, reason := Classify(fmt.Errorf("/version: %w", ErrUnexpectedResponse), creds)
		return Result{State: state, Reason: reason}
	}
	res := Result{State: StateReady, ServerVersion: v.GitVersion, LatencyMs: latency}

	// /version is often readable anonymously, so it proves nothing about the
	// user's credentials. Ask the cluster who it thinks we are.
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		state, reason := Classify(err, creds)
		return Result{State: state, Reason: reason}
	}
	review, err := cs.AuthenticationV1().SelfSubjectReviews().Create(reqCtx, &authv1.SelfSubjectReview{}, metav1.CreateOptions{})
	switch {
	case err == nil:
		res.User = review.Status.UserInfo.Username
		if res.User == anonymousUser {
			return Result{State: StateLoginRequired, Reason: "Login missing — the cluster treats this connection as anonymous", ServerVersion: v.GitVersion, LatencyMs: latency}
		}
		return res
	case apierrors.IsNotFound(err) || apierrors.IsMethodNotSupported(err):
		// Older clusters have no SelfSubjectReview; any authenticated user may create a SelfSubjectAccessReview.
		_, err = cs.AuthorizationV1().SelfSubjectAccessReviews().Create(reqCtx, &authzv1.SelfSubjectAccessReview{
			Spec: authzv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authzv1.ResourceAttributes{Verb: "get", Resource: "namespaces"}},
		}, metav1.CreateOptions{})
		if err == nil {
			return res
		}
	}
	state, reason := Classify(err, creds)
	out := Result{State: state, Reason: reason, ServerVersion: v.GitVersion, LatencyMs: latency}
	if state == StateReady {
		out.User = res.User
	}
	return out
}
