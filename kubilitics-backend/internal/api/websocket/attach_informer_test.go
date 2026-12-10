package websocket

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kubilitics/kubilitics-backend/internal/k8s"
)

// Production wiring: nothing ever called SetupInformerHandlers, so the hub had
// no event source and the UI never got live pod updates (a pod stayed
// "ContainerCreating" until the 5-minute poll). AttachInformerManager is the
// production entry point: it must (a) broadcast under the real cluster ID,
// (b) NOT overwrite handlers already registered on the manager (the overview
// cache registers its own on the same kinds).
func TestAttachInformerManager_BroadcastsScopedAndPreservesExistingHandlers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := NewHub(ctx)
	go hub.Run()
	defer hub.Stop()

	clientset := fake.NewSimpleClientset()
	im := k8s.NewInformerManager(k8s.NewClientForTest(clientset))

	var existingCalls int32
	im.RegisterHandler("Pod", func(string, interface{}) { atomic.AddInt32(&existingCalls, 1) })

	hub.AttachInformerManager("cluster-a", im)

	if err := im.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer im.Stop()

	a := newScopedClient("a", "cluster-a")
	b := newScopedClient("b", "cluster-b")
	hub.register <- a
	hub.register <- b
	time.Sleep(10 * time.Millisecond)

	if _, err := clientset.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default"},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	drainOrTimeout(t, a.send, true, "cluster-a subscriber must receive cluster-a pod event")
	drainOrTimeout(t, b.send, false, "cluster-b subscriber must not receive cluster-a event")

	if atomic.LoadInt32(&existingCalls) == 0 {
		t.Fatal("pre-registered Pod handler was overwritten by AttachInformerManager")
	}
}
