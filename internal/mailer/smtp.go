package mailer

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"
)

// SMTP is the main transport: the operator's mail server.
type SMTP struct {
	Host string `yaml:"host" json:"host"`
	// Port defaults by TLS mode: 587 for starttls, 465 for tls, 25 for none.
	Port int `yaml:"port" json:"port"`
	// TLS is "starttls" (the default: upgrade the connection, and refuse to go on if the server cannot),
	// "tls" (encrypted from the first byte, usually port 465) or "none" (an internal relay without
	// authentication; credentials are never sent unencrypted).
	TLS      string `yaml:"tls" json:"tls"`
	Username string `yaml:"username" json:"username"`
	Password string `yaml:"password" json:"-"`
	// CAFile is a PEM file of the certificate authority that signed the server's certificate, for a
	// mail server with a company CA. The certificate is always checked.
	CAFile string `yaml:"ca_file" json:"ca_file"`
	// HelloName is what the gateway calls itself in EHLO (default: the sender's domain).
	HelloName string        `yaml:"hello_name" json:"hello_name"`
	Timeout   time.Duration `yaml:"timeout" json:"timeout"`
}

func (s SMTP) tlsMode() string {
	if s.TLS == "" {
		return "starttls"
	}
	return s.TLS
}

func (s SMTP) port() int {
	if s.Port != 0 {
		return s.Port
	}
	switch s.tlsMode() {
	case "tls":
		return 465
	case "none":
		return 25
	}
	return 587
}

func (s SMTP) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return 30 * time.Second
}

func (s SMTP) validate() error {
	if strings.TrimSpace(s.Host) == "" || strings.ContainsAny(s.Host, " /\r\n") {
		return errors.New("email.smtp.host is required")
	}
	switch s.tlsMode() {
	case "starttls", "tls":
	case "none":
		if s.Username != "" {
			return errors.New(`email.smtp.tls "none" cannot be used with a username: the password would be sent unencrypted`)
		}
	default:
		return fmt.Errorf(`email.smtp.tls must be "starttls", "tls" or "none", not %q`, s.TLS)
	}
	if s.Port < 0 || s.Port > 65535 {
		return errors.New("email.smtp.port is not a port")
	}
	if (s.Username == "") != (s.Password == "") {
		return errors.New("email.smtp.username and email.smtp.password go together")
	}
	if s.Timeout < 0 || s.Timeout > 5*time.Minute {
		return errors.New("email.smtp.timeout up to 5m")
	}
	return nil
}

type smtpTransport struct {
	cfg SMTP
	tls *tls.Config
}

func newSMTP(cfg SMTP) (smtpTransport, error) {
	t := smtpTransport{cfg: cfg, tls: &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}}
	if cfg.CAFile != "" {
		pem, e := os.ReadFile(cfg.CAFile)
		if e != nil {
			return smtpTransport{}, fmt.Errorf("email.smtp.ca_file: %w", e)
		}
		pool, e := x509.SystemCertPool()
		if e != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return smtpTransport{}, errors.New("email.smtp.ca_file holds no certificate")
		}
		t.tls.RootCAs = pool
	}
	return t, nil
}

func (t smtpTransport) send(ctx context.Context, from string, m Message) error {
	ctx, cancel := context.WithTimeout(ctx, t.cfg.timeout())
	defer cancel()
	host := t.cfg.Host
	var d net.Dialer
	conn, e := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(t.cfg.port())))
	if e != nil {
		return fmt.Errorf("could not reach the mail server: %w", e)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if t.cfg.tlsMode() == "tls" {
		tc := tls.Client(conn, t.tls)
		if e = tc.HandshakeContext(ctx); e != nil {
			conn.Close()
			return fmt.Errorf("the mail server's certificate or TLS was refused: %w", e)
		}
		conn = tc
	}
	c, e := smtp.NewClient(conn, host)
	if e != nil {
		conn.Close()
		return fmt.Errorf("the mail server did not greet: %w", e)
	}
	defer c.Close()
	hello := t.cfg.HelloName
	if hello == "" {
		hello = domainOf(from)
	}
	if e = c.Hello(hello); e != nil {
		return e
	}
	if t.cfg.tlsMode() == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("the mail server does not offer STARTTLS, so nothing was sent")
		}
		if e = c.StartTLS(t.tls); e != nil {
			return fmt.Errorf("the mail server's certificate or TLS was refused: %w", e)
		}
	}
	if t.cfg.Username != "" {
		// PlainAuth itself refuses to send the password on a connection that is not encrypted.
		if e = c.Auth(smtp.PlainAuth("", t.cfg.Username, t.cfg.Password, host)); e != nil {
			return fmt.Errorf("the mail server refused the sign-in: %w", e)
		}
	}
	if e = c.Mail(from); e != nil {
		return e
	}
	for _, r := range m.To {
		if e = c.Rcpt(r); e != nil {
			return fmt.Errorf("the mail server refused %s: %w", r, e)
		}
	}
	w, e := c.Data()
	if e != nil {
		return e
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	if _, e = w.Write(buildMessage(from, m, time.Now(), hex.EncodeToString(id))); e != nil {
		return e
	}
	if e = w.Close(); e != nil {
		return e
	}
	return c.Quit()
}

func domainOf(addr string) string { return addr[strings.LastIndex(addr, "@")+1:] }

// buildMessage writes the RFC 5322 message. Every header value was checked to be one line, and the
// subject and body are encoded, so nothing in them can start another header.
func buildMessage(from string, m Message, now time.Time, id string) []byte {
	var b strings.Builder
	h := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	h("From", from)
	h("To", strings.Join(m.To, ", "))
	h("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	h("Date", now.Format(time.RFC1123Z))
	h("Message-ID", "<"+id+"@"+domainOf(from)+">")
	h("MIME-Version", "1.0")
	h("Content-Type", "text/plain; charset=utf-8")
	h("Content-Transfer-Encoding", "base64")
	h("Auto-Submitted", "auto-generated") // sent by software on someone's behalf: no auto-replies
	b.WriteString("\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(normalizeNewlines(m.Body)))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return []byte(b.String())
}

// normalizeNewlines gives the body CRLF line ends, as mail requires.
func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}
