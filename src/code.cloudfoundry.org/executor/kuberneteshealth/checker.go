// Package kuberneteshealth reports node schedulability through executor health.
package kuberneteshealth

import (
	"fmt"
	"os"

	"code.cloudfoundry.org/executor"
	"code.cloudfoundry.org/lager/v3"
	"github.com/tedsuo/ifrit"
	corev1 "k8s.io/api/core/v1"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache"
)

type Checker struct {
	nodeName string
	informer cache.Informer
}

// NewChecker uses the node informer owned by the Kubernetes garden client's cache.
func NewChecker(nodeName string, informer cache.Informer) *Checker {
	return &Checker{nodeName: nodeName, informer: informer}
}

// Runner binds the checker to the executor after the executor has been initialized.
// A cordoned node remains unhealthy until it is uncordoned, without exiting the runner.
func (c *Checker) Runner(logger lager.Logger, executorClient executor.Client) ifrit.Runner {
	return ifrit.RunFunc(func(signals <-chan os.Signal, ready chan<- struct{}) error {
		logger := logger.Session("kubernetes-healthcheck")
		setHealthy := func(healthy bool) {
			logger.Info("set-state", lager.Data{"node": c.nodeName, "healthy": healthy})
			executorClient.SetHealthy(logger, healthy)
		}

		// The initial Add event also covers a rep starting on an already cordoned node.
		setHealthy(false)
		registration, err := c.informer.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
			AddFunc: func(obj any) {
				node, ok := obj.(*corev1.Node)
				if ok && node.Name == c.nodeName {
					setHealthy(!node.Spec.Unschedulable)
				}
			},
			UpdateFunc: func(oldObj, newObj any) {
				oldNode, oldOK := oldObj.(*corev1.Node)
				node, ok := newObj.(*corev1.Node)
				if oldOK && ok && node.Name == c.nodeName && oldNode.Spec.Unschedulable != node.Spec.Unschedulable {
					setHealthy(!node.Spec.Unschedulable)
				}
			},
			DeleteFunc: func(obj any) {
				if tombstone, ok := obj.(toolscache.DeletedFinalStateUnknown); ok {
					obj = tombstone.Obj
				}
				node, ok := obj.(*corev1.Node)
				if ok && node.Name == c.nodeName {
					setHealthy(false)
				}
			},
		})
		if err != nil {
			return fmt.Errorf("register node health handler: %w", err)
		}

		close(ready)
		<-signals
		// Only remove our handler; the garden client still uses the shared informer.
		return c.informer.RemoveEventHandler(registration)
	})
}
