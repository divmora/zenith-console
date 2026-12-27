package models

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/divmora/zenith-console/internal/store"
)

func TestCheckKeyEnv(t *testing.T) {
	for name, ok := range map[string]bool{"OPENAI_API_KEY": true, "GOOGLE_API_KEY": true, "ZENITH_MODEL_KEY_KIMI": true,
		"ZENITH_MODEL_KEY_": false, "GITHUB_TOKEN": false, "ZENITH_CONSOLE_SECRET": false, "lower": false} {
		if (CheckKeyEnv(name) == nil) != ok {
			t.Errorf("CheckKeyEnv(%q) ok = %v", name, !ok)
		}
	}
}

func TestValidate(t *testing.T) {
	good := store.ModelProfile{Name: "qwen", Provider: "bedrock", Model: "qwen.qwen3-coder-next", Region: "us-east-1", InputPrice: 0.5}
	if err := Validate(good); err != nil {
		t.Errorf("good: %v", err)
	}
	for name, p := range map[string]store.ModelProfile{
		"bad name":       {Name: "Qwen Big", Provider: "bedrock", Model: "m"},
		"bad provider":   {Name: "x", Provider: "cohere", Model: "m"},
		"comma in model": {Name: "x", Provider: "openai", Model: "a,b"},
		"region off":     {Name: "x", Provider: "openai", Model: "m", Region: "us-east-1"},
		"bad region":     {Name: "x", Provider: "bedrock", Model: "m", Region: "mars"},
		"key on bedrock": {Name: "x", Provider: "bedrock", Model: "m", APIKeyEnv: "OPENAI_API_KEY"},
		"other secret":   {Name: "x", Provider: "openai", Model: "m", APIKeyEnv: "GITHUB_TOKEN"},
		"fixed endpoint": {Name: "x", Provider: "groq", Model: "m", BaseURL: "https://g.example.com"},
		"bad url":        {Name: "x", Provider: "openai", Model: "m", BaseURL: "ftp://x"},
		"negative price": {Name: "x", Provider: "openai", Model: "m", OutputPrice: -1},
	} {
		if Validate(p) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func setup(t *testing.T, vars map[string]string) (*Service, *store.Memory) {
	st := store.NewMemory()
	return &Service{Store: st, Getenv: func(k string) string { return vars[k] }}, st
}

func TestResolve(t *testing.T) {
	ctx := context.Background()
	vars := map[string]string{"ZENITH_MODEL_KEY_WORK": "sk-work", "ANTHROPIC_API_KEY": "sk-ant", "AWS_ACCESS_KEY_ID": "AKIA", "AWS_SECRET_ACCESS_KEY": "s", "GITHUB_TOKEN": "gh"}
	s, st := setup(t, vars)
	if _, err := s.Resolve(ctx, ""); !errors.Is(err, ErrNoModel) {
		t.Errorf("no profiles: %v", err)
	}
	s.LegacySpec = "bedrock:legacy"
	if r, _ := s.Resolve(ctx, ""); r.Spec != "bedrock:legacy" {
		t.Errorf("legacy = %+v", r)
	}
	for _, p := range []store.ModelProfile{
		{Name: "qwen", Provider: "bedrock", Model: "qwen.q", Region: "us-east-1"},
		{Name: "work", Provider: "openai", Model: "gpt-x", APIKeyEnv: "ZENITH_MODEL_KEY_WORK", BaseURL: "https://llm.example.com/v1"},
		{Name: "public", Provider: "openai", Model: "gpt-y"},
		{Name: "claude", Provider: "anthropic", Model: "claude-sonnet-5-5"},
	} {
		_, _ = st.PutModelProfile(ctx, p)
	}
	if err := s.SetChoice(ctx, Choice{Default: "work", Fallback: []string{"public", "claude", "qwen"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetChoice(ctx, Choice{Default: "nope"}); err == nil {
		t.Error("unknown default accepted")
	}
	r, err := s.Resolve(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	// "public" clashes with "work" (another OPENAI_BASE_URL / key) and is left out.
	if r.Spec != "openai:gpt-x,anthropic:claude-sonnet-5-5,bedrock:qwen.q" || !slices.Equal(r.Skipped, []string{"public"}) || r.Primary.Name != "work" {
		t.Errorf("Resolve = %+v", r)
	}
	if r.Env["OPENAI_API_KEY"] != "sk-work" || r.Env["OPENAI_BASE_URL"] != "https://llm.example.com/v1" || r.Env["ANTHROPIC_API_KEY"] != "sk-ant" ||
		r.Env["AWS_REGION"] != "us-east-1" || r.Env["AWS_ACCESS_KEY_ID"] != "AKIA" {
		t.Errorf("env = %v", r.Env)
	}
	if _, ok := r.Env["GITHUB_TOKEN"]; ok || r.Env["ZENITH_MODEL_KEY_WORK"] != "" {
		t.Error("variables other than the provider's own went into the sandbox")
	}
	r, _ = s.Resolve(ctx, "claude")
	if r.Spec != "anthropic:claude-sonnet-5-5,openai:gpt-y,bedrock:qwen.q" {
		t.Errorf("Resolve(claude) = %q", r.Spec)
	}
	if _, err := s.Resolve(ctx, "missing"); err == nil {
		t.Error("unknown model accepted")
	}
	if p, ok := s.BySpec(ctx, "bedrock:qwen.q,openai:x"); !ok || p.Name != "qwen" {
		t.Errorf("BySpec = %+v %v", p, ok)
	}
	if !s.KeySet(store.ModelProfile{Provider: "bedrock"}) || s.KeySet(store.ModelProfile{Provider: "openai", APIKeyEnv: "ZENITH_MODEL_KEY_NONE"}) ||
		!s.KeySet(store.ModelProfile{Provider: "ollama"}) {
		t.Error("KeySet")
	}
}

func TestPrices(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := &Service{Store: st, Getenv: func(string) string { return "" }}
	usd := func(v float64) *float64 { return &v }
	for _, p := range []store.ModelProfile{
		{Name: "claude", Provider: "anthropic", Model: "c", InputPrice: 3, OutputPrice: 15, CachedInputPrice: usd(0.3), CacheWritePrice: usd(3.75)},
		{Name: "free-cache", Provider: "openai", Model: "g", InputPrice: 0.0000005, OutputPrice: 2, CachedInputPrice: usd(0)},
		{Name: "plain", Provider: "bedrock", Model: "q:0", InputPrice: 0.5, OutputPrice: 2},
		{Name: "unpriced", Provider: "ollama", Model: "l"},
	} {
		if err := Validate(p); err != nil {
			t.Fatal(err)
		}
		_, _ = st.PutModelProfile(ctx, p)
	}
	if err := s.SetChoice(ctx, Choice{Default: "claude", Fallback: []string{"free-cache", "plain", "unpriced"}}); err != nil {
		t.Fatal(err)
	}
	want := []string{"anthropic:c=3,0.3,3.75,15", "openai:g=0.0000005,0,0.0000005,2", "bedrock:q:0=0.5,0.5,0.5,2"}
	r, err := s.Resolve(ctx, "")
	if err != nil || !slices.Equal(r.Prices, want) {
		t.Errorf("Resolve prices = %q, %v", r.Prices, err)
	}
	if got := PricesFor(s.ProfilesFor(ctx, r.Spec+",anthropic:c,openai:gone")); !slices.Equal(got, want) {
		t.Errorf("PricesFor = %q", got)
	}
	for name, p := range map[string]store.ModelProfile{
		"negative cached": {Name: "x", Provider: "openai", Model: "m", CachedInputPrice: usd(-1)},
		"negative write":  {Name: "x", Provider: "openai", Model: "m", CacheWritePrice: usd(-1)},
		"over zenith's":   {Name: "x", Provider: "openai", Model: "m", InputPrice: 2e9},
	} {
		if Validate(p) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
