package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/version"
)

// EnvPrefix starts the names of the variables that channels may use, so a
// channel can't be pointed at the console's other secrets.
const EnvPrefix = "ZENITH_NOTIFY_"

const minSecret = 16

var envRE = regexp.MustCompile(`^` + EnvPrefix + `[A-Z0-9_]{1,80}$`)

// ValidEnv reports whether a channel may name the variable.
func ValidEnv(name string) bool { return envRE.MatchString(name) }

// CheckChannel says what keeps a channel from working: its variables are
// missing or wrong. The error never has their values.
func CheckChannel(c store.NotificationChannel, getenv func(string) string) error {
	_, _, err := target(c, getenv)
	return err
}

func target(c store.NotificationChannel, getenv func(string) string) (address string, key []byte, err error) {
	address = strings.TrimSpace(getenv(c.URLEnv))
	if address == "" {
		return "", nil, errors.New(c.URLEnv + " is not set in the console's environment")
	}
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && (u.Scheme != "http" || !loopback(u.Hostname())) {
		return "", nil, errors.New(c.URLEnv + " must be an https:// address")
	}
	if c.Kind != store.ChannelWebhook {
		return address, nil, nil
	}
	secret := strings.TrimSpace(getenv(c.SecretEnv))
	if secret == "" {
		return "", nil, errors.New(c.SecretEnv + " is not set in the console's environment")
	}
	key = []byte(secret)
	// The form that Standard Webhooks libraries expect.
	if enc, ok := strings.CutPrefix(secret, "whsec_"); ok {
		if key, err = base64.StdEncoding.DecodeString(enc); err != nil {
			return "", nil, errors.New(c.SecretEnv + " starts with whsec_, but the rest is not base64")
		}
	}
	if len(key) < minSecret {
		return "", nil, fmt.Errorf("%s must be a random secret of %d or more characters", c.SecretEnv, minSecret)
	}
	return address, key, nil
}

func loopback(host string) bool { return host == "localhost" || host == "127.0.0.1" || host == "::1" }

// sign makes the webhook-signature of the Standard Webhooks specification.
func sign(key []byte, id, timestamp string, body []byte) string {
	m := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(m, "%s.%s.%s", id, timestamp, body)
	return "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
}

func (n *Notifier) post(ctx context.Context, c store.NotificationChannel, d store.Notification, m Message) error {
	address, key, err := target(c, n.Getenv)
	if err != nil {
		return err
	}
	var body []byte
	if c.Kind == store.ChannelSlack {
		body, _ = json.Marshal(map[string]string{"text": m.slack()})
	} else {
		body, _ = json.Marshal(struct {
			ID        string    `json:"id"`
			CreatedAt time.Time `json:"created_at"`
			Text      string    `json:"text"`
			Message
		}{d.ID, d.CreatedAt.UTC(), m.headline(), m})
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return errors.New(c.URLEnv + " is not a valid address")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "zenith-console/"+version.Version)
	if key != nil {
		ts := strconv.FormatInt(n.Now().Unix(), 10)
		req.Header.Set("webhook-id", d.ID)
		req.Header.Set("webhook-timestamp", ts)
		req.Header.Set("webhook-signature", sign(key, d.ID, ts, body))
	}
	resp, err := n.HTTP.Do(req)
	if err != nil {
		// url.Error names the address, which is a credential.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return errors.New(hide(err.Error(), address))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 == 2 {
		return nil
	}
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	problem := fmt.Sprintf("the receiver answered %d", resp.StatusCode)
	if s := strings.Join(strings.Fields(strings.ToValidUTF8(string(answer), "")), " "); s != "" {
		problem += ": " + truncate(hide(s, address), 200)
	}
	err = errors.New(strings.ReplaceAll(problem, "\x00", ""))
	if sec, aerr := strconv.Atoi(resp.Header.Get("Retry-After")); aerr == nil && sec > 0 {
		return later{err, time.Duration(min(sec, 1<<20)) * time.Second}
	}
	return err
}

// hide removes the channel's address, and its path alone, from text.
func hide(text, address string) string {
	text = strings.ReplaceAll(text, address, "[address]")
	if u, err := url.Parse(address); err == nil && len(u.RequestURI()) > 1 {
		text = strings.ReplaceAll(text, u.RequestURI(), "[address]")
	}
	return text
}
