package k8s

import "testing"

// REL-9: a panicking handler must not stop sibling handlers chained after it.
func TestAddHandler_PanicIsolatedFromSiblings(t *testing.T) {
	im := &InformerManager{handlers: map[string]ResourceEventHandler{}}
	called := false
	im.AddHandler("Pod", func(string, interface{}) { panic("boom") })
	im.AddHandler("Pod", func(string, interface{}) { called = true })
	im.handlers["Pod"]("ADDED", nil)
	if !called {
		t.Fatal("second handler must still run after the first panics")
	}
}
