// Command osac-perses-token-refresher maintains the Perses datasource bearer
// token for the OSAC-6980 thanos-query-admin gate. Configuration is
// environment-based; see the osac chart's refresher-deployment template.
package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/osac/proxy/refresher"
)

func main() {
	log := logrus.WithField("component", "osac-perses-token-refresher")

	interval := 30 * time.Minute
	if v := os.Getenv("REFRESH_INTERVAL"); v != "" {
		parsed, err := time.ParseDuration(v)
		if err != nil {
			log.WithError(err).Fatal("invalid REFRESH_INTERVAL")
		}
		interval = parsed
	}

	// Serve /metrics on :8080; the ServiceMonitor selects this port.
	http.Handle("/metrics", refresher.MetricsHandler())
	server := &http.Server{Addr: ":8080", ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.WithError(err).Fatal("metrics server failed")
		}
	}()

	kubeClient, err := refresher.InClusterKubeClient()
	if err != nil {
		log.WithError(err).Fatal("failed to build Kubernetes client")
	}

	opts := refresher.Options{
		TokenURL:      envRequired("TOKEN_URL"),
		ClientID:      envRequired("CLIENT_ID"),
		ClientSecret:  envRequired("CLIENT_SECRET"),
		Namespace:     envRequired("NAMESPACE"),
		TokenSecret:   "osac-perses-thanos-token",
		DatasourceRef: refresher.DatasourceRefFromEnv(),
		KubeClient:    kubeClient,
		Interval:      interval,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	r := refresher.New(opts)
	r.Run(ctx)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.WithError(err).Warn("metrics server shutdown failed")
	}
}

func envRequired(key string) string {
	v := os.Getenv(key)
	if v == "" {
		logrus.WithField("env", key).Fatal("required environment variable is not set")
	}
	return v
}
