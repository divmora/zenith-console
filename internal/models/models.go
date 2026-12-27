// Package models holds the model profiles tasks run with, managed in the
// console (the database), as in code-review-console. API keys are never
// stored: a profile names the console's environment variable that holds
// its key (api_key_env), and the console passes the key into the task's
// sandbox under the provider's own variable (ANTHROPIC_API_KEY, ...), where
// zenith reads it. zenith keeps keys out of the agent's commands (they get a
// cleaned environment) and its own process unreadable through /proc.
package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/divmora/zenith-console/internal/store"
)

// Provider is a zenith provider and the variables it reads.
type Provider struct {
	Name string `json:"name"`
	// KeyEnv is where zenith reads the key ("" = no key, e.g. Bedrock,
	// which uses AWS credentials).
	KeyEnv string `json:"key_env,omitempty"`
	// KeyOptional: a local or self-hosted endpoint may need no key.
	KeyOptional bool `json:"key_optional,omitempty"`
	// BaseEnv is where zenith reads an endpoint override ("" = fixed).
	BaseEnv string `json:"base_url_env,omitempty"`
}

// Providers are zenith's providers (github.com/divmora/zenith pkg/llm).
var Providers = []Provider{
	{Name: "anthropic", KeyEnv: "ANTHROPIC_API_KEY", BaseEnv: "ANTHROPIC_BASE_URL"},
	{Name: "azure", KeyEnv: "AZURE_OPENAI_API_KEY", BaseEnv: "AZURE_OPENAI_BASE_URL"},
	{Name: "bedrock", BaseEnv: "AWS_ENDPOINT_URL_BEDROCK_RUNTIME"},
	{Name: "deepseek", KeyEnv: "DEEPSEEK_API_KEY"},
	{Name: "gemini", KeyEnv: "GEMINI_API_KEY", BaseEnv: "GEMINI_BASE_URL"},
	{Name: "groq", KeyEnv: "GROQ_API_KEY"},
	{Name: "litellm", KeyEnv: "LITELLM_API_KEY", KeyOptional: true, BaseEnv: "LITELLM_BASE_URL"},
	{Name: "mistral", KeyEnv: "MISTRAL_API_KEY"},
	{Name: "ollama", KeyOptional: true, BaseEnv: "OLLAMA_BASE_URL"},
	{Name: "openai", KeyEnv: "OPENAI_API_KEY", BaseEnv: "OPENAI_BASE_URL"},
	{Name: "openai-compatible", KeyEnv: "OPENAI_COMPATIBLE_API_KEY", KeyOptional: true, BaseEnv: "OPENAI_COMPATIBLE_BASE_URL"},
	{Name: "openrouter", KeyEnv: "OPENROUTER_API_KEY"},
	{Name: "together", KeyEnv: "TOGETHER_API_KEY"},
	{Name: "xai", KeyEnv: "XAI_API_KEY"},
}

// ProviderByName returns the named provider.
func ProviderByName(name string) (Provider, bool) {
	i := slices.IndexFunc(Providers, func(p Provider) bool { return p.Name == name })
	if i < 0 {
		return Provider{}, false
	}
	return Providers[i], true
}

// awsCredentials are copied from the console into sandboxes for Bedrock.
var awsCredentials = []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_REGION", "AWS_DEFAULT_REGION"}

// ModelKeyPrefix is the prefix for model key variables that aren't a
// provider's own key name: ZENITH_MODEL_KEY_KIMI, say.
const ModelKeyPrefix = "ZENITH_MODEL_KEY_"

// EnvReserved reports whether zenith or the model's provider may read variable
// name in the sandbox. A repository can't set it: the agent's commands get the
// repository's variables, and must never get a model key.
func EnvReserved(name string) bool {
	return name == "GOOGLE_API_KEY" || strings.HasPrefix(name, "AWS_") || slices.ContainsFunc(Providers, func(p Provider) bool {
		return name != "" && (p.KeyEnv == name || p.BaseEnv == name)
	})
}

var envNameRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)

// CheckKeyEnv allows only variables meant for model keys as a profile's
// api_key_env: a provider's own key name or ZENITH_MODEL_KEY_<NAME>. The
// variable is copied into sandboxes and sent to the profile's endpoint, so
// any other name (the OIDC client secret, a code host token) could leave
// the console.
func CheckKeyEnv(name string) error {
	if !envNameRe.MatchString(name) {
		return fmt.Errorf("api_key_env %q: use an environment variable name such as OPENAI_API_KEY", name)
	}
	if name == "GOOGLE_API_KEY" || slices.ContainsFunc(Providers, func(p Provider) bool { return p.KeyEnv == name }) ||
		strings.HasPrefix(name, ModelKeyPrefix) && len(name) > len(ModelKeyPrefix) {
		return nil
	}
	return fmt.Errorf("api_key_env %q: use a provider's key variable (such as OPENAI_API_KEY) or one named %s<NAME>, so no other secret of the console can be sent as a model key", name, ModelKeyPrefix)
}

var (
	nameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,40}$`)
	modelRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,199}$`)
	regionRe = regexp.MustCompile(`^[a-z]{2}(-gov)?-[a-z]+-\d$`)
)

// ValidName reports whether a profile can be saved under name.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// Validate checks a profile before it is saved.
func Validate(p store.ModelProfile) error {
	prov, ok := ProviderByName(p.Provider)
	switch {
	case !ValidName(p.Name):
		return errors.New("name: lower-case letters, digits, '.', '_' or '-', up to 41 characters")
	case !ok:
		return fmt.Errorf("provider %q is not one of zenith's", p.Provider)
	case !modelRe.MatchString(p.Model):
		return errors.New("model: the provider's model ID, without spaces or commas")
	case !validPrices(p):
		return errors.New("prices are USD per million tokens and cannot be negative")
	case p.Region != "" && (p.Provider != "bedrock" || !regionRe.MatchString(p.Region)):
		return errors.New("region applies to Bedrock only, e.g. us-east-1")
	case p.APIKeyEnv != "" && prov.KeyEnv == "":
		return fmt.Errorf("%s takes no API key variable", p.Provider)
	}
	if p.APIKeyEnv != "" {
		if err := CheckKeyEnv(p.APIKeyEnv); err != nil {
			return err
		}
	}
	if p.BaseURL != "" {
		if prov.BaseEnv == "" {
			return fmt.Errorf("%s has a fixed endpoint: leave base_url empty", p.Provider)
		}
		u, err := url.Parse(p.BaseURL)
		if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" {
			return errors.New("base_url must be an http(s) address")
		}
	}
	return nil
}

// Choice is the default model and its fallbacks.
type Choice struct {
	Default  string   `json:"default"`
	Fallback []string `json:"fallback"`
}

// SettingKey is the settings row holding the Choice.
const SettingKey = "models"

// ReviewChoice says how zenith reviews finished changes.
type ReviewChoice struct {
	Off bool `json:"off"`
	// Model is the profile that reviews; "" = each task's own model.
	Model string `json:"model"`
}

// ReviewKey is the settings row holding the ReviewChoice.
const ReviewKey = "review"

// Service reads model profiles and turns them into what a sandbox needs.
type Service struct {
	Store store.Store
	// Getenv reads the console's environment (os.Getenv when nil).
	Getenv func(string) string
	// LegacySpec is ZENITH_CONSOLE_DEFAULT_MODEL, used while no profile
	// exists (zenith then reads the variables in SANDBOX_PASS_ENV).
	LegacySpec string
}

func (s *Service) getenv(k string) string {
	if s.Getenv != nil {
		return s.Getenv(k)
	}
	return os.Getenv(k)
}

// Choice returns the default and fallbacks.
func (s *Service) Choice(ctx context.Context) (Choice, error) {
	var c Choice
	v, err := s.Store.GetSetting(ctx, SettingKey)
	if errors.Is(err, store.ErrNotFound) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal([]byte(v), &c)
}

// SetChoice saves the default and fallbacks; every name must be a profile.
func (s *Service) SetChoice(ctx context.Context, c Choice) error {
	seen := map[string]bool{}
	for _, n := range append([]string{c.Default}, c.Fallback...) {
		if n == "" && len(c.Fallback) == 0 {
			continue
		}
		if seen[n] {
			return fmt.Errorf("%q is listed twice", n)
		}
		seen[n] = true
		if _, err := s.Store.GetModelProfile(ctx, n); err != nil {
			return fmt.Errorf("no model %q", n)
		}
	}
	if c.Fallback == nil {
		c.Fallback = []string{}
	}
	b, _ := json.Marshal(c)
	return s.Store.SetSetting(ctx, SettingKey, string(b))
}

// Review returns how changes are reviewed (on, by the task's model, when never set).
func (s *Service) Review(ctx context.Context) (ReviewChoice, error) {
	var c ReviewChoice
	v, err := s.Store.GetSetting(ctx, ReviewKey)
	if errors.Is(err, store.ErrNotFound) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal([]byte(v), &c)
}

// SetReview saves how changes are reviewed; the model must be a profile.
func (s *Service) SetReview(ctx context.Context, c ReviewChoice) error {
	if c.Model != "" {
		if _, err := s.Store.GetModelProfile(ctx, c.Model); err != nil {
			return fmt.Errorf("no model %q", c.Model)
		}
	}
	b, _ := json.Marshal(c)
	return s.Store.SetSetting(ctx, ReviewKey, string(b))
}

// KeySet reports whether the console has the profile's key (always true
// for providers that need none; Bedrock needs AWS credentials).
func (s *Service) KeySet(p store.ModelProfile) bool {
	prov, _ := ProviderByName(p.Provider)
	if p.Provider == "bedrock" {
		return s.getenv("AWS_ACCESS_KEY_ID") != "" && s.getenv("AWS_SECRET_ACCESS_KEY") != ""
	}
	if prov.KeyEnv == "" || prov.KeyOptional && p.APIKeyEnv == "" {
		return true
	}
	return s.getenv(cmp(p.APIKeyEnv, prov.KeyEnv)) != ""
}

// Env is what a sandbox needs for the profile: its key under the
// provider's own variable, its endpoint, and AWS credentials for Bedrock.
func (s *Service) Env(p store.ModelProfile) map[string]string {
	env := map[string]string{}
	prov, ok := ProviderByName(p.Provider)
	if !ok {
		return env
	}
	if prov.KeyEnv != "" {
		if v := s.getenv(cmp(p.APIKeyEnv, prov.KeyEnv)); v != "" {
			env[prov.KeyEnv] = v
		}
	}
	if p.BaseURL != "" && prov.BaseEnv != "" {
		env[prov.BaseEnv] = p.BaseURL
	}
	if p.Provider == "bedrock" {
		for _, n := range awsCredentials {
			if v := s.getenv(n); v != "" {
				env[n] = v
			}
		}
		if p.Region != "" {
			env["AWS_REGION"] = p.Region
		}
	}
	return env
}

// Resolved is the model a task runs with.
type Resolved struct {
	// Spec is zenith's --model: the profile first, fallbacks after,
	// comma-separated. Empty when no model is configured.
	Spec string
	Env  map[string]string
	// Primary is the first profile (zero for the legacy spec).
	Primary store.ModelProfile
	// Profiles are the profiles behind Spec, in its order.
	Profiles []store.ModelProfile
	// Prices are zenith's --price values, one for each model with prices.
	Prices []string
	// Skipped are fallbacks left out because their variables clash with
	// an earlier profile's (two endpoints for one provider).
	Skipped []string
}

// ErrNoModel means no model is configured.
var ErrNoModel = errors.New("no model is configured: add one on the Models page")

// Resolve returns what a task asking for name ("" = the default) runs
// with: that profile, then the default's fallbacks.
func (s *Service) Resolve(ctx context.Context, name string) (Resolved, error) {
	profiles, err := s.Store.ListModelProfiles(ctx)
	if err != nil {
		return Resolved{}, err
	}
	if len(profiles) == 0 {
		if s.LegacySpec == "" {
			return Resolved{}, ErrNoModel
		}
		return Resolved{Spec: s.LegacySpec, Env: map[string]string{}}, nil
	}
	c, err := s.Choice(ctx)
	if err != nil {
		return Resolved{}, err
	}
	first := cmp(name, c.Default)
	if first == "" {
		first = profiles[0].Name
	}
	chain := []string{first}
	for _, f := range c.Fallback {
		if !slices.Contains(chain, f) {
			chain = append(chain, f)
		}
	}
	byName := map[string]store.ModelProfile{}
	for _, p := range profiles {
		byName[p.Name] = p
	}
	var r Resolved
	r.Env = map[string]string{}
	var specs []string
	for i, n := range chain {
		p, ok := byName[n]
		if !ok {
			if i == 0 {
				return Resolved{}, fmt.Errorf("no model %q", n)
			}
			continue
		}
		env := s.Env(p)
		if i > 0 && !r.fits(p, env) {
			r.Skipped = append(r.Skipped, n)
			continue
		}
		maps.Copy(r.Env, env)
		if i == 0 {
			r.Primary = p
		}
		if !slices.Contains(specs, p.Spec()) {
			r.Prices = append(r.Prices, priceArgs(p)...)
		}
		specs = append(specs, p.Spec())
		r.Profiles = append(r.Profiles, p)
	}
	r.Spec = strings.Join(specs, ",")
	return r, nil
}

// fits reports whether p, which needs env, can be used next to r's models.
// zenith reads one set of variables per provider, so every profile of a
// provider must use the same key, endpoint and region.
func (r *Resolved) fits(p store.ModelProfile, env map[string]string) bool {
	return !clashes(r.Env, env) && !slices.ContainsFunc(r.Profiles, func(q store.ModelProfile) bool {
		return q.Provider == p.Provider && binding(q) != binding(p)
	})
}

func binding(p store.ModelProfile) string {
	prov, _ := ProviderByName(p.Provider)
	return cmp(p.APIKeyEnv, prov.KeyEnv) + "|" + p.BaseURL + "|" + p.Region
}

// AddReviewer gives r what profile name needs to review the change, next to
// r's own models, and returns its spec. It returns "" and leaves r as it is
// when the profile doesn't fit (see fits) or is gone: then the task's own
// model has to review.
func (s *Service) AddReviewer(ctx context.Context, r *Resolved, name string) (string, error) {
	p, err := s.Store.GetModelProfile(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	env := s.Env(p)
	if !r.fits(p, env) {
		return "", nil
	}
	if r.Env == nil {
		r.Env = map[string]string{}
	}
	maps.Copy(r.Env, env)
	if !slices.ContainsFunc(r.Profiles, func(q store.ModelProfile) bool { return q.Spec() == p.Spec() }) {
		r.Prices = append(r.Prices, priceArgs(p)...)
	}
	return p.Spec(), nil
}

// ReviewConflicts names the profiles that the review model can't be used
// next to: tasks with them are reviewed by their own model.
func (s *Service) ReviewConflicts(ctx context.Context, c ReviewChoice) ([]string, error) {
	out := []string{}
	if c.Off || c.Model == "" {
		return out, nil
	}
	profiles, err := s.Store.ListModelProfiles(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range profiles {
		r, err := s.Resolve(ctx, p.Name)
		if err != nil {
			return nil, err
		}
		if spec, err := s.AddReviewer(ctx, &r, c.Model); err != nil {
			return nil, err
		} else if spec == "" {
			out = append(out, p.Name)
		}
	}
	return out, nil
}

// BySpec returns the profile whose spec is spec (the model a run reports).
func (s *Service) BySpec(ctx context.Context, spec string) (store.ModelProfile, bool) {
	first, _, _ := strings.Cut(spec, ",")
	profiles, err := s.Store.ListModelProfiles(ctx)
	if err != nil {
		return store.ModelProfile{}, false
	}
	for _, p := range profiles {
		if p.Spec() == first {
			return p, true
		}
	}
	return store.ModelProfile{}, false
}

// ProfilesFor returns the profiles of a chain of specs, without those that
// have none.
func (s *Service) ProfilesFor(ctx context.Context, chain string) []store.ModelProfile {
	var out []store.ModelProfile
	var seen []string
	for spec := range strings.SplitSeq(chain, ",") {
		if slices.Contains(seen, spec) {
			continue
		}
		seen = append(seen, spec)
		if p, ok := s.BySpec(ctx, spec); ok {
			out = append(out, p)
		}
	}
	return out
}

// Add gives r what the profiles need, next to what it has. It leaves out those
// that don't fit (see fits): their models get the variables of the ones
// before them.
func (s *Service) Add(r *Resolved, profiles []store.ModelProfile) {
	if r.Env == nil {
		r.Env = map[string]string{}
	}
	for _, p := range profiles {
		env := s.Env(p)
		if !r.fits(p, env) {
			r.Skipped = append(r.Skipped, p.Name)
			continue
		}
		maps.Copy(r.Env, env)
		r.Profiles = append(r.Profiles, p)
	}
}

// PricesFor returns zenith's --price values for profiles that have prices.
func PricesFor(profiles []store.ModelProfile) []string {
	var out []string
	for _, p := range profiles {
		out = append(out, priceArgs(p)...)
	}
	return out
}

// maxPrice is the highest price zenith accepts.
const maxPrice = 1e9

func validPrices(p store.ModelProfile) bool {
	for _, v := range []float64{p.InputPrice, p.OutputPrice, cachePrice(p, p.CachedInputPrice), cachePrice(p, p.CacheWritePrice)} {
		if v < 0 || v > maxPrice {
			return false
		}
	}
	return true
}

// cachePrice is a cache price of p: the input price unless set.
func cachePrice(p store.ModelProfile, v *float64) float64 {
	if v == nil {
		return p.InputPrice
	}
	return *v
}

// priceArgs is p's --price value, SPEC=INPUT,CACHED_INPUT,CACHE_WRITE,OUTPUT;
// none when p has no prices, so zenith doesn't report its use as free.
func priceArgs(p store.ModelProfile) []string {
	prices := []float64{p.InputPrice, cachePrice(p, p.CachedInputPrice), cachePrice(p, p.CacheWritePrice), p.OutputPrice}
	if !slices.ContainsFunc(prices, func(v float64) bool { return v != 0 }) {
		return nil
	}
	vals := make([]string, len(prices))
	for i, v := range prices {
		vals[i] = strconv.FormatFloat(v, 'f', -1, 64)
	}
	return []string{p.Spec() + "=" + strings.Join(vals, ",")}
}

func clashes(a, b map[string]string) bool {
	for k, v := range b {
		if old, ok := a[k]; ok && old != v {
			return true
		}
	}
	return false
}

func cmp(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
