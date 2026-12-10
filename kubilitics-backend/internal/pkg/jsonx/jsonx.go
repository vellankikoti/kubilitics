// Package jsonx makes API responses safe for JavaScript consumers.
//
// Go marshals a nil slice as `null` and a nil map as `null`. Frontend code
// then calls `.map`, `.slice` or `.length` on the value and crashes with
// "null is not an object (evaluating 't.slice')" — the failure class behind
// the Secrets page error. Normalize rewrites nil slices to `[]` and nil maps
// to `{}` in API response values so the contract is "collections are never
// null". Nil pointers, nil interfaces and []byte are left alone: those are
// legitimate "absent" values.
//
// It is copy-on-write: the input is never mutated, because response values
// are sometimes shared (cached graphs, informer objects) and concurrent
// readers must not race with a normalising writer.
package jsonx

import (
	"encoding/json"
	"reflect"
	"strings"
)

var (
	marshalerType     = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	textMarshalerType = reflect.TypeOf((*interface{ MarshalText() ([]byte, error) })(nil)).Elem()
)

// Normalize returns v with every nil slice replaced by an empty slice and
// every nil map replaced by an empty map, at any depth. v itself is not
// modified; unchanged subtrees are shared, so the common case (nothing nil)
// allocates nothing beyond reflection bookkeeping.
func Normalize(v interface{}) interface{} {
	if v == nil {
		return nil
	}
	out, changed := norm(reflect.ValueOf(v), 0)
	if !changed {
		return v
	}
	return out.Interface()
}

const maxDepth = 64

func skipType(t reflect.Type) bool {
	if t.Implements(marshalerType) || reflect.PointerTo(t).Implements(marshalerType) ||
		t.Implements(textMarshalerType) || reflect.PointerTo(t).Implements(textMarshalerType) {
		return true // type controls its own encoding (time.Time, custom types)
	}
	// Kubernetes API types already use omitempty for collections and are
	// large and shared via informer caches; leave them untouched.
	return strings.HasPrefix(t.PkgPath(), "k8s.io/")
}

func norm(v reflect.Value, depth int) (reflect.Value, bool) {
	if !v.IsValid() || depth > maxDepth {
		return v, false
	}
	t := v.Type()
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return v, false
		}
		inner, ch := norm(v.Elem(), depth+1)
		if !ch {
			return v, false
		}
		out := reflect.New(t).Elem()
		out.Set(inner)
		return out, true

	case reflect.Pointer:
		if v.IsNil() || skipType(t.Elem()) {
			return v, false
		}
		inner, ch := norm(v.Elem(), depth+1)
		if !ch {
			return v, false
		}
		p := reflect.New(t.Elem())
		p.Elem().Set(inner)
		return p, true

	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 || skipType(t) {
			return v, false // []byte encodes as base64 string/null by design
		}
		if v.IsNil() {
			return reflect.MakeSlice(t, 0, 0), true
		}
		var out reflect.Value
		for i := 0; i < v.Len(); i++ {
			el, ch := norm(v.Index(i), depth+1)
			if !ch {
				continue
			}
			if !out.IsValid() {
				out = reflect.MakeSlice(t, v.Len(), v.Len())
				reflect.Copy(out, v)
			}
			out.Index(i).Set(el)
		}
		if out.IsValid() {
			return out, true
		}
		return v, false

	case reflect.Array:
		if skipType(t) {
			return v, false
		}
		var out reflect.Value
		for i := 0; i < v.Len(); i++ {
			el, ch := norm(v.Index(i), depth+1)
			if !ch {
				continue
			}
			if !out.IsValid() {
				out = reflect.New(t).Elem()
				out.Set(v)
			}
			out.Index(i).Set(el)
		}
		if out.IsValid() {
			return out, true
		}
		return v, false

	case reflect.Map:
		if skipType(t) {
			return v, false
		}
		if v.IsNil() {
			return reflect.MakeMap(t), true
		}
		var out reflect.Value
		iter := v.MapRange()
		for iter.Next() {
			el, ch := norm(iter.Value(), depth+1)
			if !ch {
				continue
			}
			if !out.IsValid() {
				out = reflect.MakeMapWithSize(t, v.Len())
				for it2 := v.MapRange(); it2.Next(); {
					out.SetMapIndex(it2.Key(), it2.Value())
				}
			}
			out.SetMapIndex(iter.Key(), el)
		}
		if out.IsValid() {
			return out, true
		}
		return v, false

	case reflect.Struct:
		if skipType(t) {
			return v, false
		}
		var out reflect.Value
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.PkgPath != "" { // unexported: encoding/json ignores it
				continue
			}
			if tag := f.Tag.Get("json"); tag == "-" {
				continue
			}
			fv, ch := norm(v.Field(i), depth+1)
			if !ch {
				continue
			}
			// A field tagged omitempty is dropped by encoding/json when
			// empty; don't turn "absent" into "present but empty".
			if strings.Contains(f.Tag.Get("json"), "omitempty") && isEmptyColl(fv) {
				continue
			}
			if !out.IsValid() {
				out = reflect.New(t).Elem()
				out.Set(v)
			}
			out.Field(i).Set(fv)
		}
		if out.IsValid() {
			return out, true
		}
		return v, false
	}
	return v, false
}

func isEmptyColl(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Slice, reflect.Map:
		return v.Len() == 0
	}
	return false
}
