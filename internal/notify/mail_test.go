package notify

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"
	"time"
)

// smtpServer is a small SMTP server for one connection. It offers the login
// methods in auth once the connection is encrypted.
type smtpServer struct {
	addr     string
	conf     *tls.Config
	roots    *x509.CertPool
	implicit bool
	starttls bool
	auth     string
	refuse   string // answer to RCPT

	done  chan struct{}
	creds string
	from  string
	to    string
	tls   bool
	data  string
}

func (s *smtpServer) start(t *testing.T) {
	t.Helper()
	ts := httptest.NewTLSServer(nil) // for its certificate, valid for 127.0.0.1
	s.conf = &tls.Config{Certificates: ts.TLS.Certificates}
	s.roots = x509.NewCertPool()
	s.roots.AddCert(ts.Certificate())
	ts.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.addr, s.done = ln.Addr().String(), make(chan struct{})
	t.Cleanup(func() { _ = ln.Close(); <-s.done })
	go func() {
		defer close(s.done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		if s.implicit {
			c, s.tls = tls.Server(c, s.conf), true
		}
		s.serve(c)
	}()
}

func (s *smtpServer) serve(c net.Conn) {
	r := bufio.NewReader(c)
	say := func(f string, a ...any) { _, _ = fmt.Fprintf(c, f+"\r\n", a...) }
	ask := func(q string) string {
		say("334 %s", base64.StdEncoding.EncodeToString([]byte(q)))
		l, _ := r.ReadString('\n')
		b, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(l))
		return string(b)
	}
	say("220 test")
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			return
		}
		l = strings.TrimSpace(l)
		switch verb, _, _ := strings.Cut(strings.ToUpper(l), " "); verb {
		case "EHLO":
			say("250-test")
			if s.starttls && !s.tls {
				say("250-STARTTLS")
			}
			if s.auth != "" && s.tls {
				say("250-AUTH %s", s.auth)
			}
			say("250 8BITMIME")
		case "STARTTLS":
			if !s.starttls {
				say("502 not here")
				continue
			}
			say("220 go")
			c, s.tls = tls.Server(c, s.conf), true
			r = bufio.NewReader(c)
		case "AUTH":
			f := strings.Fields(l)
			if f[1] == "LOGIN" {
				s.creds = "login:" + ask("Username:") + ":" + ask("Password:")
			} else {
				b, _ := base64.StdEncoding.DecodeString(f[2])
				s.creds = "plain" + strings.ReplaceAll(string(b), "\x00", ":")
			}
			say("235 ok")
		case "MAIL":
			s.from = l
			say("250 ok")
		case "RCPT":
			s.to = l
			if s.refuse != "" {
				say("%s", s.refuse)
				continue
			}
			say("250 ok")
		case "DATA":
			say("354 go")
			for {
				l, err := r.ReadString('\n')
				if err != nil || l == ".\r\n" {
					break
				}
				s.data += strings.TrimPrefix(l, ".")
			}
			say("250 ok")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("500 what")
		}
	}
}

func (s *smtpServer) send(t *testing.T, mode, user string) error {
	t.Helper()
	m := &Mailer{Addr: s.addr, From: mail.Address{Name: "Zenith", Address: "zenith@example.com"}, TLS: mode, Username: user, Password: "pw", Hello: "console.example.com", tlsConfig: &tls.Config{RootCAs: s.roots}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return m.Send(ctx, "id-1", "asha@example.com", "[Zenith] A plan for größe/api", "Hello ü\n.dot\n"+strings.Repeat("long ", 40)+"\n", time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC))
}

func TestMail(t *testing.T) {
	for name, c := range map[string]struct {
		srv              smtpServer
		mode, user, cred string
	}{
		"starttls, plain": {smtpServer{starttls: true, auth: "LOGIN PLAIN"}, TLSStartTLS, "u", "plain:u:pw"},
		"starttls, login": {smtpServer{starttls: true, auth: "LOGIN XOAUTH2"}, TLSStartTLS, "u", "login:u:pw"},
		"implicit tls":    {smtpServer{implicit: true, auth: "PLAIN"}, TLSImplicit, "u", "plain:u:pw"},
		"internal relay":  {smtpServer{}, TLSNone, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := &c.srv
			s.start(t)
			if err := s.send(t, c.mode, c.user); err != nil {
				t.Fatal(err)
			}
			<-s.done
			if s.creds != c.cred || s.tls != (c.mode != TLSNone) || !strings.HasPrefix(s.from, "MAIL FROM:<zenith@example.com>") || s.to != "RCPT TO:<asha@example.com>" {
				t.Errorf("creds %q, tls %v, from %q, to %q", s.creds, s.tls, s.from, s.to)
			}
			msg, err := mail.ReadMessage(strings.NewReader(s.data))
			if err != nil {
				t.Fatal(err)
			}
			if h := msg.Header; h.Get("Message-ID") != "<id-1@example.com>" || h.Get("To") != "<asha@example.com>" || h.Get("From") != `"Zenith" <zenith@example.com>` ||
				!strings.HasPrefix(h.Get("Subject"), "=?utf-8?q?") || h.Get("Auto-Submitted") != "auto-generated" {
				t.Errorf("headers = %v", h)
			}
			if b, _ := io.ReadAll(quotedprintable.NewReader(msg.Body)); !strings.HasPrefix(string(b), "Hello ü\r\n.dot\r\nlong long") {
				t.Errorf("body = %q", b)
			}
		})
	}
}

func TestMailRefusals(t *testing.T) {
	// A server without STARTTLS never gets the message, let alone a password.
	s := &smtpServer{auth: "PLAIN"}
	s.start(t)
	if err := s.send(t, TLSStartTLS, "u"); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("no STARTTLS: %v", err)
	}
	if <-s.done; s.creds != "" || s.from != "" {
		t.Errorf("sent in the clear: %q %q", s.creds, s.from)
	}
	s = &smtpServer{refuse: "550 no such user"}
	s.start(t)
	if err := s.send(t, TLSNone, ""); err == nil || !strings.Contains(err.Error(), "no such user") {
		t.Errorf("refused recipient: %v", err)
	}
	if err := (&Mailer{Addr: "127.0.0.1:1"}).Send(context.Background(), "i", "a@example.com\r\nBcc: b@example.com", "s", "t", time.Now()); err == nil || !strings.Contains(err.Error(), "not a valid") {
		t.Errorf("header injection: %v", err)
	}
}
