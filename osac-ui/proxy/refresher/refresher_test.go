package refresher

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// fakeKeycloak returns a token server that always issues the given token.
func fakeKeycloak(t *testing.T, token string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("parse form: %v", err)
		}
		if got := r.FormValue("grant_type"); got != "client_credentials" {
			t.Fatalf("grant_type = %q, want client_credentials", got)
		}
		if r.FormValue("client_id") == "" || r.FormValue("client_secret") == "" {
			t.Fatal("client credentials missing")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":%q,"expires_in":3600}`, token)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// fakeKeycloakError returns a token server that always fails with 500.
func fakeKeycloakError(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "keycloak down", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// fakePatcher records TouchDatasource calls.
type fakePatcher struct {
	calls []types.NamespacedName
}

func (f *fakePatcher) TouchDatasource(_ context.Context, ref types.NamespacedName) error {
	f.calls = append(f.calls, ref)
	return nil
}

func newTestRefresher(t *testing.T, tokenURL string) (*Refresher, *fake.Clientset, *fakePatcher, *prometheus.Registry) {
	t.Helper()

	oldSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "osac-perses-thanos-token", Namespace: "osac-observability"},
		Data:       map[string][]byte{"authorization": []byte(`{"authorization":{"type":"Bearer","token":"old-token"}}`)},
	}
	client := fake.NewSimpleClientset(oldSecret)

	patcher := &fakePatcher{}
	reg := prometheus.NewRegistry()
	r := New(Options{
		TokenURL:      tokenURL,
		ClientID:      "osac-perses",
		ClientSecret:  "secret",
		Namespace:     "osac-observability",
		TokenSecret:   "osac-perses-thanos-token",
		DatasourceRef: types.NamespacedName{Namespace: "osac-observability", Name: "osac-thanos"},
		KubeClient:    client,
		Patcher:       patcher,
		Registry:      reg,
		Interval:      30 * time.Minute,
	})
	return r, client, patcher, reg
}

func currentToken(t *testing.T, client *fake.Clientset) string {
	t.Helper()
	secret, err := client.CoreV1().Secrets("osac-observability").Get(
		t.Context(), "osac-perses-thanos-token", metav1.GetOptions{},
	)
	if err != nil {
		t.Fatalf("get token secret: %v", err)
	}
	raw, ok := secret.Data["authorization"]
	if !ok {
		t.Fatalf("authorization key missing from secret: %v", secret.Data)
	}
	var spec struct {
		Authorization struct {
			Type  string `json:"type"`
			Token string `json:"token"`
		} `json:"authorization"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("unmarshal authorization spec %q: %v", raw, err)
	}
	return spec.Authorization.Token
}

func TestRefreshWritesTokenToSecret(t *testing.T) {
	srv := fakeKeycloak(t, "new-token")
	r, client, patcher, reg := newTestRefresher(t, srv.URL)

	if err := r.RefreshOnce(t.Context()); err != nil {
		t.Fatalf("RefreshOnce: %v", err)
	}

	if got := currentToken(t, client); got != "new-token" {
		t.Fatalf("token = %q, want new-token", got)
	}
	if got := testutil.ToFloat64(r.metrics.refreshTotal.WithLabelValues("success")); got != 1 {
		t.Fatalf("refresh_total{success} = %v, want 1", got)
	}
	if got := testutil.ToFloat64(r.metrics.lastSuccess); got <= 0 {
		t.Fatalf("last_success_timestamp = %v, want > 0", got)
	}
	if len(patcher.calls) != 1 || patcher.calls[0].Name != "osac-thanos" {
		t.Fatalf("patcher calls = %v, want one osac-thanos", patcher.calls)
	}
	_ = reg
}

func TestRefreshKeycloakFailureKeepsOldToken(t *testing.T) {
	srv := fakeKeycloakError(t)
	r, client, patcher, _ := newTestRefresher(t, srv.URL)

	err := r.RefreshOnce(t.Context())
	if err == nil {
		t.Fatal("RefreshOnce succeeded, want error")
	}

	if got := currentToken(t, client); got != "old-token" {
		t.Fatalf("token = %q, want old-token preserved on failure", got)
	}
	if got := testutil.ToFloat64(r.metrics.refreshTotal.WithLabelValues("failure")); got != 1 {
		t.Fatalf("refresh_total{failure} = %v, want 1", got)
	}
	if len(patcher.calls) != 0 {
		t.Fatalf("patcher calls = %v, want none on failure", patcher.calls)
	}
}

func TestRefreshSecretWriteFailureKeepsOldToken(t *testing.T) {
	srv := fakeKeycloak(t, "new-token")
	r, client, _, _ := newTestRefresher(t, srv.URL)

	// Make Secret updates fail while GET still works: preDeleteReactors on
	// update only. fake clientset reactors run before the object store.
	client.PrependReactor("update", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, fmt.Errorf("etcdserver: request timed out")
	})

	if err := r.RefreshOnce(t.Context()); err == nil {
		t.Fatal("RefreshOnce succeeded, want error")
	}
	if got := currentToken(t, client); got != "old-token" {
		t.Fatalf("token = %q, want old-token preserved on write failure", got)
	}
	if got := testutil.ToFloat64(r.metrics.refreshTotal.WithLabelValues("failure")); got != 1 {
		t.Fatalf("refresh_total{failure} = %v, want 1", got)
	}
}
