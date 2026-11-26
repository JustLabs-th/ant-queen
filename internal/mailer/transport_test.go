package mailer

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type sentMail struct {
	from, data     string
	rcpt           []string
	secure, authed bool
}

// fakeSMTP is a mail server on a loopback port: it speaks enough SMTP for a client to submit a message,
// with TLS from the first byte or STARTTLS, and AUTH PLAIN.
type fakeSMTP struct {
	ln         net.Listener
	cert       tls.Certificate
	implicit   bool   // TLS from the first byte
	startTLS   bool   // offer STARTTLS
	auth       string // "user:password" required before MAIL; empty: no authentication
	refuseRcpt string
	mu         sync.Mutex
	mails      []sentMail
	helos      []string
}

func newCert(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "mail.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, e := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if e = os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); e != nil {
		t.Fatal(e)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, caFile
}

func startSMTP(t *testing.T, f *fakeSMTP) (host string, port int) {
	t.Helper()
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	f.ln = ln
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			go f.handle(c)
		}
	}()
	a := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", a.Port
}

func (f *fakeSMTP) handle(c net.Conn) {
	defer func() { c.Close() }()
	secure, authed := false, false
	conf := &tls.Config{Certificates: []tls.Certificate{f.cert}}
	if f.implicit {
		tc := tls.Server(c, conf)
		if tc.Handshake() != nil {
			return
		}
		c, secure = tc, true
	}
	r := bufio.NewReader(c)
	say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
	say("220 fake ESMTP")
	cur := sentMail{}
	for {
		line, e := r.ReadString('\n')
		if e != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		up := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(up, "EHLO"), strings.HasPrefix(up, "HELO"):
			f.mu.Lock()
			f.helos = append(f.helos, strings.TrimSpace(line[4:]))
			f.mu.Unlock()
			ext := []string{"fake"}
			if f.startTLS && !secure {
				ext = append(ext, "STARTTLS")
			}
			if f.auth != "" {
				ext = append(ext, "AUTH PLAIN")
			}
			for i, x := range ext {
				sep := "-"
				if i == len(ext)-1 {
					sep = " "
				}
				say("250" + sep + x)
			}
		case up == "STARTTLS":
			say("220 go ahead")
			tc := tls.Server(c, conf)
			if tc.Handshake() != nil {
				return
			}
			c, secure = tc, true
			r = bufio.NewReader(c)
		case strings.HasPrefix(up, "AUTH PLAIN "):
			raw, _ := base64.StdEncoding.DecodeString(line[len("AUTH PLAIN "):])
			parts := strings.Split(string(raw), "\x00")
			if f.auth != "" && len(parts) == 3 && parts[1]+":"+parts[2] == f.auth {
				authed = true
				say("235 ok")
			} else {
				say("535 no")
			}
		case strings.HasPrefix(up, "MAIL FROM:"):
			if f.auth != "" && !authed {
				say("530 authenticate first")
				continue
			}
			cur = sentMail{from: strings.Trim(line[len("MAIL FROM:"):], "<> "), secure: secure, authed: authed}
			say("250 ok")
		case strings.HasPrefix(up, "RCPT TO:"):
			rc := strings.Trim(line[len("RCPT TO:"):], "<> ")
			if rc == f.refuseRcpt {
				say("550 no such user")
				continue
			}
			cur.rcpt = append(cur.rcpt, rc)
			say("250 ok")
		case up == "DATA":
			say("354 go on")
			var b strings.Builder
			for {
				l, e := r.ReadString('\n')
				if e != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			cur.data = b.String()
			f.mu.Lock()
			f.mails = append(f.mails, cur)
			f.mu.Unlock()
			say("250 queued")
		case up == "QUIT":
			say("221 bye")
			return
		default:
			say("502 what")
		}
	}
}

func (f *fakeSMTP) got() []sentMail {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMail(nil), f.mails...)
}

func smtpMailer(t *testing.T, host string, port int, s SMTP) *Mailer {
	t.Helper()
	s.Host, s.Port = host, port
	m, e := New(Config{From: "bot@corp.example", AllowedDomains: []string{"corp.example"}, SMTP: s})
	if e != nil {
		t.Fatal(e)
	}
	return m
}

var thai = Message{To: []string{"somchai@corp.example", "lek@corp.example"}, Subject: "สรุปงานวันนี้", Body: "สวัสดีครับ\nรายงานอยู่ด้านล่าง\n" + strings.Repeat("ข้อมูล ", 40)}

// What arrives is what was meant: the fixed sender, the recipients, a decodable subject and body, and
// no header nobody asked for.
func checkDelivered(t *testing.T, got sentMail, wantSecure, wantAuthed bool) {
	t.Helper()
	if got.from != "bot@corp.example" || strings.Join(got.rcpt, ",") != "somchai@corp.example,lek@corp.example" {
		t.Errorf("envelope: %q -> %v", got.from, got.rcpt)
	}
	if got.secure != wantSecure || got.authed != wantAuthed {
		t.Errorf("secure=%v authed=%v, want %v %v", got.secure, got.authed, wantSecure, wantAuthed)
	}
	msg, e := mail.ReadMessage(strings.NewReader(got.data))
	if e != nil {
		t.Fatal(e)
	}
	if h := msg.Header.Get("From"); h != "bot@corp.example" {
		t.Errorf("From: %q", h)
	}
	if h := msg.Header.Get("To"); h != "somchai@corp.example, lek@corp.example" {
		t.Errorf("To: %q", h)
	}
	if h := msg.Header.Get("Bcc") + msg.Header.Get("Cc") + msg.Header.Get("Reply-To"); h != "" {
		t.Errorf("unexpected headers: %q", h)
	}
	if msg.Header.Get("Auto-Submitted") != "auto-generated" || !strings.HasSuffix(msg.Header.Get("Message-Id"), "@corp.example>") || msg.Header.Get("Date") == "" {
		t.Errorf("headers: %v", msg.Header)
	}
	subject, e := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if e != nil || subject != thai.Subject {
		t.Errorf("subject %q: %v", subject, e)
	}
	raw, _ := io.ReadAll(msg.Body)
	body, e := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(raw), "\r\n", ""))
	if e != nil || strings.ReplaceAll(string(body), "\r\n", "\n") != thai.Body {
		t.Errorf("body %q: %v", body, e)
	}
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\r\n"), "\r\n") {
		if len(line) > 76 {
			t.Errorf("a body line of %d characters", len(line))
		}
	}
}

func TestSMTPStartTLSWithAuth(t *testing.T) {
	cert, ca := newCert(t)
	f := &fakeSMTP{cert: cert, startTLS: true, auth: "bot:s3cret"}
	host, port := startSMTP(t, f)
	m := smtpMailer(t, host, port, SMTP{TLS: "starttls", Username: "bot", Password: "s3cret", CAFile: ca})
	if _, e := m.Send(context.Background(), thai); e != nil {
		t.Fatal(e)
	}
	mails := f.got()
	if len(mails) != 1 {
		t.Fatalf("%d mails", len(mails))
	}
	checkDelivered(t, mails[0], true, true)
	if f.helos[0] != "corp.example" {
		t.Errorf("EHLO %q: the sender's domain is the default", f.helos[0])
	}
}

func TestSMTPImplicitTLS(t *testing.T) {
	cert, ca := newCert(t)
	f := &fakeSMTP{cert: cert, implicit: true, auth: "bot:s3cret"}
	host, port := startSMTP(t, f)
	m := smtpMailer(t, host, port, SMTP{TLS: "tls", Username: "bot", Password: "s3cret", CAFile: ca, HelloName: "gateway.corp.example"})
	if _, e := m.Send(context.Background(), thai); e != nil {
		t.Fatal(e)
	}
	checkDelivered(t, f.got()[0], true, true)
	if f.helos[0] != "gateway.corp.example" {
		t.Errorf("EHLO %q", f.helos[0])
	}
}

func TestSMTPInternalRelayWithoutTLS(t *testing.T) {
	f := &fakeSMTP{}
	host, port := startSMTP(t, f)
	m := smtpMailer(t, host, port, SMTP{TLS: "none"})
	if _, e := m.Send(context.Background(), thai); e != nil {
		t.Fatal(e)
	}
	checkDelivered(t, f.got()[0], false, false)
}

// A server that cannot encrypt is not sent to, and the password is never offered in the clear.
func TestSMTPRefusesToGoOnWithoutTLS(t *testing.T) {
	f := &fakeSMTP{auth: "bot:s3cret"} // no STARTTLS
	host, port := startSMTP(t, f)
	m := smtpMailer(t, host, port, SMTP{TLS: "starttls", Username: "bot", Password: "s3cret"})
	_, e := m.Send(context.Background(), thai)
	if e == nil || !strings.Contains(e.Error(), "STARTTLS") {
		t.Fatalf("sent without encryption: %v", e)
	}
	if len(f.got()) != 0 {
		t.Fatal("a mail was delivered")
	}
	if strings.Contains(e.Error(), "s3cret") {
		t.Fatal("the password is in the error")
	}
}

// The certificate is always checked: a server nobody vouches for gets nothing.
func TestSMTPChecksTheCertificate(t *testing.T) {
	cert, _ := newCert(t)
	for _, mode := range []string{"starttls", "tls"} {
		f := &fakeSMTP{cert: cert, startTLS: true, implicit: mode == "tls"}
		host, port := startSMTP(t, f)
		m := smtpMailer(t, host, port, SMTP{TLS: mode}) // no ca_file: the system's roots do not know it
		_, e := m.Send(context.Background(), thai)
		if e == nil || !strings.Contains(e.Error(), "certificate") {
			t.Errorf("%s: %v", mode, e)
		}
		if len(f.got()) != 0 {
			t.Errorf("%s: a mail was delivered", mode)
		}
	}
}

func TestSMTPWrongPasswordAndRefusedRecipient(t *testing.T) {
	cert, ca := newCert(t)
	f := &fakeSMTP{cert: cert, startTLS: true, auth: "bot:s3cret", refuseRcpt: "lek@corp.example"}
	host, port := startSMTP(t, f)
	bad := smtpMailer(t, host, port, SMTP{Username: "bot", Password: "wrong", CAFile: ca})
	if _, e := bad.Send(context.Background(), thai); e == nil || !strings.Contains(e.Error(), "sign-in") || strings.Contains(e.Error(), "wrong") {
		t.Fatalf("wrong password: %v", e)
	}
	good := smtpMailer(t, host, port, SMTP{Username: "bot", Password: "s3cret", CAFile: ca})
	if _, e := good.Send(context.Background(), thai); e == nil || !strings.Contains(e.Error(), "lek@corp.example") {
		t.Fatalf("refused recipient: %v", e)
	}
	if len(f.got()) != 0 {
		t.Fatal("a message was delivered although a recipient was refused")
	}
}

func TestSMTPUnreachableAndSlowServers(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close() // nothing listens any more
	m := smtpMailer(t, "127.0.0.1", port, SMTP{TLS: "none", Timeout: 2 * time.Second})
	if _, e := m.Send(context.Background(), thai); e == nil || !strings.Contains(e.Error(), "could not reach") {
		t.Fatalf("closed port: %v", e)
	}
	// A server that accepts and never speaks ends at the timeout, not never.
	silent, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { silent.Close() })
	go func() {
		for {
			c, e := silent.Accept()
			if e != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	slow := smtpMailer(t, "127.0.0.1", silent.Addr().(*net.TCPAddr).Port, SMTP{TLS: "none", Timeout: 300 * time.Millisecond})
	start := time.Now()
	if _, e := slow.Send(context.Background(), thai); e == nil {
		t.Fatal("a silent server succeeded")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
}

func TestHTTPTransport(t *testing.T) {
	var hits atomic.Int32
	var got apiEmail
	var contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		contentType = r.Header.Get("Content-Type")
		if r.Method != http.MethodPost || r.URL.Path != "/api/email" || json.NewDecoder(r.Body).Decode(&got) != nil {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, "Success")
	}))
	t.Cleanup(srv.Close)
	m, e := New(Config{Transport: "http", From: "bot@corp.example", AllowedDomains: []string{"corp.example"}, HTTP: HTTP{URL: srv.URL + "/api/email", Token: "tok-123"}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.Send(context.Background(), thai); e != nil {
		t.Fatal(e)
	}
	if contentType != "application/json" || got.Token != "tok-123" || got.FromAddress != "bot@corp.example" || got.Subject != thai.Subject || got.Body != thai.Body ||
		strings.Join(got.ToAddress, ",") != "somchai@corp.example,lek@corp.example" {
		t.Errorf("%q %+v", contentType, got)
	}

	// A refused message never reaches the API.
	hits.Store(0)
	if _, e = m.Send(context.Background(), Message{To: []string{"x@evil.example"}, Subject: "s", Body: "b"}); e == nil || hits.Load() != 0 {
		t.Fatalf("outside domain: %v, %d calls", e, hits.Load())
	}
}

func TestHTTPTransportErrorsDoNotLeakTheToken(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"echoed token": func(w http.ResponseWriter, r *http.Request) {
			var in apiEmail
			_ = json.NewDecoder(r.Body).Decode(&in)
			w.WriteHeader(401)
			_, _ = io.WriteString(w, "invalid token "+in.Token+"\n\nsorry")
		},
		"redirect": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "http://elsewhere.invalid/", 302) },
		"server error": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(500)
			_, _ = io.WriteString(w, strings.Repeat("x", 5000))
		},
	} {
		srv := httptest.NewServer(handler)
		m, _ := New(Config{Transport: "http", From: "bot@corp.example", AllowedDomains: []string{"corp.example"}, HTTP: HTTP{URL: srv.URL + "/api/email", Token: "tok-secret"}})
		_, e := m.Send(context.Background(), thai)
		srv.Close()
		if e == nil || !strings.Contains(e.Error(), "HTTP") || strings.Contains(e.Error(), "tok-secret") || len(e.Error()) > 400 {
			t.Errorf("%s: %v", name, e)
		}
	}
	// And an unreachable API does not echo the request it was sent.
	m, _ := New(Config{Transport: "http", From: "bot@corp.example", AllowedDomains: []string{"corp.example"}, HTTP: HTTP{URL: "http://127.0.0.1:1/api/email", Token: "tok-secret", Timeout: time.Second}})
	if _, e := m.Send(context.Background(), thai); e == nil || strings.Contains(e.Error(), "tok-secret") || !strings.Contains(e.Error(), "could not reach") {
		t.Errorf("unreachable: %v", e)
	}
}

func TestBuildMessageEncodesWhatCouldBreakAHeader(t *testing.T) {
	msg := buildMessage("bot@corp.example", Message{To: []string{"a@corp.example"}, Subject: "แจ้งเตือน: ข้อมูล", Body: "line1\nline2\rline3"}, time.Unix(0, 0).UTC(), "id1")
	if strings.Contains(string(msg), "แจ้งเตือน") {
		t.Error("the subject is not encoded")
	}
	parsed, e := mail.ReadMessage(strings.NewReader(string(msg)))
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := io.ReadAll(parsed.Body)
	body, _ := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(raw), "\r\n", ""))
	if string(body) != "line1\r\nline2\r\nline3" {
		t.Errorf("body line ends: %q", body)
	}
	if strconv.Itoa(len(parsed.Header["To"])) != "1" {
		t.Errorf("To: %v", parsed.Header["To"])
	}
}
