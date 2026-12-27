package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/version"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func valid() map[string]string {
	return map[string]string{
		"ZENITH_CONSOLE_DATABASE_URL":      "postgres://zc@localhost/zc",
		"ZENITH_CONSOLE_PUBLIC_URL":        "https://zenith.example.com/",
		"ZENITH_CONSOLE_OIDC_ISSUER":       "https://idp.example.com",
		"ZENITH_CONSOLE_OIDC_CLIENT_ID":    "zc",
		"ZENITH_CONSOLE_OIDC_ADMIN_EMAILS": "a@example.com, b@example.com",
	}
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(valid()))
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != DefaultAddr || c.PublicURL != "https://zenith.example.com" || c.SessionTTL != DefaultSessionTTL {
		t.Errorf("defaults: %+v", c)
	}
	if !reflect.DeepEqual(c.OIDC.AdminEmails, []string{"a@example.com", "b@example.com"}) {
		t.Errorf("AdminEmails = %q", c.OIDC.AdminEmails)
	}
	if !reflect.DeepEqual(c.OIDC.Scopes, DefaultScopes) || c.OIDC.GroupsClaim != "groups" || !c.OIDC.RequireEmailVerified {
		t.Errorf("OIDC defaults: %+v", c.OIDC)
	}
	if !c.SecretGenerated || len(c.Secret) < 32 {
		t.Error("a secret should be generated")
	}
}

func TestOverrides(t *testing.T) {
	m := valid()
	m["ZENITH_CONSOLE_SESSION_TTL"] = "2h"
	m["ZENITH_CONSOLE_SECRET"] = strings.Repeat("s", 32)
	m["ZENITH_CONSOLE_OIDC_REQUIRE_EMAIL_VERIFIED"] = "false"
	m["ZENITH_CONSOLE_OIDC_SCOPES"] = "openid email groups"
	c, err := Load(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.SessionTTL != 2*time.Hour || c.SecretGenerated || c.OIDC.RequireEmailVerified || len(c.OIDC.Scopes) != 3 {
		t.Errorf("overrides: %+v", c)
	}
}

func TestSMTP(t *testing.T) {
	base := map[string]string{"SMTP_ADDR": "smtp.example.com:587", "SMTP_FROM": "Zenith <zenith@example.com>", "SMTP_USERNAME": "u", "SMTP_PASSWORD": "p"}
	for name, c := range map[string]struct {
		set       map[string]string
		tls, want string
	}{
		"defaults":          {nil, "starttls", ""},
		"port 465":          {map[string]string{"SMTP_ADDR": "smtp.example.com:465"}, "tls", ""},
		"relay":             {map[string]string{"SMTP_TLS": "none", "SMTP_USERNAME": "", "SMTP_PASSWORD": ""}, "none", ""},
		"password unsafe":   {map[string]string{"SMTP_TLS": "none"}, "", "in the clear"},
		"no port":           {map[string]string{"SMTP_ADDR": "smtp.example.com"}, "", "host:port"},
		"no sender":         {map[string]string{"SMTP_FROM": ""}, "", "SMTP_FROM must be"},
		"no password":       {map[string]string{"SMTP_PASSWORD": ""}, "", "go together"},
		"unknown mode":      {map[string]string{"SMTP_TLS": "ssl"}, "", "must be starttls"},
		"sender, no server": {map[string]string{"SMTP_ADDR": ""}, "", "SMTP_ADDR is required"},
	} {
		m := valid()
		for _, set := range []map[string]string{base, c.set} {
			for k, v := range set {
				m[Prefix+k] = v
			}
		}
		got, err := Load(env(m))
		if c.want != "" {
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if got.SMTP.TLS != c.tls || got.SMTP.From.Address != "zenith@example.com" {
			t.Errorf("%s: %+v", name, got.SMTP)
		}
	}
	if c, err := Load(env(valid())); err != nil || c.SMTP.Addr != "" {
		t.Errorf("without a mail server: %+v, %v", c, err)
	}
}

func TestErrors(t *testing.T) {
	tests := map[string]struct {
		set  map[string]string
		want string
	}{
		"no database":   {map[string]string{"ZENITH_CONSOLE_DATABASE_URL": ""}, "DATABASE_URL is required"},
		"no public url": {map[string]string{"ZENITH_CONSOLE_PUBLIC_URL": ""}, "PUBLIC_URL is required"},
		"url with path": {map[string]string{"ZENITH_CONSOLE_PUBLIC_URL": "https://x.example.com/console"}, "no path"},
		"bad scheme":    {map[string]string{"ZENITH_CONSOLE_PUBLIC_URL": "ftp://x"}, "PUBLIC_URL must be"},
		"no issuer":     {map[string]string{"ZENITH_CONSOLE_OIDC_ISSUER": ""}, "OIDC_ISSUER"},
		"nobody":        {map[string]string{"ZENITH_CONSOLE_OIDC_ADMIN_EMAILS": ""}, "nobody can sign in"},
		"short secret":  {map[string]string{"ZENITH_CONSOLE_SECRET": "short"}, "at least 32"},
		"bad ttl":       {map[string]string{"ZENITH_CONSOLE_SESSION_TTL": "5s"}, "SESSION_TTL"},
		"bad bool":      {map[string]string{"ZENITH_CONSOLE_OIDC_REQUIRE_EMAIL_VERIFIED": "maybe"}, "not true or false"},
		"bad egress":    {map[string]string{"ZENITH_CONSOLE_SANDBOX_EGRESS_ALLOW": "github.com,https://x.example.com"}, "SANDBOX_EGRESS_ALLOW: \"https://x.example.com\""},
		"empty egress":  {map[string]string{"ZENITH_CONSOLE_SANDBOX_EGRESS_ALLOW": ","}, "names no host"},
		"host network":  {map[string]string{"ZENITH_CONSOLE_SANDBOX_EGRESS_ALLOW": "github.com", "ZENITH_CONSOLE_SANDBOX_NETWORK": "host"}, "SANDBOX_NETWORK=host"},
		"missing file":  {map[string]string{"ZENITH_CONSOLE_LICENSE_FILE": "/nonexistent/key"}, "LICENSE_FILE"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			m := valid()
			for k, v := range tt.set {
				m[k] = v
			}
			_, err := Load(env(m))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestLicenseFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, []byte("DIV1.abc.def\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := valid()
	m["ZENITH_CONSOLE_LICENSE_FILE"] = p
	c, err := Load(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.LicenseKey != "DIV1.abc.def" {
		t.Errorf("LicenseKey = %q", c.LicenseKey)
	}
	m["ZENITH_CONSOLE_LICENSE_KEY"] = "DIV1.env"
	if c, _ = Load(env(m)); c.LicenseKey != "DIV1.env" {
		t.Errorf("the env key should win over the file, got %q", c.LicenseKey)
	}
}

func TestSandbox(t *testing.T) {
	c, err := Load(env(valid()))
	if err != nil {
		t.Fatal(err)
	}
	if c.Sandbox.Image != DefaultImage || c.Sandbox.Docker != "docker" || c.Sandbox.TaskTimeout != DefaultTaskTimeout ||
		c.Sandbox.PIDs != DefaultPIDs || c.Sandbox.MaxConcurrency != 0 || c.Sandbox.CloneDepth != DefaultCloneDepth {
		t.Errorf("sandbox defaults: %+v", c.Sandbox)
	}
	m := valid()
	m["ZENITH_CONSOLE_SANDBOX_PASS_ENV"] = "AWS_REGION, ZENITH_MODEL"
	m["ZENITH_CONSOLE_MAX_CONCURRENCY"] = "3"
	m["ZENITH_CONSOLE_TASK_TIMEOUT"] = "30m"
	m["ZENITH_CONSOLE_CLONE_DEPTH"] = "0"
	if c, err = Load(env(m)); err != nil {
		t.Fatal(err)
	}
	if len(c.Sandbox.PassEnv) != 2 || c.Sandbox.MaxConcurrency != 3 || c.Sandbox.TaskTimeout != 30*time.Minute || c.Sandbox.CloneDepth != 0 {
		t.Errorf("sandbox overrides: %+v", c.Sandbox)
	}
	for _, bad := range []map[string]string{
		{"ZENITH_CONSOLE_SANDBOX_PASS_ENV": "ZENITH_CONSOLE_SECRET"},
		{"ZENITH_CONSOLE_SANDBOX_PASS_ENV": "A-B"},
		{"ZENITH_CONSOLE_MAX_CONCURRENCY": "-1"},
		{"ZENITH_CONSOLE_TASK_TIMEOUT": "10s"},
		{"ZENITH_CONSOLE_CLONE_DEPTH": "-1"},
	} {
		m := valid()
		for k, v := range bad {
			m[k] = v
		}
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%v should be refused", bad)
		}
	}
}

func TestExecutorSettings(t *testing.T) {
	c, err := Load(env(valid()))
	if err != nil || c.Sandbox.Executor != "docker" || c.Sandbox.Kube.EphemeralStorage != "10Gi" || c.Sandbox.Kube.Namespace == "" {
		t.Fatalf("defaults: %+v %v", c.Sandbox, err)
	}
	m := valid()
	m["ZENITH_CONSOLE_EXECUTOR"] = "kubernetes"
	m["ZENITH_CONSOLE_KUBE_NAMESPACE"] = "zenith"
	m["ZENITH_CONSOLE_KUBE_NODE_SELECTOR"] = "pool=agents, zone=a"
	if c, err = Load(env(m)); err != nil || c.Sandbox.Kube.Namespace != "zenith" || c.Sandbox.Kube.NodeSelector["zone"] != "a" {
		t.Errorf("kubernetes: %+v %v", c.Sandbox.Kube, err)
	}
	for _, bad := range []map[string]string{{"ZENITH_CONSOLE_EXECUTOR": "local"}, {"ZENITH_CONSOLE_KUBE_NODE_SELECTOR": "pool"}} {
		m := valid()
		for k, v := range bad {
			m[k] = v
		}
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestProxyEnv(t *testing.T) {
	vars := map[string]string{"HTTPS_PROXY": "http://proxy:3128", "no_proxy": ".internal", "HTTP_PROXY": "http://unlisted:3128",
		"AWS_SECRET_ACCESS_KEY": "aws-secret"}
	sb := Sandbox{PassEnv: []string{"AWS_SECRET_ACCESS_KEY", "HTTPS_PROXY", "NO_PROXY", "no_proxy"}}
	want := map[string]string{"HTTPS_PROXY": "http://proxy:3128", "no_proxy": ".internal"}
	if got := sb.ProxyEnv(env(vars)); !reflect.DeepEqual(got, want) {
		t.Errorf("ProxyEnv = %v, want %v (listed, set proxy variables only)", got, want)
	}
}

func TestEgress(t *testing.T) {
	c, err := Load(env(valid()))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Sandbox.EgressAllow.Empty() || c.Sandbox.EgressImage != "ghcr.io/divmora/zenith-console:"+version.Version {
		t.Errorf("egress defaults: %+v", c.Sandbox)
	}
	m := valid()
	m["ZENITH_CONSOLE_SANDBOX_EGRESS_ALLOW"] = "github.com, *.example.com"
	m["ZENITH_CONSOLE_EGRESS_IMAGE"] = "registry.example.com/console:1"
	if c, err = Load(env(m)); err != nil {
		t.Fatal(err)
	}
	if got := c.Sandbox.EgressAllow.String(); got != "github.com,*.example.com" || c.Sandbox.EgressImage != "registry.example.com/console:1" {
		t.Errorf("egress = %q from %q", got, c.Sandbox.EgressImage)
	}
	for v, want := range map[string]string{"0.4.0": "ghcr.io/divmora/zenith-console:0.4.0", "v0.4.0": "ghcr.io/divmora/zenith-console:0.4.0", "0.0.0-dev": "", "": ""} {
		if got := releasedImage(v); got != want {
			t.Errorf("releasedImage(%q) = %q", v, got)
		}
	}
}
