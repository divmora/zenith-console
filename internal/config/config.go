// Package config loads the console configuration from ZENITH_CONSOLE_*
// environment variables.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/divmora/zenith-console/internal/egress"
	"github.com/divmora/zenith-console/internal/version"
)

// Prefix starts every environment variable the console reads.
const Prefix = "ZENITH_CONSOLE_"

// Config is the runtime configuration of the console.
type Config struct {
	// Addr is the listen address, e.g. ":8080".
	Addr string
	// PublicURL is the externally reachable base URL (scheme and host, no
	// path). The OIDC redirect URL and the CSRF origin check derive from it.
	PublicURL string
	// DatabaseURL is a PostgreSQL connection string.
	DatabaseURL string
	// Secret signs the short-lived sign-in cookie. Generated at startup when
	// unset, which only breaks sign-ins in progress during a restart.
	Secret []byte
	// SecretGenerated reports that Secret was generated, not configured.
	SecretGenerated bool
	// LicenseKey is a Divmora licence key (DIV1 token). Empty runs the free
	// core, or the key stored from the UI.
	LicenseKey string
	// SessionTTL is how long a sign-in lasts.
	SessionTTL time.Duration
	// OIDC configures sign-in.
	OIDC OIDC
	// Sandbox configures where tasks run.
	Sandbox Sandbox
	// TriggerLabel starts a task when added to an issue.
	TriggerLabel string
	// MetricsToken is the bearer token for /metrics ("" = off).
	MetricsToken string
	// SMTP is the mail server for notifications.
	SMTP SMTP
}

// Kube configures the Kubernetes executor.
type Kube struct {
	Kubeconfig       string // "" = in-cluster
	Namespace        string
	ServiceAccount   string
	EphemeralStorage string
	NodeSelector     map[string]string
	Tolerations      []corev1.Toleration
	// CacheClaim is the PersistentVolumeClaim that keeps prepared
	// environments ("" = none are kept).
	CacheClaim string
}

// Sandbox configures the Docker executor that runs zenith for each task.
type Sandbox struct {
	// Docker is the docker CLI to call.
	Docker string
	// Image is the zenith image tasks run in.
	Image string
	// Network is the docker network sandboxes join ("" = docker's default).
	Network string
	// CPUs, Memory and PIDs limit each sandbox container.
	CPUs   string
	Memory string
	PIDs   int
	// TaskTimeout stops a task that runs longer.
	TaskTimeout time.Duration
	// CloneDepth is how many commits of history each clone gets (0 = all).
	CloneDepth int
	// MaxConcurrency caps tasks running at once on top of the licence
	// limit (0 = the licence limit only).
	MaxConcurrency int
	// DefaultModel is the zenith model spec used when a task names none.
	DefaultModel string
	// Executor is "docker" (default) or "kubernetes" (needs the kubernetes
	// licence feature).
	Executor string
	// Kube configures the Kubernetes executor.
	Kube Kube
	// PassEnv names environment variables copied into the agent's sandbox
	// (model provider credentials, ZENITH_MODEL); proxy variables also
	// reach the clone and publishing (see ProxyEnv). Until the model proxy
	// (C4) this is how the agent reaches its model.
	PassEnv []string
	// EgressAllow lists the only hosts sandboxes may reach (empty = no
	// limit). Needs the egress licence feature.
	EgressAllow egress.Allowlist
	// EgressImage is the image the egress proxies run from: the console's.
	EgressImage string
}

// proxyVars are the variables that tell git and zenith which proxy to use.
// Tools disagree on the case, so both count.
var proxyVars = []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"}

// ProxyVar reports whether n says which proxy to use.
func ProxyVar(n string) bool { return slices.Contains(proxyVars, n) }

// ProxyEnv returns the proxy variables listed in PassEnv that are set.
// The clone and publishing need them too; the rest of PassEnv may hold
// model credentials and goes to the agent's own step only.
func (s Sandbox) ProxyEnv(getenv func(string) string) map[string]string {
	env := map[string]string{}
	for _, n := range s.PassEnv {
		if v := getenv(n); v != "" && slices.Contains(proxyVars, n) {
			env[n] = v
		}
	}
	return env
}

// OIDC configures single sign-on. Without a licence, admin_emails become
// admins and member_emails members; nobody else signs in. Domain and group
// rules and the approver role need the sso_rules feature.
type OIDC struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	Scopes       []string
	// GroupsClaim is the ID token claim that lists the user's groups.
	GroupsClaim string
	// RequireEmailVerified: email and domain rules match only addresses the
	// provider marks email_verified (default true). Turn off only for
	// providers that send no such claim and verify every address.
	RequireEmailVerified bool

	AdminEmails    []string
	MemberEmails   []string
	ApproverEmails []string // sso_rules
	AdminGroups    []string // sso_rules
	ApproverGroups []string // sso_rules
	MemberGroups   []string // sso_rules
	MemberDomains  []string // sso_rules
}

// Defaults for optional settings.
const (
	DefaultAddr        = ":8080"
	DefaultSessionTTL  = 12 * time.Hour
	DefaultGroupsClaim = "groups"
	DefaultImage       = "ghcr.io/divmora/zenith:0.5.0"
	DefaultTaskTimeout = time.Hour
	DefaultCPUs        = "2"
	DefaultMemory      = "4g"
	DefaultPIDs        = 1024
	DefaultCloneDepth  = 50
)

// DefaultScopes are requested when OIDC_SCOPES is unset.
var DefaultScopes = []string{"openid", "email", "profile"}

// FromEnv reads the configuration from the process environment.
func FromEnv() (*Config, error) { return Load(os.Getenv) }

// Load reads the configuration through getenv, so tests can supply values.
func Load(getenv func(string) string) (*Config, error) {
	get := func(name string) string { return strings.TrimSpace(getenv(Prefix + name)) }
	c := &Config{
		Addr:         firstNonEmpty(get("ADDR"), DefaultAddr),
		PublicURL:    strings.TrimRight(get("PUBLIC_URL"), "/"),
		DatabaseURL:  get("DATABASE_URL"),
		LicenseKey:   get("LICENSE_KEY"),
		SessionTTL:   DefaultSessionTTL,
		TriggerLabel: firstNonEmpty(get("TRIGGER_LABEL"), "zenith"),
		MetricsToken: get("METRICS_TOKEN"),
		Sandbox: Sandbox{
			Docker:       firstNonEmpty(get("DOCKER"), "docker"),
			Image:        firstNonEmpty(get("ZENITH_IMAGE"), DefaultImage),
			Network:      get("SANDBOX_NETWORK"),
			CPUs:         firstNonEmpty(get("SANDBOX_CPUS"), DefaultCPUs),
			Memory:       firstNonEmpty(get("SANDBOX_MEMORY"), DefaultMemory),
			PIDs:         DefaultPIDs,
			TaskTimeout:  DefaultTaskTimeout,
			CloneDepth:   DefaultCloneDepth,
			DefaultModel: get("DEFAULT_MODEL"),
			PassEnv:      list(get("SANDBOX_PASS_ENV")),
			Executor:     firstNonEmpty(get("EXECUTOR"), "docker"),
			EgressImage:  firstNonEmpty(get("EGRESS_IMAGE"), releasedImage(version.Version)),
			Kube: Kube{
				Kubeconfig:       get("KUBECONFIG"),
				Namespace:        firstNonEmpty(get("KUBE_NAMESPACE"), inClusterNamespace(), "default"),
				ServiceAccount:   get("KUBE_SERVICE_ACCOUNT"),
				EphemeralStorage: firstNonEmpty(get("KUBE_EPHEMERAL_STORAGE"), "10Gi"),
				CacheClaim:       get("KUBE_CACHE_CLAIM"),
			},
		},
		OIDC: OIDC{
			Issuer:               get("OIDC_ISSUER"),
			ClientID:             get("OIDC_CLIENT_ID"),
			ClientSecret:         get("OIDC_CLIENT_SECRET"),
			Scopes:               list(get("OIDC_SCOPES")),
			GroupsClaim:          firstNonEmpty(get("OIDC_GROUPS_CLAIM"), DefaultGroupsClaim),
			RequireEmailVerified: true,
			AdminEmails:          list(get("OIDC_ADMIN_EMAILS")),
			MemberEmails:         list(get("OIDC_MEMBER_EMAILS")),
			ApproverEmails:       list(get("OIDC_APPROVER_EMAILS")),
			AdminGroups:          list(get("OIDC_ADMIN_GROUPS")),
			ApproverGroups:       list(get("OIDC_APPROVER_GROUPS")),
			MemberGroups:         list(get("OIDC_MEMBER_GROUPS")),
			MemberDomains:        list(get("OIDC_MEMBER_DOMAINS")),
		},
	}
	if len(c.OIDC.Scopes) == 0 {
		c.OIDC.Scopes = DefaultScopes
	}

	var errs []error
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New(Prefix+"DATABASE_URL is required (a PostgreSQL connection string)"))
	}
	if c.PublicURL == "" {
		errs = append(errs, errors.New(Prefix+"PUBLIC_URL is required (the URL people open the console at)"))
	} else if u, err := url.Parse(c.PublicURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") {
		errs = append(errs, fmt.Errorf("%sPUBLIC_URL must be http(s)://host[:port] with no path, got %q", Prefix, c.PublicURL))
	}
	if c.OIDC.Issuer == "" || c.OIDC.ClientID == "" {
		errs = append(errs, errors.New(Prefix+"OIDC_ISSUER and "+Prefix+"OIDC_CLIENT_ID are required"))
	}
	o := c.OIDC
	if len(o.AdminEmails)+len(o.MemberEmails)+len(o.ApproverEmails)+len(o.AdminGroups)+len(o.ApproverGroups)+len(o.MemberGroups)+len(o.MemberDomains) == 0 {
		errs = append(errs, errors.New("set at least "+Prefix+"OIDC_ADMIN_EMAILS, or nobody can sign in"))
	}
	if v := get("OIDC_REQUIRE_EMAIL_VERIFIED"); v != "" {
		switch strings.ToLower(v) {
		case "true", "1", "yes":
		case "false", "0", "no":
			c.OIDC.RequireEmailVerified = false
		default:
			errs = append(errs, fmt.Errorf("%sOIDC_REQUIRE_EMAIL_VERIFIED: %q is not true or false", Prefix, v))
		}
	}
	if v := get("TASK_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute {
			errs = append(errs, fmt.Errorf("%sTASK_TIMEOUT: %q is not a duration of at least 1m", Prefix, v))
		} else {
			c.Sandbox.TaskTimeout = d
		}
	}
	for name, dst := range map[string]*int{"SANDBOX_PIDS": &c.Sandbox.PIDs, "MAX_CONCURRENCY": &c.Sandbox.MaxConcurrency, "CLONE_DEPTH": &c.Sandbox.CloneDepth} {
		if v := get(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				errs = append(errs, fmt.Errorf("%s%s: %q is not a whole number", Prefix, name, v))
			} else {
				*dst = n
			}
		}
	}
	var err error
	if c.SMTP, err = smtp(get); err != nil {
		errs = append(errs, err)
	}
	if c.MetricsToken != "" && len(c.MetricsToken) < 16 {
		errs = append(errs, errors.New(Prefix+"METRICS_TOKEN must be at least 16 characters"))
	}
	if c.Sandbox.Executor != "docker" && c.Sandbox.Executor != "kubernetes" {
		errs = append(errs, fmt.Errorf("%sEXECUTOR must be docker or kubernetes, got %q", Prefix, c.Sandbox.Executor))
	}
	if v := get("SANDBOX_EGRESS_ALLOW"); v != "" {
		var err error
		sb := &c.Sandbox
		if sb.EgressAllow, err = egress.Parse(list(v)); err != nil {
			errs = append(errs, fmt.Errorf("%sSANDBOX_EGRESS_ALLOW: %w", Prefix, err))
		} else if sb.EgressAllow.Empty() {
			errs = append(errs, fmt.Errorf("%sSANDBOX_EGRESS_ALLOW names no host", Prefix))
		}
		if sb.EgressImage == "" {
			errs = append(errs, fmt.Errorf("%sSANDBOX_EGRESS_ALLOW needs %sEGRESS_IMAGE, the console's own image: this is not a released build", Prefix, Prefix))
		}
		if n := sb.Network; sb.Executor == "docker" && (n == "host" || n == "none" || strings.HasPrefix(n, "container:")) {
			errs = append(errs, fmt.Errorf("%sSANDBOX_EGRESS_ALLOW doesn't work with %sSANDBOX_NETWORK=%s: name a bridge network or leave it unset", Prefix, Prefix, n))
		}
	}
	if v := get("KUBE_NODE_SELECTOR"); v != "" {
		c.Sandbox.Kube.NodeSelector = map[string]string{}
		for _, kv := range list(v) {
			k, val, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				errs = append(errs, fmt.Errorf("%sKUBE_NODE_SELECTOR: %q is not key=value", Prefix, kv))
				continue
			}
			c.Sandbox.Kube.NodeSelector[k] = val
		}
	}
	if v := get("KUBE_TOLERATIONS"); v != "" {
		var err error
		if c.Sandbox.Kube.Tolerations, err = tolerations(v); err != nil {
			errs = append(errs, fmt.Errorf("%sKUBE_TOLERATIONS: %w", Prefix, err))
		}
	}
	for _, n := range c.Sandbox.PassEnv {
		if !EnvName(n) {
			errs = append(errs, fmt.Errorf("%sSANDBOX_PASS_ENV: %q is not an environment variable name the console may pass on", Prefix, n))
		}
	}
	if v := get("SESSION_TTL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute {
			errs = append(errs, fmt.Errorf("%sSESSION_TTL: %q is not a duration of at least 1m", Prefix, v))
		} else {
			c.SessionTTL = d
		}
	}
	if s := get("SECRET"); s != "" {
		if len(s) < 32 {
			errs = append(errs, errors.New(Prefix+"SECRET must be at least 32 characters"))
		}
		c.Secret = []byte(s)
	} else {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			errs = append(errs, fmt.Errorf("generate secret: %w", err))
		}
		c.Secret = []byte(hex.EncodeToString(b))
		c.SecretGenerated = true
	}
	if c.LicenseKey == "" {
		if f := get("LICENSE_FILE"); f != "" {
			b, err := os.ReadFile(f)
			if err != nil {
				errs = append(errs, fmt.Errorf("%sLICENSE_FILE: %w", Prefix, err))
			} else {
				c.LicenseKey = strings.TrimSpace(string(b))
			}
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return c, nil
}

// DatabaseURLFromEnv returns only the database URL, for `migrate`.
func DatabaseURLFromEnv() (string, error) {
	u := strings.TrimSpace(os.Getenv(Prefix + "DATABASE_URL"))
	if u == "" {
		return "", errors.New(Prefix + "DATABASE_URL is required")
	}
	return u, nil
}

// releasedImage is the console image of a released version, "" for a
// development build.
func releasedImage(v string) string {
	if v == "" || strings.Contains(v, "-") {
		return ""
	}
	return "ghcr.io/divmora/zenith-console:" + strings.TrimPrefix(v, "v")
}

// inClusterNamespace is the console's own namespace when it runs in a pod.
func inClusterNamespace() string {
	b, err := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/namespace")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// envName is an environment variable name.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// EnvName reports whether n is a variable the console may read for a
// code host token or pass to a sandbox: a valid name, and none of the
// console's own settings.
func EnvName(n string) bool { return envName.MatchString(n) && !strings.HasPrefix(n, Prefix) }

// list splits a comma- or space-separated value.
func list(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' })
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
