// Package kuberneteshealth reports node schedulability through executor health.
package kuberneteshealth

import (
	"fmt"
	"os"
	"time"

	"code.cloudfoundry.org/executor"
	"code.cloudfoundry.org/lager/v3"
	"github.com/tedsuo/ifrit"
	corev1 "k8s.io/api/core/v1"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache"
)

// ResyncPeriod is also configured on the shared Node informer before it starts.
const ResyncPeriod = 30 * time.Second

type Checker struct {
	informer cache.Informer
}

// NewChecker uses the node informer owned by the Kubernetes garden client's cache.
// The informer must be filtered to the target node.
func NewChecker(informer cache.Informer) *Checker {
	return &Checker{informer: informer}
}

// Runner binds the checker to the executor after the executor has been initialized.
// A cordoned node remains unhealthy until it is uncordoned, without exiting the runner.
func (c *Checker) Runner(logger lager.Logger, executorClient executor.Client) ifrit.Runner {
	return ifrit.RunFunc(func(signals <-chan os.Signal, ready chan<- struct{}) error {
		logger := logger.Session("kubernetes-healthcheck")
		setHealthy := func(healthy bool) {
			logger.Info("set-state", lager.Data{"healthy": healthy})
			executorClient.SetHealthy(logger, healthy)
		}

		// The initial Add event also covers a rep starting on an already cordoned node.
		setHealthy(false)
		registration, err := c.informer.AddEventHandlerWithResyncPeriod(toolscache.ResourceEventHandlerFuncs{
			AddFunc: func(obj any) {
				node, ok := obj.(*corev1.Node)
				if ok {
					setHealthy(!node.Spec.Unschedulable)
				}
			},
			UpdateFunc: func(oldObj, newObj any) {
				node, ok := newObj.(*corev1.Node)
				// Resync replays the cached node with identical old and new objects.
				if ok {
					setHealthy(!node.Spec.Unschedulable)
				}
			},
		}, ResyncPeriod)
		if err != nil {
			return fmt.Errorf("register node health handler: %w", err)
		}

		close(ready)
		<-signals
		// Only remove our handler; the garden client still uses the shared informer.
		return c.informer.RemoveEventHandler(registration)
	})
}
