package mailer

import (
	"strings"
	"testing"
)

func policy() Policy {
	return Policy{From: "bot@corp.example", AllowedDomains: []string{"corp.example", "*.dept.example"}, MaxRecipients: 3}
}

func TestPolicyAcceptsOrdinaryMail(t *testing.T) {
	got, e := policy().Check(Message{
		To:      []string{" Somchai@CORP.example ", "somchai@corp.example", "lek@a.dept.example"},
		Subject: "  สรุปงานวันนี้  ",
		Body:    "สวัสดีครับ\nรายงานแนบด้านล่าง",
	})
	if e != nil {
		t.Fatal(e)
	}
	// Domains lower-cased, duplicates dropped, subject trimmed; the local part keeps its case.
	if strings.Join(got.To, ",") != "Somchai@corp.example,lek@a.dept.example" || got.Subject != "สรุปงานวันนี้" {
		t.Fatalf("%+v", got)
	}
}

func TestPolicyRefuses(t *testing.T) {
	ok := Message{To: []string{"a@corp.example"}, Subject: "hi", Body: "text"}
	with := func(f func(*Message)) Message {
		m := ok
		m.To = append([]string(nil), ok.To...)
		f(&m)
		return m
	}
	for name, m := range map[string]Message{
		"no recipient": with(func(m *Message) { m.To = nil }),
		"too many": with(func(m *Message) {
			m.To = []string{"a@corp.example", "b@corp.example", "c@corp.example", "d@corp.example"}
		}),
		"outside domain":         with(func(m *Message) { m.To = []string{"x@evil.example"} }),
		"look-alike domain":      with(func(m *Message) { m.To = []string{"x@corp.example.evil.test"} }),
		"suffix without a dot":   with(func(m *Message) { m.To = []string{"x@evildept.example"} }),
		"the bare wildcard base": with(func(m *Message) { m.To = []string{"x@dept.example"} }),
		"one bad among good":     with(func(m *Message) { m.To = []string{"a@corp.example", "x@evil.example"} }),
		"display name":           with(func(m *Message) { m.To = []string{"Boss <a@corp.example>"} }),
		"quoted local part":      with(func(m *Message) { m.To = []string{`"a b"@corp.example`} }),
		"comment":                with(func(m *Message) { m.To = []string{"a@corp.example (boss)"} }),
		"header injection in To": with(func(m *Message) { m.To = []string{"a@corp.example\r\nBcc: x@evil.example"} }),
		"newline in To":          with(func(m *Message) { m.To = []string{"a@corp.example\nBcc:x@evil.example"} }),
		"two addresses in one":   with(func(m *Message) { m.To = []string{"a@corp.example,x@evil.example"} }),
		"semicolon list":         with(func(m *Message) { m.To = []string{"a@corp.example;x@evil.example"} }),
		"no domain dot":          with(func(m *Message) { m.To = []string{"a@corp"} }),
		"non-ASCII address":      with(func(m *Message) { m.To = []string{"ก@corp.example"} }),
		"empty address":          with(func(m *Message) { m.To = []string{"  "} }),
		"empty subject":          with(func(m *Message) { m.Subject = "  " }),
		"newline in subject":     with(func(m *Message) { m.Subject = "hi\r\nBcc: x@evil.example" }),
		"control in subject":     with(func(m *Message) { m.Subject = "hi\x00" }),
		"long subject":           with(func(m *Message) { m.Subject = strings.Repeat("a", maxSubjectBytes+1) }),
		"empty body":             with(func(m *Message) { m.Body = " \n " }),
		"NUL in body":            with(func(m *Message) { m.Body = "a\x00b" }),
		"invalid UTF-8 in body":  with(func(m *Message) { m.Body = "a\xffb" }),
		"long body":              with(func(m *Message) { m.Body = strings.Repeat("a", maxBodyBytes+1) }),
	} {
		if _, e := policy().Check(m); e == nil {
			t.Errorf("%s was accepted", name)
		} else if _, isPolicy := e.(*PolicyError); !isPolicy {
			t.Errorf("%s: %T is not a *PolicyError", name, e)
		}
	}
	// Nobody is allowed unless the operator says so.
	if _, e := (Policy{From: "bot@corp.example"}).Check(ok); e == nil {
		t.Error("an empty allow-list let mail through")
	}
}

func TestConfigValidation(t *testing.T) {
	smtp := SMTP{Host: "smtp.corp.example"}
	good := Config{From: "bot@corp.example", AllowedDomains: []string{"corp.example"}, SMTP: smtp}
	if e := good.Validate(); e != nil {
		t.Fatal(e)
	}
	for name, c := range map[string]Config{
		"no sender":           {AllowedDomains: good.AllowedDomains, SMTP: smtp},
		"sender with a name":  {From: "Bot <bot@corp.example>", AllowedDomains: good.AllowedDomains, SMTP: smtp},
		"nobody allowed":      {From: good.From, SMTP: smtp},
		"a domain with @":     {From: good.From, AllowedDomains: []string{"@corp.example"}, SMTP: smtp},
		"too many recipients": {From: good.From, AllowedDomains: good.AllowedDomains, MaxRecipients: 1000, SMTP: smtp},
		"unknown transport":   {Transport: "pigeon", From: good.From, AllowedDomains: good.AllowedDomains, SMTP: smtp},
		"no smtp host":        {From: good.From, AllowedDomains: good.AllowedDomains},
		"password in the clear": {From: good.From, AllowedDomains: good.AllowedDomains,
			SMTP: SMTP{Host: "smtp.corp.example", TLS: "none", Username: "u", Password: "p"}},
		"username alone": {From: good.From, AllowedDomains: good.AllowedDomains, SMTP: SMTP{Host: "smtp.corp.example", Username: "u"}},
		"unknown tls":    {From: good.From, AllowedDomains: good.AllowedDomains, SMTP: SMTP{Host: "smtp.corp.example", TLS: "maybe"}},
		"http without token": {Transport: "http", From: good.From, AllowedDomains: good.AllowedDomains,
			HTTP: HTTP{URL: "http://mail.internal:7000/api/email"}},
		"http bad url":      {Transport: "http", From: good.From, AllowedDomains: good.AllowedDomains, HTTP: HTTP{URL: "ftp://x", Token: "t"}},
		"http url with key": {Transport: "http", From: good.From, AllowedDomains: good.AllowedDomains, HTTP: HTTP{URL: "http://u:p@x/api", Token: "t"}},
	} {
		if e := c.Validate(); e == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	web := Config{Transport: "http", From: good.From, AllowedDomains: good.AllowedDomains, HTTP: HTTP{URL: "http://mail.internal:7000/api/email", Token: "t"}}
	if e := web.Validate(); e != nil {
		t.Errorf("a valid http configuration: %v", e)
	}
	if (SMTP{}).port() != 587 || (SMTP{TLS: "tls"}).port() != 465 || (SMTP{TLS: "none"}).port() != 25 || (SMTP{TLS: "none", Port: 2525}).port() != 2525 {
		t.Error("default ports")
	}
}

func TestDefaultSenderNeedsSendingAsTheUser(t *testing.T) {
	base := Config{Transport: "http", From: "bot@corp.example", AllowedDomains: []string{"corp.example"}, HTTP: HTTP{URL: "http://mail.corp.example/api", Token: "t"}}
	for name, tc := range map[string]struct {
		allow   bool
		sender  string
		wantErr bool
	}{
		"unset":                   {false, "", false},
		"system":                  {false, "system", false},
		"user without the switch": {false, "user", true},
		"user with the switch":    {true, "user", false},
		"something else":          {true, "nobody", true},
	} {
		c := base
		c.AllowSendAsUser, c.DefaultSender = tc.allow, tc.sender
		if e := c.Validate(); (e != nil) != tc.wantErr {
			t.Errorf("%s: %v", name, e)
		}
	}
	c := base
	c.AllowSendAsUser, c.DefaultSender = true, "user"
	m, e := New(c)
	if e != nil || !m.DefaultsToUser() || !m.CanSendAs("a@corp.example") || m.CanSendAs("a@evil.example") || m.CanSendAs("") {
		t.Fatalf("mailer: %v", e)
	}
	c.AllowSendAsUser, c.DefaultSender = false, ""
	if m, _ = New(c); m.DefaultsToUser() || m.CanSendAs("a@corp.example") {
		t.Fatal("sending as the user is on by itself")
	}
}
