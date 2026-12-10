package rest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

func toU(t *testing.T, obj interface{}) unstructured.Unstructured {
	t.Helper()
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		t.Fatal(err)
	}
	return unstructured.Unstructured{Object: m}
}

func facetMatches(t *testing.T, kind string, u unstructured.Unstructured, ctx *facetCtx) []string {
	t.Helper()
	var got []string
	for _, d := range facetsForKind(kind) {
		if d.Match(&u, ctx) {
			got = append(got, d.ID)
		}
	}
	sort.Strings(got)
	return got
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func podWith(phase corev1.PodPhase, mut func(*corev1.Pod)) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "d"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c"}}},
		Status:     corev1.PodStatus{Phase: phase},
	}
	if mut != nil {
		mut(p)
	}
	return p
}

func waiting(reason string) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: "c", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}}
}

// Each case is the Go twin of Pods.tsx transformResource + POD_CARD_STATUSES.
func TestPodFacets_MatchPageDerivation(t *testing.T) {
	now := metav1.NewTime(time.Now())
	cases := []struct {
		name string
		pod  *corev1.Pod
		want string // facet id
		stat string // derived status
	}{
		{"running ready", podWith(corev1.PodRunning, func(p *corev1.Pod) {
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "c", Ready: true}}
		}), "running", "Running"},
		{"running not ready", podWith(corev1.PodRunning, func(p *corev1.Pod) {
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "c", Ready: false}}
		}), "running", "NotReady"},
		{"completed", podWith(corev1.PodSucceeded, nil), "succeeded", "Succeeded"},
		{"pending", podWith(corev1.PodPending, nil), "pending", "Pending"},
		{"container creating", podWith(corev1.PodPending, func(p *corev1.Pod) {
			p.Status.ContainerStatuses = []corev1.ContainerStatus{waiting("ContainerCreating")}
		}), "pending", "ContainerCreating"},
		{"image pull (phase Pending) is failed, not pending", podWith(corev1.PodPending, func(p *corev1.Pod) {
			p.Status.ContainerStatuses = []corev1.ContainerStatus{waiting("ImagePullBackOff")}
		}), "failed", "ImagePullBackOff"},
		{"err image pull", podWith(corev1.PodPending, func(p *corev1.Pod) {
			p.Status.ContainerStatuses = []corev1.ContainerStatus{waiting("ErrImagePull")}
		}), "failed", "ImagePullBackOff"},
		{"crashloop", podWith(corev1.PodRunning, func(p *corev1.Pod) {
			p.Status.ContainerStatuses = []corev1.ContainerStatus{waiting("CrashLoopBackOff")}
		}), "failed", "CrashLoopBackOff"},
		{"config error", podWith(corev1.PodPending, func(p *corev1.Pod) {
			p.Status.ContainerStatuses = []corev1.ContainerStatus{waiting("CreateContainerConfigError")}
		}), "failed", "CreateContainerError"},
		{"oom killed", podWith(corev1.PodRunning, func(p *corev1.Pod) {
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "c", Ready: true,
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled"}}}}
		}), "failed", "OOMKilled"},
		{"failed phase", podWith(corev1.PodFailed, nil), "failed", "Failed"},
		{"terminating", podWith(corev1.PodRunning, func(p *corev1.Pod) { p.DeletionTimestamp = &now }), "failed", "Terminating"},
		{"no phase", podWith("", nil), "failed", "Unknown"},
	}
	for _, c := range cases {
		u := toU(t, c.pod)
		if got := podDerivedStatus(&u); got != c.stat {
			t.Errorf("%s: derived status = %s, want %s", c.name, got, c.stat)
		}
		if got := facetMatches(t, "pods", u, nil); !eq(got, []string{c.want}) {
			t.Errorf("%s: facets = %v, want [%s]", c.name, got, c.want)
		}
	}
}

func TestWorkloadFacets_MatchPageDerivation(t *testing.T) {
	i32 := func(v int32) *int32 { return &v }
	dep := func(desired, ready int32, paused bool, deadline bool) *appsv1.Deployment {
		d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "d"},
			Spec:   appsv1.DeploymentSpec{Replicas: i32(desired), Paused: paused},
			Status: appsv1.DeploymentStatus{ReadyReplicas: ready}}
		if deadline {
			d.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Reason: "ProgressDeadlineExceeded"}}
		}
		return d
	}
	for _, c := range []struct {
		name string
		obj  runtime.Object
		kind string
		want []string
	}{
		{"deploy healthy", dep(3, 3, false, false), "deployments", []string{"healthy"}},
		{"deploy zero replicas is healthy", dep(0, 0, false, false), "deployments", []string{"healthy"}},
		{"deploy progressing", dep(3, 1, false, false), "deployments", []string{"progressing"}},
		{"deploy none ready is degraded", dep(3, 0, false, false), "deployments", []string{"degraded"}},
		{"deploy deadline exceeded is degraded", dep(3, 1, false, true), "deployments", []string{"degraded"}},
		{"deploy paused wins", dep(3, 0, true, false), "deployments", []string{"paused"}},
		{"sts degraded", &appsv1.StatefulSet{Spec: appsv1.StatefulSetSpec{Replicas: i32(2)}}, "statefulsets", []string{"degraded"}},
		{"sts healthy", &appsv1.StatefulSet{Spec: appsv1.StatefulSetSpec{Replicas: i32(2)}, Status: appsv1.StatefulSetStatus{ReadyReplicas: 2}}, "statefulsets", []string{"healthy"}},
		{"rs active+mismatched", &appsv1.ReplicaSet{Spec: appsv1.ReplicaSetSpec{Replicas: i32(2)}, Status: appsv1.ReplicaSetStatus{ReadyReplicas: 1}}, "replicasets", []string{"active", "mismatched"}},
		{"rs scaled to zero", &appsv1.ReplicaSet{Spec: appsv1.ReplicaSetSpec{Replicas: i32(0)}}, "replicasets", []string{"scaledtozero"}},
		{"ds none ready", &appsv1.DaemonSet{Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 3}}, "daemonsets", []string{"degraded", "updating"}},
		{"ds full", &appsv1.DaemonSet{Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 3, NumberReady: 3, UpdatedNumberScheduled: 3}}, "daemonsets", []string{"healthy"}},
		{"ds rolling", &appsv1.DaemonSet{Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 3, NumberReady: 3, UpdatedNumberScheduled: 1}}, "daemonsets", []string{"healthy", "updating"}},
		{"ds partial", &appsv1.DaemonSet{Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 3, NumberReady: 1, UpdatedNumberScheduled: 3}}, "daemonsets", []string{"progressing"}},
		{"job complete (default completions 1)", &batchv1.Job{Status: batchv1.JobStatus{Succeeded: 1}}, "jobs", []string{"complete"}},
		{"job failed", &batchv1.Job{Status: batchv1.JobStatus{Failed: 2}}, "jobs", []string{"failed"}},
		{"job running", &batchv1.Job{Status: batchv1.JobStatus{Active: 1, Failed: 1}}, "jobs", []string{"running"}},
		{"cron suspended+run", &batchv1.CronJob{Spec: batchv1.CronJobSpec{Suspend: func() *bool { b := true; return &b }()}, Status: batchv1.CronJobStatus{LastScheduleTime: &metav1.Time{Time: time.Now()}}}, "cronjobs", []string{"hasrun", "suspended"}},
		{"cron active", &batchv1.CronJob{Status: batchv1.CronJobStatus{Active: []corev1.ObjectReference{{Name: "j"}}}}, "cronjobs", []string{"active"}},
		{"svc nodeport", &corev1.Service{Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort}}, "services", []string{"nodeport"}},
		{"svc default type is clusterip", &corev1.Service{}, "services", []string{"clusterip"}},
		{"ingress pending address", &networkingv1.Ingress{Spec: networkingv1.IngressSpec{TLS: []networkingv1.IngressTLS{{}}}}, "ingresses", []string{"degraded", "tls"}},
		{"ingress with ip", &networkingv1.Ingress{Status: networkingv1.IngressStatus{LoadBalancer: networkingv1.IngressLoadBalancerStatus{Ingress: []networkingv1.IngressLoadBalancerIngress{{IP: "1.2.3.4"}}}}}, "ingresses", []string{"healthy"}},
		{"secret tls", &corev1.Secret{Type: corev1.SecretTypeTLS}, "secrets", []string{"tls"}},
		{"secret legacy docker", &corev1.Secret{Type: corev1.SecretTypeDockercfg}, "secrets", []string{"docker"}},
		{"secret empty type is opaque", &corev1.Secret{}, "secrets", []string{"opaque"}},
		{"secret custom type is in no card", &corev1.Secret{Type: "example.com/x"}, "secrets", nil},
		{"pvc expanding", &corev1.PersistentVolumeClaim{Status: corev1.PersistentVolumeClaimStatus{Phase: "Expanding"}}, "persistentvolumeclaims", []string{"expanding"}},
		{"configmap large", &corev1.ConfigMap{Data: map[string]string{"k": string(make([]byte, 1024*1024+1))}}, "configmaps", []string{"large", "unused"}},
	} {
		u := toU(t, c.obj)
		if got := facetMatches(t, c.kind, u, nil); !eq(got, c.want) {
			t.Errorf("%s: facets = %v, want %v", c.name, got, c.want)
		}
	}
}

// End to end through the real handler and informer cache: counts cover the
// whole set, a facet narrows total+rows, and paging works inside the facet.
func TestListResources_FacetsCountAndFilterWholeSet(t *testing.T) {
	var objs []runtime.Object
	mk := func(name string, phase corev1.PodPhase, reason string) {
		p := podWith(phase, func(p *corev1.Pod) {
			p.Name = name
			if reason != "" {
				p.Status.ContainerStatuses = []corev1.ContainerStatus{waiting(reason)}
			}
		})
		objs = append(objs, p)
	}
	for i := 0; i < 30; i++ {
		mk(fmt.Sprintf("run-%02d", i), corev1.PodPending, "") // plain Pending
	}
	for i := 0; i < 7; i++ {
		mk(fmt.Sprintf("img-%02d", i), corev1.PodPending, "ImagePullBackOff") // phase Pending, status failed
	}
	for i := 0; i < 5; i++ {
		mk(fmt.Sprintf("done-%02d", i), corev1.PodSucceeded, "")
	}
	router, clusterID := newSyncedStatsHandler(t, objs...)
	get := func(q string) (items []map[string]interface{}, meta map[string]interface{}) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/pods?"+q, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s -> %d %s", q, rec.Code, rec.Body.String())
		}
		var out struct {
			Items    []map[string]interface{} `json:"items"`
			Metadata map[string]interface{}   `json:"metadata"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Items, out.Metadata
	}

	items, meta := get("limit=10&facets=1")
	counts := meta["facets"].(map[string]interface{})
	if counts["pending"].(float64) != 30 || counts["failed"].(float64) != 7 || counts["succeeded"].(float64) != 5 || counts["running"].(float64) != 0 {
		t.Fatalf("facet counts over whole set wrong: %v", counts)
	}
	if counts["all"].(float64) != 42 {
		t.Fatalf("all = %v, want 42", counts["all"])
	}
	if len(items) != 10 || meta["total"].(float64) != 42 {
		t.Fatalf("unfiltered page: %d rows, total %v (want 10 / 42)", len(items), meta["total"])
	}

	// Card says 7 failed; clicking it must show exactly those 7 (not the 37 with phase Pending).
	items, meta = get("limit=5&facet=failed&facets=1")
	if meta["total"].(float64) != 7 || len(items) != 5 {
		t.Fatalf("facet=failed page 1: %d rows, total %v (want 5 / 7)", len(items), meta["total"])
	}
	if meta["facets"].(map[string]interface{})["pending"].(float64) != 30 {
		t.Fatalf("counts must ignore the active facet, got %v", meta["facets"])
	}
	items, _ = get("limit=5&offset=5&facet=failed")
	if len(items) != 2 {
		t.Fatalf("facet=failed page 2: %d rows, want 2", len(items))
	}

	// facet + search together: counts reflect the search, the filter the facet.
	items, meta = get("limit=50&facet=pending&facets=1&search=run-0")
	if meta["total"].(float64) != 10 || len(items) != 10 {
		t.Fatalf("pending+search: %d rows, total %v (want 10/10)", len(items), meta["total"])
	}
	if meta["facets"].(map[string]interface{})["failed"].(float64) != 0 {
		t.Fatalf("search must scope counts, got %v", meta["facets"])
	}

	// no facet params: behaviour unchanged, no facets key
	_, meta = get("limit=10")
	if _, has := meta["facets"]; has {
		t.Fatal("facets must only appear on request")
	}

	// unknown facet is a client error
	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/pods?facet=nope", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown facet -> %d, want 400", rec.Code)
	}
}

func TestListResources_FacetsUsingClusterContext(t *testing.T) {
	sel := map[string]string{"app": "x"}
	svc := func(n string) *corev1.Service {
		return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "d"}, Spec: corev1.ServiceSpec{Selector: sel}}
	}
	ep := func(n string, ready int) *discoveryv1.EndpointSlice {
		sl := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Name: n + "-x", Namespace: "d", Labels: map[string]string{serviceNameLabel: n}}}
		for i := 0; i < ready; i++ {
			sl.Endpoints = append(sl.Endpoints, discoveryv1.Endpoint{Addresses: []string{"10.0.0.1"}})
		}
		return sl
	}
	cm := func(n string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "d"}}
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "d"}, Spec: corev1.PodSpec{
		Volumes: []corev1.Volume{{Name: "v", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "used"}}}}}}}
	router, clusterID := newSyncedStatsHandler(t, svc("ok"), ep("ok", 2), svc("bad"), ep("bad", 0), svc("noep"), cm("used"), cm("idle1"), cm("idle2"), pod)
	count := func(kind, q string) (rows int, total float64, facets map[string]interface{}) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/"+kind+"?"+q, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var out struct {
			Items    []map[string]interface{} `json:"items"`
			Metadata map[string]interface{}   `json:"metadata"`
		}
		_ = json.NewDecoder(rec.Body).Decode(&out)
		f, _ := out.Metadata["facets"].(map[string]interface{})
		return len(out.Items), out.Metadata["total"].(float64), f
	}
	rows, total, f := count("services", "facet=unhealthyendpoints&facets=1")
	if rows != 2 || total != 2 || f["unhealthyendpoints"].(float64) != 2 || f["clusterip"].(float64) != 3 {
		t.Fatalf("services: rows=%d total=%v facets=%v (want 2 unhealthy of 3)", rows, total, f)
	}
	rows, total, f = count("configmaps", "facet=unused&facets=1")
	if rows != 2 || total != 2 || f["inuse"].(float64) != 1 || f["unused"].(float64) != 2 {
		t.Fatalf("configmaps: rows=%d total=%v facets=%v (want 1 in use, 2 unused)", rows, total, f)
	}
}
