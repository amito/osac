package authgate

import (
	"crypto/x509"
	"encoding/pem"
	"github.com/osac-project/osac/osac-observability/internal/queryscope"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMCOUpstream(t *testing.T) {
	dir := t.TempDir()
	ca, token := dir+"/ca", dir+"/token"
	save := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-Forwarded-Access-Token") != "" {
			t.Error("user header leaked")
		}
		switch r.URL.Query().Get("case") {
		case "deny":
			w.WriteHeader(403)
			return
		case "slow":
			<-r.Context().Done()
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		w.Header().Set("Seen", strings.Join([]string{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Form.Get("query"), strings.Join(r.Form["match[]"], ",")}, " "))
	}))
	defer srv.Close()
	save(ca, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))
	build := func(scope string) *Gate {
		target, _ := url.Parse(srv.URL + "/tenant/")
		proxy, err := NewMCOProxy(target, ca, token)
		if err != nil {
			t.Fatal(err)
		}
		if scope == "wrong" {
			proxy.Transport.(*backendTransport).TLSClientConfig.RootCAs = x509.NewCertPool()
		}
		if scope == "platform" {
			proxy.Transport.(*backendTransport).ResponseHeaderTimeout = 100 * time.Millisecond
		}
		sidecar := httptest.NewServer(proxy)
		t.Cleanup(sidecar.Close)
		g, err := New(Config{Authenticator: &stubAuth{}, Scope: queryscope.Rewriter{Label: "visibility", Value: scope}, AllowlistURL: sidecar.URL})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	cpa, cia := build(""), build("platform")
	send := func(g *Gate, method, path string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/"+path, nil)
		if status != 401 {
			r.Header.Set("Authorization", "Bearer user")
		}
		r.Header.Set("Cookie", "user")
		r.Header.Set("X-Forwarded-Access-Token", "user")
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: %d want %d", path, w.Code, status)
		}
		return w.Header().Get("Seen")
	}
	for _, path := range []string{"query", "query_range", "labels", "series", "label/job/values"} {
		method, params, n := "GET", "?match[]=provider_only&match[]=unclassified", 2
		if strings.HasPrefix(path, "query") {
			method, params, n = "POST", "?query=up", 1
		}
		for i, g := range []*Gate{cpa, cia} {
			credential := []string{"one", "two"}[i]
			save(token, credential)
			seen := send(g, method, path+params, 200)
			if !strings.HasPrefix(seen, method+" /tenant/api/v1/"+path+" Bearer "+credential+" ") || strings.Count(seen, `visibility="platform"`) != n*i {
				t.Error(seen)
			}
		}
	}
	send(cia, "GET", "targets", 400)
	send(cpa, "GET", "labels", 401)
	send(cpa, "GET", "labels?case=deny", 403)

	send(cia, "GET", "labels?case=slow", 502)
	save(token, "")
	send(cpa, "GET", "labels", 502)
	save(token, "new")
	wrong := build("wrong")
	send(wrong, "GET", "labels", 502)
}
