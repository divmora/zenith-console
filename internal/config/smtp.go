package config

import (
	"errors"
	"fmt"
	"net"
	"net/mail"
	"strconv"
	"strings"
)

// SMTP is the mail server for notifications.
type SMTP struct {
	Addr     string // host:port; "" = no email
	From     mail.Address
	Username string
	Password string
	TLS      string // starttls, tls or none
}

// smtp reads the ZENITH_CONSOLE_SMTP_* settings.
func smtp(get func(string) string) (SMTP, error) {
	s := SMTP{Addr: get("SMTP_ADDR"), Username: get("SMTP_USERNAME"), Password: get("SMTP_PASSWORD"), TLS: strings.ToLower(get("SMTP_TLS"))}
	from := get("SMTP_FROM")
	if s.Addr == "" {
		if from != "" || s.Username != "" || s.Password != "" || s.TLS != "" {
			return SMTP{}, errors.New(Prefix + "SMTP_ADDR is required when another SMTP setting is set")
		}
		return SMTP{}, nil
	}
	var errs []error
	host, port, err := net.SplitHostPort(s.Addr)
	if n, perr := strconv.Atoi(port); err != nil || host == "" || perr != nil || n < 1 || n > 65535 {
		errs = append(errs, fmt.Errorf("%sSMTP_ADDR must be host:port, e.g. smtp.example.com:587, got %q", Prefix, s.Addr))
	}
	if a, err := mail.ParseAddress(from); err != nil {
		errs = append(errs, errors.New(Prefix+"SMTP_FROM must be an email address, e.g. Zenith <zenith@example.com>"))
	} else {
		s.From = *a
	}
	switch s.TLS {
	case "":
		s.TLS = "starttls"
		if port == "465" {
			s.TLS = "tls"
		}
	case "starttls", "tls":
	case "none":
		if s.Username != "" {
			errs = append(errs, errors.New(Prefix+"SMTP_TLS=none would send the password in the clear: use starttls or tls, or unset "+Prefix+"SMTP_USERNAME"))
		}
	default:
		errs = append(errs, fmt.Errorf("%sSMTP_TLS must be starttls, tls or none, got %q", Prefix, s.TLS))
	}
	if (s.Username == "") != (s.Password == "") {
		errs = append(errs, errors.New(Prefix+"SMTP_USERNAME and "+Prefix+"SMTP_PASSWORD go together"))
	}
	return s, errors.Join(errs...)
}
