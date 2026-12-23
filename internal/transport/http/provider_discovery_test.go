package httptransport

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDiscoverModels(t *testing.T) {
	for _, kind := range []string{"openai", "anthropic"} {
		t.Run(kind, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/models" || r.Method != "GET" {
					t.Error("incorrect request")
				}
				if kind == "anthropic" {
					if r.Header.Get("x-api-key") != "test" || r.Header.Get("anthropic-version") == "" {
						t.Error("missing Anthropic headers")
					}
				} else if r.Header.Get("Authorization") != "Bearer test" {
					t.Error("missing bearer")
				}
				io.WriteString(w, `{"data":[{"id":"b"},{"id":"a"},{"id":"b"}],"has_more":true}`)
			}))
			defer srv.Close()
			w := httptest.NewRecorder()
			discoverModels(t.Context(), w, srv.Client(), kind, srv.URL+"/v1", "test")
			if w.Code != 200 || !strings.Contains(w.Body.String(), `["a","b"]`) || !strings.Contains(w.Body.String(), `"more":true`) {
				t.Fatal(w.Body.String())
			}
		})
	}
}
func TestDiscoveryErrors(t *testing.T) {
	for _, code := range []int{200, 401, 403, 404, 500} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			io.WriteString(w, "private upstream details")
		}))
		w := httptest.NewRecorder()
		discoverModels(t.Context(), w, srv.Client(), "openai", srv.URL, "test")
		srv.Close()
		if w.Code != 502 || strings.Contains(w.Body.String(), "private") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
