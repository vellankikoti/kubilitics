package jsonx

import (
	"encoding/json"
	"testing"
	"time"
)

type inner struct {
	Tags []string          `json:"tags"`
	Meta map[string]string `json:"meta"`
}

type resp struct {
	Pods    []string         `json:"pods"`
	Nested  inner            `json:"nested"`
	Ptr     *inner           `json:"ptr"`
	NilPtr  *inner           `json:"nilPtr"`
	List    []inner          `json:"list"`
	Any     interface{}      `json:"any"`
	ByKey   map[string][]int `json:"byKey"`
	Omit    []string         `json:"omit,omitempty"`
	Raw     []byte           `json:"raw"`
	When    time.Time        `json:"when"`
	skipped []string         //nolint:unused
	Ignore  []string         `json:"-"`
}

func marshal(t *testing.T, v interface{}) string {
	t.Helper()
	b, err := json.Marshal(Normalize(v))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNormalize_NilCollectionsBecomeEmpty(t *testing.T) {
	r := resp{
		Ptr:   &inner{},
		List:  []inner{{}},
		Any:   []string(nil),
		ByKey: map[string][]int{"a": nil},
	}
	got := marshal(t, r)
	want := `{"pods":[],"nested":{"tags":[],"meta":{}},"ptr":{"tags":[],"meta":{}},"nilPtr":null,"list":[{"tags":[],"meta":{}}],"any":[],"byKey":{"a":[]},"raw":null,"when":"0001-01-01T00:00:00Z"}`
	if got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
}

func TestNormalize_TopLevelNilSliceAndMap(t *testing.T) {
	if g := marshal(t, []string(nil)); g != "[]" {
		t.Fatalf("got %s", g)
	}
	if g := marshal(t, map[string]string(nil)); g != "{}" {
		t.Fatalf("got %s", g)
	}
	if g := marshal(t, map[string]interface{}{"items": []int(nil), "n": 1}); g != `{"items":[],"n":1}` {
		t.Fatalf("got %s", g)
	}
}

func TestNormalize_DoesNotMutateInput(t *testing.T) {
	r := &resp{}
	_ = Normalize(r)
	if r.Pods != nil || r.Nested.Tags != nil {
		t.Fatal("input must not be mutated (shared/cached values)")
	}
}

func TestNormalize_UnchangedReturnsSameValue(t *testing.T) {
	s := []string{"a"}
	out := Normalize(s).([]string)
	if &out[0] != &s[0] {
		t.Fatal("unchanged input should be returned as is")
	}
}
