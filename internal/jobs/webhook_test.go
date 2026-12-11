package jobs

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func sign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestOnlyABodySignedWithTheJobsSecretIsTaken(t *testing.T) {
	body := `{"action":"opened"}`
	if !SignedBy([]byte("whs_1"), []byte(body), sign("whs_1", body)) {
		t.Fatal("the right signature is taken")
	}
	for name, signature := range map[string]string{
		"another secret": sign("whs_2", body),
		"another body":   sign("whs_1", body+" "),
		"no prefix":      sign("whs_1", body)[len("sha256="):],
		"sha1":           "sha1=" + sign("whs_1", body)[len("sha256="):],
		"not hex":        "sha256=zz",
		"missing":        "",
		"truncated":      sign("whs_1", body)[:20],
	} {
		if SignedBy([]byte("whs_1"), []byte(body), signature) {
			t.Errorf("%s: taken", name)
		}
	}
	if SignedBy(nil, []byte(body), sign("", body)) {
		t.Error("a job without a secret takes nothing")
	}
}
