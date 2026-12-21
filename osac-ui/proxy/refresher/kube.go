package refresher

import (
	"net/http"
	"os"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// MetricsHandler serves the refresher's Prometheus metrics. The refresher
// registers its collectors on DefaultRegisterer, so the default handler
// serves them alongside Go runtime and process metrics.
func MetricsHandler() http.Handler {
	return promhttp.HandlerFor(prometheus.DefaultGatherer, promhttp.HandlerOpts{})
}

// InClusterKubeClient builds a clientset from the in-cluster service account.
func InClusterKubeClient() (kubernetes.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(cfg)
}

// DatasourceRefFromEnv reads the PERSES_DATASOURCE_NAMESPACE and
// PERSES_DATASOURCE_NAME environment variables.
func DatasourceRefFromEnv() types.NamespacedName {
	return types.NamespacedName{
		Namespace: os.Getenv("PERSES_DATASOURCE_NAMESPACE"),
		Name:      os.Getenv("PERSES_DATASOURCE_NAME"),
	}
}
