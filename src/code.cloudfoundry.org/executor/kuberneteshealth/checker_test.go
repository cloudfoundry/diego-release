package kuberneteshealth_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"testing/synctest"
	"time"

	fakeexecutor "code.cloudfoundry.org/executor/fakes"
	"code.cloudfoundry.org/executor/kuberneteshealth"
	"code.cloudfoundry.org/lager/v3/lagertest"
	. "github.com/onsi/gomega"
	"github.com/tedsuo/ifrit"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache"
)

func TestInitialNodeState(t *testing.T) {
	for _, unschedulable := range []bool{false, true} {
		t.Run(map[bool]string{false: "schedulable", true: "cordoned"}[unschedulable], func(t *testing.T) {
			g := NewWithT(t)
			informer := &fakeInformer{}
			client, _ := startChecker(t, informer)
			g.Expect(informer.resyncPeriod).To(Equal(kuberneteshealth.ResyncPeriod))
			g.Expect(client.SetHealthyCallCount()).To(Equal(1))
			_, healthy := client.SetHealthyArgsForCall(0)
			g.Expect(healthy).To(BeFalse(), "unknown node state must block auctions")

			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cell-node"}}
			node.Spec.Unschedulable = unschedulable
			informer.handler.OnAdd(node, true)
			g.Expect(client.SetHealthyCallCount()).To(Equal(2))
			_, healthy = client.SetHealthyArgsForCall(1)
			g.Expect(healthy).To(Equal(!unschedulable))
		})
	}
}

func TestCordonAndUncordon(t *testing.T) {
	g := NewWithT(t)
	informer := &fakeInformer{}
	client, _ := startChecker(t, informer)
	schedulable := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cell-node"}}
	cordoned := schedulable.DeepCopy()
	cordoned.Spec.Unschedulable = true
	informer.handler.OnAdd(schedulable, true)

	informer.handler.OnUpdate(schedulable, cordoned)
	g.Expect(client.SetHealthyCallCount()).To(Equal(3))
	_, healthy := client.SetHealthyArgsForCall(2)
	g.Expect(healthy).To(BeFalse())

	informer.handler.OnUpdate(cordoned, schedulable)
	g.Expect(client.SetHealthyCallCount()).To(Equal(4))
	_, healthy = client.SetHealthyArgsForCall(3)
	g.Expect(healthy).To(BeTrue())
}

func TestInvalidAndDeleteEventsDoNotChangeHealth(t *testing.T) {
	g := NewWithT(t)
	informer := &fakeInformer{}
	client, _ := startChecker(t, informer)
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cell-node"}}
	informer.handler.OnAdd(node, true)

	informer.handler.OnAdd("invalid", false)
	informer.handler.OnUpdate(node, "invalid")
	informer.handler.OnDelete(node)
	g.Expect(client.SetHealthyCallCount()).To(Equal(2))
}

func TestResyncReconcilesCachedNodeState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := NewWithT(t)
		node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cell-node", ResourceVersion: "1"}}
		events := watch.NewRaceFreeFake()
		lw := &listWatch{ListWatch: &toolscache.ListWatch{
			ListWithContextFunc: func(context.Context, metav1.ListOptions) (runtime.Object, error) {
				return &corev1.NodeList{ListMeta: metav1.ListMeta{ResourceVersion: "1"}, Items: []corev1.Node{*node}}, nil
			},
			WatchFuncWithContext: func(context.Context, metav1.ListOptions) (watch.Interface, error) {
				return events, nil
			},
		}}
		// The shared informer must support short resyncs before it starts.
		informer := toolscache.NewSharedIndexInformer(lw, &corev1.Node{}, kuberneteshealth.ResyncPeriod, toolscache.Indexers{})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			informer.RunWithContext(ctx)
		}()
		t.Cleanup(func() {
			cancel()
			g.Eventually(done).Should(BeClosed())
		})
		synctest.Wait()
		g.Expect(informer.HasSynced()).To(BeTrue())
		client := &fakeexecutor.FakeClient{}
		checker := kuberneteshealth.NewChecker(informer)
		process := ifrit.Background(checker.Runner(lagertest.NewTestLogger("test"), client))
		t.Cleanup(func() {
			process.Signal(os.Interrupt)
			g.Eventually(process.Wait()).Should(Receive(BeNil()))
		})
		synctest.Wait()
		g.Expect(process.Ready()).To(BeClosed())
		g.Expect(client.SetHealthyCallCount()).To(Equal(2))

		for i, unschedulable := range []bool{true, false} {
			node = node.DeepCopy()
			node.Spec.Unschedulable = unschedulable
			// Update only the store to simulate an event missed by the handler.
			g.Expect(informer.GetStore().Update(node)).To(Succeed())
			synctest.Wait()
			g.Expect(client.SetHealthyCallCount()).To(Equal(2 + i))
			time.Sleep(kuberneteshealth.ResyncPeriod + time.Second)
			synctest.Wait()
			g.Expect(client.SetHealthyCallCount()).To(Equal(3 + i))
			_, healthy := client.SetHealthyArgsForCall(2 + i)
			g.Expect(healthy).To(Equal(!unschedulable))
		}
	})
}

func TestRegistrationFailure(t *testing.T) {
	g := NewWithT(t)
	registrationErr := errors.New("informer stopped")
	informer := &fakeInformer{addErr: registrationErr}
	client := &fakeexecutor.FakeClient{}
	checker := kuberneteshealth.NewChecker(informer)
	process := ifrit.Background(checker.Runner(lagertest.NewTestLogger("test"), client))
	g.Eventually(process.Wait()).Should(Receive(MatchError(ContainSubstring(registrationErr.Error()))))
	g.Expect(process.Ready()).NotTo(BeClosed())
	_, healthy := client.SetHealthyArgsForCall(0)
	g.Expect(healthy).To(BeFalse())
}

func TestShutdownRemovesHandler(t *testing.T) {
	g := NewWithT(t)
	registration := &fakeRegistration{}
	informer := &fakeInformer{registration: registration}
	_, process := startChecker(t, informer)
	process.Signal(os.Interrupt)
	g.Eventually(process.Wait()).Should(Receive(BeNil()))
	g.Expect(informer.removed).To(BeIdenticalTo(registration))
}

// The garden client may have synced the node informer before the health runner starts.
// Check that registering on a running informer still delivers the initial node state.
func TestAlreadyRunningInformer(t *testing.T) {
	g := NewWithT(t)
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cell-node", ResourceVersion: "1"}}
	node.Spec.Unschedulable = true
	events := watch.NewRaceFreeFake()
	lw := &listWatch{ListWatch: &toolscache.ListWatch{
		ListWithContextFunc: func(context.Context, metav1.ListOptions) (runtime.Object, error) {
			return &corev1.NodeList{ListMeta: metav1.ListMeta{ResourceVersion: "1"}, Items: []corev1.Node{*node}}, nil
		},
		WatchFuncWithContext: func(context.Context, metav1.ListOptions) (watch.Interface, error) {
			return events, nil
		},
	}}
	informer := toolscache.NewSharedIndexInformer(lw, &corev1.Node{}, 0, toolscache.Indexers{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		informer.RunWithContext(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		g.Eventually(done).Should(BeClosed())
	})
	g.Eventually(informer.HasSynced).Should(BeTrue())

	client, process := startChecker(t, informer)
	g.Eventually(client.SetHealthyCallCount).Should(Equal(2))
	_, healthy := client.SetHealthyArgsForCall(1)
	g.Expect(healthy).To(BeFalse())

	uncordoned := node.DeepCopy()
	uncordoned.ResourceVersion = "2"
	uncordoned.Spec.Unschedulable = false
	events.Modify(uncordoned)
	g.Eventually(client.SetHealthyCallCount).Should(Equal(3))
	_, healthy = client.SetHealthyArgsForCall(2)
	g.Expect(healthy).To(BeTrue())

	process.Signal(os.Interrupt)
	g.Eventually(process.Wait()).Should(Receive(BeNil()))
	g.Expect(informer.IsStopped()).To(BeFalse())
	cordoned := uncordoned.DeepCopy()
	cordoned.ResourceVersion = "3"
	cordoned.Spec.Unschedulable = true
	events.Modify(cordoned)
	g.Eventually(func() string {
		obj, _, _ := informer.GetStore().GetByKey(node.Name)
		return obj.(*corev1.Node).ResourceVersion
	}).Should(Equal("3"))
	g.Expect(client.SetHealthyCallCount()).To(Equal(3))
}

func startChecker(t *testing.T, informer cache.Informer) (*fakeexecutor.FakeClient, ifrit.Process) {
	t.Helper()
	g := NewWithT(t)
	client := &fakeexecutor.FakeClient{}
	checker := kuberneteshealth.NewChecker(informer)
	process := ifrit.Background(checker.Runner(lagertest.NewTestLogger("test"), client))
	t.Cleanup(func() {
		process.Signal(os.Interrupt)
		g.Eventually(process.Wait(), 5*time.Second).Should(Receive(BeNil()))
	})
	g.Eventually(process.Ready()).Should(BeClosed())
	return client, process
}

type fakeInformer struct {
	cache.Informer
	handler      toolscache.ResourceEventHandler
	registration toolscache.ResourceEventHandlerRegistration
	removed      toolscache.ResourceEventHandlerRegistration
	addErr       error
	resyncPeriod time.Duration
}

func (f *fakeInformer) AddEventHandlerWithResyncPeriod(handler toolscache.ResourceEventHandler, resyncPeriod time.Duration) (toolscache.ResourceEventHandlerRegistration, error) {
	f.handler = handler
	f.resyncPeriod = resyncPeriod
	return f.registration, f.addErr
}

func (f *fakeInformer) RemoveEventHandler(registration toolscache.ResourceEventHandlerRegistration) error {
	f.removed = registration
	return nil
}

type fakeRegistration struct {
	toolscache.ResourceEventHandlerRegistration
}

type listWatch struct {
	*toolscache.ListWatch
}

func (*listWatch) IsWatchListSemanticsUnSupported() bool { return true }
