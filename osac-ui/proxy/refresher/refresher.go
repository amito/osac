// Package refresher maintains the Perses datasource bearer token for the
// OSAC-6980 thanos-query-admin gate. It requests a client-credentials token
// from Keycloak, writes the Perses authorization spec into the token Secret,
// and touches the PersesDatasource so the Perses operator reconciles it.
//
// Failure semantics: a failed refresh leaves the previous token in place
// until it expires; panels then return 401. The loop never deletes Secret
// content.
package refresher

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/sirupsen/logrus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// Patcher touches the PersesDatasource so the Perses operator re-reads the
// token Secret. It is an interface so tests can record calls; the production
// implementation patches a metadata annotation.
type Patcher interface {
	TouchDatasource(ctx context.Context, ref types.NamespacedName) error
}

// SecretPatcher patches a metadata annotation on the PersesDatasource using
// the Kubernetes client. perses.dev resources are unstructured, so the patch
// only touches metadata.annotations.
type SecretPatcher struct {
	Client kubernetes.Interface
}

// TouchDatasource bumps the osac.openshift.io/token-refreshed-at annotation.
func (p *SecretPatcher) TouchDatasource(ctx context.Context, ref types.NamespacedName) error {
	patch := fmt.Sprintf(
		`{"metadata":{"annotations":{"osac.openshift.io/token-refreshed-at":%q}}}`,
		time.Now().Format(time.RFC3339),
	)
	_, err := p.Client.CoreV1().RESTClient().
		Patch(types.MergePatchType).
		Namespace(ref.Namespace).
		Resource("persesdatasources").
		Name(ref.Name).
		Body(strings.NewReader(patch)).
		Do(ctx).Raw()
	if err != nil {
		return fmt.Errorf("patch datasource %s/%s: %w", ref.Namespace, ref.Name, err)
	}
	return nil
}

// Options configures the refresher. Zero-value fields are invalid except
// Patcher (defaults to SecretPatcher on KubeClient) and Registry (defaults
// to prometheus.DefaultRegisterer).
type Options struct {
	TokenURL      string // Keycloak token endpoint
	ClientID      string // osac-perses Keycloak client
	ClientSecret  string // osac-perses client secret
	Namespace     string // osac-observability namespace
	TokenSecret   string // name of the token Secret
	DatasourceRef types.NamespacedName
	KubeClient    kubernetes.Interface
	Patcher       Patcher
	Registry      prometheus.Registerer
	Interval      time.Duration // refresh cadence; default 30m
	HTTPClient    *http.Client  // default http.Client with 30s timeout
}

// Metrics holds the refresher's Prometheus metrics:
// osac_perses_token_refresh_total{result} and
// osac_perses_token_refresh_last_success_timestamp_seconds.
type Metrics struct {
	refreshTotal *prometheus.CounterVec
	lastSuccess  prometheus.Gauge
}

func newMetrics(reg prometheus.Registerer) *Metrics {
	if reg == nil {
		reg = prometheus.DefaultRegisterer
	}
	m := &Metrics{
		refreshTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "osac_perses_token_refresh_total",
			Help: "Token refresh attempts by result.",
		}, []string{"result"}),
		lastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "osac_perses_token_refresh_last_success_timestamp_seconds",
			Help: "Unix timestamp of the last successful token refresh.",
		}),
	}
	reg.MustRegister(m.refreshTotal, m.lastSuccess)
	return m
}

// Refresher refreshes the Perses datasource token on an interval.
type Refresher struct {
	opts    Options
	patcher Patcher
	metrics *Metrics
	log     *logrus.Entry
}

// New builds a Refresher from Options.
func New(opts Options) *Refresher {
	if opts.Interval <= 0 {
		opts.Interval = 30 * time.Minute
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	patcher := opts.Patcher
	if patcher == nil && opts.KubeClient != nil {
		patcher = &SecretPatcher{Client: opts.KubeClient}
	}
	return &Refresher{
		opts:    opts,
		patcher: patcher,
		metrics: newMetrics(opts.Registry),
		log:     logrus.WithField("component", "osac-perses-token-refresher"),
	}
}

// tokenResponse is the Keycloak client-credentials token response.
type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
}

// authorizationSpec is the Perses HTTPProxy secret payload.
type authorizationSpec struct {
	Authorization struct {
		Type  string `json:"type"`
		Token string `json:"token"`
	} `json:"authorization"`
}

// fetchToken requests a client-credentials token from Keycloak.
func (r *Refresher) fetchToken(ctx context.Context) (string, error) {
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {r.opts.ClientID},
		"client_secret": {r.opts.ClientSecret},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.opts.TokenURL,
		bytes.NewBufferString(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := r.opts.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("token request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("token endpoint status %d: %s", resp.StatusCode, body)
	}
	var tr tokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&tr); err != nil {
		return "", fmt.Errorf("decode token response: %w", err)
	}
	if tr.AccessToken == "" {
		return "", fmt.Errorf("token response has no access_token")
	}
	return tr.AccessToken, nil
}

// writeToken writes the Perses authorization spec into the token Secret.
// It only updates the data key; it never deletes the Secret or other keys.
func (r *Refresher) writeToken(ctx context.Context, token string) error {
	spec := authorizationSpec{}
	spec.Authorization.Type = "Bearer"
	spec.Authorization.Token = token
	payload, err := json.Marshal(spec)
	if err != nil {
		return fmt.Errorf("marshal authorization spec: %w", err)
	}

	// Read-modify-write so other keys in the Secret survive.
	secret, err := r.opts.KubeClient.CoreV1().Secrets(r.opts.Namespace).Get(
		ctx, r.opts.TokenSecret, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get token secret: %w", err)
	}
	secret.Data = map[string][]byte{"authorization": payload}
	if _, err := r.opts.KubeClient.CoreV1().Secrets(r.opts.Namespace).Update(
		ctx, secret, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("update token secret: %w", err)
	}
	return nil
}

// RefreshOnce performs one refresh cycle: fetch, write, touch. On failure it
// increments the failure counter and returns the error; the old token stays.
func (r *Refresher) RefreshOnce(ctx context.Context) error {
	token, err := r.fetchToken(ctx)
	if err == nil {
		err = r.writeToken(ctx, token)
	}
	if err == nil && r.patcher != nil {
		err = r.patcher.TouchDatasource(ctx, r.opts.DatasourceRef)
	}
	if err != nil {
		r.metrics.refreshTotal.WithLabelValues("failure").Inc()
		r.log.WithError(err).Warn("token refresh failed; keeping previous token")
		return err
	}
	r.metrics.refreshTotal.WithLabelValues("success").Inc()
	r.metrics.lastSuccess.SetToCurrentTime()
	r.log.Debug("token refreshed")
	return nil
}

// Run loops RefreshOnce until ctx is done, sleeping Interval between cycles.
// The first refresh runs immediately; errors never stop the loop.
func (r *Refresher) Run(ctx context.Context) {
	ticker := time.NewTicker(r.opts.Interval)
	defer ticker.Stop()
	for {
		if err := r.RefreshOnce(ctx); err != nil && ctx.Err() == nil {
			r.log.WithError(err).Info("will retry next cycle")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
