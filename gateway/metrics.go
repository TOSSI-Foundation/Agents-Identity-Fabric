// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Prometheus metrics for the trust gateway. Served on a SEPARATE plain-HTTP
// listener (metricsAddr, default :9091) — the main listener (:9090) requires
// a client X.509 cert via RequireAndVerifyClientCert, and Prometheus has no
// Fabric-issued identity. Metrics are operational telemetry, not a checked
// request path, so they don't go through the 5-check pipeline either.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const namespace = "aif_gateway"

// latencyBuckets spans 100µs to ~13s in roughly 2x steps.
//
// prometheus.DefBuckets starts at 5ms, which is unusable for per-check
// attribution here: local crypto verification runs in the hundreds of
// MICROseconds (SEB measures Ed25519 verify + parse + match at 0.25 ms), so
// under DefBuckets the mTLS, DPoP and OPA checks all land in the single
// [0, 5ms] bucket and their p50/p95/p99 collapse to the same interpolated
// number. The published comparison needs sub-millisecond resolution at the
// bottom and seconds at the top, because the same histogram must also capture a
// slow Keycloak introspection or a lagging peer.
var latencyBuckets = []float64{
	0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05,
	0.1, 0.25, 0.5, 1, 2.5, 5, 10,
}

var (
	// checkDuration times each of the 5 checks independently, so a slow
	// dependency (e.g. Keycloak introspection, a lagging Fabric peer) shows up
	// against the specific check, not just as a vague "the gateway is slow."
	//
	// The trust_anchor label makes every sample attributable to the backend that
	// produced it, so a sweep across backends can be compared from one scrape
	// rather than relying on when a run happened.
	checkDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: namespace,
		Name:      "check_duration_seconds",
		Help:      "Duration of each pipeline check, in seconds.",
		Buckets:   latencyBuckets,
	}, []string{"check", "trust_anchor"})

	// pipelineDuration times the full request from check 1 to the final
	// allow/deny decision (does not include the downstream proxy hop).
	pipelineDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: namespace,
		Name:      "pipeline_duration_seconds",
		Help:      "Total 5-check pipeline duration, in seconds, by outcome.",
		Buckets:   latencyBuckets,
	}, []string{"outcome", "trust_anchor"})

	// anchorQueries separates cache hits from live backend queries. Without this
	// the cache-TTL sweep cannot attribute a latency change: a lower p50 might
	// mean a faster backend or simply a higher hit rate, and the two are not
	// distinguishable from the duration histogram alone.
	anchorQueries = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "anchor_queries_total",
		Help:      "Trust-anchor lookups by backend and cache result.",
	}, []string{"trust_anchor", "result"}) // result: hit | miss

	// requestsTotal is the outcome counter. denied_check is empty on allow.
	requestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "requests_total",
		Help:      "Total requests processed by the pipeline, by outcome and (if denied) which check denied it.",
	}, []string{"outcome", "denied_check"}) // outcome: allow|deny
)

// activeTrustAnchor labels every measurement with the backend that produced it.
// Set once at startup by main.go before the listener accepts traffic, and read-only
// afterwards, so no synchronisation is needed. Defaults to "fabric" so metrics from
// a binary that never set it are still labelled rather than blank.
var activeTrustAnchor = "fabric"

// observeCheck records how long one named check took. Called inline around
// each check in checker.go — it only observes the fail-closed decision, never
// alters it.
func observeCheck(check string, start time.Time) {
	checkDuration.WithLabelValues(check, activeTrustAnchor).Observe(time.Since(start).Seconds())
}

// recordPipelineOutcome records the terminal outcome of one pipeline run.
// deniedCheck is "" for an allow.
func recordPipelineOutcome(start time.Time, outcome, deniedCheck string) {
	pipelineDuration.WithLabelValues(outcome, activeTrustAnchor).Observe(time.Since(start).Seconds())
	requestsTotal.WithLabelValues(outcome, deniedCheck).Inc()
}

// observeAnchorQuery records whether a trust-anchor lookup was served from cache.
func observeAnchorQuery(result string) {
	anchorQueries.WithLabelValues(activeTrustAnchor, result).Inc()
}

// startMetricsServer serves /metrics (and /healthz) on a plain-HTTP listener,
// independent of the mTLS pipeline server. Runs until ctx is cancelled.
func startMetricsServer(ctx context.Context, addr string) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/healthz", healthzHandler)

	srv := &http.Server{Addr: addr, Handler: mux}
	go func() {
		slog.Info("metrics server starting", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("metrics server error", "error", err)
		}
	}()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	return srv
}
