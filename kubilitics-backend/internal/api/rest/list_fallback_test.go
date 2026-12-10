package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// User report (2026-12-10), large OpenShift cluster: Services showed "Total 10 /
// Showing 1–10 of 10" with 326 in the sidebar, searching an existing name showed
// unrelated rows, page 2 repeated page 1, and the dashboard counted "496 active
// pods" out of 1,496. All of it came from ListResources' direct-API fallback
// (used whenever an informer kind isn't served from cache): it ignored `search`
// and `offset`, reported total = len(returned page), and capped every list at
// 500. The cache path was correct, so small clusters never noticed.

func svcObj(name, ns string) *unstructured.Unstructured {
	s := &corev1.Service{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP},
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(s)
	if err != nil {
		panic(err)
	}
	return &unstructured.Unstructured{Object: obj}
}

type listResp struct {
	Items    []struct{ Metadata struct{ Name, Namespace string } } `json:"items"`
	Metadata struct {
		Total int `json:"total"`
	} `json:"metadata"`
}

func getList(t *testing.T, query string) listResp {
	t.Helper()
	var objs []runtime.Object
	for i := 0; i < 15; i++ {
		objs = append(objs, svcObj(fmt.Sprintf("alpha-%02d", i), "ns-a"))
	}
	for i := 0; i < 10; i++ {
		objs = append(objs, svcObj(fmt.Sprintf("zeta-%02d", i), "ns-b"))
	}
	client := newCronJobsTestClient(t, objs...)
	router := newCronJobsTestHandler(t, client, "c1")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/c1/resources/services?"+query, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out listResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestListResourcesFallback_PageSizeAndRealTotal(t *testing.T) {
	out := getList(t, "limit=10&offset=0")
	if len(out.Items) != 10 {
		t.Fatalf("page size: got %d items, want 10", len(out.Items))
	}
	if out.Metadata.Total != 25 {
		t.Fatalf("total: got %d, want 25 (the full set, not the page)", out.Metadata.Total)
	}
}

func TestListResourcesFallback_OffsetAdvancesThePage(t *testing.T) {
	p1 := getList(t, "limit=10&offset=0")
	p2 := getList(t, "limit=10&offset=10")
	p3 := getList(t, "limit=10&offset=20")
	if len(p2.Items) != 10 || len(p3.Items) != 5 {
		t.Fatalf("page sizes: p2=%d p3=%d, want 10 and 5", len(p2.Items), len(p3.Items))
	}
	seen := map[string]bool{}
	for _, p := range []listResp{p1, p2, p3} {
		for _, it := range p.Items {
			k := it.Metadata.Namespace + "/" + it.Metadata.Name
			if seen[k] {
				t.Fatalf("%s appears on more than one page (offset ignored)", k)
			}
			seen[k] = true
		}
	}
	if len(seen) != 25 {
		t.Fatalf("pages cover %d distinct items, want 25", len(seen))
	}
}

func TestListResourcesFallback_SearchByName(t *testing.T) {
	out := getList(t, "limit=10&search=zeta")
	if out.Metadata.Total != 10 || len(out.Items) != 10 {
		t.Fatalf("search zeta: total=%d items=%d, want 10/10", out.Metadata.Total, len(out.Items))
	}
	for _, it := range out.Items {
		if it.Metadata.Name[:4] != "zeta" {
			t.Fatalf("search returned unrelated row %q", it.Metadata.Name)
		}
	}
	// case-insensitive, and matches namespace too (same contract as the cache path)
	if got := getList(t, "limit=50&search=ALPHA-0").Metadata.Total; got != 10 {
		t.Fatalf("case-insensitive search: total=%d, want 10", got)
	}
	if got := getList(t, "limit=50&search=ns-b").Metadata.Total; got != 10 {
		t.Fatalf("namespace search: total=%d, want 10", got)
	}
}

func TestListResourcesFallback_MultiNamespaceHasRealTotal(t *testing.T) {
	out := getList(t, "limit=10&namespaces=ns-a,ns-b")
	if out.Metadata.Total != 25 || len(out.Items) != 10 {
		t.Fatalf("multi-ns: total=%d items=%d, want 25/10", out.Metadata.Total, len(out.Items))
	}
	one := getList(t, "limit=50&namespaces=ns-b")
	if one.Metadata.Total != 10 {
		t.Fatalf("single ns via namespaces=: total=%d, want 10", one.Metadata.Total)
	}
}

// A real API server honors limit/continue and, when served from its watch
// cache, reports NO remainingItemCount. listAllPages must walk every page.
func TestListAllPages_WalksEveryPageBeyondTheServerCap(t *testing.T) {
	const n = 1496 // the user's pod count; old code returned only the first 500
	all := make([]unstructured.Unstructured, n)
	for i := range all {
		all[i] = *svcObj(fmt.Sprintf("p-%04d", i), "ns")
	}
	calls := 0
	pager := func(_ context.Context, _ string, o metav1.ListOptions) (*unstructured.UnstructuredList, error) {
		calls++
		start := 0
		if o.Continue != "" {
			start, _ = strconv.Atoi(o.Continue)
		}
		end := start + int(o.Limit)
		if end > n {
			end = n
		}
		l := &unstructured.UnstructuredList{Items: all[start:end]}
		if end < n {
			l.SetContinue(strconv.Itoa(end))
		}
		return l, nil
	}
	got, _, truncated, err := listAllPages(context.Background(), pager, "", metav1.ListOptions{Limit: 500}, 5000)
	if err != nil || truncated {
		t.Fatalf("err=%v truncated=%v", err, truncated)
	}
	if len(got) != n {
		t.Fatalf("got %d items, want %d", len(got), n)
	}
	if calls != 3 {
		t.Fatalf("calls=%d, want 3 pages of 500", calls)
	}
}

func TestListAllPages_FlagsTruncationAtTheSafetyCap(t *testing.T) {
	pager := func(_ context.Context, _ string, o metav1.ListOptions) (*unstructured.UnstructuredList, error) {
		items := make([]unstructured.Unstructured, o.Limit)
		for i := range items {
			items[i] = *svcObj(fmt.Sprintf("x-%d-%d", len(o.Continue), i), "ns")
		}
		l := &unstructured.UnstructuredList{Items: items}
		l.SetContinue(o.Continue + "x") // never ends
		return l, nil
	}
	got, _, truncated, err := listAllPages(context.Background(), pager, "", metav1.ListOptions{Limit: 500}, 1200)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated || len(got) != 1200 {
		t.Fatalf("truncated=%v len=%d, want true/1200", truncated, len(got))
	}
}
