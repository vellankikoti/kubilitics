package service

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/k8s"
)

const (
	healthMonitorInterval = 15 * time.Second
	healthProbeTimeout    = 10 * time.Second
	healthProbeWorkers    = 8
)

// StartHealthMonitor makes cluster reachability an authoritative, independent
// signal instead of a side effect of whichever user request happened to run
// last. Before this, "Cluster unreachable" appeared when any request failed
// and only cleared when some later request happened to succeed — so the
// dashboard flapped at random and could stay red on a healthy cluster that
// nobody was querying. Every connected cluster is probed on a fixed cadence
// with its own bounded context (never a request context), which also gives an
// open circuit breaker its half-open probe so recovery needs no user action.
//
// Blocks until ctx is cancelled; run it in a goroutine.
func (s *clusterService) StartHealthMonitor(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("health monitor: recovered from panic: %v", r)
		}
	}()
	t := time.NewTicker(healthMonitorInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.probeAllClusters(ctx)
		}
	}
}

// probeAllClusters probes every live client once, bounded concurrency.
func (s *clusterService) probeAllClusters(ctx context.Context) {
	s.mu.RLock()
	clients := make([]*k8s.Client, 0, len(s.clients))
	for _, c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.RUnlock()

	sem := make(chan struct{}, healthProbeWorkers)
	var wg sync.WaitGroup
	for _, c := range clients {
		wg.Add(1)
		sem <- struct{}{}
		go func(c *k8s.Client) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() { _ = recover() }()
			pctx, cancel := context.WithTimeout(ctx, healthProbeTimeout)
			defer cancel()
			_ = c.TestConnection(pctx) // outcome is recorded by updateHealth
		}(c)
	}
	wg.Wait()
}
