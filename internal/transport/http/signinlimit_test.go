package httptransport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"ant-queen/internal/quota"
)

func TestSignInLimitCountsPerAddressAndEndpoint(t *testing.T) {
	q, e := quota.New("redis://" + miniredis.RunT(t).Addr())
	if e != nil {
		t.Fatal(e)
	}
	h := signInLimit(q, 2, false)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	status := func(path, remote string) int {
		req := httptest.NewRequest("POST", path, nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := 0; i < 2; i++ {
		if c := status("/auth/device", "203.0.113.7:4000"); c != 200 {
			t.Fatalf("request %d within the limit: %d", i+1, c)
		}
	}
	over := httptest.NewRequest("POST", "/auth/device", nil)
	over.RemoteAddr = "203.0.113.7:4001"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, over)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("over the limit, from another port of the same address: %d", rec.Code)
	}
	// A tool polling for its sign-in must read this as "wait longer", not as the end of the sign-in.
	var said map[string]string
	if e := json.Unmarshal(rec.Body.Bytes(), &said); e != nil || said["error"] != "slow_down" || said["error_description"] == "" {
		t.Fatalf("the refusal must be an OAuth slow_down: %s (%v)", rec.Body.String(), e)
	}
	if c := status("/auth/token", "203.0.113.7:4000"); c != 200 {
		t.Fatalf("another endpoint has its own count: %d", c)
	}
	if c := status("/auth/device", "198.51.100.9:4000"); c != 200 {
		t.Fatalf("another address has its own count: %d", c)
	}
}

func TestClientAddressTrustsOnlyTheNearestProxy(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.0.0.2:5000"
	req.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.7")
	if got := clientAddress(req, false); got != "10.0.0.2" {
		t.Fatalf("not behind a proxy, the header is the client's own claim: %s", got)
	}
	if got := clientAddress(req, true); got != "203.0.113.7" {
		t.Fatalf("behind a proxy, the entry it added: %s", got)
	}
}
