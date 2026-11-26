package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HTTP is the alternative transport: the company's mail API (SRTEmail.API), a POST of JSON with a
// token the application registered for. Its token travels in the request body, and the API is
// usually plain http inside the network, so use SMTP with TLS where you can.
type HTTP struct {
	// URL is the endpoint, e.g. http://mail.internal:7000/api/email.
	URL     string        `yaml:"url" json:"url"`
	Token   string        `yaml:"token" json:"-"`
	Timeout time.Duration `yaml:"timeout" json:"timeout"`
}

func (h HTTP) validate() error {
	u, e := url.Parse(h.URL)
	if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return errors.New("email.http.url must be an http or https URL without credentials")
	}
	if strings.TrimSpace(h.Token) == "" {
		return errors.New("email.http.token is required")
	}
	if h.Timeout < 0 || h.Timeout > 5*time.Minute {
		return errors.New("email.http.timeout up to 5m")
	}
	return nil
}

type httpTransport struct{ cfg HTTP }

// The body of POST /api/email.
type apiEmail struct {
	ToAddress   []string `json:"toAddress"`
	FromAddress string   `json:"fromAddress"`
	Subject     string   `json:"subject"`
	Body        string   `json:"body"`
	Token       string   `json:"token"`
}

func (t httpTransport) send(ctx context.Context, from string, m Message) error {
	timeout := t.cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body, e := json.Marshal(apiEmail{ToAddress: m.To, FromAddress: from, Subject: m.Subject, Body: m.Body, Token: t.cfg.Token})
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, t.cfg.URL, bytes.NewReader(body))
	if e != nil {
		return errors.New("the mail API URL is not usable")
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		// The request holds the token; report only what the transport says, not the request.
		var ue *url.Error
		if errors.As(e, &ue) {
			e = ue.Err
		}
		return fmt.Errorf("could not reach the mail API: %w", e)
	}
	defer resp.Body.Close()
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("the mail API answered HTTP %d: %s", resp.StatusCode, oneLine(string(said), t.cfg.Token))
	}
	return nil
}

// oneLine shortens a server's answer for an error message, without the token should it be echoed.
func oneLine(s, secret string) string {
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "***")
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
