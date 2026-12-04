package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"
)

func TestWatcherEvacuatesOncePerCordon(t *testing.T) {
	for _, initiallyCordoned := range []bool{false, true} {
		t.Run(fmt.Sprintf("initially-cordoned=%t", initiallyCordoned), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				evacuate := func(context.Context) error { calls.Add(1); return nil }
				node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cell-node", ResourceVersion: "1"}}
				node.Spec.Unschedulable = initiallyCordoned
				events, _, stop := startWatcher(t, node, evacuate)
				want := int32(0)
				if initiallyCordoned {
					want = 1
				}
				time.Sleep(20 * time.Second) // Include informer resyncs after the initial Add.
				synctest.Wait()
				if calls.Load() != want {
					t.Fatalf("evacuation calls after startup and resync = %d, want %d", calls.Load(), want)
				}

				update := func(version string, cordoned bool) {
					node = node.DeepCopy()
					node.ResourceVersion = version
					node.Spec.Unschedulable = cordoned
					events.Modify(node)
					synctest.Wait()
				}
				update("2", false)
				update("3", true)
				want++
				if calls.Load() != want {
					t.Fatalf("evacuation calls after cordon = %d, want %d", calls.Load(), want)
				}
				node = node.DeepCopy()
				node.Labels = map[string]string{"unrelated": "label"}
				update("4", true)
				time.Sleep(time.Minute)
				synctest.Wait()
				if calls.Load() != want {
					t.Fatalf("unchanged cordon repeated evacuation: %d calls", calls.Load())
				}

				// Uncordoning allows a new evacuation request on the next cordon.
				update("5", false)
				update("6", true)
				want++
				if calls.Load() != want {
					t.Fatalf("evacuation calls after second cordon = %d, want %d", calls.Load(), want)
				}

				// Restart the watcher while the same node remains cordoned.
				stop()
				events, _, _ = startWatcher(t, node, evacuate)
				time.Sleep(20 * time.Second)
				synctest.Wait()
				want++
				if calls.Load() != want {
					t.Fatalf("evacuation calls after restart = %d, want %d", calls.Load(), want)
				}
				update("7", false)
				update("8", true)
				want++
				if calls.Load() != want {
					t.Fatalf("evacuation calls after new cordon following restart = %d, want %d", calls.Load(), want)
				}
			})
		})
	}
}

func TestWatcherResyncEvacuatesWithoutUpdateEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cell-node", ResourceVersion: "1"}}
		_, informer, _ := startWatcher(t, node, func(context.Context) error {
			calls.Add(1)
			return nil
		})
		cordoned := node.DeepCopy()
		cordoned.ResourceVersion = "2"
		cordoned.Spec.Unschedulable = true
		// Populate the cache without notifying the handler, simulating a missed update.
		if err := informer.GetStore().Update(cordoned); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if calls.Load() != 0 {
			t.Fatalf("evacuation calls before resync = %d, want 0", calls.Load())
		}
		time.Sleep(15 * time.Second)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("evacuation calls after resync = %d, want 1", calls.Load())
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("resync repeated evacuation: %d calls", calls.Load())
		}
	})
}

func TestWatcherRetriesUntilSuccessOrCancellation(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", cancel), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cell-node", ResourceVersion: "1"}}
				node.Spec.Unschedulable = true
				_, _, stop := startWatcher(t, node, func(context.Context) error {
					if calls.Add(1) < 3 || cancel {
						return errors.New("rep unavailable")
					}
					return nil
				})
				if calls.Load() != 1 {
					t.Fatalf("initial evacuation calls = %d, want 1", calls.Load())
				}
				time.Sleep(1500 * time.Millisecond)
				synctest.Wait()
				if calls.Load() != 2 {
					t.Fatalf("evacuation calls after retry = %d, want 2", calls.Load())
				}
				want := int32(3)
				if cancel {
					stop()
					want = 2
				}
				time.Sleep(time.Minute)
				synctest.Wait()
				if calls.Load() != want {
					t.Fatalf("evacuation calls = %d, want %d", calls.Load(), want)
				}
			})
		})
	}
}

func TestWatcherStopsRetryingAfterUncordon(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cell-node", ResourceVersion: "1"}}
		node.Spec.Unschedulable = true
		events, informer, _ := startWatcher(t, node, func(context.Context) error {
			if calls.Add(1) == 1 {
				return errors.New("rep unavailable")
			}
			return nil
		})
		uncordoned := node.DeepCopy()
		uncordoned.ResourceVersion = "2"
		uncordoned.Spec.Unschedulable = false
		events.Modify(uncordoned)
		synctest.Wait()
		obj, exists, err := informer.GetStore().GetByKey(node.Name)
		if err != nil || !exists || obj.(*v1.Node).Spec.Unschedulable {
			t.Fatal("uncordon did not reach the store while evacuation was retrying")
		}
		time.Sleep(1500 * time.Millisecond)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("evacuation calls after uncordon = %d, want 1", calls.Load())
		}

		cordoned := uncordoned.DeepCopy()
		cordoned.ResourceVersion = "3"
		cordoned.Spec.Unschedulable = true
		events.Modify(cordoned)
		synctest.Wait()
		if calls.Load() != 2 {
			t.Fatalf("evacuation calls after next cordon = %d, want 2", calls.Load())
		}
	})
}

func TestWatcherShutdownCancelsInFlightEvacuation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		requests := make(chan context.Context, 1)
		node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cell-node", ResourceVersion: "1"}}
		events, _, stop := startWatcher(t, node, func(ctx context.Context) error {
			requests <- ctx
			<-ctx.Done()
			return ctx.Err()
		})
		cordoned := node.DeepCopy()
		cordoned.ResourceVersion = "2"
		cordoned.Spec.Unschedulable = true
		events.Modify(cordoned)
		synctest.Wait()
		if len(requests) != 1 {
			t.Fatalf("requests = %d, want 1", len(requests))
		}
		stop()
		if ctx := <-requests; ctx.Err() != context.Canceled {
			t.Fatal("shutdown did not cancel the request")
		}
	})
}

func TestEvacuateRequiresAcceptedAndClosesResponse(t *testing.T) {
	for _, status := range []int{http.StatusAccepted, http.StatusOK, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			body := &trackedBody{Reader: strings.NewReader("no ping path needed")}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := &client{http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodPost || req.URL.String() != "https://localhost:1800/evacuate" {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				}
				if req.Context() != ctx {
					t.Error("request context was not propagated")
				}
				return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: body}, nil
			})}}
			err := c.evacuate(ctx)
			if (err == nil) != (status == http.StatusAccepted) {
				t.Errorf("evacuate returned %v for status %d", err, status)
			}
			if !body.closed {
				t.Error("response body was not closed")
			}
		})
	}
}

func TestEvacuateReturnsTransportError(t *testing.T) {
	transportErr := errors.New("connection refused")
	c := &client{http: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, transportErr
	})}}
	if err := c.evacuate(context.Background()); !errors.Is(err, transportErr) {
		t.Fatalf("got %v, want transport error", err)
	}
}

func TestEvacuateCancelsHTTPRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := &client{http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		})}}
		done := make(chan error, 1)
		go func() { done <- c.evacuate(ctx) }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context cancellation", err)
		}
	})
}

func startWatcher(t *testing.T, node *v1.Node, evacuate func(context.Context) error) (*watch.RaceFreeFakeWatcher, cache.SharedInformer, func()) {
	t.Helper()
	events := watch.NewRaceFreeFake()
	initialNode := node.DeepCopy()
	lw := &listWatch{ListWatch: &cache.ListWatch{
		ListWithContextFunc: func(context.Context, metav1.ListOptions) (runtime.Object, error) {
			return &v1.NodeList{ListMeta: metav1.ListMeta{ResourceVersion: initialNode.ResourceVersion}, Items: []v1.Node{*initialNode}}, nil
		},
		WatchFuncWithContext: func(context.Context, metav1.ListOptions) (watch.Interface, error) {
			return events, nil
		},
	}}
	informer := cache.NewSharedInformer(lw, &v1.Node{}, 10*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := runWatcher(ctx, informer, evacuate); err != nil {
			t.Errorf("watcher exited with error: %v", err)
		}
	}()
	stop := func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	synctest.Wait()
	if !informer.HasSynced() {
		t.Fatal("informer did not sync")
	}
	return events, informer, stop
}

type listWatch struct{ *cache.ListWatch }

func (*listWatch) IsWatchListSemanticsUnSupported() bool { return true }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type trackedBody struct {
	io.Reader
	closed bool
}

func (b *trackedBody) Close() error { b.closed = true; return nil }
