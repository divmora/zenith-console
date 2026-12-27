package notify

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

// How the connection to the mail server is encrypted.
const (
	TLSStartTLS = "starttls" // required, never skipped when the server lacks it
	TLSImplicit = "tls"
	TLSNone     = "none"
)

// Mailer sends email through an SMTP server.
type Mailer struct {
	Addr     string // host:port
	From     mail.Address
	Username string // "" = no authentication
	Password string
	TLS      string
	// Hello is the name the console gives itself (localhost when "").
	Hello string

	tlsConfig *tls.Config // tests
}

// Send sends a plain text email. id makes its Message-ID, so a repeated
// attempt is recognised as the same message.
func (m *Mailer) Send(ctx context.Context, id, to, subject, text string, at time.Time) error {
	rcpt, err := mail.ParseAddress(to)
	if err != nil {
		return final{errors.New("not a valid email address")}
	}
	host, _, err := net.SplitHostPort(m.Addr)
	if err != nil {
		return err
	}
	conf := &tls.Config{}
	if m.tlsConfig != nil {
		conf = m.tlsConfig.Clone()
	}
	conf.ServerName = host

	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", m.Addr)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if end, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(end)
	}
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	if m.TLS == TLSImplicit {
		conn = tls.Client(conn, conf)
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return fmt.Errorf("mail server: %w", err)
	}
	if err := c.Hello(cmp.Or(m.Hello, "localhost")); err != nil {
		return fmt.Errorf("mail server: %w", err)
	}
	if m.TLS == TLSStartTLS {
		if err := c.StartTLS(conf); err != nil {
			return fmt.Errorf("mail server: STARTTLS: %w", err)
		}
	}
	if m.Username != "" {
		auth := smtp.PlainAuth("", m.Username, m.Password, host)
		if ok, mechs := c.Extension("AUTH"); ok && !hasWord(mechs, "PLAIN") && hasWord(mechs, "LOGIN") {
			auth = &loginAuth{m.Username, m.Password}
		}
		if err := c.Auth(auth); err != nil {
			return fmt.Errorf("mail server: sign-in: %w", err)
		}
	}
	if err := c.Mail(m.From.Address); err != nil {
		return fmt.Errorf("mail server: sender: %w", err)
	}
	if err := c.Rcpt(rcpt.Address); err != nil {
		return fmt.Errorf("mail server: recipient: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail server: %w", err)
	}
	if _, err := w.Write(m.compose(id, rcpt.Address, subject, text, at)); err != nil {
		return fmt.Errorf("mail server: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail server: %w", err)
	}
	_ = c.Quit() // accepted already
	return nil
}

func (m *Mailer) compose(id, to, subject, text string, at time.Time) []byte {
	_, domain, _ := strings.Cut(m.From.Address, "@")
	var b bytes.Buffer
	for _, h := range [][2]string{
		{"From", m.From.String()}, {"To", (&mail.Address{Address: to}).String()},
		{"Subject", mime.QEncoding.Encode("utf-8", subject)}, {"Date", at.Format(time.RFC1123Z)},
		{"Message-ID", "<" + id + "@" + domain + ">"}, {"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"}, {"Content-Type", "text/plain; charset=utf-8"}, {"Content-Transfer-Encoding", "quoted-printable"},
	} {
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	b.WriteString("\r\n")
	q := quotedprintable.NewWriter(&b)
	_, _ = q.Write([]byte(strings.ReplaceAll(text, "\n", "\r\n")))
	_ = q.Close()
	return b.Bytes()
}

func hasWord(list, word string) bool {
	for _, w := range strings.Fields(list) {
		if strings.EqualFold(w, word) {
			return true
		}
	}
	return false
}

// loginAuth is AUTH LOGIN, which some servers (Microsoft 365) offer instead of
// PLAIN and net/smtp doesn't have.
type loginAuth struct{ user, password string }

func (a *loginAuth) Start(s *smtp.ServerInfo) (string, []byte, error) {
	if !s.TLS {
		return "", nil, errors.New("the connection is not encrypted")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(prompt []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch p := strings.ToLower(string(prompt)); {
	case strings.HasPrefix(p, "user"):
		return []byte(a.user), nil
	case strings.HasPrefix(p, "pass"):
		return []byte(a.password), nil
	}
	return nil, errors.New("unexpected question from the server")
}
