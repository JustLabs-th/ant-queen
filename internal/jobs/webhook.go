package jobs

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// MaxWebhookPayload is the largest webhook body a run takes (docs/worker-jobs.md, decision 9).
const MaxWebhookPayload = 64 << 10

// SignedBy says whether `signature`, the value of an X-Hub-Signature-256 header ("sha256=" and the hex HMAC-SHA256
// of the body, as Gitea and GitHub send it), was made with `secret` over `body`.
func SignedBy(secret, body []byte, signature string) bool {
	given, ok := strings.CutPrefix(strings.TrimSpace(signature), "sha256=")
	if !ok || len(secret) == 0 {
		return false
	}
	sum, err := hex.DecodeString(given)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(sum, mac.Sum(nil))
}
