package integration

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"ant-queen/internal/app"
)

// Switching capture encryption off stores new conversations as plain text, while those captured
// before stay sealed and readable, in the database and after archiving.
func TestCaptureEncryptionSetting(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	payload := func(rid string) []byte {
		t.Helper()
		var p []byte
		if e := f.rt.Store.DB.QueryRow(ctx, `SELECT payload FROM capture_events WHERE request_id=$1 ORDER BY id LIMIT 1`, rid).Scan(&p); e != nil {
			t.Fatal(e)
		}
		return p
	}
	send := func() string {
		t.Helper()
		status, b, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
		if status != 200 {
			t.Fatalf("%d %s", status, b)
		}
		rid := h.Get("X-Request-ID")
		f.waitRequest(rid, "completed")
		return rid
	}
	readable := func(rid string) {
		t.Helper()
		status, b, _ := f.call("GET", "/admin/api/requests/"+rid+"/payload", "", "", false)
		if status != 200 || !bytes.Contains(b, []byte("private prompt")) || !bytes.Contains(b, []byte("Hello OpenAI")) {
			t.Fatalf("payload of %s: %d %s", rid, status, b)
		}
	}

	status, b, _ := f.call("GET", "/admin/api/settings", "", "", false)
	if status != 200 || !strings.Contains(string(b), `"capture_encryption":true`) {
		t.Fatalf("default settings %d %s", status, b)
	}
	sealed := send()
	if bytes.Contains(payload(sealed), []byte("private prompt")) {
		t.Fatal("plaintext stored while encryption is on")
	}

	if status, b, _ = f.call("PUT", "/admin/api/settings", "", `{}`, true); status != 400 {
		t.Fatalf("missing field accepted: %d %s", status, b)
	}
	if status, b, _ = f.call("PUT", "/admin/api/settings", "", `{"capture_encryption":false}`, false); status != 403 {
		t.Fatalf("change without the admin header: %d %s", status, b)
	}
	if status, b, _ = f.call("PUT", "/admin/api/settings", "", `{"capture_encryption":false}`, true); status != 200 || !strings.Contains(string(b), `"capture_encryption":false`) {
		t.Fatalf("turn off: %d %s", status, b)
	}
	var audited int
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action='settings.capture_encryption_off'`).Scan(&audited); e != nil || audited != 1 {
		t.Fatalf("audit rows %d %v", audited, e)
	}

	plain := send()
	if !bytes.Contains(payload(plain), []byte("private prompt")) {
		t.Fatal("encryption off but the payload is not plain text")
	}
	for rid, want := range map[string]bool{sealed: true, plain: false} {
		r, e := f.rt.Store.Request(ctx, rid)
		if e != nil || r.Encrypted != want {
			t.Fatalf("request %s encrypted=%v, want %v (%v)", rid, r.Encrypted, want, e)
		}
		readable(rid)
	}

	worker := app.Worker{Store: f.rt.Store, Archive: f.rt.Archive, Config: f.c}
	for i := 0; i < 2; i++ {
		if e := worker.Tick(ctx); e != nil {
			t.Fatal(e)
		}
	}
	for rid, suffix := range map[string]string{sealed: ".json.enc", plain: ".json"} {
		r, e := f.rt.Store.Request(ctx, rid)
		if e != nil || r.ArchiveKey == nil || *r.ArchiveKey != rid+suffix {
			t.Fatalf("archive key of %s: %v %v", rid, r.ArchiveKey, e)
		}
		readable(rid)
	}

	// Back on: new requests are sealed again; the plain one stays readable.
	if status, b, _ = f.call("PUT", "/admin/api/settings", "", `{"capture_encryption":true}`, true); status != 200 {
		t.Fatalf("turn on: %d %s", status, b)
	}
	again := send()
	if bytes.Contains(payload(again), []byte("private prompt")) {
		t.Fatal("plaintext stored after turning encryption back on")
	}
	readable(again)
	readable(plain)
}
