package k8s

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsclientset "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	apiextensionsinformers "k8s.io/apiextensions-apiserver/pkg/client/informers/externalversions"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	vpaclientset "k8s.io/autoscaler/vertical-pod-autoscaler/pkg/client/clientset/versioned"
	vpainformers "k8s.io/autoscaler/vertical-pod-autoscaler/pkg/client/informers/externalversions"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/tools/cache"
	kubeaggregatorclientset "k8s.io/kube-aggregator/pkg/client/clientset_generated/clientset"
	kubeaggregatorinformers "k8s.io/kube-aggregator/pkg/client/informers/externalversions"
)

// ResourceEventHandler handles resource events
type ResourceEventHandler func(eventType string, obj interface{})

// InformerManager manages Kubernetes informers for real-time updates.
// After Start() completes and HasSynced() returns true, its stores contain
// a full snapshot of all cluster resources — reads are sub-millisecond.
type InformerManager struct {
	client   *Client
	factory  informers.SharedInformerFactory
	stopCh   chan struct{}
	handlers map[string]ResourceEventHandler
	// client-go's generated informers (factory.Core().V1().Pods().Informer(),
	// etc.) already register cache.Indexers{cache.NamespaceIndex:
	// cache.MetaNamespaceIndexFunc} by default — GetIndexer() exposes that
	// for O(1) namespace lookups via ByIndex; GetStore() would throw it away.
	stores map[string]cache.Indexer
	// informers holds the SAME informer objects stores' indexers came from,
	// keyed identically — populated in the one shared choke point,
	// setupInformer, so none of the ~34 setupXInformer call sites needed
	// touching. Lets SyncProgress() report true per-kind sync status
	// (each SharedIndexInformer's own HasSynced()) instead of only the
	// single all-or-nothing `synced` flag below, which only becomes true
	// once EVERY kind on the main factory has finished — see SyncProgress's
	// doc comment for why that distinction matters to the UI.
	informers map[string]cache.SharedIndexInformer
	synced    atomic.Bool // true after the MAIN factory's WaitForCacheSync succeeds
	// started flips true in Start() once every informer has been registered in
	// im.informers (right before the factories run). WaitEssentialSynced reads
	// im.informers only after this, so it never races the registration phase.
	started atomic.Bool
	// crdFactory is a separate SharedInformerFactory for CustomResourceDefinition:
	// apiextensions.k8s.io isn't part of kubernetes.Interface, so it needs its own
	// clientset. nil if that clientset failed to construct — CRDs then keep using
	// the direct API fallback, same as any other uncached kind.
	crdFactory apiextensionsinformers.SharedInformerFactory
	// crdSynced tracks the CRD factory's own sync state, deliberately SEPARATE from
	// `synced` above. CustomResourceDefinition is cluster-scoped and commonly outside
	// a restricted/viewer-style ServiceAccount's RBAC (unlike namespaced resources) —
	// if its sync were ANDed into the same global flag as the other ~34 kinds (as it
	// was in an earlier version of this code), one cluster lacking CRD watch/list
	// permission would silently and permanently disable the ENTIRE cache — pods,
	// deployments, services, everything — not just CRDs. See docs/ai/KNOWN-ISSUES.md.
	crdSynced atomic.Bool

	// apiServiceFactory is a separate SharedInformerFactory for APIService:
	// apiregistration.k8s.io isn't part of kubernetes.Interface either, same
	// reasoning as crdFactory above. nil if client.Config is nil or the
	// clientset failed to construct — APIService then falls back to the
	// direct API, same as any other uncached kind.
	apiServiceFactory kubeaggregatorinformers.SharedInformerFactory
	// vpaFactory is a separate SharedInformerFactory for VerticalPodAutoscaler:
	// autoscaling.k8s.io has no typed client in client-go — it needs the VPA
	// project's own generated clientset. Same nil-safety reasoning as
	// apiServiceFactory above.
	vpaFactory vpainformers.SharedInformerFactory
	// draFactory is a SEPARATE SharedInformerFactory (built from the SAME
	// client.Clientset as the main factory — resource.k8s.io informers are
	// already part of kubernetes.Interface, no new dependency needed) for
	// ResourceSlice/DeviceClass. It must stay separate from im.factory: DRA
	// is version-skewed across Kubernetes releases (v1alpha3/v1beta1/
	// v1beta2/v1 GA) and plenty of clusters don't serve it at all, so if its
	// informers were registered on the main factory, a cluster that doesn't
	// serve draVersion would permanently fail ONE informer's sync forever —
	// which, before this separation, ANDed into mainSynced and would have
	// silently disabled the cache-first path for pods/deployments/every
	// other kind too. Nil if discoverDRAVersion found no servable version.
	// See docs/ai/KNOWN-ISSUES.md.
	draFactory informers.SharedInformerFactory
	// draVersion is the resource.k8s.io version discoverDRAVersion picked
	// for this cluster ("v1", "v1beta2", or "v1beta1"); empty if draFactory
	// is nil.
	draVersion string
	// auxFactories generalizes the crdFactory/crdSynced pattern above for
	// every aux factory ADDED AFTER CRD (APIService, VPA now; DRA follows the
	// same shape later) — each tracked with its own independent sync flag,
	// routed to by kindSynced via auxByKind, so a kind's RBAC gap can only
	// ever disable ITS OWN aux factory's cache-first path. CRD itself keeps
	// its original hand-written fields above rather than being migrated
	// into this slice, to avoid touching its already-hardened, separately
	// regression-tested isolation behavior (informer_coverage_gap_test.go).
	auxFactories []*auxInformerFactory
	auxByKind    map[string]*auxInformerFactory

	// watchErrMu/watchErrorAt guard a mid-session watch-drop visibility
	// gap: client-go's reflector relists and resumes automatically on a
	// watch error (SetWatchErrorHandler below), so HasSynced()/
	// SyncProgress() stay permanently "fully synced" throughout — they're
	// sticky once true, by client-go's own design — giving zero signal
	// that a kind is momentarily relisting rather than freshly healthy.
	// Each handler call records when; IsResyncing reports kinds with a
	// recent-enough error that a relist is plausibly still in flight. This
	// is a visibility fix, not a correctness one: the cache itself already
	// keeps serving its last-known-good snapshot during a relist (same
	// cache-first guarantee this file provides everywhere else), bounded
	// by the existing liveListTimeout fallback if a caller bypasses the
	// cache entirely — see docs/ai/KNOWN-ISSUES.md's slow-connect entry.
	watchErrMu   sync.Mutex
	watchErrorAt map[string]time.Time
}

// syncableFactory is the subset of a generated SharedInformerFactory's
// interface needed to start it and track its own sync state — satisfied by
// every k8s.io code-generated informers package (kube-aggregator today; VPA
// and the DRA client later), letting auxInformerFactory share one
// implementation instead of hand-duplicating crdFactory/crdSynced per kind.
type syncableFactory interface {
	Start(stopCh <-chan struct{})
	WaitForCacheSync(stopCh <-chan struct{}) map[reflect.Type]bool
}

// auxInformerFactory is a secondary informer factory for an API group that
// isn't part of kubernetes.Interface, backing one or more store keys with
// its own independent sync flag (see the crdSynced field comment for why
// that independence matters).
type auxInformerFactory struct {
	name    string // for logging, e.g. "APIService"
	factory syncableFactory
	synced  atomic.Bool
	kinds   map[string]bool // storeKeys backed by this factory
}

// draCandidateVersions are the resource.k8s.io versions this backend knows
// typed informers for, in decreasing order of GA-ness. DRA has moved
// v1alpha2 -> v1alpha3 -> v1beta1 -> v1beta2 -> v1 (GA) across Kubernetes
// releases; v1alpha3 no longer carries ResourceSlice/DeviceClass in this
// client-go version (narrowed to DeviceTaintRule only), so it's excluded
// here — a cluster that old simply won't match any candidate and falls
// back to the direct API, same as before this change.
var draCandidateVersions = []string{"v1", "v1beta2", "v1beta1"}

// discoveryCallTimeout bounds each discovery round-trip (REL-6). The shared
// rest.Config deliberately has no global Timeout (it would kill long-lived
// watches), so discovery gets its own client with one. Without this an
// unreachable cluster blocked informer construction — and every request
// queued behind that cluster's lifecycle lock — for the OS TCP timeout.
const discoveryCallTimeout = 10 * time.Second

// discoverGroupVersion calls ServerResourcesForGroupVersion but returns after
// discoveryCallTimeout no matter what. The call takes no context, so it is run
// in a goroutine; if the cluster is unreachable the goroutine finishes when the
// OS-level dial times out, but the caller (informer construction, holding the
// cluster's lifecycle lock) is released immediately. Going through the
// existing Clientset keeps fakes in tests working.
func discoverGroupVersion(client *Client, groupVersion string) (*metav1.APIResourceList, error) {
	type result struct {
		list *metav1.APIResourceList
		err  error
	}
	ch := make(chan result, 1) // buffered: the goroutine never blocks if we gave up
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- result{err: fmt.Errorf("discovery panicked: %v", r)}
			}
		}()
		l, err := client.Clientset.Discovery().ServerResourcesForGroupVersion(groupVersion)
		ch <- result{l, err}
	}()
	select {
	case r := <-ch:
		return r.list, r.err
	case <-time.After(discoveryCallTimeout):
		return nil, fmt.Errorf("discovery of %s timed out after %v", groupVersion, discoveryCallTimeout)
	}
}

// clusterServesResources reports whether the connected cluster's API server
// currently serves every named resource under the given "group/version"
// string. Used to gate every aux informer whose API group may not be
// installed at all (VPA, DRA) — constructing a generated clientset never
// fails just because its CRD is missing (it's just an HTTP client for a
// URL path), but STARTING that informer against a nonexistent resource
// makes the reflector retry a 404 forever, spamming logs with "could not
// find the requested resource" on every cluster that doesn't have it
// installed — the common case for both VPA and DRA. Checking first avoids
// ever registering an informer that can't possibly succeed.
func clusterServesResources(client *Client, groupVersion string, resourceNames ...string) bool {
	if client == nil || client.Clientset == nil {
		return false
	}
	list, err := discoverGroupVersion(client, groupVersion)
	if err != nil || list == nil {
		return false
	}
	served := make(map[string]bool, len(list.APIResources))
	for _, r := range list.APIResources {
		served[r.Name] = true
	}
	for _, name := range resourceNames {
		if !served[name] {
			return false
		}
	}
	return true
}

// discoverDRAVersion returns the first candidate version the connected
// cluster's API server actually serves BOTH ResourceSlice and DeviceClass
// under, or ("", false) if none match (DRA disabled entirely, or served
// only under a version this backend doesn't have a typed informer for).
// Hardcoding one version (e.g. always v1) would make the informer for any
// cluster not yet on that exact version fail to sync forever — see the
// draFactory field comment for why that must never be allowed to leak into
// other kinds' sync state, and docs/ai/KNOWN-ISSUES.md for the history.
func discoverDRAVersion(client *Client) (string, bool) {
	if client == nil || client.Clientset == nil {
		return "", false
	}
	for _, v := range draCandidateVersions {
		if clusterServesResources(client, "resource.k8s.io/"+v, "resourceslices", "deviceclasses") {
			return v, true
		}
	}
	return "", false
}

// NewInformerManager creates a new informer manager
func NewInformerManager(client *Client) *InformerManager {
	// Resync period: periodic full re-list from K8s API as a consistency check.
	// 30s was too aggressive — with 25+ resource types per cluster it generates
	// a constant stream of LIST calls even when nothing changes. 5 minutes matches
	// Headlamp's approach: informers get real-time Watch events; the resync is just
	// a safety net for missed events, not a data source.
	factory := informers.NewSharedInformerFactory(client.Clientset, 5*time.Minute)

	im := &InformerManager{
		client:       client,
		factory:      factory,
		stopCh:       make(chan struct{}),
		handlers:     make(map[string]ResourceEventHandler),
		stores:       make(map[string]cache.Indexer),
		informers:    make(map[string]cache.SharedIndexInformer),
		auxByKind:    make(map[string]*auxInformerFactory),
		watchErrorAt: make(map[string]time.Time),
	}

	// client.Config is nil for test-only clients (NewClientForTest) — apiextensionsclientset.NewForConfig
	// panics on a nil *rest.Config rather than returning an error, so this must be checked first.
	if client.Config != nil {
		if crdClient, err := apiextensionsclientset.NewForConfig(client.Config); err == nil {
			im.crdFactory = apiextensionsinformers.NewSharedInformerFactory(crdClient, 5*time.Minute)
		} else {
			log.Printf("informer manager: CustomResourceDefinition caching disabled (apiextensions clientset: %v); CRD reads will use the direct API fallback", err)
		}

		if asClient, err := kubeaggregatorclientset.NewForConfig(client.Config); err == nil {
			im.apiServiceFactory = kubeaggregatorinformers.NewSharedInformerFactory(asClient, 5*time.Minute)
		} else {
			log.Printf("informer manager: APIService caching disabled (kube-aggregator clientset: %v); APIService reads will use the direct API fallback", err)
		}

		// Most clusters don't install the VPA CRDs at all. Building the
		// clientset above never fails for that reason (it's just an HTTP
		// client for a URL path) — only actually starting an informer
		// against a resource the server doesn't have would fail, and would
		// do so by retrying a 404 forever, spamming logs. Check first via
		// clusterServesResources (same reasoning as DRA's version
		// negotiation below) rather than finding out by trying.
		if clusterServesResources(client, "autoscaling.k8s.io/v1", "verticalpodautoscalers") {
			if vpaClient, err := vpaclientset.NewForConfig(client.Config); err == nil {
				im.vpaFactory = vpainformers.NewSharedInformerFactory(vpaClient, 5*time.Minute)
			} else {
				log.Printf("informer manager: VerticalPodAutoscaler caching disabled (VPA clientset: %v); VPA reads will use the direct API fallback", err)
			}
		} else {
			log.Printf("informer manager: VerticalPodAutoscaler caching disabled (cluster does not serve autoscaling.k8s.io/v1 verticalpodautoscalers — VPA likely not installed); VPA reads will use the direct API fallback")
		}
	}

	// ResourceSlice/DeviceClass (DRA): negotiate the version this specific
	// cluster actually serves rather than hardcoding one — see draVersion's
	// field comment and discoverDRAVersion below.
	if version, ok := discoverDRAVersion(client); ok {
		im.draVersion = version
		im.draFactory = informers.NewSharedInformerFactory(client.Clientset, 5*time.Minute)
	} else {
		log.Printf("informer manager: ResourceSlice/DeviceClass caching disabled (cluster does not serve resource.k8s.io under v1, v1beta2, or v1beta1); DRA reads will use the direct API fallback")
	}

	return im
}

// RegisterHandler registers an event handler for a resource type
func (im *InformerManager) RegisterHandler(resourceType string, handler ResourceEventHandler) {
	im.handlers[resourceType] = handler
}

// AddHandler registers an additional event handler for a resource type
// WITHOUT replacing one already registered (RegisterHandler overwrites).
// Use this when several independent consumers (overview cache, WebSocket
// broadcaster) listen to the same kind on the same manager. Like
// RegisterHandler it must be called before Start.
func (im *InformerManager) AddHandler(resourceType string, handler ResourceEventHandler) {
	handler = recoverHandler(resourceType, handler)
	prev, ok := im.handlers[resourceType]
	if !ok || prev == nil {
		im.handlers[resourceType] = handler
		return
	}
	prev = recoverHandler(resourceType, prev)
	im.handlers[resourceType] = func(eventType string, obj interface{}) {
		prev(eventType, obj)
		handler(eventType, obj)
	}
}

// recoverHandler isolates a handler: informer callbacks run on client-go's
// processor goroutine, so a panic in one consumer (overview cache, WS
// broadcaster) would otherwise kill the whole process or skip the sibling
// handlers chained after it (REL-9).
func recoverHandler(kind string, h ResourceEventHandler) ResourceEventHandler {
	return func(eventType string, obj interface{}) {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("informer handler for %s panicked on %s (recovered): %v", kind, eventType, r)
			}
		}()
		h(eventType, obj)
	}
}

// essentialKinds are the informers the cluster overview (counts, pod phases,
// node/namespace totals, workload health) is actually computed from. Everything
// else (Secrets, ConfigMaps, RBAC, ReplicaSets, CRDs...) enriches other pages
// but must never gate the dashboard: on a large cluster, or one where the
// user's RBAC denies list on some kind, "main factory fully synced" can take
// minutes or never happen, leaving Cluster Health on "Loading…" forever.
var essentialKinds = []string{"Pod", "Node", "Namespace", "Deployment", "DaemonSet", "StatefulSet"}

// WaitEssentialSynced waits until the essential informers have synced.
// It returns all=true as soon as every essential kind has synced. If timeout
// elapses first it returns all=false and any=true when at least one essential
// kind had synced (a partially-restricted user still gets a real, if partial,
// dashboard instead of an endless spinner). It returns early with both false
// if stop closes. Safe to call before Start has registered informers.
func (im *InformerManager) WaitEssentialSynced(stop <-chan struct{}, timeout time.Duration) (all, any bool) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if im.started.Load() {
			synced, total := 0, 0
			for _, k := range essentialKinds {
				inf, ok := im.informers[k]
				if !ok {
					continue
				}
				total++
				if inf.HasSynced() {
					synced++
				}
			}
			if total > 0 && synced == total {
				return true, true
			}
			any = synced > 0
		}
		select {
		case <-stop:
			return false, false
		case <-deadline.C:
			return false, any
		case <-tick.C:
		}
	}
}

// Start starts all informers
func (im *InformerManager) Start(ctx context.Context) error {
	// Core resources
	im.setupPodInformer()
	im.setupServiceInformer()
	im.setupConfigMapInformer()
	im.setupSecretInformer()
	im.setupNodeInformer()
	im.setupNamespaceInformer()
	im.setupPersistentVolumeInformer()
	im.setupPersistentVolumeClaimInformer()
	im.setupServiceAccountInformer()
	im.setupEndpointsInformer()
	im.setupEventInformer()

	// Apps resources
	im.setupDeploymentInformer()
	im.setupReplicaSetInformer()
	im.setupStatefulSetInformer()
	im.setupDaemonSetInformer()

	// Batch resources
	im.setupJobInformer()
	im.setupCronJobInformer()

	// Networking resources
	im.setupIngressInformer()
	im.setupIngressClassInformer()
	im.setupNetworkPolicyInformer()

	// RBAC resources
	im.setupRoleInformer()
	im.setupRoleBindingInformer()
	im.setupClusterRoleInformer()
	im.setupClusterRoleBindingInformer()

	// Storage resources
	im.setupStorageClassInformer()

	// Autoscaling resources
	im.setupHorizontalPodAutoscalerInformer()

	// Policy resources
	im.setupPodDisruptionBudgetInformer()

	// Oct 2026 informer-cache coverage-gap kinds (docs/ai/KNOWN-ISSUES.md) —
	// same client-go SharedInformerFactory as everything above, all stable/GA
	// APIs, so no new sync-compatibility risk.
	im.setupInformer("ResourceQuota", im.factory.Core().V1().ResourceQuotas().Informer())
	im.setupInformer("LimitRange", im.factory.Core().V1().LimitRanges().Informer())
	im.setupInformer("EndpointSlice", im.factory.Discovery().V1().EndpointSlices().Informer())
	im.setupInformer("Lease", im.factory.Coordination().V1().Leases().Informer())
	im.setupInformer("VolumeAttachment", im.factory.Storage().V1().VolumeAttachments().Informer())
	im.setupInformer("MutatingWebhookConfiguration", im.factory.Admissionregistration().V1().MutatingWebhookConfigurations().Informer())
	im.setupInformer("ValidatingWebhookConfiguration", im.factory.Admissionregistration().V1().ValidatingWebhookConfigurations().Informer())

	// CustomResourceDefinition uses the separate apiextensions clientset/factory
	// built in NewInformerManager; only registered if that clientset is available.
	if im.crdFactory != nil {
		im.setupInformer("CustomResourceDefinition", im.crdFactory.Apiextensions().V1().CustomResourceDefinitions().Informer())
	}

	// APIService uses its own clientset/factory (apiregistration.k8s.io isn't
	// part of kubernetes.Interface, same reasoning as CRD above), registered
	// via the generic auxFactories mechanism rather than duplicating
	// crdFactory's hand-written fields. See docs/ai/KNOWN-ISSUES.md.
	if im.apiServiceFactory != nil {
		im.setupInformer("APIService", im.apiServiceFactory.Apiregistration().V1().APIServices().Informer())
		aux := &auxInformerFactory{name: "APIService", factory: im.apiServiceFactory, kinds: map[string]bool{"APIService": true}}
		im.auxFactories = append(im.auxFactories, aux)
		im.auxByKind["APIService"] = aux
	}

	// VerticalPodAutoscaler uses its own clientset/factory (autoscaling.k8s.io
	// has no typed client in client-go). Many clusters never install the VPA
	// CRDs at all — in that case this informer simply never syncs (the API
	// group/resource doesn't exist to watch), which the independent sync flag
	// handles correctly: VPA cache-first reads stay permanently disabled on
	// that cluster while every other kind is unaffected. See
	// docs/ai/KNOWN-ISSUES.md.
	if im.vpaFactory != nil {
		im.setupInformer("VerticalPodAutoscaler", im.vpaFactory.Autoscaling().V1().VerticalPodAutoscalers().Informer())
		aux := &auxInformerFactory{name: "VerticalPodAutoscaler", factory: im.vpaFactory, kinds: map[string]bool{"VerticalPodAutoscaler": true}}
		im.auxFactories = append(im.auxFactories, aux)
		im.auxByKind["VerticalPodAutoscaler"] = aux
	}

	// ResourceSlice/DeviceClass (DRA) — draFactory is only non-nil when
	// discoverDRAVersion (in NewInformerManager) found a version this
	// cluster actually serves both resources under. Deliberately a
	// SEPARATE SharedInformerFactory from im.factory even though
	// resource.k8s.io informers live in the same client-go package — see
	// the draFactory field comment for why.
	if im.draFactory != nil {
		var sliceInformer, classInformer cache.SharedIndexInformer
		switch im.draVersion {
		case "v1":
			sliceInformer = im.draFactory.Resource().V1().ResourceSlices().Informer()
			classInformer = im.draFactory.Resource().V1().DeviceClasses().Informer()
		case "v1beta2":
			sliceInformer = im.draFactory.Resource().V1beta2().ResourceSlices().Informer()
			classInformer = im.draFactory.Resource().V1beta2().DeviceClasses().Informer()
		case "v1beta1":
			sliceInformer = im.draFactory.Resource().V1beta1().ResourceSlices().Informer()
			classInformer = im.draFactory.Resource().V1beta1().DeviceClasses().Informer()
		}
		if sliceInformer != nil && classInformer != nil {
			im.setupInformer("ResourceSlice", sliceInformer)
			im.setupInformer("DeviceClass", classInformer)
			aux := &auxInformerFactory{
				name:    "DRA(" + im.draVersion + ")",
				factory: im.draFactory,
				kinds:   map[string]bool{"ResourceSlice": true, "DeviceClass": true},
			}
			im.auxFactories = append(im.auxFactories, aux)
			im.auxByKind["ResourceSlice"] = aux
			im.auxByKind["DeviceClass"] = aux
		}
	}

	// Wire a watch-error handler for every informer BEFORE starting any
	// factory — SetWatchErrorHandler returns an error once an informer has
	// already started, so this must happen here, not after Start(). See
	// the watchErrMu/watchErrorAt field comment and recordWatchError.
	for kind, inf := range im.informers {
		k := kind
		if err := inf.SetWatchErrorHandler(func(r *cache.Reflector, watchErr error) {
			im.recordWatchError(k, watchErr)
			cache.DefaultWatchErrorHandler(context.Background(), r, watchErr)
		}); err != nil {
			log.Printf("informer manager: could not install watch-error handler for %s: %v (watch-drop visibility degraded for this kind only)", k, err)
		}
	}

	im.started.Store(true)

	// Start all informers
	im.factory.Start(im.stopCh)
	if im.crdFactory != nil {
		im.crdFactory.Start(im.stopCh)
	}
	for _, aux := range im.auxFactories {
		aux.factory.Start(im.stopCh)
	}

	// LOADING-5 (docs/PRODUCTION-RELIABILITY-AUDIT.md): WaitForCacheSync(im.stopCh)
	// previously blocked forever if any single resource type never completed its
	// initial sync (e.g. an RBAC watch denial on one resource) — im.stopCh only
	// closes on an explicit Stop(), so nothing ever woke this up. This only ever
	// blocked a background goroutine (StartClusterCache launches Start via `go
	// func(){}`), never an HTTP request, but left the cluster's cache permanently
	// "still warming up" with no actionable signal and no further retry. Bound the
	// initial wait, then keep retrying in the background instead of giving up.
	mainSynced, crdSynced := im.waitForSync(initialSyncTimeout)
	if mainSynced {
		im.synced.Store(true)
	}
	if crdSynced {
		im.crdSynced.Store(true)
	}
	if mainSynced && crdSynced {
		return nil
	}

	select {
	case <-im.stopCh:
		// A real Stop() was requested while waiting — not a timeout. Don't retry.
		return fmt.Errorf("informer manager stopped before initial cache sync completed")
	default:
	}

	log.Printf("informer cache did not finish initial sync within %s (main synced=%t, CRD synced=%t); affected resource reads for this cluster will use the slower direct API fallback until it succeeds. Retrying in the background every %s.",
		initialSyncTimeout, mainSynced, crdSynced, syncRetryInterval)
	go im.retrySyncInBackground()
	return fmt.Errorf("informer cache sync did not complete within %s; continuing to retry in background", initialSyncTimeout)
}

// initialSyncTimeout bounds how long Start() waits for the first full cache
// sync before giving up and handing off to the background retry loop.
// syncRetryInterval paces the retry loop afterward — generous enough not to
// hammer the API server the way the resync-period comment above warns against.
const (
	initialSyncTimeout = 2 * time.Minute
	syncRetryInterval  = 30 * time.Second
)

// waitForSync blocks until every registered informer cache reports synced,
// the manager is stopped, or timeout elapses — whichever happens first.
// Returns (mainSynced, crdSynced) independently — deliberately NOT ANDed
// into one bool. CustomResourceDefinition is cluster-scoped and commonly
// outside a restricted ServiceAccount's RBAC; if its factory's sync were
// coupled to the main factory's, one cluster lacking CRD permissions would
// permanently disable caching for pods/deployments/everything else too, not
// just CRDs. crdSynced is always true when crdFactory is nil (nothing to
// wait for).
func (im *InformerManager) waitForSync(timeout time.Duration) (mainSynced, crdSynced bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	giveUp := make(chan struct{})
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Default().Error("panic in informer cache-sync timeout goroutine", "error", r)
				// giveUp gates WaitForCacheSync below — if this goroutine
				// panics before the normal close(giveUp) below, that call
				// blocks forever with nothing else able to unblock it.
				close(giveUp)
			}
		}()
		select {
		case <-im.stopCh:
		case <-timer.C:
		case <-done:
			return
		}
		close(giveUp)
	}()

	mainSynced = true
	crdSynced = im.crdFactory == nil
	var mu sync.Mutex
	var wg sync.WaitGroup

	checkSync := func(syncMap map[reflect.Type]bool, ok *bool) {
		mu.Lock()
		defer mu.Unlock()
		for informerType, synced := range syncMap {
			if !synced {
				*ok = false
				log.Printf("informer cache sync: %s did not sync within the timeout (commonly RBAC — this service account may lack list/watch on that resource; the cache-first perf path stays permanently disabled for this specific kind on this cluster until it does)", informerType)
			}
		}
	}

	// Both factories share stopCh/giveUp, so waiting on them concurrently keeps
	// the total wait bounded by one timeout instead of two sequential ones.
	// Every backend goroutine needs defer recover() (docs/ai/ARCHITECTURE.md) —
	// without it, a panic inside client-go's WaitForCacheSync crashes the
	// entire backend process, not just this cluster's warm-up.
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Default().Error("panic in informer cache-sync goroutine (main factory)", "error", r)
			}
		}()
		checkSync(im.factory.WaitForCacheSync(giveUp), &mainSynced)
	}()
	if im.crdFactory != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					slog.Default().Error("panic in informer cache-sync goroutine (CRD factory)", "error", r)
				}
			}()
			checkSync(im.crdFactory.WaitForCacheSync(giveUp), &crdSynced)
		}()
	}
	// Each aux factory (APIService today; VPA/DRA later) is waited on the
	// same way as CRD above, but stores its result directly into its own
	// atomic.Bool rather than this function's return tuple — kindSynced
	// reads it directly via auxByKind, so a slow/RBAC-denied aux factory
	// never blocks or is conflated with mainSynced/crdSynced.
	for _, aux := range im.auxFactories {
		aux := aux
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					slog.Default().Error("panic in informer cache-sync goroutine ("+aux.name+" factory)", "error", r)
				}
			}()
			ok := true
			checkSync(aux.factory.WaitForCacheSync(giveUp), &ok)
			if ok {
				aux.synced.Store(true)
			}
		}()
	}
	wg.Wait()

	return mainSynced, crdSynced
}

// retrySyncInBackground polls (non-blocking) for sync completion every
// syncRetryInterval until it succeeds or the manager is stopped. Runs only
// after the initial bounded wait in Start() gave up without every cache
// having synced.
func (im *InformerManager) retrySyncInBackground() {
	// Every backend goroutine needs this (see docs/ai/ARCHITECTURE.md) — an
	// unrecovered panic here previously would have crashed the entire backend
	// process for every connected cluster, not just stopped this retry loop.
	defer func() {
		if r := recover(); r != nil {
			slog.Default().Error("panic in informer cache-sync background retry loop", "error", r)
		}
	}()

	ticker := time.NewTicker(syncRetryInterval)
	defer ticker.Stop()

	alreadyClosed := make(chan struct{})
	close(alreadyClosed)

	// Diagnostic logging of which informer(s) are stuck (e.g. permanently
	// RBAC-blocked) fires every 10th tick (~5min) instead of every tick, so a
	// cluster that never finishes syncing doesn't spam the log forever.
	tick := 0
	const diagnosticEvery = 10

	for {
		select {
		case <-im.stopCh:
			return
		case <-ticker.C:
			tick++
			// Non-blocking poll: an already-closed stop channel makes
			// WaitForCacheSync return immediately with current state.
			// main and CRD are tracked and stored independently — see the
			// comment on crdSynced in the struct definition above for why
			// they must not be ANDed into one flag.
			if !im.synced.Load() {
				mainOK := true
				for informerType, ok := range im.factory.WaitForCacheSync(alreadyClosed) {
					if !ok {
						mainOK = false
						if tick%diagnosticEvery == 0 {
							log.Printf("informer cache sync: %s still not synced after retrying in the background — commonly RBAC; the cache-first perf path stays disabled for this kind on this cluster until it does", informerType)
						}
					}
				}
				if mainOK {
					im.synced.Store(true)
					log.Printf("informer cache (main) finished initial sync after retrying in the background")
				}
			}
			if im.crdFactory != nil && !im.crdSynced.Load() {
				crdOK := true
				for informerType, ok := range im.crdFactory.WaitForCacheSync(alreadyClosed) {
					if !ok {
						crdOK = false
						if tick%diagnosticEvery == 0 {
							log.Printf("informer cache sync: %s still not synced after retrying in the background — commonly RBAC; the CRD cache stays disabled for this cluster until it does (other resource kinds are unaffected)", informerType)
						}
					}
				}
				if crdOK {
					im.crdSynced.Store(true)
					log.Printf("informer cache (CRD) finished initial sync after retrying in the background")
				}
			}
			for _, aux := range im.auxFactories {
				if aux.synced.Load() {
					continue
				}
				ok := true
				for informerType, synced := range aux.factory.WaitForCacheSync(alreadyClosed) {
					if !synced {
						ok = false
						if tick%diagnosticEvery == 0 {
							log.Printf("informer cache sync: %s still not synced after retrying in the background — commonly RBAC; the %s cache stays disabled for this cluster until it does (other resource kinds are unaffected)", informerType, aux.name)
						}
					}
				}
				if ok {
					aux.synced.Store(true)
					log.Printf("informer cache (%s) finished initial sync after retrying in the background", aux.name)
				}
			}

			allAuxSynced := true
			for _, aux := range im.auxFactories {
				if !aux.synced.Load() {
					allAuxSynced = false
					break
				}
			}
			if im.synced.Load() && (im.crdFactory == nil || im.crdSynced.Load()) && allAuxSynced {
				return
			}
		}
	}
}

// HasSynced returns true after the MAIN factory's informer caches have
// completed their initial list+watch sync (~34 kinds — everything except
// CustomResourceDefinition, which syncs via a separate factory/flag; see
// crdSynced). Before this returns true, ListFromCache will return
// (nil, false) for those kinds to force a direct API call.
func (im *InformerManager) HasSynced() bool {
	return im.synced.Load()
}

// SyncProgress reports how many of the main factory's informers have
// completed their initial sync right now, out of how many are registered —
// e.g. (18, 26) partway through a brand-new connection's warm-up. Unlike
// HasSynced's single all-or-nothing bool, this lets the UI show real
// progress ("18/26 resource caches ready") instead of an undifferentiated
// spinner that looks identical whether the connection is slow-but-working
// or genuinely stuck — a real user complaint (docs/ai/KNOWN-ISSUES.md's
// slow-connect entry) about not being able to tell the two apart.
// total is always len(im.informers), a constant for a given cluster/RBAC
// scope (not every informer that COULD exist — see the clusterServesResources
// version-gating elsewhere in this file for why a cluster's own API surface
// can make that a smaller, legitimate number). Safe to call before Start();
// an informer not yet started reports HasSynced()==false, same as one that
// started but hasn't caught up yet — both correctly count as "not ready".
func (im *InformerManager) SyncProgress() (synced int, total int) {
	if im == nil {
		return 0, 0
	}
	total = len(im.informers)
	for _, inf := range im.informers {
		if inf.HasSynced() {
			synced++
		}
	}
	return synced, total
}

// recordWatchError timestamps a watch-drop for `kind`, read by IsResyncing.
func (im *InformerManager) recordWatchError(kind string, err error) {
	log.Printf("informer manager: watch error for %s, relisting: %v", kind, err)
	im.watchErrMu.Lock()
	im.watchErrorAt[kind] = time.Now()
	im.watchErrMu.Unlock()
}

// resyncVisibilityWindow bounds how long a recorded watch error keeps a kind
// flagged by IsResyncing. A `var` so tests don't need real sleeps. client-go's
// reflector relists and resumes on its own (that recovery is NOT what this
// fixes — see the watchErrMu field comment); this window exists only so a
// one-off blip eventually stops being reported once the relist has almost
// certainly finished, without needing a separate "recovered" callback (watch
// error handlers only fire on failure, never on success).
var resyncVisibilityWindow = 30 * time.Second

// IsResyncing reports whether any informer kind has had a watch error
// within resyncVisibilityWindow — i.e. a relist is plausibly still in
// flight for that kind. Unlike HasSynced()/SyncProgress(), which only ever
// go from false to true and then stay true forever (client-go's own
// contract), this can meaningfully flip back to false once a kind's
// relist(s) stop recurring.
func (im *InformerManager) IsResyncing() bool {
	if im == nil {
		return false
	}
	cutoff := time.Now().Add(-resyncVisibilityWindow)
	im.watchErrMu.Lock()
	defer im.watchErrMu.Unlock()
	for _, at := range im.watchErrorAt {
		if at.After(cutoff) {
			return true
		}
	}
	return false
}

// kindSynced reports whether the specific store key's backing informer has
// completed its initial sync — CustomResourceDefinition checks crdSynced
// (its own, separately-tracked factory), everything else checks the main
// HasSynced(). Deliberately per-kind rather than a single blanket check: see
// the crdSynced field comment for why that distinction matters.
func (im *InformerManager) kindSynced(storeKey string) bool {
	if storeKey == "CustomResourceDefinition" {
		return im.crdSynced.Load()
	}
	if aux, ok := im.auxByKind[storeKey]; ok {
		return aux.synced.Load()
	}
	return im.HasSynced()
}

// resourceKindToStoreKey maps the lowercase-plural resource type used in REST URLs
// to the PascalCase kind used as the informer store key.
var resourceKindToStoreKey = map[string]string{
	"pods":                     "Pod",
	"services":                 "Service",
	"configmaps":               "ConfigMap",
	"secrets":                  "Secret",
	"nodes":                    "Node",
	"namespaces":               "Namespace",
	"persistentvolumes":        "PersistentVolume",
	"persistentvolumeclaims":   "PersistentVolumeClaim",
	"serviceaccounts":          "ServiceAccount",
	"endpoints":                "Endpoints",
	"events":                   "Event",
	"deployments":              "Deployment",
	"replicasets":              "ReplicaSet",
	"statefulsets":             "StatefulSet",
	"daemonsets":               "DaemonSet",
	"jobs":                     "Job",
	"cronjobs":                 "CronJob",
	"ingresses":                "Ingress",
	"ingressclasses":           "IngressClass",
	"networkpolicies":          "NetworkPolicy",
	"roles":                    "Role",
	"rolebindings":             "RoleBinding",
	"clusterroles":             "ClusterRole",
	"clusterrolebindings":      "ClusterRoleBinding",
	"storageclasses":           "StorageClass",
	"horizontalpodautoscalers": "HorizontalPodAutoscaler",
	"poddisruptionbudgets":     "PodDisruptionBudget",

	// Oct 2026 coverage-gap kinds (docs/ai/KNOWN-ISSUES.md) — see setupInformer
	// call sites in Start() for the informers backing these.
	"resourcequotas":                  "ResourceQuota",
	"limitranges":                     "LimitRange",
	"endpointslices":                  "EndpointSlice",
	"leases":                          "Lease",
	"volumeattachments":               "VolumeAttachment",
	"mutatingwebhookconfigurations":   "MutatingWebhookConfiguration",
	"validatingwebhookconfigurations": "ValidatingWebhookConfiguration",
	"customresourcedefinitions":       "CustomResourceDefinition",

	// APIService: separate kube-aggregator clientset/factory, same reasoning
	// as CustomResourceDefinition above — see auxFactories in informer.go.
	"apiservices": "APIService",

	// VerticalPodAutoscaler: separate VPA-project clientset/factory, same
	// auxFactories mechanism — see informer.go.
	"verticalpodautoscalers": "VerticalPodAutoscaler",

	// ResourceSlice/DeviceClass (DRA): separate version-negotiated factory
	// (draFactory), same auxFactories mechanism — see informer.go.
	"resourceslices": "ResourceSlice",
	"deviceclasses":  "DeviceClass",
}

// ListFromCache reads resources from the in-memory informer cache.
// Returns (list, true) on cache hit or (nil, false) when the cache is
// unavailable or the resource type is not tracked by informers.
//
// This is the Lens/Headlamp model: informers maintain a live mirror of
// the cluster state via Watch; reads are served from local memory in <1ms.
// The caller should fall back to a direct K8s API call on cache miss.
//
// Supports optional namespace filtering and basic limit/offset pagination.
// Label selectors and field selectors are NOT supported — cache miss.
func (im *InformerManager) ListFromCache(resourceType, namespace string, opts metav1.ListOptions) (*unstructured.UnstructuredList, bool) {
	// Label/field selectors require server-side filtering — cache miss
	if opts.LabelSelector != "" || opts.FieldSelector != "" {
		return nil, false
	}

	// Continue tokens are K8s API server state — not applicable to local cache
	if opts.Continue != "" {
		return nil, false
	}

	// Map resource type to store key
	storeKey, ok := resourceKindToStoreKey[strings.ToLower(resourceType)]
	if !ok {
		return nil, false
	}

	// Cannot serve from cache if THIS kind's informer hasn't synced yet —
	// checked per-kind, not via a single blanket flag (see kindSynced).
	if !im.kindSynced(storeKey) {
		return nil, false
	}

	indexer := im.stores[storeKey]
	if indexer == nil {
		return nil, false
	}

	// Namespace-scoped reads use the NamespaceIndex client-go's generated
	// informers already register (cache.Indexers{cache.NamespaceIndex:
	// cache.MetaNamespaceIndexFunc}) — O(1) bucket lookup instead of an O(n)
	// scan of every item in the cluster to find the ones in this namespace.
	var items []interface{}
	if namespace != "" {
		byNS, err := indexer.ByIndex(cache.NamespaceIndex, namespace)
		if err != nil {
			// Index unexpectedly missing/broken — fall back to a live call
			// rather than silently returning an empty or wrong result.
			return nil, false
		}
		items = byNS
	} else {
		items = indexer.List()
	}

	result := &unstructured.UnstructuredList{}
	skipped := 0

	for _, item := range items {
		// Convert runtime.Object to unstructured
		obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(item)
		if err != nil {
			skipped++
			continue
		}
		result.Items = append(result.Items, unstructured.Unstructured{Object: obj})
	}
	if skipped > 0 {
		log.Printf("ListFromCache: skipped %d/%d items (%s) due to conversion errors", skipped, len(items), resourceType)
	}

	// Apply limit if specified
	if opts.Limit > 0 && int64(len(result.Items)) > opts.Limit {
		result.Items = result.Items[:opts.Limit]
	}

	return result, true
}

// ListTypedFromCache is the exported, cross-package counterpart to the
// unexported cacheItemsAs/cachedTypedItems helpers in internal/api/rest and
// internal/service (same pattern, kept separate rather than refactored to
// share one implementation, since those two are already shipped/tested and
// this is for a new caller — internal/topology/v2 — that cannot import
// their unexported helpers). Reads resourceType from the informer cache via
// ListFromCache, converting each item to T and skipping (with a logged
// count) any that fail to convert. Returns (nil, false) when the cache is
// unavailable, not yet synced, or the resource type is untracked — callers
// fall back to a live API call.
func ListTypedFromCache[T any](im *InformerManager, resourceType, namespace string, opts metav1.ListOptions) ([]T, bool) {
	if im == nil {
		return nil, false
	}
	cached, ok := im.ListFromCache(resourceType, namespace, opts)
	if !ok || cached == nil {
		return nil, false
	}
	items := make([]T, 0, len(cached.Items))
	skipped := 0
	for _, u := range cached.Items {
		var item T
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &item); err == nil {
			items = append(items, item)
		} else {
			skipped++
		}
	}
	if skipped > 0 {
		log.Printf("ListTypedFromCache[%T]: skipped %d/%d cached %s items due to conversion errors", *new(T), skipped, len(cached.Items), resourceType)
	}
	return items, true
}

// CacheListResult holds paginated cache results with metadata.
type CacheListResult struct {
	Items []unstructured.Unstructured
	Total int64 // total matching items before pagination
}

// ListFromCacheWithPagination serves resources from the in-memory informer cache
// with server-side search, sort, and offset-based pagination.
// - search: case-insensitive substring match on resource name or namespace
// - sortBy: "name", "namespace", "creationTimestamp", "status" (default: "name")
// - sortOrder: "asc" (default), "desc"
// - offset: skip first N items (for page navigation)
// - limit: max items to return (0 = all)
func (im *InformerManager) ListFromCacheWithPagination(resourceType, namespace string, search string, sortBy string, sortOrder string, offset int, limit int) (*CacheListResult, bool) {
	// Map resource type to store key
	storeKey, ok := resourceKindToStoreKey[strings.ToLower(resourceType)]
	if !ok {
		return nil, false
	}

	// Cannot serve from cache if THIS kind's informer hasn't synced yet —
	// checked per-kind, not via a single blanket flag (see kindSynced).
	if !im.kindSynced(storeKey) {
		return nil, false
	}

	indexer := im.stores[storeKey]
	if indexer == nil {
		return nil, false
	}

	// Namespace-scoped reads use the NamespaceIndex (see ListFromCache) for
	// an O(1) bucket lookup instead of scanning every item in the cluster.
	var rawItems []interface{}
	if namespace != "" {
		byNS, err := indexer.ByIndex(cache.NamespaceIndex, namespace)
		if err != nil {
			return nil, false
		}
		rawItems = byNS
	} else {
		rawItems = indexer.List()
	}

	normalizedSortBy := strings.ToLower(sortBy)
	if normalizedSortBy == "" {
		normalizedSortBy = "name"
	}
	descending := strings.ToLower(sortOrder) == "desc"

	// PERF (10K campaign P1, extended 2026-12-05): name/namespace/
	// creationTimestamp — the default sort and the two most common explicit
	// ones — are available directly on every runtime.Object via
	// metav1.Object, with no reflection-based ToUnstructured conversion
	// required. Filter+sort+paginate on the typed objects first, and
	// convert only the page actually being returned, so a request's cost
	// scales with `limit`, not with total cluster object count.
	//
	// The 10K campaign originally left status.phase/restarts/spec.nodeName/
	// status.podIP/spec.replicas/status.replicas/status.readyReplicas on the
	// slow reflection path as "exotic." In practice these are the Status,
	// Restarts, Node, and Pod IP columns on the Pods page and the Replicas
	// column on Deployments/StatefulSets/DaemonSets/ReplicaSets — the
	// second-most-clicked sort after Name on those pages, not actually
	// exotic. Extended the same fast-path mechanism to cover them via a
	// typed field extraction (extractTypedSortField below) instead of
	// reflection, so they now scale with `limit` too.
	switch normalizedSortBy {
	case "name", "namespace", "creationtimestamp",
		"status", "status.phase", "status.podip", "spec.nodename", "restarts",
		"spec.replicas", "status.replicas", "status.readyreplicas":
		return listFromCacheTypedFastPath(rawItems, namespace, search, normalizedSortBy, descending, offset, limit)
	}

	filtered := make([]unstructured.Unstructured, 0, len(rawItems))

	searchLower := strings.ToLower(search)

	for _, item := range rawItems {
		// Convert runtime.Object to unstructured
		obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(item)
		if err != nil {
			continue
		}
		u := unstructured.Unstructured{Object: obj}

		// Namespace filtering already happened above via the NamespaceIndex.

		// Search filter: case-insensitive substring on name or namespace
		if searchLower != "" {
			nameLower := strings.ToLower(u.GetName())
			nsLower := strings.ToLower(u.GetNamespace())
			if !strings.Contains(nameLower, searchLower) && !strings.Contains(nsLower, searchLower) {
				continue
			}
		}

		filtered = append(filtered, u)
	}

	// Cross-cutting tie-break: equal primary keys fall through to (namespace, name)
	// so the user-visible ordering is deterministic across reloads.
	tieBreak := func(i, j int) bool {
		ni, nj := filtered[i].GetNamespace(), filtered[j].GetNamespace()
		if ni != nj {
			return ni < nj
		}
		return filtered[i].GetName() < filtered[j].GetName()
	}
	getNStr := func(idx int, path ...string) string {
		v, _, _ := unstructured.NestedString(filtered[idx].Object, path...)
		return v
	}
	getNInt := func(idx int, path ...string) int64 {
		if v, found, _ := unstructured.NestedInt64(filtered[idx].Object, path...); found {
			return v
		}
		if v, found, _ := unstructured.NestedFloat64(filtered[idx].Object, path...); found {
			return int64(v)
		}
		return 0
	}
	getRestarts := func(idx int) int64 {
		stats, found, err := unstructured.NestedSlice(filtered[idx].Object, "status", "containerStatuses")
		if err != nil || !found {
			return 0
		}
		var total int64
		for _, s := range stats {
			m, ok := s.(map[string]interface{})
			if !ok {
				continue
			}
			if rc, found, _ := unstructured.NestedInt64(m, "restartCount"); found {
				total += rc
			} else if rcF, found, _ := unstructured.NestedFloat64(m, "restartCount"); found {
				total += int64(rcF)
			}
		}
		return total
	}

	sort.Slice(filtered, func(i, j int) bool {
		// String comparator with tie-break.
		strLess := func(a, b string) bool {
			if a == b {
				return tieBreak(i, j)
			}
			return a < b
		}
		// Int comparator with tie-break.
		intLess := func(a, b int64) bool {
			if a == b {
				return tieBreak(i, j)
			}
			return a < b
		}
		var less bool
		switch normalizedSortBy {
		case "status", "status.phase":
			a, b := getNStr(i, "status", "phase"), getNStr(j, "status", "phase")
			if a == "" {
				a = filtered[i].GetName()
			}
			if b == "" {
				b = filtered[j].GetName()
			}
			less = strLess(a, b)
		case "status.podip":
			less = strLess(getNStr(i, "status", "podIP"), getNStr(j, "status", "podIP"))
		case "spec.nodename":
			less = strLess(getNStr(i, "spec", "nodeName"), getNStr(j, "spec", "nodeName"))
		case "restarts":
			less = intLess(getRestarts(i), getRestarts(j))
		case "spec.replicas":
			less = intLess(getNInt(i, "spec", "replicas"), getNInt(j, "spec", "replicas"))
		case "status.replicas":
			less = intLess(getNInt(i, "status", "replicas"), getNInt(j, "status", "replicas"))
		case "status.readyreplicas":
			less = intLess(getNInt(i, "status", "readyReplicas"), getNInt(j, "status", "readyReplicas"))
		default: // "name"
			less = strLess(filtered[i].GetName(), filtered[j].GetName())
		}
		if descending {
			return !less
		}
		return less
	})

	// Record total after filtering and sorting, before pagination
	total := int64(len(filtered))

	// Apply offset
	if offset > 0 {
		if offset >= len(filtered) {
			return &CacheListResult{Items: []unstructured.Unstructured{}, Total: total}, true
		}
		filtered = filtered[offset:]
	}

	// Apply limit
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}

	return &CacheListResult{Items: filtered, Total: total}, true
}

// typedEntry carries the metadata needed to filter and sort a cached object
// without first paying for a full ToUnstructured conversion.
type typedEntry struct {
	obj       interface{}
	name      string
	namespace string
	created   time.Time
	sortStr   string // populated only for the sortBy key actually requested
	sortInt   int64  // populated only for the sortBy key actually requested
}

// extractTypedSortField reads the one field `sortBy` needs directly off the
// concrete typed object (Pod/Deployment/StatefulSet/DaemonSet/ReplicaSet),
// avoiding the ToUnstructured reflection the slow path pays for every item.
// Returns ("", 0) for a sortBy/kind combination that doesn't apply (e.g.
// "spec.replicas" on a DaemonSet, which has no replica count) — same
// degenerate zero-value behavior the unstructured slow path already had for
// a missing field, so this is not a regression, just a faster path to the
// same answer.
func extractTypedSortField(item interface{}, sortBy string) (strVal string, intVal int64) {
	switch sortBy {
	case "status", "status.phase":
		if pod, ok := item.(*corev1.Pod); ok {
			strVal = string(pod.Status.Phase)
		}
	case "status.podip":
		if pod, ok := item.(*corev1.Pod); ok {
			strVal = pod.Status.PodIP
		}
	case "spec.nodename":
		if pod, ok := item.(*corev1.Pod); ok {
			strVal = pod.Spec.NodeName
		}
	case "restarts":
		if pod, ok := item.(*corev1.Pod); ok {
			for _, cs := range pod.Status.ContainerStatuses {
				intVal += int64(cs.RestartCount)
			}
		}
	case "spec.replicas":
		switch obj := item.(type) {
		case *appsv1.Deployment:
			if obj.Spec.Replicas != nil {
				intVal = int64(*obj.Spec.Replicas)
			}
		case *appsv1.StatefulSet:
			if obj.Spec.Replicas != nil {
				intVal = int64(*obj.Spec.Replicas)
			}
		case *appsv1.ReplicaSet:
			if obj.Spec.Replicas != nil {
				intVal = int64(*obj.Spec.Replicas)
			}
		}
	case "status.replicas":
		switch obj := item.(type) {
		case *appsv1.Deployment:
			intVal = int64(obj.Status.Replicas)
		case *appsv1.StatefulSet:
			intVal = int64(obj.Status.Replicas)
		case *appsv1.DaemonSet:
			intVal = int64(obj.Status.CurrentNumberScheduled)
		case *appsv1.ReplicaSet:
			intVal = int64(obj.Status.Replicas)
		}
	case "status.readyreplicas":
		switch obj := item.(type) {
		case *appsv1.Deployment:
			intVal = int64(obj.Status.ReadyReplicas)
		case *appsv1.StatefulSet:
			intVal = int64(obj.Status.ReadyReplicas)
		case *appsv1.DaemonSet:
			intVal = int64(obj.Status.NumberReady)
		case *appsv1.ReplicaSet:
			intVal = int64(obj.Status.ReadyReplicas)
		}
	}
	// "status"/"status.phase" on a Pod falls back to the Pod's name when
	// phase is empty, matching the slow path's existing getNStr fallback —
	// applied by the caller below, not here, since it needs entries[i].name.
	return strVal, intVal
}

// listFromCacheTypedFastPath implements the name/namespace/creationTimestamp
// sort paths (see PERF comment above the call site) by filtering and sorting
// on typed-object metadata, then converting only the final requested page to
// unstructured.Unstructured. Output ordering and tie-break semantics are
// identical to the generic unstructured path for these three sort keys.
func listFromCacheTypedFastPath(rawItems []interface{}, namespace, search, sortBy string, descending bool, offset, limit int) (*CacheListResult, bool) {
	entries := make([]typedEntry, 0, len(rawItems))
	searchLower := strings.ToLower(search)

	for _, item := range rawItems {
		accessor, err := meta.Accessor(item)
		if err != nil {
			continue
		}

		ns := accessor.GetNamespace()
		if namespace != "" && ns != namespace {
			continue
		}

		name := accessor.GetName()
		if searchLower != "" {
			if !strings.Contains(strings.ToLower(name), searchLower) && !strings.Contains(strings.ToLower(ns), searchLower) {
				continue
			}
		}

		sortStr, sortInt := extractTypedSortField(item, sortBy)
		if (sortBy == "status" || sortBy == "status.phase") && sortStr == "" {
			// Matches the slow (unstructured) path's existing fallback:
			// an empty phase sorts by name instead of collapsing every
			// empty-phase item to the same key.
			sortStr = name
		}

		entries = append(entries, typedEntry{
			obj:       item,
			name:      name,
			namespace: ns,
			created:   accessor.GetCreationTimestamp().Time,
			sortStr:   sortStr,
			sortInt:   sortInt,
		})
	}

	tieBreak := func(i, j int) bool {
		if entries[i].namespace != entries[j].namespace {
			return entries[i].namespace < entries[j].namespace
		}
		return entries[i].name < entries[j].name
	}

	sort.Slice(entries, func(i, j int) bool {
		var less bool
		switch sortBy {
		case "namespace":
			if entries[i].namespace == entries[j].namespace {
				less = tieBreak(i, j)
			} else {
				less = entries[i].namespace < entries[j].namespace
			}
		case "creationtimestamp":
			if entries[i].created.Equal(entries[j].created) {
				less = tieBreak(i, j)
			} else {
				less = entries[i].created.Before(entries[j].created)
			}
		case "status", "status.phase", "status.podip", "spec.nodename":
			if entries[i].sortStr == entries[j].sortStr {
				less = tieBreak(i, j)
			} else {
				less = entries[i].sortStr < entries[j].sortStr
			}
		case "restarts", "spec.replicas", "status.replicas", "status.readyreplicas":
			if entries[i].sortInt == entries[j].sortInt {
				less = tieBreak(i, j)
			} else {
				less = entries[i].sortInt < entries[j].sortInt
			}
		default: // "name"
			if entries[i].name == entries[j].name {
				less = tieBreak(i, j)
			} else {
				less = entries[i].name < entries[j].name
			}
		}
		if descending {
			return !less
		}
		return less
	})

	total := int64(len(entries))

	if offset > 0 {
		if offset >= len(entries) {
			return &CacheListResult{Items: []unstructured.Unstructured{}, Total: total}, true
		}
		entries = entries[offset:]
	}
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
	}

	// Convert only the page actually being returned. A ToUnstructured failure
	// here (vanishingly rare for objects already deserialized by the
	// informer) silently shrinks this page below `limit` rather than
	// adjusting `total` to exclude it, unlike the slow path below which
	// filters unconvertible items out before counting. Accepted trade-off:
	// re-converting every item up front to pre-validate would reintroduce
	// the O(N) cost this fast path exists to remove.
	items := make([]unstructured.Unstructured, 0, len(entries))
	for _, e := range entries {
		obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(e.obj)
		if err != nil {
			continue
		}
		items = append(items, unstructured.Unstructured{Object: obj})
	}

	return &CacheListResult{Items: items, Total: total}, true
}

// Stop stops all informers
func (im *InformerManager) Stop() {
	if im.stopCh != nil {
		close(im.stopCh)
	}
}

// GetStore returns the store for a resource type
func (im *InformerManager) GetStore(resourceType string) cache.Store {
	return im.stores[resourceType]
}

// setupInformer wires a store + ADDED/MODIFIED/DELETED event dispatch for a
// kind, generically. Introduced for the Oct 2026 coverage-gap kinds (below)
// to avoid repeating the ~20-line pattern the 27 hand-written setup*Informer
// funcs above each already have — those are left as-is rather than migrated,
// keeping this change a pure addition.
func (im *InformerManager) setupInformer(kind string, informer cache.SharedIndexInformer) {
	im.stores[kind] = informer.GetIndexer()
	im.informers[kind] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers[kind]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers[kind]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers[kind]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupPodInformer sets up Pod informer
func (im *InformerManager) setupPodInformer() {
	informer := im.factory.Core().V1().Pods().Informer()
	im.stores["Pod"] = informer.GetIndexer()
	im.informers["Pod"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Pod"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["Pod"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Pod"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupServiceInformer sets up Service informer
func (im *InformerManager) setupServiceInformer() {
	informer := im.factory.Core().V1().Services().Informer()
	im.stores["Service"] = informer.GetIndexer()
	im.informers["Service"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Service"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["Service"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Service"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupDeploymentInformer sets up Deployment informer
func (im *InformerManager) setupDeploymentInformer() {
	informer := im.factory.Apps().V1().Deployments().Informer()
	im.stores["Deployment"] = informer.GetIndexer()
	im.informers["Deployment"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Deployment"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["Deployment"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Deployment"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupReplicaSetInformer sets up ReplicaSet informer
func (im *InformerManager) setupReplicaSetInformer() {
	informer := im.factory.Apps().V1().ReplicaSets().Informer()
	im.stores["ReplicaSet"] = informer.GetIndexer()
	im.informers["ReplicaSet"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["ReplicaSet"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["ReplicaSet"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["ReplicaSet"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupStatefulSetInformer sets up StatefulSet informer
func (im *InformerManager) setupStatefulSetInformer() {
	informer := im.factory.Apps().V1().StatefulSets().Informer()
	im.stores["StatefulSet"] = informer.GetIndexer()
	im.informers["StatefulSet"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["StatefulSet"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["StatefulSet"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["StatefulSet"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupDaemonSetInformer sets up DaemonSet informer
func (im *InformerManager) setupDaemonSetInformer() {
	informer := im.factory.Apps().V1().DaemonSets().Informer()
	im.stores["DaemonSet"] = informer.GetIndexer()
	im.informers["DaemonSet"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["DaemonSet"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["DaemonSet"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["DaemonSet"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupJobInformer sets up Job informer
func (im *InformerManager) setupJobInformer() {
	informer := im.factory.Batch().V1().Jobs().Informer()
	im.stores["Job"] = informer.GetIndexer()
	im.informers["Job"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Job"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["Job"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Job"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupCronJobInformer sets up CronJob informer
func (im *InformerManager) setupCronJobInformer() {
	informer := im.factory.Batch().V1().CronJobs().Informer()
	im.stores["CronJob"] = informer.GetIndexer()
	im.informers["CronJob"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["CronJob"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["CronJob"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["CronJob"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupConfigMapInformer sets up ConfigMap informer
func (im *InformerManager) setupConfigMapInformer() {
	informer := im.factory.Core().V1().ConfigMaps().Informer()
	im.stores["ConfigMap"] = informer.GetIndexer()
	im.informers["ConfigMap"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["ConfigMap"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["ConfigMap"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["ConfigMap"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupSecretInformer sets up Secret informer
func (im *InformerManager) setupSecretInformer() {
	informer := im.factory.Core().V1().Secrets().Informer()
	im.stores["Secret"] = informer.GetIndexer()
	im.informers["Secret"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Secret"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["Secret"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Secret"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupNodeInformer sets up Node informer
func (im *InformerManager) setupNodeInformer() {
	informer := im.factory.Core().V1().Nodes().Informer()
	im.stores["Node"] = informer.GetIndexer()
	im.informers["Node"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Node"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["Node"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Node"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupNamespaceInformer sets up Namespace informer
func (im *InformerManager) setupNamespaceInformer() {
	informer := im.factory.Core().V1().Namespaces().Informer()
	im.stores["Namespace"] = informer.GetIndexer()
	im.informers["Namespace"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Namespace"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["Namespace"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Namespace"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupPersistentVolumeInformer sets up PersistentVolume informer
func (im *InformerManager) setupPersistentVolumeInformer() {
	informer := im.factory.Core().V1().PersistentVolumes().Informer()
	im.stores["PersistentVolume"] = informer.GetIndexer()
	im.informers["PersistentVolume"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["PersistentVolume"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["PersistentVolume"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["PersistentVolume"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupPersistentVolumeClaimInformer sets up PersistentVolumeClaim informer
func (im *InformerManager) setupPersistentVolumeClaimInformer() {
	informer := im.factory.Core().V1().PersistentVolumeClaims().Informer()
	im.stores["PersistentVolumeClaim"] = informer.GetIndexer()
	im.informers["PersistentVolumeClaim"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["PersistentVolumeClaim"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["PersistentVolumeClaim"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["PersistentVolumeClaim"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupServiceAccountInformer sets up ServiceAccount informer
func (im *InformerManager) setupServiceAccountInformer() {
	informer := im.factory.Core().V1().ServiceAccounts().Informer()
	im.stores["ServiceAccount"] = informer.GetIndexer()
	im.informers["ServiceAccount"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["ServiceAccount"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["ServiceAccount"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["ServiceAccount"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupEndpointsInformer sets up Endpoints informer
func (im *InformerManager) setupEndpointsInformer() {
	informer := im.factory.Core().V1().Endpoints().Informer()
	im.stores["Endpoints"] = informer.GetIndexer()
	im.informers["Endpoints"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Endpoints"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["Endpoints"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Endpoints"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupEventInformer sets up Event informer
func (im *InformerManager) setupEventInformer() {
	informer := im.factory.Core().V1().Events().Informer()
	im.stores["Event"] = informer.GetIndexer()
	im.informers["Event"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Event"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["Event"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Event"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupIngressInformer sets up Ingress informer
func (im *InformerManager) setupIngressInformer() {
	informer := im.factory.Networking().V1().Ingresses().Informer()
	im.stores["Ingress"] = informer.GetIndexer()
	im.informers["Ingress"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Ingress"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["Ingress"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Ingress"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupIngressClassInformer sets up IngressClass informer
func (im *InformerManager) setupIngressClassInformer() {
	informer := im.factory.Networking().V1().IngressClasses().Informer()
	im.stores["IngressClass"] = informer.GetIndexer()
	im.informers["IngressClass"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["IngressClass"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["IngressClass"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["IngressClass"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupNetworkPolicyInformer sets up NetworkPolicy informer
func (im *InformerManager) setupNetworkPolicyInformer() {
	informer := im.factory.Networking().V1().NetworkPolicies().Informer()
	im.stores["NetworkPolicy"] = informer.GetIndexer()
	im.informers["NetworkPolicy"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["NetworkPolicy"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["NetworkPolicy"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["NetworkPolicy"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupRoleInformer sets up Role informer
func (im *InformerManager) setupRoleInformer() {
	informer := im.factory.Rbac().V1().Roles().Informer()
	im.stores["Role"] = informer.GetIndexer()
	im.informers["Role"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Role"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["Role"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["Role"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupRoleBindingInformer sets up RoleBinding informer
func (im *InformerManager) setupRoleBindingInformer() {
	informer := im.factory.Rbac().V1().RoleBindings().Informer()
	im.stores["RoleBinding"] = informer.GetIndexer()
	im.informers["RoleBinding"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["RoleBinding"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["RoleBinding"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["RoleBinding"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupClusterRoleInformer sets up ClusterRole informer
func (im *InformerManager) setupClusterRoleInformer() {
	informer := im.factory.Rbac().V1().ClusterRoles().Informer()
	im.stores["ClusterRole"] = informer.GetIndexer()
	im.informers["ClusterRole"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["ClusterRole"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["ClusterRole"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["ClusterRole"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupClusterRoleBindingInformer sets up ClusterRoleBinding informer
func (im *InformerManager) setupClusterRoleBindingInformer() {
	informer := im.factory.Rbac().V1().ClusterRoleBindings().Informer()
	im.stores["ClusterRoleBinding"] = informer.GetIndexer()
	im.informers["ClusterRoleBinding"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["ClusterRoleBinding"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["ClusterRoleBinding"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["ClusterRoleBinding"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupStorageClassInformer sets up StorageClass informer
func (im *InformerManager) setupStorageClassInformer() {
	informer := im.factory.Storage().V1().StorageClasses().Informer()
	im.stores["StorageClass"] = informer.GetIndexer()
	im.informers["StorageClass"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["StorageClass"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["StorageClass"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["StorageClass"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupHorizontalPodAutoscalerInformer sets up HorizontalPodAutoscaler informer
func (im *InformerManager) setupHorizontalPodAutoscalerInformer() {
	informer := im.factory.Autoscaling().V2().HorizontalPodAutoscalers().Informer()
	im.stores["HorizontalPodAutoscaler"] = informer.GetIndexer()
	im.informers["HorizontalPodAutoscaler"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["HorizontalPodAutoscaler"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["HorizontalPodAutoscaler"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["HorizontalPodAutoscaler"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}

// setupPodDisruptionBudgetInformer sets up PodDisruptionBudget informer
func (im *InformerManager) setupPodDisruptionBudgetInformer() {
	informer := im.factory.Policy().V1().PodDisruptionBudgets().Informer()
	im.stores["PodDisruptionBudget"] = informer.GetIndexer()
	im.informers["PodDisruptionBudget"] = informer
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if handler, ok := im.handlers["PodDisruptionBudget"]; ok {
				handler("ADDED", obj)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if handler, ok := im.handlers["PodDisruptionBudget"]; ok {
				handler("MODIFIED", newObj)
			}
		},
		DeleteFunc: func(obj interface{}) {
			if handler, ok := im.handlers["PodDisruptionBudget"]; ok {
				handler("DELETED", obj)
			}
		},
	})
}
