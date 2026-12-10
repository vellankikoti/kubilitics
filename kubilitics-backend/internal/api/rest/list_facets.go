package rest

import (
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Server-side facets for list pages.
//
// A list page shows stat cards ("Pending 4", "Degraded 2", ...). Each card
// counts the rows of one derived state and, when clicked, shows exactly those
// rows. Browsers hold at most FULL_LIST_LIMIT rows, so on bigger lists the
// cards must be computed where the whole set lives: here, over the informer
// cache, before paging.
//
// Query contract on GET /clusters/{id}/resources/{kind}:
//
//	facets=1        -> metadata.facets = {facetID: count} over the scoped set
//	                   (namespace + search applied, facet filter NOT applied)
//	facet=<id>      -> only rows matching that facet; metadata.total reflects it
//
// Every predicate here has a client-side twin in the page's transformResource
// (kubilitics-frontend/src/pages/*.tsx). They are pinned together by
// list_facets_test.go (Go) and the live card matrix (clients forced into
// server mode with VITE_FULL_LIST_LIMIT), so they cannot drift silently.

// facetCtx carries cluster-wide data some predicates need beyond the object.
type facetCtx struct {
	// unhealthyServices: "namespace/name" of pod-backed services with no ready
	// endpoint or a not-ready one (same rule as GetServiceStats).
	unhealthyServices map[string]bool
	// configMapUsedBy: "namespace/name" -> pods referencing the ConfigMap.
	configMapUsedBy map[string]int
}

type facetDef struct {
	ID    string
	Match func(u *unstructured.Unstructured, ctx *facetCtx) bool
}

// facetsForKind returns the facets of a kind, or nil when the kind has none.
func facetsForKind(kind string) []facetDef { return kindFacets[strings.ToLower(kind)] }

// facetNeedsServices / facetNeedsConfigMapUsage tell the handler which
// cluster-wide context to build before evaluating predicates.
func facetNeedsServices(kind string) bool   { return strings.EqualFold(kind, "services") }
func facetNeedsConfigMaps(kind string) bool { return strings.EqualFold(kind, "configmaps") }

// ---- tiny field readers (no reflection, no typed conversion: hot path) ----

func nestedMap(m map[string]interface{}, path ...string) map[string]interface{} {
	cur := m
	for _, p := range path {
		next, ok := cur[p].(map[string]interface{})
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func nestedStr(m map[string]interface{}, path ...string) string {
	if len(path) == 0 {
		return ""
	}
	parent := nestedMap(m, path[:len(path)-1]...)
	if parent == nil {
		return ""
	}
	s, _ := parent[path[len(path)-1]].(string)
	return s
}

func nestedNum(m map[string]interface{}, def int64, path ...string) int64 {
	if len(path) == 0 {
		return def
	}
	parent := nestedMap(m, path[:len(path)-1]...)
	if parent == nil {
		return def
	}
	switch v := parent[path[len(path)-1]].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case int32:
		return int64(v)
	case float64:
		return int64(v)
	}
	return def
}

func nestedBool(m map[string]interface{}, path ...string) bool {
	if len(path) == 0 {
		return false
	}
	parent := nestedMap(m, path[:len(path)-1]...)
	if parent == nil {
		return false
	}
	b, _ := parent[path[len(path)-1]].(bool)
	return b
}

func nestedSliceLen(m map[string]interface{}, path ...string) int {
	if len(path) == 0 {
		return 0
	}
	parent := nestedMap(m, path[:len(path)-1]...)
	if parent == nil {
		return 0
	}
	s, _ := parent[path[len(path)-1]].([]interface{})
	return len(s)
}

func nestedItems(m map[string]interface{}, path ...string) []interface{} {
	parent := nestedMap(m, path[:len(path)-1]...)
	if parent == nil {
		return nil
	}
	s, _ := parent[path[len(path)-1]].([]interface{})
	return s
}

// ---- derived statuses (mirrors of the pages' transformResource) ----

// podDerivedStatus mirrors Pods.tsx transformResource: phase refined by
// container waiting/terminated reasons, Terminating on deletionTimestamp, and
// "NotReady" for a Running pod whose containers are not all ready.
func podDerivedStatus(u *unstructured.Unstructured) string {
	o := u.Object
	status := nestedStr(o, "status", "phase")
	if status == "" {
		status = "Unknown"
	}
	css := nestedItems(o, "status", "containerStatuses")
	if u.GetDeletionTimestamp() != nil {
		status = "Terminating"
	} else {
	containers:
		for _, c := range css {
			cm, _ := c.(map[string]interface{})
			switch nestedStr(cm, "state", "waiting", "reason") {
			case "CrashLoopBackOff":
				status = "CrashLoopBackOff"
				break containers
			case "ImagePullBackOff", "ErrImagePull":
				status = "ImagePullBackOff"
				break containers
			case "ContainerCreating":
				status = "ContainerCreating"
				break containers
			case "CreateContainerConfigError", "CreateContainerError":
				status = "CreateContainerError"
				break containers
			}
			if nestedStr(cm, "lastState", "terminated", "reason") == "OOMKilled" {
				status = "OOMKilled"
				break containers
			}
		}
	}
	ready := 0
	for _, c := range css {
		if cm, ok := c.(map[string]interface{}); ok && nestedBool(cm, "ready") {
			ready++
		}
	}
	total := nestedSliceLen(o, "spec", "containers")
	if status == "Running" && total > 0 && ready < total {
		status = "NotReady"
	}
	return status
}

// replicaHealth is the Healthy/Progressing/Degraded rule shared by
// StatefulSets, ReplicaSets and DaemonSets.
func replicaHealth(desired, ready int64) string {
	switch {
	case ready == 0 && desired > 0:
		return "Degraded"
	case ready < desired:
		return "Progressing"
	}
	return "Healthy"
}

// deploymentStatus mirrors Deployments.tsx: Paused, else replicaHealth, and a
// Progressing deployment past its progress deadline counts as Degraded.
func deploymentStatus(u *unstructured.Unstructured) string {
	o := u.Object
	if nestedBool(o, "spec", "paused") {
		return "Paused"
	}
	st := replicaHealth(nestedNum(o, 0, "spec", "replicas"), nestedNum(o, 0, "status", "readyReplicas"))
	if st == "Progressing" {
		for _, c := range nestedItems(o, "status", "conditions") {
			cm, _ := c.(map[string]interface{})
			if nestedStr(cm, "type") == "Progressing" && nestedStr(cm, "reason") == "ProgressDeadlineExceeded" {
				return "Degraded"
			}
		}
	}
	return st
}

func daemonSetStatus(u *unstructured.Unstructured) string {
	return replicaHealth(nestedNum(u.Object, 0, "status", "desiredNumberScheduled"), nestedNum(u.Object, 0, "status", "numberReady"))
}

func daemonSetUpdating(u *unstructured.Unstructured) bool {
	o := u.Object
	desired := nestedNum(o, 0, "status", "desiredNumberScheduled")
	updated := nestedNum(o, -1, "status", "updatedNumberScheduled")
	if updated < 0 {
		updated = nestedNum(o, 0, "status", "currentNumberScheduled")
	}
	return desired > 0 && updated < desired
}

func jobStatus(u *unstructured.Unstructured) string {
	o := u.Object
	completions := nestedNum(o, 1, "spec", "completions")
	succeeded := nestedNum(o, 0, "status", "succeeded")
	active := nestedNum(o, 0, "status", "active")
	failed := nestedNum(o, 0, "status", "failed")
	switch {
	case succeeded >= completions:
		return "Complete"
	case failed > 0 && active == 0:
		return "Failed"
	}
	return "Running"
}

func ingressHasAddress(u *unstructured.Unstructured) bool {
	ing := nestedItems(u.Object, "status", "loadBalancer", "ingress")
	if len(ing) == 0 {
		return false
	}
	first, _ := ing[0].(map[string]interface{})
	return nestedStr(first, "ip") != "" || nestedStr(first, "hostname") != ""
}

func secretTypeClass(u *unstructured.Unstructured) string {
	t, _ := u.Object["type"].(string)
	switch t {
	case "kubernetes.io/tls":
		return "tls"
	case "kubernetes.io/dockerconfigjson", "kubernetes.io/dockercfg":
		return "docker"
	case "kubernetes.io/service-account-token":
		return "sa"
	case "", "Opaque":
		return "opaque"
	}
	return "other"
}

func configMapBytes(u *unstructured.Unstructured) int {
	total := 0
	for _, key := range []string{"data", "binaryData"} {
		if m, ok := u.Object[key].(map[string]interface{}); ok {
			for _, v := range m {
				if s, ok := v.(string); ok {
					total += len(s)
				}
			}
		}
	}
	return total
}

func serviceType(u *unstructured.Unstructured) string {
	if t := nestedStr(u.Object, "spec", "type"); t != "" {
		return t
	}
	return "ClusterIP"
}

func podIn(statuses ...string) func(*unstructured.Unstructured, *facetCtx) bool {
	set := map[string]bool{}
	for _, s := range statuses {
		set[s] = true
	}
	return func(u *unstructured.Unstructured, _ *facetCtx) bool { return set[podDerivedStatus(u)] }
}

func statusIs(fn func(*unstructured.Unstructured) string, want string) func(*unstructured.Unstructured, *facetCtx) bool {
	return func(u *unstructured.Unstructured, _ *facetCtx) bool { return fn(u) == want }
}

func stsStatus(u *unstructured.Unstructured) string {
	return replicaHealth(nestedNum(u.Object, 0, "spec", "replicas"), nestedNum(u.Object, 0, "status", "readyReplicas"))
}

func rsStatus(u *unstructured.Unstructured) string {
	return replicaHealth(nestedNum(u.Object, 0, "spec", "replicas"), nestedNum(u.Object, 0, "status", "readyReplicas"))
}

func svcTypeIs(t string) func(*unstructured.Unstructured, *facetCtx) bool {
	return func(u *unstructured.Unstructured, _ *facetCtx) bool { return serviceType(u) == t }
}

var kindFacets = map[string][]facetDef{
	"pods": {
		{"running", podIn("Running", "NotReady")},
		{"succeeded", podIn("Succeeded")},
		{"pending", podIn("Pending", "ContainerCreating")},
		{"failed", podIn("Failed", "Unknown", "CrashLoopBackOff", "ImagePullBackOff", "CreateContainerError", "OOMKilled", "Terminating")},
	},
	"deployments": {
		{"healthy", statusIs(deploymentStatus, "Healthy")},
		{"progressing", statusIs(deploymentStatus, "Progressing")},
		{"degraded", statusIs(deploymentStatus, "Degraded")},
		{"paused", statusIs(deploymentStatus, "Paused")},
	},
	"replicasets": {
		{"active", func(u *unstructured.Unstructured, _ *facetCtx) bool {
			return nestedNum(u.Object, 0, "spec", "replicas") > 0
		}},
		{"scaledtozero", func(u *unstructured.Unstructured, _ *facetCtx) bool {
			return nestedNum(u.Object, 0, "spec", "replicas") == 0
		}},
		// "Mismatched" = not Healthy (Progressing or Degraded): the same rows the
		// page's status column filter selects.
		{"mismatched", func(u *unstructured.Unstructured, _ *facetCtx) bool { return rsStatus(u) != "Healthy" }},
	},
	"daemonsets": {
		{"healthy", statusIs(daemonSetStatus, "Healthy")},
		{"progressing", statusIs(daemonSetStatus, "Progressing")},
		{"degraded", statusIs(daemonSetStatus, "Degraded")},
		{"updating", func(u *unstructured.Unstructured, _ *facetCtx) bool { return daemonSetUpdating(u) }},
	},
	"statefulsets": {
		{"healthy", statusIs(stsStatus, "Healthy")},
		{"progressing", statusIs(stsStatus, "Progressing")},
		{"degraded", statusIs(stsStatus, "Degraded")},
	},
	"jobs": {
		{"running", statusIs(jobStatus, "Running")},
		{"complete", statusIs(jobStatus, "Complete")},
		{"failed", statusIs(jobStatus, "Failed")},
	},
	"cronjobs": {
		{"active", func(u *unstructured.Unstructured, _ *facetCtx) bool {
			return nestedSliceLen(u.Object, "status", "active") > 0
		}},
		{"suspended", func(u *unstructured.Unstructured, _ *facetCtx) bool { return nestedBool(u.Object, "spec", "suspend") }},
		{"hasrun", func(u *unstructured.Unstructured, _ *facetCtx) bool {
			return nestedStr(u.Object, "status", "lastScheduleTime") != ""
		}},
	},
	"services": {
		{"clusterip", svcTypeIs("ClusterIP")},
		{"nodeport", svcTypeIs("NodePort")},
		{"loadbalancer", svcTypeIs("LoadBalancer")},
		{"externalname", svcTypeIs("ExternalName")},
		{"unhealthyendpoints", func(u *unstructured.Unstructured, c *facetCtx) bool {
			return c != nil && c.unhealthyServices[u.GetNamespace()+"/"+u.GetName()]
		}},
	},
	"ingresses": {
		{"healthy", func(u *unstructured.Unstructured, _ *facetCtx) bool { return ingressHasAddress(u) }},
		{"degraded", func(u *unstructured.Unstructured, _ *facetCtx) bool { return !ingressHasAddress(u) }},
		{"tls", func(u *unstructured.Unstructured, _ *facetCtx) bool {
			return nestedSliceLen(u.Object, "spec", "tls") > 0
		}},
	},
	"configmaps": {
		{"inuse", func(u *unstructured.Unstructured, c *facetCtx) bool {
			return c != nil && c.configMapUsedBy[u.GetNamespace()+"/"+u.GetName()] > 0
		}},
		{"unused", func(u *unstructured.Unstructured, c *facetCtx) bool {
			return c == nil || c.configMapUsedBy[u.GetNamespace()+"/"+u.GetName()] == 0
		}},
		{"large", func(u *unstructured.Unstructured, _ *facetCtx) bool {
			return configMapBytes(u) > largeConfigMapOrSecretBytes
		}},
	},
	"secrets": {
		{"opaque", func(u *unstructured.Unstructured, _ *facetCtx) bool { return secretTypeClass(u) == "opaque" }},
		{"tls", func(u *unstructured.Unstructured, _ *facetCtx) bool { return secretTypeClass(u) == "tls" }},
		{"docker", func(u *unstructured.Unstructured, _ *facetCtx) bool { return secretTypeClass(u) == "docker" }},
		{"sa", func(u *unstructured.Unstructured, _ *facetCtx) bool { return secretTypeClass(u) == "sa" }},
	},
	"persistentvolumeclaims": {
		{"bound", func(u *unstructured.Unstructured, _ *facetCtx) bool {
			return nestedStr(u.Object, "status", "phase") == "Bound"
		}},
		{"pending", func(u *unstructured.Unstructured, _ *facetCtx) bool {
			return nestedStr(u.Object, "status", "phase") == "Pending"
		}},
		{"lost", func(u *unstructured.Unstructured, _ *facetCtx) bool {
			return nestedStr(u.Object, "status", "phase") == "Lost"
		}},
		{"expanding", func(u *unstructured.Unstructured, _ *facetCtx) bool {
			return nestedStr(u.Object, "status", "phase") == "Expanding"
		}},
	},
}

// applyFacets counts every facet of kind over items and, when facetID is set,
// narrows items to the rows of that facet. counts is nil when the kind has no
// facets. An unknown facetID returns ok=false so the caller can answer 400.
func applyFacets(kind string, items []unstructured.Unstructured, facetID string, wantCounts bool, ctx *facetCtx) (out []unstructured.Unstructured, counts map[string]int, ok bool) {
	defs := facetsForKind(kind)
	var active *facetDef
	if facetID != "" {
		for i := range defs {
			if defs[i].ID == facetID {
				active = &defs[i]
				break
			}
		}
		if active == nil {
			return nil, nil, false
		}
	}
	if wantCounts && len(defs) > 0 {
		counts = make(map[string]int, len(defs)+1)
		counts["all"] = len(items) // the unfiltered scoped total, for the "Total" card
		for _, d := range defs {
			counts[d.ID] = 0
		}
		for i := range items {
			for _, d := range defs {
				if d.Match(&items[i], ctx) {
					counts[d.ID]++
				}
			}
		}
	}
	if active == nil {
		return items, counts, true
	}
	out = make([]unstructured.Unstructured, 0, len(items))
	for i := range items {
		if active.Match(&items[i], ctx) {
			out = append(out, items[i])
		}
	}
	return out, counts, true
}
