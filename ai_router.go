package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Built-in 9Router-style Multi-Account AI Router & OpenAI/Anthropic-Compatible Proxy.
// Supports pooling multiple Claude, Google Gemini, Codex, OpenAI, and custom OpenAI-compatible
// accounts (both API keys and OAuth tokens), issuing custom/generated server API keys,
// 3-tier priority + round-robin failover, model combos, protocol translation, and live logs.
// Persisted in <dataDir>/ai_router.json with 0600 permissions.

const (
	aiRouterMaxLogs       = 250
	aiRouterMaxKeyLen     = 256
	aiRouterDefaultCD     = 60 // default cooldown seconds on 429/5xx
	claudeOAuthClientID   = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
	codexOAuthClientID    = "app_EMoamEEZ73f0CkXaXp7hrann"
	defaultClaudeBaseURL  = "https://api.anthropic.com"
	defaultOpenAIBaseURL  = "https://api.openai.com/v1"
	defaultCodexOAuthBase = "https://chatgpt.com/backend-api/codex"
	defaultGoogleBaseURL  = "https://generativelanguage.googleapis.com/v1beta/openai"
	defaultGoogleNative   = "https://generativelanguage.googleapis.com/v1beta"
)

var (
	claudeOAuthAuthURL  = "https://claude.ai/oauth/authorize"
	claudeOAuthTokenURL = "https://console.anthropic.com/v1/oauth/token"
	codexOAuthAuthURL   = "https://auth.openai.com/oauth/authorize"
	codexOAuthTokenURL  = "https://auth.openai.com/oauth/token"
	googleOAuthAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	googleOAuthTokenURL = "https://oauth2.googleapis.com/token"
)

type AIRouterAccount struct {
	ID              string    `json:"id"`
	Label           string    `json:"label"`
	Provider        string    `json:"provider"` // claude | google | codex | openai | custom
	AuthMode        string    `json:"authMode"` // api_key | oauth
	Email           string    `json:"email,omitempty"`
	Note            string    `json:"note,omitempty"`
	APIKey          string    `json:"apiKey,omitempty"`
	AccessToken     string    `json:"accessToken,omitempty"`
	RefreshToken    string    `json:"refreshToken,omitempty"`
	TokenExpiresAt  string    `json:"tokenExpiresAt,omitempty"`
	ClientID        string    `json:"clientId,omitempty"`
	ClientSecret    string    `json:"clientSecret,omitempty"`
	AccountID       string    `json:"accountId,omitempty"` // chatgpt-account-id or google project id
	BaseURL         string    `json:"baseUrl,omitempty"`
	DefaultModel    string    `json:"defaultModel,omitempty"`
	Models          []string  `json:"models,omitempty"`
	Tier            int       `json:"tier"`   // 1=Primary/Sub, 2=Paid API, 3=Fallback/Free
	Weight          int       `json:"weight"` // >=1
	Enabled         bool      `json:"enabled"`
	Source          string    `json:"source,omitempty"` // manual | local-cli | bulk
	TotalRequests   int64     `json:"totalRequests"`
	SuccessRequests int64     `json:"successRequests"`
	ErrorRequests   int64     `json:"errorRequests"`
	InputTokens     int64     `json:"inputTokens"`
	OutputTokens    int64     `json:"outputTokens"`
	CostUSD         float64   `json:"costUsd"`
	LastUsedAt      string    `json:"lastUsedAt,omitempty"`
	LastStatus      int       `json:"lastStatus,omitempty"`
	LastError       string    `json:"lastError,omitempty"`
	CooldownUntil   string    `json:"cooldownUntil,omitempty"`
	ConsecutiveErrs int       `json:"consecutiveErrs,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// AIRouterAccountPublic is the redacted view sent to the console UI.
type AIRouterAccountPublic struct {
	ID              string    `json:"id"`
	Label           string    `json:"label"`
	Provider        string    `json:"provider"`
	AuthMode        string    `json:"authMode"`
	Email           string    `json:"email,omitempty"`
	Note            string    `json:"note,omitempty"`
	SecretPreview   string    `json:"secretPreview"`
	HasSecret       bool      `json:"hasSecret"`
	HasRefreshToken bool      `json:"hasRefreshToken"`
	TokenExpiresAt  string    `json:"tokenExpiresAt,omitempty"`
	ClientID        string    `json:"clientId,omitempty"`
	AccountID       string    `json:"accountId,omitempty"`
	BaseURL         string    `json:"baseUrl,omitempty"`
	EffectiveURL    string    `json:"effectiveUrl"`
	DefaultModel    string    `json:"defaultModel,omitempty"`
	Models          []string  `json:"models,omitempty"`
	Tier            int       `json:"tier"`
	Weight          int       `json:"weight"`
	Enabled         bool      `json:"enabled"`
	Source          string    `json:"source,omitempty"`
	Healthy         bool      `json:"healthy"`
	CooldownSec     int       `json:"cooldownSec"`
	TotalRequests   int64     `json:"totalRequests"`
	SuccessRequests int64     `json:"successRequests"`
	ErrorRequests   int64     `json:"errorRequests"`
	InputTokens     int64     `json:"inputTokens"`
	OutputTokens    int64     `json:"outputTokens"`
	CostUSD         float64   `json:"costUsd"`
	LastUsedAt      string    `json:"lastUsedAt,omitempty"`
	LastStatus      int       `json:"lastStatus,omitempty"`
	LastError       string    `json:"lastError,omitempty"`
	CooldownUntil   string    `json:"cooldownUntil,omitempty"`
	ConsecutiveErrs int       `json:"consecutiveErrs,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type AIRouterAPIKey struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Key              string    `json:"key"`
	KeyPreview       string    `json:"keyPreview,omitempty"`
	Enabled          bool      `json:"enabled"`
	AllowedProviders []string  `json:"allowedProviders,omitempty"`
	AllowedModels    []string  `json:"allowedModels,omitempty"`
	DefaultCombo     string    `json:"defaultCombo,omitempty"`
	RateLimitRPM     int       `json:"rateLimitRpm,omitempty"`
	MonthlyBudgetUSD float64   `json:"monthlyBudgetUsd,omitempty"`
	Note             string    `json:"note,omitempty"`
	TotalRequests    int64     `json:"totalRequests"`
	InputTokens      int64     `json:"inputTokens"`
	OutputTokens     int64     `json:"outputTokens"`
	CostUSD          float64   `json:"costUsd"`
	LastUsedAt       string    `json:"lastUsedAt,omitempty"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type AIRouterCombo struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Enabled     bool      `json:"enabled"`
	Targets     []string  `json:"targets"` // e.g. ["claude/claude-sonnet-4-6", "codex/gpt-5.3-codex", "google/gemini-2.5-pro"]
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type AIRouterSettings struct {
	Enabled      bool   `json:"enabled"`
	Strategy     string `json:"strategy"` // priority-rr | round-robin | least-used | fill-first
	DefaultCombo string `json:"defaultCombo,omitempty"`
	RequireKey   bool   `json:"requireKey"`
	CooldownSec  int    `json:"cooldownSec"`
}

type AIRouterConfig struct {
	Settings           AIRouterSettings  `json:"settings"`
	GoogleClientID     string            `json:"googleClientId,omitempty"`
	GoogleClientSecret string            `json:"googleClientSecret,omitempty"`
	Accounts           []AIRouterAccount `json:"accounts"`
	APIKeys            []AIRouterAPIKey  `json:"apiKeys"`
	Combos             []AIRouterCombo   `json:"combos"`
}

type AIRouterLogEntry struct {
	ID             string  `json:"id"`
	Time           string  `json:"time"`
	KeyID          string  `json:"keyId,omitempty"`
	KeyName        string  `json:"keyName,omitempty"`
	Protocol       string  `json:"protocol"` // openai-chat | anthropic-messages | openai-responses
	RequestedModel string  `json:"requestedModel"`
	ResolvedModel  string  `json:"resolvedModel,omitempty"`
	Provider       string  `json:"provider,omitempty"`
	AccountID      string  `json:"accountId,omitempty"`
	AccountLabel   string  `json:"accountLabel,omitempty"`
	Status         int     `json:"status"`
	LatencyMs      int64   `json:"latencyMs"`
	Stream         bool    `json:"stream"`
	InputTokens    int64   `json:"inputTokens"`
	OutputTokens   int64   `json:"outputTokens"`
	CostUSD        float64 `json:"costUsd"`
	Attempts       int     `json:"attempts"`
	Error          string  `json:"error,omitempty"`
}

type AIRouterProviderSpec struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	DefaultURL    string   `json:"defaultUrl"`
	OAuthURL      string   `json:"oauthUrl,omitempty"`
	SupportsOAuth bool     `json:"supportsOAuth"`
	DefaultModel  string   `json:"defaultModel"`
	Models        []string `json:"models"`
}

var aiRouterProviders = []AIRouterProviderSpec{
	{
		ID:            "claude",
		Name:          "Claude (Anthropic)",
		DefaultURL:    defaultClaudeBaseURL,
		OAuthURL:      defaultClaudeBaseURL,
		SupportsOAuth: true,
		DefaultModel:  "claude-sonnet-4-6",
		Models: []string{
			"claude-sonnet-4-6",
			"claude-opus-4-6",
			"claude-haiku-4-5-20251001",
			"claude-sonnet-4-5-20250929",
			"claude-3-7-sonnet-20250219",
			"claude-3-5-sonnet-20241022",
			"claude-3-5-haiku-20241022",
		},
	},
	{
		ID:            "codex",
		Name:          "Codex (ChatGPT / OpenAI)",
		DefaultURL:    defaultOpenAIBaseURL,
		OAuthURL:      defaultCodexOAuthBase,
		SupportsOAuth: true,
		DefaultModel:  "gpt-5.3-codex",
		Models: []string{
			"gpt-5.3-codex",
			"gpt-5.2-codex",
			"gpt-5.1-codex",
			"gpt-5.1-codex-mini",
			"codex-mini-latest",
			"gpt-5",
			"gpt-5-mini",
			"o3",
			"o4-mini",
		},
	},
	{
		ID:            "google",
		Name:          "Google Gemini",
		DefaultURL:    defaultGoogleBaseURL,
		OAuthURL:      defaultGoogleNative,
		SupportsOAuth: true,
		DefaultModel:  "gemini-2.5-pro",
		Models: []string{
			"gemini-2.5-pro",
			"gemini-2.5-flash",
			"gemini-2.5-flash-lite",
			"gemini-2.0-flash",
			"gemini-2.0-flash-thinking-exp",
			"gemini-1.5-pro",
		},
	},
	{
		ID:            "openai",
		Name:          "OpenAI API",
		DefaultURL:    defaultOpenAIBaseURL,
		SupportsOAuth: false,
		DefaultModel:  "gpt-4o",
		Models: []string{
			"gpt-4o",
			"gpt-4o-mini",
			"gpt-4.1",
			"gpt-4.1-mini",
			"gpt-5",
			"gpt-5-mini",
			"o3",
			"o3-mini",
			"o4-mini",
		},
	},
	{
		ID:            "custom",
		Name:          "OpenAI-Compatible (Custom)",
		DefaultURL:    "https://openrouter.ai/api/v1",
		SupportsOAuth: false,
		DefaultModel:  "deepseek-chat",
		Models: []string{
			"deepseek-chat",
			"deepseek-reasoner",
			"qwen3-coder",
			"llama-3.3-70b-versatile",
		},
	},
}

var (
	aiRouterMu        sync.RWMutex
	aiRouterCfg       AIRouterConfig
	aiRouterRR        = map[string]uint64{}
	aiRouterLogsMu    sync.Mutex
	aiRouterLogs      []AIRouterLogEntry
	aiRouterRateMu    sync.Mutex
	aiRouterKeyHits   = map[string][]time.Time{}
	aiRouterSaveDirty bool
	aiRouterSaveMu    sync.Mutex
)

func aiRouterPath() string { return filepath.Join(dataDir, "ai_router.json") }

func defaultAIRouterConfig() AIRouterConfig {
	now := time.Now().UTC()
	return AIRouterConfig{
		Settings: AIRouterSettings{
			Enabled:      true,
			Strategy:     "priority-rr",
			DefaultCombo: "auto",
			RequireKey:   true,
			CooldownSec:  aiRouterDefaultCD,
		},
		Accounts: []AIRouterAccount{},
		APIKeys:  []AIRouterAPIKey{},
		Combos: []AIRouterCombo{
			{
				ID:          "combo_auto",
				Name:        "auto",
				Description: "Default smart fallback chain: Claude -> Codex -> Google Gemini",
				Enabled:     true,
				Targets: []string{
					"claude/claude-sonnet-4-6",
					"codex/gpt-5.3-codex",
					"google/gemini-2.5-pro",
				},
				CreatedAt: now,
				UpdatedAt: now,
			},
			{
				ID:          "combo_fast",
				Name:        "fast",
				Description: "Low-latency fast models across providers",
				Enabled:     true,
				Targets: []string{
					"google/gemini-2.5-flash",
					"claude/claude-haiku-4-5-20251001",
					"openai/gpt-4o-mini",
				},
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
	}
}

func loadAIRouter() {
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()

	cfg := defaultAIRouterConfig()
	if b, err := os.ReadFile(aiRouterPath()); err == nil {
		var loaded AIRouterConfig
		if err := json.Unmarshal(b, &loaded); err == nil {
			cfg = loaded
		} else {
			log.Printf("ai-router: parse %s: %v", aiRouterPath(), err)
		}
	}
	normalizeAIRouterConfig(&cfg)
	aiRouterCfg = cfg
}

func normalizeAIRouterConfig(cfg *AIRouterConfig) {
	if cfg.Settings.Strategy == "" {
		cfg.Settings.Strategy = "priority-rr"
	}
	if cfg.Settings.CooldownSec <= 0 {
		cfg.Settings.CooldownSec = aiRouterDefaultCD
	}
	if cfg.Accounts == nil {
		cfg.Accounts = []AIRouterAccount{}
	}
	if cfg.APIKeys == nil {
		cfg.APIKeys = []AIRouterAPIKey{}
	}
	if cfg.Combos == nil {
		cfg.Combos = []AIRouterCombo{}
	}
	for i := range cfg.Accounts {
		if cfg.Accounts[i].Tier < 1 || cfg.Accounts[i].Tier > 3 {
			cfg.Accounts[i].Tier = 1
		}
		if cfg.Accounts[i].Weight < 1 {
			cfg.Accounts[i].Weight = 1
		}
		if cfg.Accounts[i].AuthMode == "" {
			if cfg.Accounts[i].AccessToken != "" && cfg.Accounts[i].APIKey == "" {
				cfg.Accounts[i].AuthMode = "oauth"
			} else {
				cfg.Accounts[i].AuthMode = "api_key"
			}
		}
	}
	for i := range cfg.APIKeys {
		cfg.APIKeys[i].KeyPreview = maskSecret(cfg.APIKeys[i].Key)
	}
}

func saveAIRouterLocked() error {
	if dataDir == "" {
		return nil
	}
	b, err := json.MarshalIndent(aiRouterCfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := aiRouterPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, aiRouterPath())
}

func scheduleAIRouterStatsSave() {
	aiRouterSaveMu.Lock()
	if aiRouterSaveDirty {
		aiRouterSaveMu.Unlock()
		return
	}
	aiRouterSaveDirty = true
	aiRouterSaveMu.Unlock()

	time.AfterFunc(2*time.Second, func() {
		aiRouterSaveMu.Lock()
		aiRouterSaveDirty = false
		aiRouterSaveMu.Unlock()

		aiRouterMu.Lock()
		_ = saveAIRouterLocked()
		aiRouterMu.Unlock()
	})
}

func genRouterID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

func genRouterAPIKey() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return "sk-tns-" + hex.EncodeToString(b)
}

func maskSecret(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) <= 10 {
		return s[:minInt(3, len(s))] + "••••"
	}
	return s[:7] + "••••" + s[len(s)-4:]
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func normalizeProvider(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "claude", "anthropic":
		return "claude"
	case "google", "gemini", "vertex", "antigravity":
		return "google"
	case "codex", "chatgpt":
		return "codex"
	case "openai", "gpt":
		return "openai"
	case "custom", "openai-compatible", "openrouter", "deepseek", "groq", "ollama":
		return "custom"
	default:
		return ""
	}
}

func providerSpecByID(id string) (AIRouterProviderSpec, bool) {
	for _, sp := range aiRouterProviders {
		if sp.ID == id {
			return sp, true
		}
	}
	return AIRouterProviderSpec{}, false
}

func effectiveAccountBaseURL(a AIRouterAccount) string {
	if u := strings.TrimRight(strings.TrimSpace(a.BaseURL), "/"); u != "" {
		return u
	}
	switch a.Provider {
	case "claude":
		return defaultClaudeBaseURL
	case "codex":
		if a.AuthMode == "oauth" {
			return defaultCodexOAuthBase
		}
		return defaultOpenAIBaseURL
	case "google":
		if a.AuthMode == "oauth" {
			return defaultGoogleNative
		}
		return defaultGoogleBaseURL
	case "openai":
		return defaultOpenAIBaseURL
	default:
		return "https://api.openai.com/v1"
	}
}

func accountSecret(a AIRouterAccount) string {
	if a.AuthMode == "oauth" {
		if strings.TrimSpace(a.AccessToken) != "" {
			return strings.TrimSpace(a.AccessToken)
		}
		return strings.TrimSpace(a.APIKey)
	}
	if strings.TrimSpace(a.APIKey) != "" {
		return strings.TrimSpace(a.APIKey)
	}
	return strings.TrimSpace(a.AccessToken)
}

func accountCooldownRemaining(a AIRouterAccount, now time.Time) int {
	if a.CooldownUntil == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, a.CooldownUntil)
	if err != nil || !now.Before(t) {
		return 0
	}
	sec := int(t.Sub(now).Seconds())
	if sec < 1 {
		sec = 1
	}
	return sec
}

func (a AIRouterAccount) toPublic(now time.Time) AIRouterAccountPublic {
	sec := accountSecret(a)
	cd := accountCooldownRemaining(a, now)
	return AIRouterAccountPublic{
		ID:              a.ID,
		Label:           a.Label,
		Provider:        a.Provider,
		AuthMode:        a.AuthMode,
		Email:           a.Email,
		Note:            a.Note,
		SecretPreview:   maskSecret(sec),
		HasSecret:       sec != "",
		HasRefreshToken: strings.TrimSpace(a.RefreshToken) != "",
		TokenExpiresAt:  a.TokenExpiresAt,
		ClientID:        a.ClientID,
		AccountID:       a.AccountID,
		BaseURL:         a.BaseURL,
		EffectiveURL:    effectiveAccountBaseURL(a),
		DefaultModel:    a.DefaultModel,
		Models:          append([]string(nil), a.Models...),
		Tier:            a.Tier,
		Weight:          a.Weight,
		Enabled:         a.Enabled,
		Source:          a.Source,
		Healthy:         a.Enabled && sec != "" && cd == 0,
		CooldownSec:     cd,
		TotalRequests:   a.TotalRequests,
		SuccessRequests: a.SuccessRequests,
		ErrorRequests:   a.ErrorRequests,
		InputTokens:     a.InputTokens,
		OutputTokens:    a.OutputTokens,
		CostUSD:         a.CostUSD,
		LastUsedAt:      a.LastUsedAt,
		LastStatus:      a.LastStatus,
		LastError:       a.LastError,
		CooldownUntil:   a.CooldownUntil,
		ConsecutiveErrs: a.ConsecutiveErrs,
		CreatedAt:       a.CreatedAt,
		UpdatedAt:       a.UpdatedAt,
	}
}

func sanitizeStringList(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// estimateRouterCostUSD estimates USD cost for any Claude, OpenAI/Codex, or Gemini model.
func estimateRouterCostUSD(provider, model string, inTok, outTok int64) float64 {
	if inTok <= 0 && outTok <= 0 {
		return 0
	}
	m := strings.ToLower(strings.TrimSpace(model))
	if strings.Contains(m, "/") {
		parts := strings.SplitN(m, "/", 2)
		m = parts[1]
	}
	// Reuse Claude pricing if claude model
	if strings.Contains(m, "claude") || provider == "claude" {
		return estimateClaudeCost(m, claudeMsgUsage{InputTokens: inTok, OutputTokens: outTok})
	}
	var inPerM, outPerM float64
	switch {
	case strings.Contains(m, "gemini-2.5-pro"), strings.Contains(m, "gemini-1.5-pro"):
		inPerM, outPerM = 1.25, 10.0
	case strings.Contains(m, "gemini-2.5-flash-lite"):
		inPerM, outPerM = 0.10, 0.40
	case strings.Contains(m, "gemini"):
		inPerM, outPerM = 0.15, 0.60
	case strings.Contains(m, "gpt-5") && strings.Contains(m, "mini"):
		inPerM, outPerM = 0.25, 2.0
	case strings.Contains(m, "gpt-5") || strings.Contains(m, "codex"):
		inPerM, outPerM = 2.0, 8.0
	case strings.Contains(m, "gpt-4o-mini"), strings.Contains(m, "gpt-4.1-mini"), strings.Contains(m, "o3-mini"), strings.Contains(m, "o4-mini"):
		inPerM, outPerM = 0.15, 0.60
	case strings.Contains(m, "gpt-4o"), strings.Contains(m, "gpt-4.1"), strings.Contains(m, "o3"):
		inPerM, outPerM = 2.5, 10.0
	case strings.Contains(m, "deepseek-reasoner"):
		inPerM, outPerM = 0.55, 2.19
	case strings.Contains(m, "deepseek"):
		inPerM, outPerM = 0.27, 1.10
	default:
		inPerM, outPerM = 1.0, 3.0
	}
	return (float64(inTok)*inPerM + float64(outTok)*outPerM) / 1e6
}

func appendRouterLog(entry AIRouterLogEntry) {
	aiRouterLogsMu.Lock()
	defer aiRouterLogsMu.Unlock()
	if entry.ID == "" {
		entry.ID = genRouterID("req")
	}
	if entry.Time == "" {
		entry.Time = time.Now().UTC().Format(time.RFC3339)
	}
	aiRouterLogs = append(aiRouterLogs, entry)
	if len(aiRouterLogs) > aiRouterMaxLogs {
		aiRouterLogs = aiRouterLogs[len(aiRouterLogs)-aiRouterMaxLogs:]
	}
}

func getRouterLogsCopy() []AIRouterLogEntry {
	aiRouterLogsMu.Lock()
	defer aiRouterLogsMu.Unlock()
	out := make([]AIRouterLogEntry, len(aiRouterLogs))
	for i := range aiRouterLogs {
		out[len(aiRouterLogs)-1-i] = aiRouterLogs[i] // newest first
	}
	return out
}

// ---------- OAuth token refresh ----------

func refreshAccountOAuthToken(ctx context.Context, acctID string) (string, error) {
	aiRouterMu.RLock()
	var acct *AIRouterAccount
	for i := range aiRouterCfg.Accounts {
		if aiRouterCfg.Accounts[i].ID == acctID {
			cp := aiRouterCfg.Accounts[i]
			acct = &cp
			break
		}
	}
	aiRouterMu.RUnlock()
	if acct == nil {
		return "", fmt.Errorf("account not found")
	}
	if strings.TrimSpace(acct.RefreshToken) == "" {
		return "", fmt.Errorf("no refresh token configured for %s", acct.Label)
	}

	var tokenURL string
	var bodyReader io.Reader
	var contentType string

	switch acct.Provider {
	case "claude":
		tokenURL = claudeOAuthTokenURL
		cid := strings.TrimSpace(acct.ClientID)
		if cid == "" {
			cid = claudeOAuthClientID
		}
		payload, _ := json.Marshal(map[string]string{
			"grant_type":    "refresh_token",
			"refresh_token": acct.RefreshToken,
			"client_id":     cid,
		})
		bodyReader = bytes.NewReader(payload)
		contentType = "application/json"
	case "codex", "openai":
		tokenURL = codexOAuthTokenURL
		cid := strings.TrimSpace(acct.ClientID)
		if cid == "" {
			cid = codexOAuthClientID
		}
		form := url.Values{}
		form.Set("grant_type", "refresh_token")
		form.Set("refresh_token", acct.RefreshToken)
		form.Set("client_id", cid)
		bodyReader = strings.NewReader(form.Encode())
		contentType = "application/x-www-form-urlencoded"
	case "google":
		tokenURL = googleOAuthTokenURL
		form := url.Values{}
		form.Set("grant_type", "refresh_token")
		form.Set("refresh_token", acct.RefreshToken)
		if strings.TrimSpace(acct.ClientID) != "" {
			form.Set("client_id", strings.TrimSpace(acct.ClientID))
		}
		if strings.TrimSpace(acct.ClientSecret) != "" {
			form.Set("client_secret", strings.TrimSpace(acct.ClientSecret))
		}
		bodyReader = strings.NewReader(form.Encode())
		contentType = "application/x-www-form-urlencoded"
	default:
		return "", fmt.Errorf("OAuth refresh not supported for provider %s", acct.Provider)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, bodyReader)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 32768))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("oauth refresh HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rb)))
	}
	var tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(rb, &tokResp); err != nil || tokResp.AccessToken == "" {
		return "", fmt.Errorf("oauth refresh returned empty access_token")
	}

	aiRouterMu.Lock()
	for i := range aiRouterCfg.Accounts {
		if aiRouterCfg.Accounts[i].ID == acctID {
			aiRouterCfg.Accounts[i].AccessToken = tokResp.AccessToken
			if tokResp.RefreshToken != "" {
				aiRouterCfg.Accounts[i].RefreshToken = tokResp.RefreshToken
			}
			if tokResp.ExpiresIn > 0 {
				aiRouterCfg.Accounts[i].TokenExpiresAt = time.Now().UTC().Add(time.Duration(tokResp.ExpiresIn) * time.Second).Format(time.RFC3339)
			}
			aiRouterCfg.Accounts[i].UpdatedAt = time.Now().UTC()
			_ = saveAIRouterLocked()
			break
		}
	}
	aiRouterMu.Unlock()
	return tokResp.AccessToken, nil
}

// ---------- Local CLI auto-importer ----------

type aiRouterImportSummary struct {
	Imported int      `json:"imported"`
	Updated  int      `json:"updated"`
	Skipped  int      `json:"skipped"`
	Items    []string `json:"items"`
}

func importLocalCLIAccounts() aiRouterImportSummary {
	var sum aiRouterImportSummary
	now := time.Now().UTC()

	upsert := func(cand AIRouterAccount) {
		aiRouterMu.Lock()
		defer aiRouterMu.Unlock()
		matchIdx := -1
		for i, ex := range aiRouterCfg.Accounts {
			if ex.Provider != cand.Provider {
				continue
			}
			if cand.Email != "" && strings.EqualFold(ex.Email, cand.Email) && ex.AuthMode == cand.AuthMode {
				matchIdx = i
				break
			}
			if ex.Source == "local-cli" && strings.EqualFold(ex.Label, cand.Label) {
				matchIdx = i
				break
			}
		}
		if matchIdx >= 0 {
			ex := &aiRouterCfg.Accounts[matchIdx]
			if cand.APIKey != "" {
				ex.APIKey = cand.APIKey
			}
			if cand.AccessToken != "" {
				ex.AccessToken = cand.AccessToken
			}
			if cand.RefreshToken != "" {
				ex.RefreshToken = cand.RefreshToken
			}
			if cand.TokenExpiresAt != "" {
				ex.TokenExpiresAt = cand.TokenExpiresAt
			}
			if cand.AccountID != "" {
				ex.AccountID = cand.AccountID
			}
			if cand.Email != "" {
				ex.Email = cand.Email
			}
			ex.CooldownUntil = ""
			ex.LastError = ""
			ex.ConsecutiveErrs = 0
			ex.UpdatedAt = now
			sum.Updated++
			sum.Items = append(sum.Items, "updated "+cand.Provider+": "+cand.Label)
		} else {
			cand.ID = genRouterID("acc")
			cand.CreatedAt = now
			cand.UpdatedAt = now
			if cand.Tier < 1 {
				cand.Tier = 1
			}
			if cand.Weight < 1 {
				cand.Weight = 1
			}
			aiRouterCfg.Accounts = append(aiRouterCfg.Accounts, cand)
			sum.Imported++
			sum.Items = append(sum.Items, "imported "+cand.Provider+": "+cand.Label)
		}
		_ = saveAIRouterLocked()
	}

	// 1. Claude CLI profiles (~/.claude, ~/.claude-*, claude2, etc.)
	for _, prof := range discoverClaudeProfiles() {
		credPath := filepath.Join(prof.ConfigDir, ".credentials.json")
		b, err := os.ReadFile(credPath)
		if err != nil {
			continue
		}
		var creds struct {
			ClaudeOAuth *struct {
				AccessToken      string `json:"accessToken"`
				RefreshToken     string `json:"refreshToken"`
				ExpiresAt        int64  `json:"expiresAt"`
				SubscriptionType string `json:"subscriptionType"`
			} `json:"claudeAiOauth"`
		}
		if json.Unmarshal(b, &creds) != nil || creds.ClaudeOAuth == nil || strings.TrimSpace(creds.ClaudeOAuth.AccessToken) == "" {
			continue
		}
		email := ""
		if jb, err := os.ReadFile(prof.JSONPath); err == nil {
			var cfg struct {
				OAuthAccount *struct {
					EmailAddress string `json:"emailAddress"`
				} `json:"oauthAccount"`
			}
			if json.Unmarshal(jb, &cfg) == nil && cfg.OAuthAccount != nil {
				email = strings.TrimSpace(cfg.OAuthAccount.EmailAddress)
			}
		}
		expStr := ""
		if creds.ClaudeOAuth.ExpiresAt > 0 {
			ms := creds.ClaudeOAuth.ExpiresAt
			if ms > 1e12 {
				expStr = time.UnixMilli(ms).UTC().Format(time.RFC3339)
			} else {
				expStr = time.Unix(ms, 0).UTC().Format(time.RFC3339)
			}
		}
		label := prof.ID
		if creds.ClaudeOAuth.SubscriptionType != "" {
			label = prof.ID + " (" + creds.ClaudeOAuth.SubscriptionType + ")"
		}
		upsert(AIRouterAccount{
			Label:          label,
			Provider:       "claude",
			AuthMode:       "oauth",
			Email:          email,
			Note:           "Auto-imported from " + prof.ConfigDir,
			AccessToken:    strings.TrimSpace(creds.ClaudeOAuth.AccessToken),
			RefreshToken:   strings.TrimSpace(creds.ClaudeOAuth.RefreshToken),
			TokenExpiresAt: expStr,
			DefaultModel:   "claude-sonnet-4-6",
			Tier:           1,
			Weight:         1,
			Enabled:        true,
			Source:         "local-cli",
		})
	}

	// 2. Codex CLI (~/.codex/auth.json)
	for _, h := range candidateHomes() {
		codexPath := filepath.Join(h, ".codex", "auth.json")
		b, err := os.ReadFile(codexPath)
		if err != nil {
			continue
		}
		var cx struct {
			OpenAIAPIKey string `json:"OPENAI_API_KEY"`
			Tokens       *struct {
				AccessToken  string `json:"access_token"`
				RefreshToken string `json:"refresh_token"`
				AccountID    string `json:"account_id"`
			} `json:"tokens"`
		}
		if json.Unmarshal(b, &cx) != nil {
			continue
		}
		if cx.Tokens != nil && strings.TrimSpace(cx.Tokens.AccessToken) != "" {
			upsert(AIRouterAccount{
				Label:        "Codex CLI (OAuth)",
				Provider:     "codex",
				AuthMode:     "oauth",
				Note:         "Auto-imported from " + codexPath,
				AccessToken:  strings.TrimSpace(cx.Tokens.AccessToken),
				RefreshToken: strings.TrimSpace(cx.Tokens.RefreshToken),
				AccountID:    strings.TrimSpace(cx.Tokens.AccountID),
				DefaultModel: "gpt-5.3-codex",
				Tier:         1,
				Weight:       1,
				Enabled:      true,
				Source:       "local-cli",
			})
		} else if strings.TrimSpace(cx.OpenAIAPIKey) != "" {
			upsert(AIRouterAccount{
				Label:        "Codex CLI (API Key)",
				Provider:     "codex",
				AuthMode:     "api_key",
				Note:         "Auto-imported from " + codexPath,
				APIKey:       strings.TrimSpace(cx.OpenAIAPIKey),
				DefaultModel: "gpt-5.3-codex",
				Tier:         2,
				Weight:       1,
				Enabled:      true,
				Source:       "local-cli",
			})
		}
		break
	}

	// 3. Gemini CLI (~/.gemini/oauth_creds.json)
	for _, h := range candidateHomes() {
		gemPath := filepath.Join(h, ".gemini", "oauth_creds.json")
		b, err := os.ReadFile(gemPath)
		if err != nil {
			continue
		}
		var gm struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpiryDate   int64  `json:"expiry_date"`
		}
		if json.Unmarshal(b, &gm) == nil && strings.TrimSpace(gm.AccessToken) != "" {
			expStr := ""
			if gm.ExpiryDate > 0 {
				if gm.ExpiryDate > 1e12 {
					expStr = time.UnixMilli(gm.ExpiryDate).UTC().Format(time.RFC3339)
				} else {
					expStr = time.Unix(gm.ExpiryDate, 0).UTC().Format(time.RFC3339)
				}
			}
			upsert(AIRouterAccount{
				Label:          "Gemini CLI (OAuth)",
				Provider:       "google",
				AuthMode:       "oauth",
				Note:           "Auto-imported from " + gemPath,
				AccessToken:    strings.TrimSpace(gm.AccessToken),
				RefreshToken:   strings.TrimSpace(gm.RefreshToken),
				TokenExpiresAt: expStr,
				DefaultModel:   "gemini-2.5-pro",
				Tier:           1,
				Weight:         1,
				Enabled:        true,
				Source:         "local-cli",
			})
			break
		}
	}

	return sum
}

// ---------- Admin API handlers ----------

func buildRouterModelsCatalogLocked() []string {
	seen := map[string]bool{}
	var out []string
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			return
		}
		seen[m] = true
		out = append(out, m)
	}
	for _, c := range aiRouterCfg.Combos {
		if c.Enabled && c.Name != "" {
			add(c.Name)
		}
	}
	enabledProviders := map[string]bool{}
	for _, a := range aiRouterCfg.Accounts {
		if !a.Enabled || accountSecret(a) == "" {
			continue
		}
		enabledProviders[a.Provider] = true
		if a.DefaultModel != "" {
			add(a.Provider + "/" + a.DefaultModel)
		}
		for _, m := range a.Models {
			if strings.Contains(m, "/") {
				add(m)
			} else {
				add(a.Provider + "/" + m)
			}
		}
	}
	for _, sp := range aiRouterProviders {
		if !enabledProviders[sp.ID] {
			continue
		}
		for _, m := range sp.Models {
			add(sp.ID + "/" + m)
		}
	}
	sort.Strings(out)
	return out
}

func handleAIRouterState(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	aiRouterMu.RLock()
	settings := aiRouterCfg.Settings
	accounts := make([]AIRouterAccountPublic, 0, len(aiRouterCfg.Accounts))
	providerCounts := map[string]int{}
	healthyCount := 0
	var totalReqs, successReqs, inTok, outTok int64
	var totalCost float64
	for _, a := range aiRouterCfg.Accounts {
		pub := a.toPublic(now)
		accounts = append(accounts, pub)
		if a.Enabled {
			providerCounts[a.Provider]++
		}
		if pub.Healthy {
			healthyCount++
		}
		totalReqs += a.TotalRequests
		successReqs += a.SuccessRequests
		inTok += a.InputTokens
		outTok += a.OutputTokens
		totalCost += a.CostUSD
	}
	keys := make([]AIRouterAPIKey, len(aiRouterCfg.APIKeys))
	copy(keys, aiRouterCfg.APIKeys)
	for i := range keys {
		keys[i].KeyPreview = maskSecret(keys[i].Key)
	}
	combos := make([]AIRouterCombo, len(aiRouterCfg.Combos))
	copy(combos, aiRouterCfg.Combos)
	models := buildRouterModelsCatalogLocked()
	googleOAuthReady := strings.TrimSpace(aiRouterCfg.GoogleClientID) != ""
	googleClientMasked := maskSecret(aiRouterCfg.GoogleClientID)
	aiRouterMu.RUnlock()

	origin := effectiveOrigin(r)
	writeJSON(w, map[string]any{
		"settings":              settings,
		"accounts":              accounts,
		"apiKeys":               keys,
		"combos":                combos,
		"providers":             aiRouterProviders,
		"availableModels":       models,
		"logs":                  getRouterLogsCopy(),
		"googleOAuthConfigured": googleOAuthReady,
		"googleClientPreview":   googleClientMasked,
		"oauthCallbackUrl":      origin + "/api/ai-router/oauth/callback",
		"endpoints": map[string]string{
			"baseUrl":      origin + "/v1",
			"openaiChat":   origin + "/v1/chat/completions",
			"openaiResp":   origin + "/v1/responses",
			"anthropicMsg": origin + "/v1/messages",
			"models":       origin + "/v1/models",
			"anthropicEnv": origin,
		},
		"stats": map[string]any{
			"totalAccounts":   len(accounts),
			"healthyAccounts": healthyCount,
			"activeKeys":      countEnabledKeys(keys),
			"totalKeys":       len(keys),
			"providerCounts":  providerCounts,
			"totalRequests":   totalReqs,
			"successRequests": successReqs,
			"inputTokens":     inTok,
			"outputTokens":    outTok,
			"costUsd":         totalCost,
		},
	})
}

func countEnabledKeys(keys []AIRouterAPIKey) int {
	n := 0
	for _, k := range keys {
		if k.Enabled {
			n++
		}
	}
	return n
}

func handleAIRouterSettingsSave(w http.ResponseWriter, r *http.Request) {
	var req AIRouterSettings
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	switch req.Strategy {
	case "priority-rr", "round-robin", "least-used", "fill-first":
	default:
		req.Strategy = "priority-rr"
	}
	if req.CooldownSec < 5 {
		req.CooldownSec = 5
	}
	if req.CooldownSec > 3600 {
		req.CooldownSec = 3600
	}
	req.DefaultCombo = strings.TrimSpace(req.DefaultCombo)

	aiRouterMu.Lock()
	aiRouterCfg.Settings = req
	err := saveAIRouterLocked()
	aiRouterMu.Unlock()
	if err != nil {
		httpErr(w, 500, "save failed: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "settings": req})
}

func handleAIRouterAccountUpsert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID             string   `json:"id"`
		Label          string   `json:"label"`
		Provider       string   `json:"provider"`
		AuthMode       string   `json:"authMode"`
		Email          string   `json:"email"`
		Note           string   `json:"note"`
		APIKey         string   `json:"apiKey"`
		AccessToken    string   `json:"accessToken"`
		RefreshToken   string   `json:"refreshToken"`
		TokenExpiresAt string   `json:"tokenExpiresAt"`
		ClientID       string   `json:"clientId"`
		ClientSecret   string   `json:"clientSecret"`
		AccountID      string   `json:"accountId"`
		BaseURL        string   `json:"baseUrl"`
		DefaultModel   string   `json:"defaultModel"`
		Models         []string `json:"models"`
		Tier           int      `json:"tier"`
		Weight         int      `json:"weight"`
		Enabled        *bool    `json:"enabled"`
	}
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	prov := normalizeProvider(req.Provider)
	if prov == "" {
		httpErr(w, 400, "provider must be one of: claude, google, codex, openai, custom")
		return
	}
	label := strings.TrimSpace(req.Label)
	if label == "" {
		httpErr(w, 400, "account label is required")
		return
	}
	authMode := strings.ToLower(strings.TrimSpace(req.AuthMode))
	if authMode != "oauth" && authMode != "api_key" {
		if strings.TrimSpace(req.AccessToken) != "" && strings.TrimSpace(req.APIKey) == "" {
			authMode = "oauth"
		} else {
			authMode = "api_key"
		}
	}
	baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if baseURL != "" {
		u, err := url.Parse(baseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			httpErr(w, 400, "invalid baseUrl (must start with http:// or https://)")
			return
		}
	}
	if prov == "custom" && baseURL == "" {
		httpErr(w, 400, "baseUrl is required for custom OpenAI-compatible provider")
		return
	}
	tier := req.Tier
	if tier < 1 || tier > 3 {
		if authMode == "oauth" {
			tier = 1
		} else {
			tier = 2
		}
	}
	weight := req.Weight
	if weight < 1 {
		weight = 1
	}
	if weight > 100 {
		weight = 100
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	now := time.Now().UTC()
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()

	if req.ID != "" {
		for i := range aiRouterCfg.Accounts {
			if aiRouterCfg.Accounts[i].ID == req.ID {
				a := &aiRouterCfg.Accounts[i]
				a.Label = label
				a.Provider = prov
				a.AuthMode = authMode
				a.Email = strings.TrimSpace(req.Email)
				a.Note = strings.TrimSpace(req.Note)
				if strings.TrimSpace(req.APIKey) != "" {
					a.APIKey = strings.TrimSpace(req.APIKey)
				}
				if strings.TrimSpace(req.AccessToken) != "" {
					a.AccessToken = strings.TrimSpace(req.AccessToken)
				}
				if strings.TrimSpace(req.RefreshToken) != "" {
					a.RefreshToken = strings.TrimSpace(req.RefreshToken)
				}
				if strings.TrimSpace(req.TokenExpiresAt) != "" {
					a.TokenExpiresAt = strings.TrimSpace(req.TokenExpiresAt)
				}
				if strings.TrimSpace(req.ClientID) != "" {
					a.ClientID = strings.TrimSpace(req.ClientID)
				}
				if strings.TrimSpace(req.ClientSecret) != "" {
					a.ClientSecret = strings.TrimSpace(req.ClientSecret)
				}
				a.AccountID = strings.TrimSpace(req.AccountID)
				a.BaseURL = baseURL
				a.DefaultModel = strings.TrimSpace(req.DefaultModel)
				a.Models = sanitizeStringList(req.Models)
				a.Tier = tier
				a.Weight = weight
				a.Enabled = enabled
				a.CooldownUntil = ""
				a.LastError = ""
				a.ConsecutiveErrs = 0
				a.UpdatedAt = now
				if err := saveAIRouterLocked(); err != nil {
					httpErr(w, 500, "save failed: "+err.Error())
					return
				}
				writeJSON(w, map[string]any{"ok": true, "account": a.toPublic(now)})
				return
			}
		}
		httpErr(w, 404, "account not found")
		return
	}

	if strings.TrimSpace(req.APIKey) == "" && strings.TrimSpace(req.AccessToken) == "" {
		httpErr(w, 400, "API key or OAuth access token is required")
		return
	}

	acct := AIRouterAccount{
		ID:             genRouterID("acc"),
		Label:          label,
		Provider:       prov,
		AuthMode:       authMode,
		Email:          strings.TrimSpace(req.Email),
		Note:           strings.TrimSpace(req.Note),
		APIKey:         strings.TrimSpace(req.APIKey),
		AccessToken:    strings.TrimSpace(req.AccessToken),
		RefreshToken:   strings.TrimSpace(req.RefreshToken),
		TokenExpiresAt: strings.TrimSpace(req.TokenExpiresAt),
		ClientID:       strings.TrimSpace(req.ClientID),
		ClientSecret:   strings.TrimSpace(req.ClientSecret),
		AccountID:      strings.TrimSpace(req.AccountID),
		BaseURL:        baseURL,
		DefaultModel:   strings.TrimSpace(req.DefaultModel),
		Models:         sanitizeStringList(req.Models),
		Tier:           tier,
		Weight:         weight,
		Enabled:        enabled,
		Source:         "manual",
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	aiRouterCfg.Accounts = append(aiRouterCfg.Accounts, acct)
	if err := saveAIRouterLocked(); err != nil {
		httpErr(w, 500, "save failed: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "account": acct.toPublic(now)})
}

func handleAIRouterAccountToggle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		httpErr(w, 400, "id is required")
		return
	}
	now := time.Now().UTC()
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()
	for i := range aiRouterCfg.Accounts {
		if aiRouterCfg.Accounts[i].ID == req.ID {
			aiRouterCfg.Accounts[i].Enabled = req.Enabled
			aiRouterCfg.Accounts[i].UpdatedAt = now
			if err := saveAIRouterLocked(); err != nil {
				httpErr(w, 500, err.Error())
				return
			}
			writeJSON(w, map[string]any{"ok": true, "account": aiRouterCfg.Accounts[i].toPublic(now)})
			return
		}
	}
	httpErr(w, 404, "account not found")
}

func handleAIRouterAccountDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		httpErr(w, 400, "id is required")
		return
	}
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()
	idx := -1
	for i, a := range aiRouterCfg.Accounts {
		if a.ID == req.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		httpErr(w, 404, "account not found")
		return
	}
	aiRouterCfg.Accounts = append(aiRouterCfg.Accounts[:idx], aiRouterCfg.Accounts[idx+1:]...)
	if err := saveAIRouterLocked(); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func handleAIRouterClearCooldown(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"` // empty clears all accounts
	}
	_ = readJSON(r, &req)
	aiRouterMu.Lock()
	cleared := 0
	for i := range aiRouterCfg.Accounts {
		if req.ID == "" || aiRouterCfg.Accounts[i].ID == req.ID {
			if aiRouterCfg.Accounts[i].CooldownUntil != "" || aiRouterCfg.Accounts[i].LastError != "" {
				cleared++
			}
			aiRouterCfg.Accounts[i].CooldownUntil = ""
			aiRouterCfg.Accounts[i].LastError = ""
			aiRouterCfg.Accounts[i].ConsecutiveErrs = 0
		}
	}
	_ = saveAIRouterLocked()
	aiRouterMu.Unlock()
	writeJSON(w, map[string]any{"ok": true, "cleared": cleared})
}

func handleAIRouterImportLocal(w http.ResponseWriter, r *http.Request) {
	sum := importLocalCLIAccounts()
	writeJSON(w, map[string]any{"ok": true, "summary": sum})
}

func handleAIRouterImportBulk(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
		AuthMode string `json:"authMode"`
		Tier     int    `json:"tier"`
		BaseURL  string `json:"baseUrl"`
		Payload  string `json:"payload"`
	}
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	raw := strings.TrimSpace(req.Payload)
	if raw == "" {
		httpErr(w, 400, "payload is required")
		return
	}
	now := time.Now().UTC()
	tier := req.Tier
	if tier < 1 || tier > 3 {
		tier = 2
	}
	var added []AIRouterAccount

	// Try parsing known CLI JSON formats first (.credentials.json, codex auth.json, gemini oauth_creds.json, or array)
	if strings.HasPrefix(raw, "{") {
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) == nil {
			if co, ok := m["claudeAiOauth"].(map[string]any); ok {
				at, _ := co["accessToken"].(string)
				rt, _ := co["refreshToken"].(string)
				sub, _ := co["subscriptionType"].(string)
				if strings.TrimSpace(at) != "" {
					lbl := "Claude OAuth"
					if sub != "" {
						lbl += " (" + sub + ")"
					}
					added = append(added, AIRouterAccount{
						ID:           genRouterID("acc"),
						Label:        lbl,
						Provider:     "claude",
						AuthMode:     "oauth",
						AccessToken:  strings.TrimSpace(at),
						RefreshToken: strings.TrimSpace(rt),
						DefaultModel: "claude-sonnet-4-6",
						Tier:         1,
						Weight:       1,
						Enabled:      true,
						Source:       "bulk",
						CreatedAt:    now,
						UpdatedAt:    now,
					})
				}
			} else if toks, ok := m["tokens"].(map[string]any); ok {
				at, _ := toks["access_token"].(string)
				rt, _ := toks["refresh_token"].(string)
				aid, _ := toks["account_id"].(string)
				if strings.TrimSpace(at) != "" {
					added = append(added, AIRouterAccount{
						ID:           genRouterID("acc"),
						Label:        "Codex OAuth",
						Provider:     "codex",
						AuthMode:     "oauth",
						AccessToken:  strings.TrimSpace(at),
						RefreshToken: strings.TrimSpace(rt),
						AccountID:    strings.TrimSpace(aid),
						DefaultModel: "gpt-5.3-codex",
						Tier:         1,
						Weight:       1,
						Enabled:      true,
						Source:       "bulk",
						CreatedAt:    now,
						UpdatedAt:    now,
					})
				}
			} else if at, ok := m["access_token"].(string); ok && strings.TrimSpace(at) != "" {
				prov := normalizeProvider(req.Provider)
				if prov == "" {
					prov = "google"
				}
				rt, _ := m["refresh_token"].(string)
				cid, _ := m["client_id"].(string)
				csec, _ := m["client_secret"].(string)
				added = append(added, AIRouterAccount{
					ID:           genRouterID("acc"),
					Label:        strings.ToUpper(prov[:1]) + prov[1:] + " OAuth",
					Provider:     prov,
					AuthMode:     "oauth",
					AccessToken:  strings.TrimSpace(at),
					RefreshToken: strings.TrimSpace(rt),
					ClientID:     strings.TrimSpace(cid),
					ClientSecret: strings.TrimSpace(csec),
					Tier:         1,
					Weight:       1,
					Enabled:      true,
					Source:       "bulk",
					CreatedAt:    now,
					UpdatedAt:    now,
				})
			}
		}
	}

	// Fallback: line-by-line keys ("key" or "label|key" or "label,key")
	if len(added) == 0 {
		lines := strings.Split(raw, "\n")
		idx := 0
		for _, ln := range lines {
			ln = strings.TrimSpace(ln)
			if ln == "" || strings.HasPrefix(ln, "#") {
				continue
			}
			label := ""
			secret := ln
			if parts := strings.SplitN(ln, "|", 2); len(parts) == 2 {
				label = strings.TrimSpace(parts[0])
				secret = strings.TrimSpace(parts[1])
			} else if parts := strings.SplitN(ln, ",", 2); len(parts) == 2 && !strings.HasPrefix(parts[0], "sk-") && !strings.HasPrefix(parts[0], "AIza") {
				label = strings.TrimSpace(parts[0])
				secret = strings.TrimSpace(parts[1])
			}
			if secret == "" {
				continue
			}
			idx++
			prov := normalizeProvider(req.Provider)
			authMode := strings.ToLower(strings.TrimSpace(req.AuthMode))
			if prov == "" {
				switch {
				case strings.HasPrefix(secret, "sk-ant-oat"):
					prov, authMode = "claude", "oauth"
				case strings.HasPrefix(secret, "sk-ant-"):
					prov, authMode = "claude", "api_key"
				case strings.HasPrefix(secret, "AIza"):
					prov, authMode = "google", "api_key"
				case strings.HasPrefix(secret, "ya29."):
					prov, authMode = "google", "oauth"
				case strings.HasPrefix(secret, "sk-"):
					prov, authMode = "openai", "api_key"
				default:
					prov = "custom"
				}
			}
			if authMode != "oauth" && authMode != "api_key" {
				if strings.HasPrefix(secret, "sk-ant-oat") || strings.HasPrefix(secret, "ya29.") {
					authMode = "oauth"
				} else {
					authMode = "api_key"
				}
			}
			if label == "" {
				label = fmt.Sprintf("%s #%d", strings.ToUpper(prov[:1])+prov[1:], idx)
			}
			acc := AIRouterAccount{
				ID:        genRouterID("acc"),
				Label:     label,
				Provider:  prov,
				AuthMode:  authMode,
				BaseURL:   strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"),
				Tier:      tier,
				Weight:    1,
				Enabled:   true,
				Source:    "bulk",
				CreatedAt: now,
				UpdatedAt: now,
			}
			if authMode == "oauth" {
				acc.AccessToken = secret
			} else {
				acc.APIKey = secret
			}
			added = append(added, acc)
		}
	}

	if len(added) == 0 {
		httpErr(w, 400, "no valid credentials found in payload")
		return
	}

	aiRouterMu.Lock()
	aiRouterCfg.Accounts = append(aiRouterCfg.Accounts, added...)
	err := saveAIRouterLocked()
	aiRouterMu.Unlock()
	if err != nil {
		httpErr(w, 500, "save failed: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "imported": len(added)})
}

func handleAIRouterKeyUpsert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID               string   `json:"id"`
		Name             string   `json:"name"`
		Key              string   `json:"key"` // optional custom key; auto-generated when creating if blank
		Enabled          *bool    `json:"enabled"`
		AllowedProviders []string `json:"allowedProviders"`
		AllowedModels    []string `json:"allowedModels"`
		DefaultCombo     string   `json:"defaultCombo"`
		RateLimitRPM     int      `json:"rateLimitRpm"`
		MonthlyBudgetUSD float64  `json:"monthlyBudgetUsd"`
		Note             string   `json:"note"`
	}
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		httpErr(w, 400, "key name is required")
		return
	}
	customKey := strings.TrimSpace(req.Key)
	if len(customKey) > aiRouterMaxKeyLen {
		httpErr(w, 400, "API key is too long")
		return
	}
	if customKey != "" && len(customKey) < 8 {
		httpErr(w, 400, "custom API key must be at least 8 characters")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if req.RateLimitRPM < 0 {
		req.RateLimitRPM = 0
	}
	if req.MonthlyBudgetUSD < 0 {
		req.MonthlyBudgetUSD = 0
	}
	var allowedProvs []string
	for _, p := range req.AllowedProviders {
		if np := normalizeProvider(p); np != "" {
			allowedProvs = append(allowedProvs, np)
		}
	}
	allowedProvs = sanitizeStringList(allowedProvs)
	allowedModels := sanitizeStringList(req.AllowedModels)

	now := time.Now().UTC()
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()

	if req.ID != "" {
		for i := range aiRouterCfg.APIKeys {
			if aiRouterCfg.APIKeys[i].ID == req.ID {
				k := &aiRouterCfg.APIKeys[i]
				if customKey != "" && customKey != k.Key {
					for j, other := range aiRouterCfg.APIKeys {
						if j != i && other.Key == customKey {
							httpErr(w, 409, "another API key already uses this exact value")
							return
						}
					}
					k.Key = customKey
					k.KeyPreview = maskSecret(customKey)
				}
				k.Name = name
				k.Enabled = enabled
				k.AllowedProviders = allowedProvs
				k.AllowedModels = allowedModels
				k.DefaultCombo = strings.TrimSpace(req.DefaultCombo)
				k.RateLimitRPM = req.RateLimitRPM
				k.MonthlyBudgetUSD = req.MonthlyBudgetUSD
				k.Note = strings.TrimSpace(req.Note)
				k.UpdatedAt = now
				if err := saveAIRouterLocked(); err != nil {
					httpErr(w, 500, "save failed: "+err.Error())
					return
				}
				writeJSON(w, map[string]any{"ok": true, "apiKey": *k})
				return
			}
		}
		httpErr(w, 404, "API key not found")
		return
	}

	keyVal := customKey
	if keyVal == "" {
		keyVal = genRouterAPIKey()
	}
	for _, other := range aiRouterCfg.APIKeys {
		if other.Key == keyVal {
			httpErr(w, 409, "an API key with this exact value already exists")
			return
		}
	}
	k := AIRouterAPIKey{
		ID:               genRouterID("key"),
		Name:             name,
		Key:              keyVal,
		KeyPreview:       maskSecret(keyVal),
		Enabled:          enabled,
		AllowedProviders: allowedProvs,
		AllowedModels:    allowedModels,
		DefaultCombo:     strings.TrimSpace(req.DefaultCombo),
		RateLimitRPM:     req.RateLimitRPM,
		MonthlyBudgetUSD: req.MonthlyBudgetUSD,
		Note:             strings.TrimSpace(req.Note),
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	aiRouterCfg.APIKeys = append(aiRouterCfg.APIKeys, k)
	if err := saveAIRouterLocked(); err != nil {
		httpErr(w, 500, "save failed: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "apiKey": k})
}

func handleAIRouterKeyToggle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		httpErr(w, 400, "id is required")
		return
	}
	now := time.Now().UTC()
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()
	for i := range aiRouterCfg.APIKeys {
		if aiRouterCfg.APIKeys[i].ID == req.ID {
			aiRouterCfg.APIKeys[i].Enabled = req.Enabled
			aiRouterCfg.APIKeys[i].UpdatedAt = now
			if err := saveAIRouterLocked(); err != nil {
				httpErr(w, 500, err.Error())
				return
			}
			writeJSON(w, map[string]any{"ok": true, "apiKey": aiRouterCfg.APIKeys[i]})
			return
		}
	}
	httpErr(w, 404, "API key not found")
}

func handleAIRouterKeyDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		httpErr(w, 400, "id is required")
		return
	}
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()
	idx := -1
	for i, k := range aiRouterCfg.APIKeys {
		if k.ID == req.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		httpErr(w, 404, "API key not found")
		return
	}
	aiRouterCfg.APIKeys = append(aiRouterCfg.APIKeys[:idx], aiRouterCfg.APIKeys[idx+1:]...)
	if err := saveAIRouterLocked(); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func handleAIRouterComboUpsert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Enabled     *bool    `json:"enabled"`
		Targets     []string `json:"targets"`
	}
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		httpErr(w, 400, "combo name is required")
		return
	}
	targets := sanitizeStringList(req.Targets)
	if len(targets) == 0 {
		httpErr(w, 400, "at least one fallback target (e.g. claude/claude-sonnet-4-6) is required")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	now := time.Now().UTC()
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()

	for i := range aiRouterCfg.Combos {
		if strings.EqualFold(aiRouterCfg.Combos[i].Name, name) && aiRouterCfg.Combos[i].ID != req.ID {
			httpErr(w, 409, "a combo with this name already exists")
			return
		}
	}

	if req.ID != "" {
		for i := range aiRouterCfg.Combos {
			if aiRouterCfg.Combos[i].ID == req.ID {
				c := &aiRouterCfg.Combos[i]
				c.Name = name
				c.Description = strings.TrimSpace(req.Description)
				c.Enabled = enabled
				c.Targets = targets
				c.UpdatedAt = now
				if err := saveAIRouterLocked(); err != nil {
					httpErr(w, 500, err.Error())
					return
				}
				writeJSON(w, map[string]any{"ok": true, "combo": *c})
				return
			}
		}
		httpErr(w, 404, "combo not found")
		return
	}

	c := AIRouterCombo{
		ID:          genRouterID("combo"),
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		Enabled:     enabled,
		Targets:     targets,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	aiRouterCfg.Combos = append(aiRouterCfg.Combos, c)
	if err := saveAIRouterLocked(); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "combo": c})
}

func handleAIRouterComboDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		httpErr(w, 400, "id is required")
		return
	}
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()
	idx := -1
	for i, c := range aiRouterCfg.Combos {
		if c.ID == req.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		httpErr(w, 404, "combo not found")
		return
	}
	aiRouterCfg.Combos = append(aiRouterCfg.Combos[:idx], aiRouterCfg.Combos[idx+1:]...)
	if err := saveAIRouterLocked(); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func handleAIRouterLogsClear(w http.ResponseWriter, r *http.Request) {
	aiRouterLogsMu.Lock()
	aiRouterLogs = nil
	aiRouterLogsMu.Unlock()
	writeJSON(w, map[string]any{"ok": true})
}

// ---------- API Key verification & rate limiting ----------

func extractClientAPIKey(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			return strings.TrimSpace(auth[7:])
		}
	}
	if k := strings.TrimSpace(r.Header.Get("x-api-key")); k != "" {
		return k
	}
	if k := strings.TrimSpace(r.Header.Get("x-goog-api-key")); k != "" {
		return k
	}
	if k := strings.TrimSpace(r.URL.Query().Get("key")); k != "" {
		return k
	}
	return ""
}

func authenticateRouterRequest(r *http.Request) (*AIRouterAPIKey, int, string) {
	aiRouterMu.RLock()
	enabled := aiRouterCfg.Settings.Enabled
	requireKey := aiRouterCfg.Settings.RequireKey
	keys := make([]AIRouterAPIKey, len(aiRouterCfg.APIKeys))
	copy(keys, aiRouterCfg.APIKeys)
	aiRouterMu.RUnlock()

	if !enabled {
		return nil, http.StatusServiceUnavailable, "AI Router is disabled in Server Console"
	}

	raw := extractClientAPIKey(r)
	if raw == "" {
		if !requireKey {
			return nil, 0, ""
		}
		return nil, http.StatusUnauthorized, "Missing API key (pass Authorization: Bearer <key> or x-api-key: <key>)"
	}

	var matched *AIRouterAPIKey
	for i := range keys {
		if subtle.ConstantTimeCompare([]byte(keys[i].Key), []byte(raw)) == 1 {
			cp := keys[i]
			matched = &cp
			break
		}
	}
	if matched == nil {
		return nil, http.StatusUnauthorized, "Invalid AI Router API key"
	}
	if !matched.Enabled {
		return nil, http.StatusForbidden, "API key is disabled"
	}
	if matched.MonthlyBudgetUSD > 0 && matched.CostUSD >= matched.MonthlyBudgetUSD {
		return nil, http.StatusTooManyRequests, fmt.Sprintf("API key budget limit ($%.2f) reached", matched.MonthlyBudgetUSD)
	}
	if matched.RateLimitRPM > 0 {
		now := time.Now()
		cut := now.Add(-time.Minute)
		aiRouterRateMu.Lock()
		hits := aiRouterKeyHits[matched.ID]
		kept := hits[:0]
		for _, t := range hits {
			if t.After(cut) {
				kept = append(kept, t)
			}
		}
		if len(kept) >= matched.RateLimitRPM {
			aiRouterKeyHits[matched.ID] = kept
			aiRouterRateMu.Unlock()
			return nil, http.StatusTooManyRequests, fmt.Sprintf("API key rate limit exceeded (%d RPM)", matched.RateLimitRPM)
		}
		aiRouterKeyHits[matched.ID] = append(kept, now)
		aiRouterRateMu.Unlock()
	}
	return matched, 0, ""
}

func keyAllowsProvider(k *AIRouterAPIKey, provider string) bool {
	if k == nil || len(k.AllowedProviders) == 0 {
		return true
	}
	for _, p := range k.AllowedProviders {
		if strings.EqualFold(p, provider) {
			return true
		}
	}
	return false
}

func keyAllowsModel(k *AIRouterAPIKey, reqModel, resolvedModel string) bool {
	if k == nil || len(k.AllowedModels) == 0 {
		return true
	}
	for _, m := range k.AllowedModels {
		if m == "*" || strings.EqualFold(m, reqModel) || strings.EqualFold(m, resolvedModel) {
			return true
		}
		if strings.HasSuffix(m, "*") {
			pref := strings.TrimSuffix(m, "*")
			if strings.HasPrefix(strings.ToLower(reqModel), strings.ToLower(pref)) ||
				strings.HasPrefix(strings.ToLower(resolvedModel), strings.ToLower(pref)) {
				return true
			}
		}
	}
	return false
}

// ---------- Built-in OAuth PKCE Login Link & Token Exchange ----------

type aiRouterOAuthFlow struct {
	FlowID       string
	State        string
	Provider     string // claude | codex | google
	Verifier     string
	RedirectURI  string
	ClientID     string
	ClientSecret string
	AccountObjID string
	Label        string
	Email        string
	AccountID    string
	BaseURL      string
	DefaultModel string
	Models       []string
	Tier         int
	Weight       int
	Note         string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	Done         bool
	DoneError    string
	SavedAccount *AIRouterAccountPublic
}

var (
	aiRouterOAuthMu    sync.Mutex
	aiRouterOAuthFlows = map[string]*aiRouterOAuthFlow{}
)

func genPKCEPair() (verifier string, challenge string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func sweepExpiredOAuthFlowsLocked(now time.Time) {
	for id, fl := range aiRouterOAuthFlows {
		if now.After(fl.ExpiresAt) {
			delete(aiRouterOAuthFlows, id)
		}
	}
}

func handleAIRouterOAuthStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID           string   `json:"id"`
		Provider     string   `json:"provider"`
		Label        string   `json:"label"`
		Email        string   `json:"email"`
		ClientID     string   `json:"clientId"`
		ClientSecret string   `json:"clientSecret"`
		SaveDefaults bool     `json:"saveDefaults"`
		RedirectMode string   `json:"redirectMode"` // web | loopback (for google)
		AccountID    string   `json:"accountId"`
		BaseURL      string   `json:"baseUrl"`
		DefaultModel string   `json:"defaultModel"`
		Models       []string `json:"models"`
		Tier         int      `json:"tier"`
		Weight       int      `json:"weight"`
		Note         string   `json:"note"`
		RedirectURI  string   `json:"redirectUri"`
	}
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	prov := normalizeProvider(req.Provider)
	if prov != "claude" && prov != "codex" && prov != "google" {
		httpErr(w, 400, "OAuth login link supports: claude, codex, google (for openai/custom use API Key mode)")
		return
	}

	verifier, challenge, err := genPKCEPair()
	if err != nil {
		httpErr(w, 500, "failed generating PKCE challenge")
		return
	}
	stBuf := make([]byte, 24)
	if _, err := rand.Read(stBuf); err != nil {
		httpErr(w, 500, "failed generating OAuth state")
		return
	}
	state := hex.EncodeToString(stBuf)

	var clientID, clientSecret, redirectURI, authURL, flowType, instructions string
	q := url.Values{}

	switch prov {
	case "claude":
		clientID = strings.TrimSpace(req.ClientID)
		if clientID == "" {
			clientID = claudeOAuthClientID
		}
		redirectURI = "https://console.anthropic.com/oauth/code/callback"
		q.Set("code", "true")
		q.Set("client_id", clientID)
		q.Set("response_type", "code")
		q.Set("redirect_uri", redirectURI)
		q.Set("scope", "org:create_api_key user:profile user:inference")
		q.Set("code_challenge", challenge)
		q.Set("code_challenge_method", "S256")
		q.Set("state", state)
		authURL = claudeOAuthAuthURL + "?" + q.Encode()
		flowType = "paste_code"
		instructions = "Sign in with Claude Pro/Max in the new tab, then copy the Authentication Code (code#state) and paste below."
	case "codex":
		clientID = strings.TrimSpace(req.ClientID)
		if clientID == "" {
			clientID = codexOAuthClientID
		}
		redirectURI = "http://localhost:1455/auth/callback"
		q.Set("response_type", "code")
		q.Set("client_id", clientID)
		q.Set("redirect_uri", redirectURI)
		q.Set("scope", "openid profile email offline_access")
		q.Set("code_challenge", challenge)
		q.Set("code_challenge_method", "S256")
		q.Set("state", state)
		q.Set("id_token_add_organizations", "true")
		q.Set("codex_cli_simplified_flow", "true")
		q.Set("originator", "codex_cli_rs")
		authURL = codexOAuthAuthURL + "?" + q.Encode()
		flowType = "paste_callback"
		instructions = "Sign in with ChatGPT. If contabo-ai-sync is running on your Mac it auto-captures localhost:1455 — otherwise copy the redirected URL (?code=...) and paste below."
	case "google":
		clientID = strings.TrimSpace(req.ClientID)
		clientSecret = strings.TrimSpace(req.ClientSecret)
		if clientID == "" {
			aiRouterMu.RLock()
			clientID = strings.TrimSpace(aiRouterCfg.GoogleClientID)
			if clientSecret == "" {
				clientSecret = strings.TrimSpace(aiRouterCfg.GoogleClientSecret)
			}
			aiRouterMu.RUnlock()
		} else if req.SaveDefaults {
			aiRouterMu.Lock()
			aiRouterCfg.GoogleClientID = clientID
			if clientSecret != "" {
				aiRouterCfg.GoogleClientSecret = clientSecret
			}
			_ = saveAIRouterLocked()
			aiRouterMu.Unlock()
		}
		if clientID == "" {
			httpErr(w, 400, "Google OAuth requires a Google Cloud OAuth Client ID (save once in Google OAuth App setup, or switch to API Key mode AIza...)")
			return
		}
		redirectURI = strings.TrimSpace(req.RedirectURI)
		if redirectURI == "" {
			if req.RedirectMode == "loopback" {
				redirectURI = "http://localhost:8085/oauth2callback"
			} else {
				redirectURI = effectiveOrigin(r) + "/api/ai-router/oauth/callback"
			}
		}
		q.Set("response_type", "code")
		q.Set("client_id", clientID)
		q.Set("redirect_uri", redirectURI)
		q.Set("scope", "openid email https://www.googleapis.com/auth/generative-language.retriever https://www.googleapis.com/auth/cloud-platform")
		q.Set("access_type", "offline")
		q.Set("prompt", "consent")
		q.Set("code_challenge", challenge)
		q.Set("code_challenge_method", "S256")
		q.Set("state", state)
		authURL = googleOAuthAuthURL + "?" + q.Encode()
		if strings.Contains(redirectURI, "/api/ai-router/oauth/callback") {
			flowType = "web_callback"
			instructions = "Sign in with Google; this modal will auto-save as soon as the callback returns."
		} else {
			flowType = "paste_callback"
			instructions = "Sign in with Google. If contabo-ai-sync is running on your Mac it auto-captures localhost:8085 — otherwise paste the redirected URL (?code=...) below."
		}
	}

	tier := req.Tier
	if tier < 1 || tier > 3 {
		tier = 1
	}
	weight := req.Weight
	if weight < 1 {
		weight = 1
	}
	if weight > 100 {
		weight = 100
	}

	now := time.Now().UTC()
	fl := &aiRouterOAuthFlow{
		FlowID:       genRouterID("oa"),
		State:        state,
		Provider:     prov,
		Verifier:     verifier,
		RedirectURI:  redirectURI,
		ClientID:     clientID,
		ClientSecret: clientSecret,
		AccountObjID: strings.TrimSpace(req.ID),
		Label:        strings.TrimSpace(req.Label),
		Email:        strings.TrimSpace(req.Email),
		AccountID:    strings.TrimSpace(req.AccountID),
		BaseURL:      strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"),
		DefaultModel: strings.TrimSpace(req.DefaultModel),
		Models:       sanitizeStringList(req.Models),
		Tier:         tier,
		Weight:       weight,
		Note:         strings.TrimSpace(req.Note),
		CreatedAt:    now,
		ExpiresAt:    now.Add(15 * time.Minute),
	}

	aiRouterOAuthMu.Lock()
	sweepExpiredOAuthFlowsLocked(now)
	aiRouterOAuthFlows[fl.FlowID] = fl
	aiRouterOAuthMu.Unlock()

	writeJSON(w, map[string]any{
		"ok":           true,
		"flowId":       fl.FlowID,
		"provider":     prov,
		"authUrl":      authURL,
		"redirectUri":  redirectURI,
		"flowType":     flowType,
		"instructions": instructions,
		"expiresInSec": 900,
	})
}

func parseOAuthCodeInput(raw string) (code string, returnedState string, oauthErr string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", ""
	}
	// 1. Full callback URL or query fragment (?code=...&state=...)
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.Contains(s, "code=") || strings.Contains(s, "error=") {
		parseTarget := s
		if !strings.Contains(s, "://") {
			parseTarget = "http://localhost/cb?" + strings.TrimPrefix(s, "?")
		}
		if u, err := url.Parse(parseTarget); err == nil {
			q := u.Query()
			if e := strings.TrimSpace(q.Get("error")); e != "" {
				desc := strings.TrimSpace(q.Get("error_description"))
				if desc != "" {
					e += ": " + desc
				}
				return "", q.Get("state"), e
			}
			if c := strings.TrimSpace(q.Get("code")); c != "" {
				// Handle Anthropic case if URL fragment/code carries #state
				if idx := strings.IndexByte(c, '#'); idx > 0 {
					return c[:idx], c[idx+1:], ""
				}
				return c, strings.TrimSpace(q.Get("state")), ""
			}
		}
	}
	// 2. Anthropic code#state paste
	if idx := strings.IndexByte(s, '#'); idx > 0 {
		return strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+1:]), ""
	}
	return s, "", ""
}

func decodeJWTClaimsMap(jwtTok string) map[string]any {
	parts := strings.Split(strings.TrimSpace(jwtTok), ".")
	if len(parts) < 2 {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}

func completeOAuthFlowExchange(ctx context.Context, fl *aiRouterOAuthFlow, rawCode, returnedState string) (*AIRouterAccountPublic, error) {
	if fl == nil {
		return nil, fmt.Errorf("OAuth flow not found or expired")
	}
	if time.Now().UTC().After(fl.ExpiresAt) {
		return nil, fmt.Errorf("OAuth login link expired; generate a new link")
	}
	if returnedState != "" && subtle.ConstantTimeCompare([]byte(returnedState), []byte(fl.State)) != 1 {
		return nil, fmt.Errorf("OAuth state mismatch (please use the code/URL from your most recent login link)")
	}
	code := strings.TrimSpace(rawCode)
	if code == "" {
		return nil, fmt.Errorf("authorization code is empty")
	}

	var tokenURL string
	var bodyReader io.Reader
	var contentType string

	switch fl.Provider {
	case "claude":
		tokenURL = claudeOAuthTokenURL
		bodyMap := map[string]string{
			"grant_type":    "authorization_code",
			"code":          code,
			"state":         fl.State,
			"client_id":     fl.ClientID,
			"redirect_uri":  fl.RedirectURI,
			"code_verifier": fl.Verifier,
		}
		pb, _ := json.Marshal(bodyMap)
		bodyReader = bytes.NewReader(pb)
		contentType = "application/json"
	case "codex":
		tokenURL = codexOAuthTokenURL
		form := url.Values{}
		form.Set("grant_type", "authorization_code")
		form.Set("code", code)
		form.Set("client_id", fl.ClientID)
		form.Set("redirect_uri", fl.RedirectURI)
		form.Set("code_verifier", fl.Verifier)
		bodyReader = strings.NewReader(form.Encode())
		contentType = "application/x-www-form-urlencoded"
	case "google":
		tokenURL = googleOAuthTokenURL
		form := url.Values{}
		form.Set("grant_type", "authorization_code")
		form.Set("code", code)
		form.Set("client_id", fl.ClientID)
		if fl.ClientSecret != "" {
			form.Set("client_secret", fl.ClientSecret)
		}
		form.Set("redirect_uri", fl.RedirectURI)
		form.Set("code_verifier", fl.Verifier)
		bodyReader = strings.NewReader(form.Encode())
		contentType = "application/x-www-form-urlencoded"
	default:
		return nil, fmt.Errorf("unsupported OAuth provider %q", fl.Provider)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")

	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("token exchange failed: %v", err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 65536))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("token exchange HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rb)))
	}

	var tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Account      *struct {
			EmailAddress string `json:"email_address"`
		} `json:"account"`
		Organization *struct {
			Name string `json:"name"`
		} `json:"organization"`
	}
	if err := json.Unmarshal(rb, &tokResp); err != nil || strings.TrimSpace(tokResp.AccessToken) == "" {
		return nil, fmt.Errorf("token endpoint returned empty access_token")
	}

	email := fl.Email
	accountID := fl.AccountID
	if tokResp.Account != nil && strings.TrimSpace(tokResp.Account.EmailAddress) != "" {
		email = strings.TrimSpace(tokResp.Account.EmailAddress)
	}
	if claims := decodeJWTClaimsMap(tokResp.IDToken); claims != nil {
		if email == "" {
			if e, ok := claims["email"].(string); ok {
				email = strings.TrimSpace(e)
			}
		}
		if accountID == "" {
			if authClaim, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
				if aid, ok := authClaim["chatgpt_account_id"].(string); ok {
					accountID = strings.TrimSpace(aid)
				}
			}
		}
	}

	expStr := ""
	if tokResp.ExpiresIn > 0 {
		expStr = time.Now().UTC().Add(time.Duration(tokResp.ExpiresIn) * time.Second).Format(time.RFC3339)
	}

	label := fl.Label
	if label == "" {
		prefix := "Claude"
		switch fl.Provider {
		case "codex":
			prefix = "Codex"
		case "google":
			prefix = "Google Gemini"
		}
		if email != "" {
			label = prefix + " (" + email + ")"
		} else {
			label = prefix + " OAuth"
		}
	}
	defModel := fl.DefaultModel
	if defModel == "" {
		switch fl.Provider {
		case "claude":
			defModel = "claude-sonnet-4-6"
		case "codex":
			defModel = "gpt-5.3-codex"
		case "google":
			defModel = "gemini-2.5-pro"
		}
	}

	now := time.Now().UTC()
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()

	var saved AIRouterAccount
	updated := false
	if fl.AccountObjID != "" {
		for i := range aiRouterCfg.Accounts {
			if aiRouterCfg.Accounts[i].ID == fl.AccountObjID {
				a := &aiRouterCfg.Accounts[i]
				a.Label = label
				a.Provider = fl.Provider
				a.AuthMode = "oauth"
				if email != "" {
					a.Email = email
				}
				a.AccessToken = strings.TrimSpace(tokResp.AccessToken)
				if strings.TrimSpace(tokResp.RefreshToken) != "" {
					a.RefreshToken = strings.TrimSpace(tokResp.RefreshToken)
				}
				if expStr != "" {
					a.TokenExpiresAt = expStr
				}
				if fl.ClientID != "" {
					a.ClientID = fl.ClientID
				}
				if fl.ClientSecret != "" {
					a.ClientSecret = fl.ClientSecret
				}
				if accountID != "" {
					a.AccountID = accountID
				}
				a.CooldownUntil = ""
				a.LastError = ""
				a.ConsecutiveErrs = 0
				a.Enabled = true
				a.UpdatedAt = now
				saved = *a
				updated = true
				break
			}
		}
	}
	if !updated {
		saved = AIRouterAccount{
			ID:             genRouterID("acc"),
			Label:          label,
			Provider:       fl.Provider,
			AuthMode:       "oauth",
			Email:          email,
			Note:           fl.Note,
			AccessToken:    strings.TrimSpace(tokResp.AccessToken),
			RefreshToken:   strings.TrimSpace(tokResp.RefreshToken),
			TokenExpiresAt: expStr,
			ClientID:       fl.ClientID,
			ClientSecret:   fl.ClientSecret,
			AccountID:      accountID,
			BaseURL:        fl.BaseURL,
			DefaultModel:   defModel,
			Models:         fl.Models,
			Tier:           fl.Tier,
			Weight:         fl.Weight,
			Enabled:        true,
			Source:         "oauth-login",
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		aiRouterCfg.Accounts = append(aiRouterCfg.Accounts, saved)
	}
	if err := saveAIRouterLocked(); err != nil {
		return nil, fmt.Errorf("failed saving account: %v", err)
	}
	pub := saved.toPublic(now)
	return &pub, nil
}

func handleAIRouterOAuthExchange(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FlowID       string   `json:"flowId"`
		Code         string   `json:"code"`
		Label        string   `json:"label"`
		Email        string   `json:"email"`
		AccountID    string   `json:"accountId"`
		BaseURL      string   `json:"baseUrl"`
		DefaultModel string   `json:"defaultModel"`
		Models       []string `json:"models"`
		Tier         int      `json:"tier"`
		Weight       int      `json:"weight"`
		Note         string   `json:"note"`
	}
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	code, retState, oauthErr := parseOAuthCodeInput(req.Code)
	if oauthErr != "" {
		httpErr(w, 400, "OAuth provider returned error: "+oauthErr)
		return
	}
	if code == "" {
		httpErr(w, 400, "paste the authentication code or full callback URL")
		return
	}

	aiRouterOAuthMu.Lock()
	fl := aiRouterOAuthFlows[strings.TrimSpace(req.FlowID)]
	if fl == nil {
		aiRouterOAuthMu.Unlock()
		httpErr(w, 404, "OAuth session expired or not found — click Generate Login Link again")
		return
	}
	if fl.Done && fl.SavedAccount != nil {
		pub := fl.SavedAccount
		aiRouterOAuthMu.Unlock()
		writeJSON(w, map[string]any{"ok": true, "account": pub})
		return
	}
	if s := strings.TrimSpace(req.Label); s != "" {
		fl.Label = s
	}
	if s := strings.TrimSpace(req.Email); s != "" {
		fl.Email = s
	}
	if s := strings.TrimSpace(req.AccountID); s != "" {
		fl.AccountID = s
	}
	if s := strings.TrimSpace(req.BaseURL); s != "" {
		fl.BaseURL = strings.TrimRight(s, "/")
	}
	if s := strings.TrimSpace(req.DefaultModel); s != "" {
		fl.DefaultModel = s
	}
	if len(req.Models) > 0 {
		fl.Models = sanitizeStringList(req.Models)
	}
	if req.Tier >= 1 && req.Tier <= 3 {
		fl.Tier = req.Tier
	}
	if req.Weight >= 1 && req.Weight <= 100 {
		fl.Weight = req.Weight
	}
	if s := strings.TrimSpace(req.Note); s != "" {
		fl.Note = s
	}
	flCopy := *fl
	aiRouterOAuthMu.Unlock()

	pub, err := completeOAuthFlowExchange(r.Context(), &flCopy, code, retState)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}

	aiRouterOAuthMu.Lock()
	if cur := aiRouterOAuthFlows[flCopy.FlowID]; cur != nil {
		cur.Done = true
		cur.DoneError = ""
		cur.SavedAccount = pub
	}
	aiRouterOAuthMu.Unlock()

	writeJSON(w, map[string]any{"ok": true, "account": pub})
}

func handleAIRouterOAuthStatus(w http.ResponseWriter, r *http.Request) {
	flowID := strings.TrimSpace(r.URL.Query().Get("flowId"))
	aiRouterOAuthMu.Lock()
	defer aiRouterOAuthMu.Unlock()
	sweepExpiredOAuthFlowsLocked(time.Now().UTC())
	fl := aiRouterOAuthFlows[flowID]
	if fl == nil {
		httpErr(w, 404, "OAuth flow expired or not found")
		return
	}
	writeJSON(w, map[string]any{
		"ok":      true,
		"done":    fl.Done,
		"error":   fl.DoneError,
		"account": fl.SavedAccount,
	})
}

func writeOAuthCallbackHTML(w http.ResponseWriter, title, msg string, ok bool) {
	color := "#15803d"
	if !ok {
		color = "#b91c1c"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>
<style>body{font-family:system-ui,-apple-system,sans-serif;background:#0f172a;color:#e2e8f0;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0}
.box{background:#1e293b;border:1px solid #334155;border-radius:14px;padding:28px 32px;max-width:460px;text-align:center;box-shadow:0 20px 50px rgba(0,0,0,.4)}
.pill{display:inline-block;padding:4px 12px;border-radius:999px;font-size:12px;font-weight:700;background:%s;color:#fff;margin-bottom:12px}
p{color:#94a3b8;line-height:1.5}</style></head>
<body><div class="box"><div class="pill">%s</div><h2 style="margin:4px 0 10px">%s</h2><p>%s</p><p style="font-size:12px">You can close this tab and return to Server Console.</p></div></body></html>`,
		html.EscapeString(title), color, map[bool]string{true: "CONNECTED", false: "ERROR"}[ok], html.EscapeString(title), html.EscapeString(msg))
}

func processOAuthCallback(ctx context.Context, state, code, oauthErr string) (int, string, string, bool, *AIRouterAccountPublic) {
	if state == "" {
		return http.StatusBadRequest, "Missing OAuth State", "No state parameter present in callback URL.", false, nil
	}

	now := time.Now().UTC()
	aiRouterOAuthMu.Lock()
	sweepExpiredOAuthFlowsLocked(now)
	var fl *aiRouterOAuthFlow
	for _, item := range aiRouterOAuthFlows {
		if subtle.ConstantTimeCompare([]byte(item.State), []byte(state)) == 1 {
			fl = item
			break
		}
	}
	if fl == nil {
		aiRouterOAuthMu.Unlock()
		return http.StatusNotFound, "OAuth Session Expired", "This login link expired or does not match an active request. Generate a new link from AI Router.", false, nil
	}
	if fl.Done {
		saved := fl.SavedAccount
		errTxt := fl.DoneError
		aiRouterOAuthMu.Unlock()
		if errTxt != "" {
			return http.StatusBadRequest, "OAuth Connection Failed", errTxt, false, nil
		}
		name := "Account"
		if saved != nil {
			name = saved.Label
		}
		return http.StatusOK, "AI Account Connected", name + " is saved to your AI Router pool.", true, saved
	}
	if oauthErr != "" {
		fl.Done = true
		fl.DoneError = oauthErr
		aiRouterOAuthMu.Unlock()
		return http.StatusBadRequest, "OAuth Declined", oauthErr, false, nil
	}
	flCopy := *fl
	aiRouterOAuthMu.Unlock()

	pub, err := completeOAuthFlowExchange(ctx, &flCopy, code, state)
	aiRouterOAuthMu.Lock()
	if cur := aiRouterOAuthFlows[flCopy.FlowID]; cur != nil {
		cur.Done = true
		if err != nil {
			cur.DoneError = err.Error()
		} else {
			cur.DoneError = ""
			cur.SavedAccount = pub
		}
	}
	aiRouterOAuthMu.Unlock()

	if err != nil {
		return http.StatusBadRequest, "Token Exchange Failed", err.Error(), false, nil
	}
	return http.StatusOK, "AI Account Connected", pub.Label + " is now active in your AI Router pool.", true, pub
}

func handleAIRouterOAuthCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := strings.TrimSpace(q.Get("state"))
	code := strings.TrimSpace(q.Get("code"))
	oauthErr := strings.TrimSpace(q.Get("error"))
	if desc := strings.TrimSpace(q.Get("error_description")); oauthErr != "" && desc != "" {
		oauthErr += ": " + desc
	}

	status, title, msg, ok, _ := processOAuthCallback(r.Context(), state, code, oauthErr)
	if status != http.StatusOK {
		w.WriteHeader(status)
	}
	writeOAuthCallbackHTML(w, title, msg, ok)
}

func handleAIRouterOAuthRelay(w http.ResponseWriter, r *http.Request) {
	if !validAIIngestKey(r) && (!validSession(r) || r.Header.Get("X-TNS") != "1") {
		httpErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req struct {
		State string `json:"state"`
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	status, title, msg, ok, pub := processOAuthCallback(r.Context(), strings.TrimSpace(req.State), strings.TrimSpace(req.Code), strings.TrimSpace(req.Error))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":      ok,
		"title":   title,
		"message": msg,
		"account": pub,
	})
}

func handleAIRouterGoogleAppSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
		Clear        bool   `json:"clear"`
	}
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()
	if req.Clear {
		aiRouterCfg.GoogleClientID = ""
		aiRouterCfg.GoogleClientSecret = ""
	} else {
		cid := strings.TrimSpace(req.ClientID)
		if cid == "" {
			httpErr(w, 400, "clientId is required")
			return
		}
		aiRouterCfg.GoogleClientID = cid
		if sec := strings.TrimSpace(req.ClientSecret); sec != "" {
			aiRouterCfg.GoogleClientSecret = sec
		}
	}
	if err := saveAIRouterLocked(); err != nil {
		httpErr(w, 500, "save failed: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{
		"ok":                    true,
		"googleOAuthConfigured": aiRouterCfg.GoogleClientID != "",
		"googleClientPreview":   maskSecret(aiRouterCfg.GoogleClientID),
	})
}
