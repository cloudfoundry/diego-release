package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
)

type client struct {
	http *http.Client
}

func newClient() *client {
	ca, err := os.ReadFile("/etc/ssl/certs/rep/ca.crt")
	if err != nil {
		log.Fatalf("Failed to read CA certificate: %v", err)
	}

	cert, err := tls.LoadX509KeyPair("/etc/ssl/certs/rep/tls.crt", "/etc/ssl/certs/rep/tls.key")
	if err != nil {
		log.Fatalf("Failed to load client certificate/key: %v", err)
	}

	pool := x509.NewCertPool()
	if ok := pool.AppendCertsFromPEM(ca); !ok {
		logger.Fatal("Failed to append CA certificate")
	}

	c := &http.Client{
		Timeout: 30 * time.Second, // Set a timeout for the HTTP request
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:      pool,
				Certificates: []tls.Certificate{cert},
			},
		},
	}

	return &client{
		http: c,
	}
}

var logger *log.Logger = log.Default()

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	config, err := rest.InClusterConfig()
	if err != nil {
		panic(err.Error())
	}

	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		panic(err.Error())
	}

	nodeName := os.Getenv("NODE_NAME")
	log.Printf("Started on node %q\n", nodeName)

	c := newClient()

	lw := cache.NewListWatchFromClient(
		clientset.CoreV1().RESTClient(),
		"nodes",
		metav1.NamespaceAll,
		fields.OneTermEqualSelector("metadata.name", nodeName),
	)

	nodeInformer := cache.NewSharedInformer(
		lw,
		&v1.Node{},
		time.Second*10,
	)
	if err := runWatcher(ctx, nodeInformer, c.evacuate); err != nil {
		logger.Fatal(err)
	}
}

func runWatcher(ctx context.Context, nodeInformer cache.SharedInformer, evacuate func(context.Context) error) error {
	// The informer delivers events to this handler sequentially.
	isEvacuating := false
	handleNode := func(obj any) {
		node, ok := obj.(*v1.Node)
		if !ok {
			return
		}
		if !node.Spec.Unschedulable {
			isEvacuating = false
			return
		}
		if isEvacuating || ctx.Err() != nil {
			return
		}
		logger.Printf("Node %q is unschedulable, requesting evacuation\n", node.Name)
		for ctx.Err() == nil {
			// The store keeps updating while this handler is blocked retrying.
			obj, exists, err := nodeInformer.GetStore().GetByKey(node.Name)
			if err != nil {
				logger.Printf("Failed to read node %q from informer store: %v\n", node.Name, err)
				return
			}
			if !exists {
				return
			}
			latestNode, ok := obj.(*v1.Node)
			if !ok || !latestNode.Spec.Unschedulable {
				return
			}
			if err := evacuate(ctx); err != nil {
				logger.Printf("Evacuation request failed: %v\n", err)
			} else {
				isEvacuating = true
				logger.Print("Evacuation accepted; continuing to watch the node")
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
	_, err := nodeInformer.AddEventHandlerWithResyncPeriod(cache.ResourceEventHandlerFuncs{
		AddFunc: handleNode,
		UpdateFunc: func(oldObj, newObj any) {
			handleNode(newObj)
		},
	}, 10*time.Second)
	if err != nil {
		return fmt.Errorf("register node watcher: %w", err)
	}

	nodeInformer.RunWithContext(ctx)
	return nil
}

func (c *client) evacuate(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://localhost:1800/evacuate", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusAccepted {
		return fmt.Errorf("evacuation returned %s, expected %d", resp.Status, http.StatusAccepted)
	}
	return nil
}
