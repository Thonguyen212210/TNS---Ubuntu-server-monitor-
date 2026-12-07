package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// AI CLI Quota, Per-Project Token Usage, and API Cost Tracking for claude, claude2, and agy.
// Strictly redacts all OAuth credentials/tokens; only email, plan tier, utilization,
// spend, and aggregated token counts are returned to or ingested by the console UI.

const (
	aiQuotaCacheTTL    = 10 * time.Minute
	aiManualSyncMinGap = 60 * time.Second
	aiAutoPollInterval = 120 * time.Second
	aiHistoryMaxAge    = 24 * time.Hour
	aiHistoryMaxPts    = 288
)

type AIBillingPlan struct {
	ID         string  `json:"id"`
	MonthlyFee float64 `json:"monthlyFee"`
	Currency   string  `json:"currency"` // USD, AUD, VND
	PlanName   string  `json:"planName"`
}

type AIBillingConfig struct {
	DisplayCurrency string          `json:"displayCurrency"` // USD, VND, AUD
	VNDPerUSD       float64         `json:"vndPerUsd"`
	AUDPerUSD       float64         `json:"audPerUsd"`
	MonthlyBudget   float64         `json:"monthlyBudget"`
	Plans           []AIBillingPlan `json:"plans"`
}

type AIQuotaWindow struct {
	ID           string  `json:"id"`
	Label        string  `json:"label"`
	UsedPct      float64 `json:"usedPct"`
	RemainingPct float64 `json:"remainingPct"`
	ResetsAt     string  `json:"resetsAt,omitempty"`
	Severity     string  `json:"severity,omitempty"` // normal, warning, critical
	Description  string  `json:"description,omitempty"`
}

type AIBreakdownRow struct {
	Key            string  `json:"key"`
	Name           string  `json:"name"`
	SharePct       float64 `json:"sharePct"`
	PercentOfLimit float64 `json:"percentOfLimit"`
}

type AISpendInfo struct {
	Enabled        bool    `json:"enabled"`
	Used           float64 `json:"used"`
	Limit          float64 `json:"limit"`
	Currency       string  `json:"currency"`
	Percent        float64 `json:"percent"`
	DisabledReason string  `json:"disabledReason,omitempty"`
}

type AITokenTotals struct {
	InputTokens         int64   `json:"inputTokens"`
	OutputTokens        int64   `json:"outputTokens"`
	CacheCreationTokens int64   `json:"cacheCreationTokens"`
	CacheReadTokens     int64   `json:"cacheReadTokens"`
	ThinkingTokens      int64   `json:"thinkingTokens"`
	CostUSD             float64 `json:"costUsd"`
	Messages            int     `json:"messages"`
}

type AIModelUsage struct {
	Model  string `json:"model"`
	ToolID string `json:"toolId"`
	Email  string `json:"email,omitempty"`
	AITokenTotals
}

type AIProjectUsage struct {
	Key             string   `json:"key"`
	Project         string   `json:"project"`
	Path            string   `json:"path"`
	ToolID          string   `json:"toolId"`
	Host            string   `json:"host"`
	Email           string   `json:"email,omitempty"`
	Models          []string `json:"models,omitempty"`
	Sessions        int      `json:"sessions"`
	TodayCostUSD    float64  `json:"todayCostUsd"`
	Week7dCostUSD   float64  `json:"week7dCostUsd"`
	Month30dCostUSD float64  `json:"month30dCostUsd"`
	LastUsedAt      string   `json:"lastUsedAt,omitempty"`
	AITokenTotals
}

type AISessionSummary struct {
	ID        string  `json:"id"`
	ToolID    string  `json:"toolId"`
	Host      string  `json:"host,omitempty"`
	Email     string  `json:"email,omitempty"`
	Project   string  `json:"project"`
	Path      string  `json:"path,omitempty"`
	Model     string  `json:"model"`
	UpdatedAt string  `json:"updatedAt"`
	Tokens    int64   `json:"tokens"`
	CostUSD   float64 `json:"costUsd"`
	Messages  int     `json:"messages"`
}

type AIDailyPoint struct {
	Date   string             `json:"date"` // YYYY-MM-DD
	Cost   float64            `json:"costUsd"`
	Tokens int64              `json:"tokens"`
	ByTool map[string]float64 `json:"byTool,omitempty"`
}

type AIToolAccount struct {
	ID             string           `json:"id"`   // claude, claude2, agy
	Kind           string           `json:"kind"` // claude | agy
	Label          string           `json:"label"`
	Email          string           `json:"email,omitempty"`
	OrgName        string           `json:"orgName,omitempty"`
	Plan           string           `json:"plan,omitempty"`
	ActiveModel    string           `json:"activeModel,omitempty"`
	ConfigDir      string           `json:"configDir,omitempty"`
	Available      bool             `json:"available"`
	LiveOK         bool             `json:"liveOk"`
	LiveError      string           `json:"liveError,omitempty"`
	QuotaFetchedAt string           `json:"quotaFetchedAt,omitempty"`
	QuotaRetryAt   string           `json:"quotaRetryAt,omitempty"`
	QuotaCached    bool             `json:"quotaCached,omitempty"`
	QuotaStale     bool             `json:"quotaStale,omitempty"`
	RateLimited    bool             `json:"rateLimited,omitempty"`
	Windows        []AIQuotaWindow  `json:"windows"`
	Breakdown      []AIBreakdownRow `json:"breakdown,omitempty"`
	Spend          *AISpendInfo     `json:"spend,omitempty"`
	Today          AITokenTotals    `json:"today"`
	Week7d         AITokenTotals    `json:"week7d"`
	Month30d       AITokenTotals    `json:"month30d"`
	AllTime        AITokenTotals    `json:"allTime"`
	ProjectsCount  int              `json:"projectsCount"`
	SessionsCount  int              `json:"sessionsCount"`
	Conversations  int              `json:"conversations,omitempty"`
	MonthlyFee     float64          `json:"monthlyFee"`
	FeeCurrency    string           `json:"feeCurrency"`
	PlanLabel      string           `json:"planLabel"`
	SyncedHosts    []string         `json:"syncedHosts,omitempty"`
}

type AIQuotaHistPoint struct {
	T      int64              `json:"t"` // unix ms
	Values map[string]float64 `json:"values"`
}

type AIRemoteAccountTokens struct {
	ID       string        `json:"id"`
	Email    string        `json:"email,omitempty"`
	Today    AITokenTotals `json:"today"`
	Week7d   AITokenTotals `json:"week7d"`
	Month30d AITokenTotals `json:"month30d"`
	AllTime  AITokenTotals `json:"allTime"`
}

type AIRemoteHostPayload struct {
	Host      string                  `json:"host"`
	UpdatedAt string                  `json:"updatedAt"`
	Accounts  []AIRemoteAccountTokens `json:"accounts"`
	Projects  []AIProjectUsage        `json:"projects"`
	Models    []AIModelUsage          `json:"models"`
	Daily     []AIDailyPoint          `json:"daily"`
	Sessions  []AISessionSummary      `json:"sessions"`
}

type AIUsageReport struct {
	Available        bool               `json:"available"`
	UpdatedAt        string             `json:"updatedAt"`
	Cached           bool               `json:"cached"`
	AutoPollSec      int                `json:"autoPollSec"`
	QuotaCacheTTLSec int                `json:"quotaCacheTtlSec"`
	OnlineMacs       int                `json:"onlineMacs"`
	SyncedHosts      []string           `json:"syncedHosts,omitempty"`
	Billing          AIBillingConfig    `json:"billing"`
	Accounts         []AIToolAccount    `json:"accounts"`
	Projects         []AIProjectUsage   `json:"projects"`
	Models           []AIModelUsage     `json:"models"`
	Daily            []AIDailyPoint     `json:"daily"`
	QuotaHistory     []AIQuotaHistPoint `json:"quotaHistory"`
	Sessions         []AISessionSummary `json:"sessions"`
	Recommendation   string             `json:"recommendation,omitempty"`
}

type aiClaudeProfile struct {
	ID        string
	ConfigDir string
	JSONPath  string
}

type aiModelPricing struct {
	InPerM        float64
	OutPerM       float64
	CacheReadPerM float64
	CacheWr5mPerM float64
	CacheWr1hPerM float64
}

type aiQuotaCacheEntry struct {
	ID             string           `json:"id"`
	Email          string           `json:"email,omitempty"`
	OrgName        string           `json:"orgName,omitempty"`
	Plan           string           `json:"plan,omitempty"`
	PlanLabel      string           `json:"planLabel,omitempty"`
	ActiveModel    string           `json:"activeModel,omitempty"`
	Conversations  int              `json:"conversations,omitempty"`
	Windows        []AIQuotaWindow  `json:"windows,omitempty"`
	Breakdown      []AIBreakdownRow `json:"breakdown,omitempty"`
	Spend          *AISpendInfo     `json:"spend,omitempty"`
	LiveOK         bool             `json:"liveOk"`
	LiveError      string           `json:"liveError,omitempty"`
	RateLimited    bool             `json:"rateLimited,omitempty"`
	Consecutive429 int              `json:"consecutive429,omitempty"`
	FetchedAt      time.Time        `json:"fetchedAt"`
	CooldownUntil  time.Time        `json:"cooldownUntil,omitempty"`
}

type aiQuotaHTTPError struct {
	StatusCode int
	RetryAfter time.Duration
	Message    string
}

func (e *aiQuotaHTTPError) Error() string { return e.Message }

type aiMacPresence struct {
	Host         string
	Arch         string
	OS           string
	Version      string
	LastSeenAt   time.Time
	LastSyncedAt time.Time
	ActiveWait   int
}

type AIMacHostStatus struct {
	Host          string   `json:"host"`
	Arch          string   `json:"arch,omitempty"`
	OS            string   `json:"os,omitempty"`
	Version       string   `json:"version,omitempty"`
	Online        bool     `json:"online"`
	ProjectsCount int      `json:"projectsCount"`
	SessionsCount int      `json:"sessionsCount"`
	LastSyncedAt  string   `json:"lastSyncedAt,omitempty"`
	LastSeenAt    string   `json:"lastSeenAt,omitempty"`
	CostUSD       float64  `json:"costUsd"`
	Accounts      []string `json:"accounts,omitempty"`
}

var (
	aiBillingMu          sync.Mutex
	aiRefreshMu          sync.Mutex
	aiQuotaCacheMu       sync.Mutex
	aiQuotaCacheMap      = map[string]aiQuotaCacheEntry{}
	aiHistMu             sync.Mutex
	aiQuotaHist          []AIQuotaHistPoint
	aiHistSavedAt        time.Time
	aiRemoteMu           sync.Mutex
	aiIngestKeyVal       string
	aiMacSyncEpoch       atomic.Int64
	aiMacSyncMu          sync.Mutex
	aiMacSyncNotifyCh    = make(chan struct{})
	aiMacIngestNotifyCh  = make(chan struct{})
	aiMacSyncRequestedAt time.Time
	aiMacPresenceMap     = map[string]*aiMacPresence{}
	aiHTTPClient         = &http.Client{Timeout: 10 * time.Second}
	reClaudeDir          = regexp.MustCompile(`CLAUDE_CONFIG_DIR=["']?([^"'\s]+)`)
)

func aiBillingPath() string      { return filepath.Join(dataDir, "ai_billing.json") }
func aiQuotaHistPath() string    { return filepath.Join(dataDir, "ai_quota_history.json") }
func aiQuotaCachePath() string   { return filepath.Join(dataDir, "ai_quota_cache.json") }
func aiRemoteTokensPath() string { return filepath.Join(dataDir, "ai_remote_tokens.json") }
func aiIngestKeyPath() string    { return filepath.Join(dataDir, "ai-ingest-key") }

func ensureAIIngestKey() string {
	b, err := os.ReadFile(aiIngestKeyPath())
	if err == nil {
		if k := strings.TrimSpace(string(b)); k != "" {
			aiIngestKeyVal = k
			return k
		}
	}
	rb := make([]byte, 24)
	_, _ = rand.Read(rb)
	k := hex.EncodeToString(rb)
	if err := os.WriteFile(aiIngestKeyPath(), []byte(k+"\n"), 0o600); err == nil {
		aiIngestKeyVal = k
		return k
	}
	return ""
}

func validAIIngestKey(r *http.Request) bool {
	if aiIngestKeyVal == "" {
		return false
	}
	got := strings.TrimSpace(r.Header.Get("X-TNS-Ingest-Key"))
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(aiIngestKeyVal)) == 1
}

func validAIIngestKeyOrQuery(r *http.Request) bool {
	if validAIIngestKey(r) {
		return true
	}
	if aiIngestKeyVal != "" {
		if q := strings.TrimSpace(r.URL.Query().Get("key")); q != "" &&
			subtle.ConstantTimeCompare([]byte(q), []byte(aiIngestKeyVal)) == 1 {
			return true
		}
	}
	return validSession(r)
}

func resolveIngestKey(explicit string) string {
	if k := strings.TrimSpace(explicit); k != "" {
		return k
	}
	if k := strings.TrimSpace(os.Getenv("TNS_INGEST_KEY")); k != "" {
		return k
	}
	for _, h := range candidateHomes() {
		for _, sub := range []string{".contabo-monitor", ".tns"} {
			if b, err := os.ReadFile(filepath.Join(h, sub, "ai-ingest-key")); err == nil {
				if k := strings.TrimSpace(string(b)); k != "" {
					return k
				}
			}
		}
	}
	return ""
}

func loadAIBilling() AIBillingConfig {
	aiBillingMu.Lock()
	defer aiBillingMu.Unlock()
	cfg := defaultAIBilling()
	b, err := os.ReadFile(aiBillingPath())
	if err != nil {
		return cfg
	}
	var parsed AIBillingConfig
	if json.Unmarshal(b, &parsed) != nil {
		return cfg
	}
	if parsed.DisplayCurrency == "USD" || parsed.DisplayCurrency == "VND" || parsed.DisplayCurrency == "AUD" {
		cfg.DisplayCurrency = parsed.DisplayCurrency
	}
	if parsed.VNDPerUSD > 1000 {
		cfg.VNDPerUSD = parsed.VNDPerUSD
	}
	if parsed.AUDPerUSD > 0.1 {
		cfg.AUDPerUSD = parsed.AUDPerUSD
	}
	if parsed.MonthlyBudget >= 0 {
		cfg.MonthlyBudget = parsed.MonthlyBudget
	}
	if len(parsed.Plans) > 0 {
		byID := map[string]AIBillingPlan{}
		for _, p := range cfg.Plans {
			byID[p.ID] = p
		}
		for _, p := range parsed.Plans {
			if p.ID == "" || p.MonthlyFee < 0 {
				continue
			}
			cur := p.Currency
			if cur != "USD" && cur != "AUD" && cur != "VND" {
				cur = "USD"
			}
			byID[p.ID] = AIBillingPlan{
				ID:         p.ID,
				MonthlyFee: p.MonthlyFee,
				Currency:   cur,
				PlanName:   strings.TrimSpace(p.PlanName),
			}
		}
		cfg.Plans = cfg.Plans[:0]
		for _, id := range []string{"claude", "claude2", "agy"} {
			if p, ok := byID[id]; ok {
				cfg.Plans = append(cfg.Plans, p)
				delete(byID, id)
			}
		}
		var rest []string
		for id := range byID {
			rest = append(rest, id)
		}
		sort.Strings(rest)
		for _, id := range rest {
			cfg.Plans = append(cfg.Plans, byID[id])
		}
	}
	return cfg
}

func defaultAIBilling() AIBillingConfig {
	return AIBillingConfig{
		DisplayCurrency: "USD",
		VNDPerUSD:       25400,
		AUDPerUSD:       1.55,
		MonthlyBudget:   0,
		Plans: []AIBillingPlan{
			{ID: "claude", MonthlyFee: 20, Currency: "USD", PlanName: "Claude Pro"},
			{ID: "claude2", MonthlyFee: 20, Currency: "USD", PlanName: "Claude Pro"},
			{ID: "agy", MonthlyFee: 0, Currency: "USD", PlanName: "Antigravity"},
		},
	}
}

func saveAIBilling(cfg AIBillingConfig) error {
	aiBillingMu.Lock()
	defer aiBillingMu.Unlock()
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := aiBillingPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, aiBillingPath())
}

func loadAIRemoteHosts() map[string]AIRemoteHostPayload {
	aiRemoteMu.Lock()
	defer aiRemoteMu.Unlock()
	b, err := os.ReadFile(aiRemoteTokensPath())
	if err != nil {
		return map[string]AIRemoteHostPayload{}
	}
	var m map[string]AIRemoteHostPayload
	if json.Unmarshal(b, &m) != nil || m == nil {
		return map[string]AIRemoteHostPayload{}
	}
	return m
}

func upsertAIRemoteHost(payload AIRemoteHostPayload) error {
	aiRemoteMu.Lock()
	defer aiRemoteMu.Unlock()
	m := map[string]AIRemoteHostPayload{}
	if b, err := os.ReadFile(aiRemoteTokensPath()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	if payload.UpdatedAt == "" {
		payload.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	m[payload.Host] = payload
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := aiRemoteTokensPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, aiRemoteTokensPath())
}

func loadAIQuotaHistory() {
	b, err := os.ReadFile(aiQuotaHistPath())
	if err != nil {
		return
	}
	var pts []AIQuotaHistPoint
	if json.Unmarshal(b, &pts) != nil {
		return
	}
	cut := time.Now().Add(-aiHistoryMaxAge).UnixMilli()
	var kept []AIQuotaHistPoint
	for _, p := range pts {
		if p.T >= cut && len(p.Values) > 0 {
			kept = append(kept, p)
		}
	}
	if len(kept) > aiHistoryMaxPts {
		kept = kept[len(kept)-aiHistoryMaxPts:]
	}
	aiHistMu.Lock()
	aiQuotaHist = kept
	aiHistMu.Unlock()
}

func recordAIQuotaSnapshot(accounts []AIToolAccount) []AIQuotaHistPoint {
	vals := map[string]float64{}
	for _, a := range accounts {
		if !a.LiveOK {
			continue
		}
		for _, w := range a.Windows {
			switch {
			case a.Kind == "claude" && w.ID == "5h":
				vals[a.ID+" 5h"] = w.UsedPct
			case a.Kind == "claude" && w.ID == "7d":
				vals[a.ID+" 7d"] = w.UsedPct
			case a.Kind == "agy" && w.ID == "gemini-5h":
				vals["agy Gemini 5h"] = w.UsedPct
			case a.Kind == "agy" && w.ID == "3p-5h":
				vals["agy Claude 5h"] = w.UsedPct
			}
		}
	}

	now := time.Now()
	nowMs := now.UnixMilli()
	cut := now.Add(-aiHistoryMaxAge).UnixMilli()

	aiHistMu.Lock()
	defer aiHistMu.Unlock()

	if len(vals) > 0 {
		shouldAdd := len(aiQuotaHist) == 0
		if !shouldAdd {
			last := aiQuotaHist[len(aiQuotaHist)-1]
			if nowMs-last.T >= int64(2*time.Minute/time.Millisecond) {
				shouldAdd = true
			} else {
				for k, v := range vals {
					if lv, ok := last.Values[k]; !ok || (v-lv >= 0.3 || lv-v >= 0.3) {
						shouldAdd = true
						break
					}
				}
			}
		}
		if shouldAdd {
			aiQuotaHist = append(aiQuotaHist, AIQuotaHistPoint{T: nowMs, Values: vals})
		}
	}

	var kept []AIQuotaHistPoint
	for _, p := range aiQuotaHist {
		if p.T >= cut {
			kept = append(kept, p)
		}
	}
	if len(kept) > aiHistoryMaxPts {
		kept = kept[len(kept)-aiHistoryMaxPts:]
	}
	aiQuotaHist = kept

	if len(aiQuotaHist) > 0 && (aiHistSavedAt.IsZero() || time.Since(aiHistSavedAt) >= time.Minute) {
		if b, err := json.Marshal(aiQuotaHist); err == nil {
			tmp := aiQuotaHistPath() + ".tmp"
			if os.WriteFile(tmp, b, 0o600) == nil {
				_ = os.Rename(tmp, aiQuotaHistPath())
				aiHistSavedAt = now
			}
		}
	}

	out := make([]AIQuotaHistPoint, len(aiQuotaHist))
	copy(out, aiQuotaHist)
	return out
}

// startAIUsageCollector loads saved quota history and cached external quotas on startup
// without running an aggressive background HTTP loop against Anthropic/agy endpoints.
func startAIUsageCollector() {
	ensureAIIngestKey()
	loadAIQuotaHistory()
	loadAIQuotaCache()
}

func refreshAIUsageCache(refreshQuota bool) AIUsageReport {
	aiRefreshMu.Lock()
	defer aiRefreshMu.Unlock()
	return buildAIUsageReport(refreshQuota)
}

func loadAIQuotaCache() {
	aiQuotaCacheMu.Lock()
	defer aiQuotaCacheMu.Unlock()
	b, err := os.ReadFile(aiQuotaCachePath())
	if err != nil {
		return
	}
	var m map[string]aiQuotaCacheEntry
	if json.Unmarshal(b, &m) == nil && m != nil {
		aiQuotaCacheMap = m
	}
}

func saveAIQuotaCacheLocked() {
	b, err := json.Marshal(aiQuotaCacheMap)
	if err != nil {
		return
	}
	tmp := aiQuotaCachePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, aiQuotaCachePath())
}

func getQuotaCacheEntry(id string) (aiQuotaCacheEntry, bool) {
	aiQuotaCacheMu.Lock()
	defer aiQuotaCacheMu.Unlock()
	e, ok := aiQuotaCacheMap[id]
	return e, ok
}

func shouldFetchLiveQuota(entry aiQuotaCacheEntry, ok bool, force bool, now time.Time) bool {
	if ok && !entry.CooldownUntil.IsZero() && now.Before(entry.CooldownUntil) {
		return false
	}
	if !ok || entry.FetchedAt.IsZero() {
		return true
	}
	age := now.Sub(entry.FetchedAt)
	if force {
		return age >= aiManualSyncMinGap
	}
	return age >= aiQuotaCacheTTL
}

func parseRetryAfterHeader(val string, now time.Time) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0
	}
	if sec, err := strconv.Atoi(val); err == nil && sec > 0 {
		return time.Duration(sec) * time.Second
	}
	if t, err := http.ParseTime(val); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

func compute429Cooldown(retryAfter time.Duration, consecutive int) time.Duration {
	const minWait = 5 * time.Minute
	const maxWait = 60 * time.Minute
	if retryAfter > 0 {
		d := retryAfter + 15*time.Second
		if d < minWait {
			d = minWait
		}
		if d > maxWait {
			d = maxWait
		}
		return d
	}
	shift := consecutive - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 3 {
		shift = 3
	}
	d := 10 * time.Minute * time.Duration(1<<shift)
	if d > maxWait {
		d = maxWait
	}
	return d
}

func formatShortDuration(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	sec := int(d.Round(time.Second).Seconds())
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	min := sec / 60
	rem := sec % 60
	if min < 60 {
		if rem == 0 {
			return fmt.Sprintf("%dm", min)
		}
		return fmt.Sprintf("%dm %ds", min, rem)
	}
	return fmt.Sprintf("%dh %dm", min/60, min%60)
}

func copyWindows(in []AIQuotaWindow) []AIQuotaWindow {
	if len(in) == 0 {
		return nil
	}
	out := make([]AIQuotaWindow, len(in))
	copy(out, in)
	return out
}

func copyBreakdown(in []AIBreakdownRow) []AIBreakdownRow {
	if len(in) == 0 {
		return nil
	}
	out := make([]AIBreakdownRow, len(in))
	copy(out, in)
	return out
}

func applyQuotaCacheEntry(acct *AIToolAccount, e aiQuotaCacheEntry, cached, stale bool) {
	acct.Windows = copyWindows(e.Windows)
	acct.Breakdown = copyBreakdown(e.Breakdown)
	if e.Spend != nil {
		cp := *e.Spend
		acct.Spend = &cp
	}
	acct.LiveOK = e.LiveOK
	acct.LiveError = e.LiveError
	acct.RateLimited = e.RateLimited
	acct.QuotaCached = cached
	acct.QuotaStale = stale
	if !e.FetchedAt.IsZero() {
		acct.QuotaFetchedAt = e.FetchedAt.UTC().Format(time.RFC3339)
	}
	if !e.CooldownUntil.IsZero() && time.Now().Before(e.CooldownUntil) {
		acct.QuotaRetryAt = e.CooldownUntil.UTC().Format(time.RFC3339)
		acct.QuotaStale = true
	}
	if acct.Email == "" {
		acct.Email = e.Email
	}
	if acct.OrgName == "" {
		acct.OrgName = e.OrgName
	}
	if acct.Plan == "" {
		acct.Plan = e.Plan
	}
	if acct.PlanLabel == "" {
		acct.PlanLabel = e.PlanLabel
	}
	if acct.ActiveModel == "" {
		acct.ActiveModel = e.ActiveModel
	}
	if acct.Conversations == 0 {
		acct.Conversations = e.Conversations
	}
}

func recordQuotaFetchResult(id string, acct *AIToolAccount, err error, now time.Time) aiQuotaCacheEntry {
	aiQuotaCacheMu.Lock()
	defer aiQuotaCacheMu.Unlock()
	if aiQuotaCacheMap == nil {
		aiQuotaCacheMap = map[string]aiQuotaCacheEntry{}
	}
	prev, hadPrev := aiQuotaCacheMap[id]
	next := aiQuotaCacheEntry{
		ID:            id,
		Email:         acct.Email,
		OrgName:       acct.OrgName,
		Plan:          acct.Plan,
		PlanLabel:     acct.PlanLabel,
		ActiveModel:   acct.ActiveModel,
		Conversations: acct.Conversations,
		FetchedAt:     now,
	}

	if err == nil {
		next.Windows = copyWindows(acct.Windows)
		next.Breakdown = copyBreakdown(acct.Breakdown)
		if acct.Spend != nil {
			cp := *acct.Spend
			next.Spend = &cp
		}
		next.LiveOK = true
		aiQuotaCacheMap[id] = next
		saveAIQuotaCacheLocked()
		return next
	}

	var httpErr *aiQuotaHTTPError
	is429 := errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusTooManyRequests
	if is429 {
		next.Consecutive429 = prev.Consecutive429 + 1
		next.RateLimited = true
		wait := compute429Cooldown(httpErr.RetryAfter, next.Consecutive429)
		next.CooldownUntil = now.Add(wait)
		next.LiveError = fmt.Sprintf("Rate-limited (HTTP 429) — paused %s to protect quota", formatShortDuration(wait))
	} else {
		next.LiveError = err.Error()
		if errors.As(err, &httpErr) && httpErr.StatusCode >= 500 {
			next.CooldownUntil = now.Add(2 * time.Minute)
		}
	}

	// Preserve last-known-good quota bars/breakdown/spend instead of wiping the UI empty
	if hadPrev && (len(prev.Windows) > 0 || prev.Spend != nil || len(prev.Breakdown) > 0) {
		next.Windows = copyWindows(prev.Windows)
		next.Breakdown = copyBreakdown(prev.Breakdown)
		if prev.Spend != nil {
			cp := *prev.Spend
			next.Spend = &cp
		}
		next.LiveOK = len(prev.Windows) > 0
		if next.Email == "" {
			next.Email = prev.Email
		}
		if next.OrgName == "" {
			next.OrgName = prev.OrgName
		}
		if next.Plan == "" {
			next.Plan = prev.Plan
		}
		if next.PlanLabel == "" {
			next.PlanLabel = prev.PlanLabel
		}
	}

	aiQuotaCacheMap[id] = next
	saveAIQuotaCacheLocked()
	return next
}

func candidateHomes() []string {
	seen := map[string]bool{}
	var homes []string
	add := func(h string) {
		h = filepath.Clean(strings.TrimSpace(h))
		if h == "" || h == "." || seen[h] {
			return
		}
		if st, err := os.Stat(h); err == nil && st.IsDir() {
			seen[h] = true
			homes = append(homes, h)
		}
	}
	if h := os.Getenv("HOME"); h != "" {
		add(h)
	}
	if h, err := os.UserHomeDir(); err == nil {
		add(h)
	}
	if os.Geteuid() == 0 {
		add("/root")
	}
	return homes
}

func expandHomeVars(raw, home string) string {
	raw = strings.ReplaceAll(raw, "$HOME", home)
	raw = strings.ReplaceAll(raw, "${HOME}", home)
	if strings.HasPrefix(raw, "~/") {
		raw = filepath.Join(home, raw[2:])
	}
	return filepath.Clean(raw)
}

func discoverClaudeProfiles() []aiClaudeProfile {
	homes := candidateHomes()
	byDir := map[string]aiClaudeProfile{}

	for _, h := range homes {
		dir := filepath.Join(h, ".claude")
		if _, err := os.Stat(dir); err == nil {
			byDir[dir] = aiClaudeProfile{
				ID:        "claude",
				ConfigDir: dir,
				JSONPath:  filepath.Join(h, ".claude.json"),
			}
			break
		}
	}

	var binDirs []string
	binDirs = append(binDirs, "/usr/local/bin", "/opt/homebrew/bin")
	for _, h := range homes {
		binDirs = append(binDirs, filepath.Join(h, ".local", "bin"))
	}
	for _, bd := range binDirs {
		ents, err := os.ReadDir(bd)
		if err != nil {
			continue
		}
		for _, e := range ents {
			name := e.Name()
			if e.IsDir() || !strings.Contains(strings.ToLower(name), "claude") {
				continue
			}
			fp := filepath.Join(bd, name)
			info, err := os.Stat(fp)
			if err != nil || info.Size() <= 0 || info.Size() > 8192 {
				continue
			}
			b, err := os.ReadFile(fp)
			if err != nil {
				continue
			}
			if m := reClaudeDir.FindSubmatch(b); len(m) == 2 && len(homes) > 0 {
				dir := expandHomeVars(string(m[1]), homes[0])
				if _, err := os.Stat(dir); err == nil {
					if _, exists := byDir[dir]; !exists {
						byDir[dir] = aiClaudeProfile{
							ID:        name,
							ConfigDir: dir,
							JSONPath:  filepath.Join(dir, ".claude.json"),
						}
					}
				}
			}
		}
	}

	for _, h := range homes {
		matches, _ := filepath.Glob(filepath.Join(h, ".claude-*"))
		for _, dir := range matches {
			st, err := os.Stat(dir)
			if err != nil || !st.IsDir() {
				continue
			}
			if _, exists := byDir[dir]; exists {
				continue
			}
			base := filepath.Base(dir)
			id := strings.ReplaceAll(strings.TrimPrefix(base, "."), "-", "")
			if id == "" {
				id = base
			}
			byDir[dir] = aiClaudeProfile{
				ID:        id,
				ConfigDir: dir,
				JSONPath:  filepath.Join(dir, ".claude.json"),
			}
		}
	}

	var out []aiClaudeProfile
	for _, p := range byDir {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID == "claude" {
			return true
		}
		if out[j].ID == "claude" {
			return false
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func findAgyBinary() string {
	if p, err := exec.LookPath("agy"); err == nil {
		return p
	}
	for _, p := range []string{"/usr/local/bin/agy"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, h := range candidateHomes() {
		p := filepath.Join(h, ".local", "bin", "agy")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func hasAnyAICLI() bool {
	if *flagDemo {
		return true
	}
	if len(discoverClaudeProfiles()) > 0 {
		return true
	}
	return findAgyBinary() != ""
}

func handleAIUsage(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true"
	rep := refreshAIUsageCache(force)
	writeJSON(w, rep)
}

func handleAIIngest(w http.ResponseWriter, r *http.Request) {
	if !validAIIngestKey(r) {
		if !validSession(r) || r.Header.Get("X-TNS") != "1" {
			httpErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
	}
	var payload AIRemoteHostPayload
	if err := readJSON(r, &payload); err != nil {
		httpErr(w, 400, "invalid ingest JSON")
		return
	}
	payload.Host = strings.TrimSpace(payload.Host)
	if payload.Host == "" {
		httpErr(w, 400, "host is required")
		return
	}
	if err := upsertAIRemoteHost(payload); err != nil {
		httpErr(w, 500, "failed to store remote AI usage: "+err.Error())
		return
	}
	markMacSynced(payload.Host, time.Now())
	writeJSON(w, map[string]any{"ok": true, "host": payload.Host, "projects": len(payload.Projects), "sessions": len(payload.Sessions)})
}

func effectiveOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func macPresenceLocked(host string) *aiMacPresence {
	p, ok := aiMacPresenceMap[host]
	if !ok {
		p = &aiMacPresence{Host: host}
		aiMacPresenceMap[host] = p
	}
	return p
}

func markMacSynced(host string, now time.Time) {
	if host == "" {
		return
	}
	aiMacSyncMu.Lock()
	p := macPresenceLocked(host)
	p.LastSyncedAt = now
	p.LastSeenAt = now
	close(aiMacIngestNotifyCh)
	aiMacIngestNotifyCh = make(chan struct{})
	aiMacSyncMu.Unlock()
}

func macIsOnline(p *aiMacPresence, now time.Time) bool {
	if p == nil {
		return false
	}
	return p.ActiveWait > 0 || (!p.LastSeenAt.IsZero() && now.Sub(p.LastSeenAt) < 40*time.Second)
}

func buildAIMacStatusList(now time.Time) ([]AIMacHostStatus, int) {
	remote := loadAIRemoteHosts()
	localHost, _ := os.Hostname()

	aiMacSyncMu.Lock()
	presSnap := make(map[string]aiMacPresence, len(aiMacPresenceMap))
	for k, v := range aiMacPresenceMap {
		presSnap[k] = *v
	}
	aiMacSyncMu.Unlock()

	hostSet := map[string]bool{}
	for h := range remote {
		if !strings.EqualFold(h, localHost) {
			hostSet[h] = true
		}
	}
	for h := range presSnap {
		if !strings.EqualFold(h, localHost) {
			hostSet[h] = true
		}
	}

	var list []AIMacHostStatus
	onlineCnt := 0
	for h := range hostSet {
		rPay, hasRemote := remote[h]
		p, hasPres := presSnap[h]
		item := AIMacHostStatus{
			Host: h,
		}
		if hasPres {
			item.Arch = p.Arch
			item.OS = p.OS
			item.Version = p.Version
			item.Online = macIsOnline(&p, now)
			if !p.LastSeenAt.IsZero() {
				item.LastSeenAt = p.LastSeenAt.UTC().Format(time.RFC3339)
			}
			if !p.LastSyncedAt.IsZero() {
				item.LastSyncedAt = p.LastSyncedAt.UTC().Format(time.RFC3339)
			}
		}
		if item.Online {
			onlineCnt++
		}
		if hasRemote {
			item.ProjectsCount = len(rPay.Projects)
			item.SessionsCount = len(rPay.Sessions)
			if item.LastSyncedAt == "" && rPay.UpdatedAt != "" {
				item.LastSyncedAt = rPay.UpdatedAt
			}
			for _, pr := range rPay.Projects {
				item.CostUSD += pr.CostUSD
			}
			for _, ac := range rPay.Accounts {
				item.Accounts = appendUniqueStr(item.Accounts, ac.ID)
			}
		}
		list = append(list, item)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Online != list[j].Online {
			return list[i].Online
		}
		return list[i].Host < list[j].Host
	})
	return list, onlineCnt
}

func countOnlineMacs(now time.Time) int {
	aiMacSyncMu.Lock()
	defer aiMacSyncMu.Unlock()
	cnt := 0
	for _, p := range aiMacPresenceMap {
		if macIsOnline(p, now) {
			cnt++
		}
	}
	return cnt
}

func handleAIMacsStatus(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	macs, online := buildAIMacStatusList(now)
	key := ensureAIIngestKey()
	origin := effectiveOrigin(r)
	installURL := ""
	installCmd := ""
	if key != "" {
		installURL = origin + "/api/ai/mac-install.sh?key=" + url.QueryEscape(key)
		installCmd = fmt.Sprintf(`curl -fsSL "%s" | bash`, installURL)
	}
	hasArm64 := findDarwinBinaryPath("arm64") != ""
	hasAmd64 := findDarwinBinaryPath("amd64") != ""

	aiMacSyncMu.Lock()
	reqAt := aiMacSyncRequestedAt
	aiMacSyncMu.Unlock()
	reqStr := ""
	if !reqAt.IsZero() {
		reqStr = reqAt.UTC().Format(time.RFC3339)
	}

	writeJSON(w, map[string]any{
		"macs":            macs,
		"onlineCount":     online,
		"syncEpoch":       aiMacSyncEpoch.Load(),
		"lastRequestedAt": reqStr,
		"installCmd":      installCmd,
		"hasDarwinArm64":  hasArm64,
		"hasDarwinAmd64":  hasAmd64,
	})
}

func triggerMacSyncAndWait(wait time.Duration) (int64, int, []AIMacHostStatus, int) {
	now := time.Now()
	aiMacSyncMu.Lock()
	epoch := aiMacSyncEpoch.Add(1)
	aiMacSyncRequestedAt = now
	close(aiMacSyncNotifyCh)
	aiMacSyncNotifyCh = make(chan struct{})
	onlineBefore := 0
	for _, p := range aiMacPresenceMap {
		if macIsOnline(p, now) {
			onlineBefore++
		}
	}
	ingestCh := aiMacIngestNotifyCh
	aiMacSyncMu.Unlock()

	if onlineBefore > 0 && wait > 0 {
		deadline := time.NewTimer(wait)
		defer deadline.Stop()
		for {
			syncedCnt := 0
			aiMacSyncMu.Lock()
			for _, p := range aiMacPresenceMap {
				if macIsOnline(p, now) && !p.LastSyncedAt.Before(now) {
					syncedCnt++
				}
			}
			ingestCh = aiMacIngestNotifyCh
			aiMacSyncMu.Unlock()
			if syncedCnt >= onlineBefore {
				break
			}
			select {
			case <-ingestCh:
			case <-deadline.C:
				goto doneWait
			}
		}
	}
doneWait:
	macs, onlineAfter := buildAIMacStatusList(time.Now())
	syncedHosts := 0
	for _, m := range macs {
		if t, err := time.Parse(time.RFC3339, m.LastSyncedAt); err == nil && !t.Before(now.Truncate(time.Second)) {
			syncedHosts++
		}
	}
	return epoch, syncedHosts, macs, onlineAfter
}

func handleAISyncMacs(w http.ResponseWriter, r *http.Request) {
	waitMs := 2500
	if raw := r.URL.Query().Get("waitMs"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 && v <= 4000 {
			waitMs = v
		}
	}
	epoch, synced, macs, online := triggerMacSyncAndWait(time.Duration(waitMs) * time.Millisecond)
	writeJSON(w, map[string]any{
		"ok":          true,
		"syncEpoch":   epoch,
		"syncedCount": synced,
		"onlineCount": online,
		"macs":        macs,
	})
}

func handleAISyncSignal(w http.ResponseWriter, r *http.Request) {
	if !validAIIngestKeyOrQuery(r) {
		httpErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	host := strings.TrimSpace(r.URL.Query().Get("host"))
	arch := strings.TrimSpace(r.URL.Query().Get("arch"))
	osName := strings.TrimSpace(r.URL.Query().Get("os"))
	ver := strings.TrimSpace(r.URL.Query().Get("ver"))
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	waitSec := 25
	if raw := r.URL.Query().Get("wait"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 && v <= 30 {
			waitSec = v
		}
	}

	if host != "" {
		aiMacSyncMu.Lock()
		p := macPresenceLocked(host)
		p.Arch = arch
		p.OS = osName
		p.Version = ver
		p.LastSeenAt = time.Now()
		p.ActiveWait++
		aiMacSyncMu.Unlock()
		defer func() {
			aiMacSyncMu.Lock()
			if p := aiMacPresenceMap[host]; p != nil {
				if p.ActiveWait > 0 {
					p.ActiveWait--
				}
				p.LastSeenAt = time.Now()
			}
			aiMacSyncMu.Unlock()
		}()
	}

	curEpoch := aiMacSyncEpoch.Load()
	if curEpoch <= since && waitSec > 0 {
		aiMacSyncMu.Lock()
		ch := aiMacSyncNotifyCh
		aiMacSyncMu.Unlock()
		if aiMacSyncEpoch.Load() <= since {
			t := time.NewTimer(time.Duration(waitSec) * time.Second)
			select {
			case <-ch:
			case <-r.Context().Done():
				t.Stop()
				return
			case <-t.C:
			}
			t.Stop()
		}
		curEpoch = aiMacSyncEpoch.Load()
	}

	aiMacSyncMu.Lock()
	reqAt := aiMacSyncRequestedAt
	aiMacSyncMu.Unlock()
	reqStr := ""
	if !reqAt.IsZero() {
		reqStr = reqAt.UTC().Format(time.RFC3339)
	}
	writeJSON(w, map[string]any{
		"syncEpoch":   curEpoch,
		"requestedAt": reqStr,
	})
}

func handleAIMacInstallScript(w http.ResponseWriter, r *http.Request) {
	if !validAIIngestKeyOrQuery(r) {
		httpErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	key := ensureAIIngestKey()
	hubURL := effectiveOrigin(r)
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, `#!/usr/bin/env bash
set -euo pipefail

HUB_URL=%q
KEY=%q

if [ "$(uname -s)" != "Darwin" ]; then
  echo "This installer targets macOS (Darwin)." >&2
  exit 1
fi

ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  arm64|aarch64) ARCH="arm64" ;;
  x86_64|amd64) ARCH="amd64" ;;
  *) echo "Unsupported macOS architecture: $ARCH_RAW" >&2; exit 1 ;;
esac

mkdir -p "$HOME/.contabo-monitor" "$HOME/.local/bin" "$HOME/Library/LaunchAgents"
printf '%%s\n' "$KEY" > "$HOME/.contabo-monitor/ai-ingest-key"
chmod 600 "$HOME/.contabo-monitor/ai-ingest-key"

TMP_BIN="$(mktemp)"
trap 'rm -f "$TMP_BIN"' EXIT
echo "Downloading Contabo AI Sync agent ($ARCH)..."
curl -fsSL "$HUB_URL/api/ai/mac-binary?arch=$ARCH&key=$KEY" -o "$TMP_BIN"
chmod 755 "$TMP_BIN"
xattr -d com.apple.quarantine "$TMP_BIN" 2>/dev/null || true
mv "$TMP_BIN" "$HOME/.local/bin/contabo-ai-sync"

echo "Running initial Claude project token sync..."
"$HOME/.local/bin/contabo-ai-sync" -push-ai "$HUB_URL"

UID_NUM="$(id -u)"
# Clean up legacy agent name if upgrading
launchctl bootout "gui/$UID_NUM/vn.thonguyenstudio.tns-ai-sync" 2>/dev/null || true
rm -f "$HOME/Library/LaunchAgents/vn.thonguyenstudio.tns-ai-sync.plist" "$HOME/.local/bin/tns"

PLIST="$HOME/Library/LaunchAgents/vn.thonguyenstudio.contabo-ai-sync.plist"
cat > "$PLIST" <<PLIST_EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>vn.thonguyenstudio.contabo-ai-sync</string>
  <key>ProgramArguments</key>
  <array>
    <string>$HOME/.local/bin/contabo-ai-sync</string>
    <string>-ai-daemon</string>
    <string>$HUB_URL</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>HOME</key>
    <string>$HOME</string>
    <key>PATH</key>
    <string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>$HOME/.contabo-monitor/ai-sync.log</string>
  <key>StandardErrorPath</key>
  <string>$HOME/.contabo-monitor/ai-sync.log</string>
</dict>
</plist>
PLIST_EOF

launchctl bootout "gui/$UID_NUM/vn.thonguyenstudio.contabo-ai-sync" 2>/dev/null || true
launchctl bootstrap "gui/$UID_NUM" "$PLIST"
launchctl kickstart -k "gui/$UID_NUM/vn.thonguyenstudio.contabo-ai-sync" 2>/dev/null || true
echo "contabo-ai-sync daemon is running and listening for Sync Macs commands from $HUB_URL"
`, hubURL, key)
}

func findDarwinBinaryPath(arch string) string {
	for _, name := range []string{"contabo-ai-sync-darwin-" + arch, "tns-darwin-" + arch} {
		fp := filepath.Join(dataDir, "bin", name)
		if st, err := os.Stat(fp); err == nil && !st.IsDir() {
			return fp
		}
	}
	return ""
}

func handleAIMacBinary(w http.ResponseWriter, r *http.Request) {
	if !validAIIngestKeyOrQuery(r) {
		httpErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	arch := r.URL.Query().Get("arch")
	if arch != "arm64" && arch != "amd64" {
		httpErr(w, 400, "arch must be arm64 or amd64")
		return
	}
	fp := findDarwinBinaryPath(arch)
	if fp == "" {
		httpErr(w, 404, fmt.Sprintf("macOS binary %s not present on server (%s)", arch, filepath.Join(dataDir, "bin")))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="contabo-ai-sync"`)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, fp)
}

func handleAIBillingSave(w http.ResponseWriter, r *http.Request) {
	var q AIBillingConfig
	if err := readJSON(r, &q); err != nil {
		httpErr(w, 400, "invalid JSON payload")
		return
	}
	if q.DisplayCurrency != "USD" && q.DisplayCurrency != "VND" && q.DisplayCurrency != "AUD" {
		httpErr(w, 400, "displayCurrency must be USD, VND, or AUD")
		return
	}
	if q.VNDPerUSD <= 1000 {
		q.VNDPerUSD = 25400
	}
	if q.AUDPerUSD <= 0.1 {
		q.AUDPerUSD = 1.55
	}
	if q.MonthlyBudget < 0 {
		httpErr(w, 400, "monthlyBudget cannot be negative")
		return
	}
	for _, p := range q.Plans {
		if p.MonthlyFee < 0 {
			httpErr(w, 400, "monthlyFee cannot be negative")
			return
		}
	}
	if err := saveAIBilling(q); err != nil {
		httpErr(w, 500, "failed to save AI billing config: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "billing": loadAIBilling()})
}

func applyBillingToReport(rep *AIUsageReport) {
	planMap := map[string]AIBillingPlan{}
	for _, p := range rep.Billing.Plans {
		planMap[p.ID] = p
	}
	for i := range rep.Accounts {
		a := &rep.Accounts[i]
		if p, ok := planMap[a.ID]; ok {
			a.MonthlyFee = p.MonthlyFee
			a.FeeCurrency = p.Currency
			if p.PlanName != "" {
				a.PlanLabel = p.PlanName
			}
		} else if a.Kind == "claude" {
			a.MonthlyFee = 20
			a.FeeCurrency = "USD"
			if a.PlanLabel == "" && len(a.Plan) > 0 {
				a.PlanLabel = "Claude " + strings.ToUpper(a.Plan[:1]) + a.Plan[1:]
			}
		} else {
			a.FeeCurrency = "USD"
		}
	}
}

func collectLocalTokenSnapshot() AIRemoteHostPayload {
	hostname, _ := os.Hostname()
	profiles := discoverClaudeProfiles()
	out := AIRemoteHostPayload{
		Host:      hostname,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	dailyMap := map[string]*AIDailyPoint{}
	modelsAgg := map[string]*AIModelUsage{}

	for _, p := range profiles {
		acct, mList, pList, sList, dMap := collectClaudeTokensOnly(p, hostname)
		out.Accounts = append(out.Accounts, AIRemoteAccountTokens{
			ID:       acct.ID,
			Email:    acct.Email,
			Today:    acct.Today,
			Week7d:   acct.Week7d,
			Month30d: acct.Month30d,
			AllTime:  acct.AllTime,
		})
		out.Projects = append(out.Projects, pList...)
		out.Sessions = append(out.Sessions, sList...)
		for _, m := range mList {
			k := m.ToolID + "|" + m.Model
			cur, ok := modelsAgg[k]
			if !ok {
				cp := m
				modelsAgg[k] = &cp
			} else {
				mergeTokenTotals(&cur.AITokenTotals, m.AITokenTotals)
			}
		}
		for dt, pt := range dMap {
			cur, ok := dailyMap[dt]
			if !ok {
				cur = &AIDailyPoint{Date: dt, ByTool: map[string]float64{}}
				dailyMap[dt] = cur
			}
			cur.Cost += pt.CostUSD
			cur.Tokens += pt.Tokens
			cur.ByTool[p.ID] += pt.CostUSD
		}
	}
	for _, m := range modelsAgg {
		out.Models = append(out.Models, *m)
	}
	for _, pt := range dailyMap {
		out.Daily = append(out.Daily, *pt)
	}
	sort.Slice(out.Sessions, func(i, j int) bool { return out.Sessions[i].UpdatedAt > out.Sessions[j].UpdatedAt })
	if len(out.Sessions) > 40 {
		out.Sessions = out.Sessions[:40]
	}
	return out
}

func pushLocalSnapshot(hubURL, ingestKey, prevHash string, force bool) (string, bool, int, int, string, error) {
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	if hubURL == "" {
		return prevHash, false, 0, 0, "", fmt.Errorf("push URL is empty")
	}
	ingestKey = resolveIngestKey(ingestKey)
	if ingestKey == "" {
		return prevHash, false, 0, 0, "", fmt.Errorf("ingest key is required (-push-key, TNS_INGEST_KEY, or ~/.tns/ai-ingest-key)")
	}
	snap := collectLocalTokenSnapshot()
	hashSnap := snap
	hashSnap.UpdatedAt = ""
	hb, err := json.Marshal(hashSnap)
	if err != nil {
		return prevHash, false, 0, 0, "", err
	}
	sum := sha256.Sum256(hb)
	hashHex := hex.EncodeToString(sum[:])
	if !force && hashHex == prevHash {
		return prevHash, false, len(snap.Projects), len(snap.Sessions), "", nil
	}

	b, err := json.Marshal(snap)
	if err != nil {
		return prevHash, false, 0, 0, "", err
	}
	req, err := http.NewRequest("POST", hubURL+"/api/ai/ingest", bytes.NewReader(b))
	if err != nil {
		return prevHash, false, 0, 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-TNS-Ingest-Key", ingestKey)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return prevHash, false, 0, 0, "", err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 400 {
		return prevHash, false, 0, 0, "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rb)))
	}
	return hashHex, true, len(snap.Projects), len(snap.Sessions), strings.TrimSpace(string(rb)), nil
}

// runAIPushCLI collects local Claude Code project/session token metrics (zero secrets/prompts)
// and pushes them to a hub TNS server's /api/ai/ingest endpoint.
func runAIPushCLI(hubURL, ingestKey string) error {
	_, _, proj, ses, rb, err := pushLocalSnapshot(hubURL, ingestKey, "", true)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	fmt.Printf("Synced %d projects (%d sessions) from %s -> %s: %s\n", proj, ses, host, strings.TrimRight(strings.TrimSpace(hubURL), "/"), rb)
	return nil
}

// runAIDaemonCLI maintains an automatic background sync + instant Sync Macs wakeup listener
// without running an HTTP server or opening inbound ports on the Mac.
func runAIDaemonCLI(hubURL, ingestKey string) error {
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	if hubURL == "" {
		return fmt.Errorf("hub URL is required")
	}
	ingestKey = resolveIngestKey(ingestKey)
	if ingestKey == "" {
		return fmt.Errorf("ingest key is required (-push-key, TNS_INGEST_KEY, or ~/.tns/ai-ingest-key)")
	}
	host, _ := os.Hostname()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var (
		pushMu   sync.Mutex
		lastHash string
		lastPush time.Time
	)
	doPush := func(force bool, reason string) {
		pushMu.Lock()
		defer pushMu.Unlock()
		h, pushed, proj, ses, _, err := pushLocalSnapshot(hubURL, ingestKey, lastHash, force)
		if err != nil {
			fmt.Printf("[%s] push (%s) error: %v\n", time.Now().Format(time.RFC3339), reason, err)
			return
		}
		if pushed {
			lastHash = h
			lastPush = time.Now()
			fmt.Printf("[%s] synced (%s): %d projects, %d sessions -> %s\n", time.Now().Format(time.RFC3339), reason, proj, ses, hubURL)
		}
	}

	doPush(true, "startup")
	startMacOAuthLoopbackRelays(ctx, hubURL, ingestKey)

	go func() {
		tick := time.NewTicker(5 * time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				forceHB := time.Since(lastPush) >= 15*time.Minute
				doPush(forceHB, "periodic")
			}
		}
	}()

	pollClient := &http.Client{Timeout: 40 * time.Second}
	var lastEpoch int64
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return nil
		}
		u := fmt.Sprintf("%s/api/ai/sync-signal?since=%d&host=%s&arch=%s&os=%s&ver=%s&wait=25",
			hubURL, lastEpoch, url.QueryEscape(host), url.QueryEscape(runtime.GOARCH), url.QueryEscape(runtime.GOOS), url.QueryEscape(appVersion))
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("X-TNS-Ingest-Key", ingestKey)
		resp, err := pollClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			fmt.Printf("[%s] sync-signal error: %v (retry %s)\n", time.Now().Format(time.RFC3339), err, backoff)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
			}
			continue
		}
		var sig struct {
			SyncEpoch int64 `json:"syncEpoch"`
		}
		dErr := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&sig)
		resp.Body.Close()
		if resp.StatusCode >= 400 || dErr != nil {
			fmt.Printf("[%s] sync-signal HTTP %d err=%v (retry %s)\n", time.Now().Format(time.RFC3339), resp.StatusCode, dErr, backoff)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 2 * time.Second
		if sig.SyncEpoch < lastEpoch {
			lastEpoch = sig.SyncEpoch
		}
		if sig.SyncEpoch > lastEpoch {
			firstSeen := lastEpoch == 0
			lastEpoch = sig.SyncEpoch
			if !firstSeen {
				doPush(true, "remote-trigger")
			}
		}
	}
}

func startMacOAuthLoopbackRelays(ctx context.Context, hubURL, ingestKey string) {
	handler := newOAuthLoopbackRelayHandler(hubURL, ingestKey)
	for _, addr := range []string{"127.0.0.1:1455", "127.0.0.1:8085"} {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			fmt.Printf("[%s] oauth-relay skip %s: %v\n", time.Now().Format(time.RFC3339), addr, err)
			continue
		}
		srv := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		}
		fmt.Printf("[%s] oauth-relay listening on http://%s\n", time.Now().Format(time.RFC3339), addr)
		go func(s *http.Server) {
			<-ctx.Done()
			shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.Shutdown(shutCtx)
		}(srv)
		go func(s *http.Server, l net.Listener) {
			_ = s.Serve(l)
		}(srv, ln)
	}
}

func newOAuthLoopbackRelayHandler(hubURL, ingestKey string) http.Handler {
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		state := strings.TrimSpace(q.Get("state"))
		code := strings.TrimSpace(q.Get("code"))
		oauthErr := strings.TrimSpace(q.Get("error"))
		if desc := strings.TrimSpace(q.Get("error_description")); oauthErr != "" && desc != "" {
			oauthErr += ": " + desc
		}
		if state == "" || (code == "" && oauthErr == "") {
			w.WriteHeader(http.StatusBadRequest)
			writeOAuthCallbackHTML(w, "Invalid OAuth Callback", "Expected OAuth state and authorization code in query parameters.", false)
			return
		}

		payload, _ := json.Marshal(map[string]string{
			"state": state,
			"code":  code,
			"error": oauthErr,
		})
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, hubURL+"/api/ai/oauth-relay", bytes.NewReader(payload))
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			writeOAuthCallbackHTML(w, "Relay Request Failed", err.Error(), false)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-TNS-Ingest-Key", ingestKey)

		resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			writeOAuthCallbackHTML(w, "Could Not Reach Contabo Hub", err.Error(), false)
			return
		}
		defer resp.Body.Close()

		var res struct {
			OK      bool   `json:"ok"`
			Title   string `json:"title"`
			Message string `json:"message"`
		}
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
		if json.Unmarshal(rb, &res) != nil || res.Title == "" {
			w.WriteHeader(resp.StatusCode)
			writeOAuthCallbackHTML(w, "Hub Relay Error", fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rb))), false)
			return
		}
		fmt.Printf("[%s] oauth-relay -> %s (ok=%v)\n", time.Now().Format(time.RFC3339), res.Title, res.OK)
		if resp.StatusCode >= 400 {
			w.WriteHeader(resp.StatusCode)
		}
		writeOAuthCallbackHTML(w, res.Title, res.Message, res.OK)
	})
}

func buildAIUsageReport(refreshQuota bool) AIUsageReport {
	billing := loadAIBilling()
	profiles := discoverClaudeProfiles()
	agyBin := findAgyBinary()
	hostname, _ := os.Hostname()
	remoteHosts := loadAIRemoteHosts()

	if !*flagDemo && len(profiles) == 0 && agyBin == "" && len(remoteHosts) == 0 {
		return AIUsageReport{
			Available: false,
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
			Billing:   billing,
		}
	}

	var (
		mu       sync.Mutex
		accounts []AIToolAccount
		projects []AIProjectUsage
		models   []AIModelUsage
		sessions []AISessionSummary
		dailyMap = map[string]*AIDailyPoint{}
		wg       sync.WaitGroup
	)

	accounts = make([]AIToolAccount, len(profiles))
	for i, prof := range profiles {
		wg.Add(1)
		go func(idx int, p aiClaudeProfile) {
			defer wg.Done()
			acct, mList, pList, sList, dMap := collectClaudeProfile(p, hostname, refreshQuota)
			accounts[idx] = acct
			mu.Lock()
			projects = append(projects, pList...)
			models = append(models, mList...)
			sessions = append(sessions, sList...)
			for dt, pt := range dMap {
				cur, ok := dailyMap[dt]
				if !ok {
					cur = &AIDailyPoint{Date: dt, ByTool: map[string]float64{}}
					dailyMap[dt] = cur
				}
				cur.Cost += pt.CostUSD
				cur.Tokens += pt.Tokens
				cur.ByTool[p.ID] += pt.CostUSD
			}
			mu.Unlock()
		}(i, prof)
	}

	var agyAcct *AIToolAccount
	if agyBin != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a := collectAgyUsage(agyBin, refreshQuota)
			mu.Lock()
			agyAcct = &a
			mu.Unlock()
		}()
	}

	wg.Wait()
	if agyAcct != nil {
		accounts = append(accounts, *agyAcct)
	}

	// Merge synced remote host token snapshots cleanly (skipping local hostname to never double count)
	hostSet := map[string]bool{}
	if len(profiles) > 0 || agyBin != "" {
		hostSet[hostname] = true
	}
	modelMap := map[string]*AIModelUsage{}
	for i := range models {
		m := models[i]
		k := m.ToolID + "|" + m.Model
		if cur, ok := modelMap[k]; !ok {
			cp := m
			modelMap[k] = &cp
		} else {
			mergeTokenTotals(&cur.AITokenTotals, m.AITokenTotals)
		}
	}

	for rHost, rPay := range remoteHosts {
		if strings.EqualFold(rHost, hostname) {
			continue
		}
		hostSet[rHost] = true
		for _, rAcct := range rPay.Accounts {
			// Match remote tokens to local account by email first, fallback tool ID
			var target *AIToolAccount
			for i := range accounts {
				if rAcct.Email != "" && strings.EqualFold(accounts[i].Email, rAcct.Email) {
					target = &accounts[i]
					break
				}
			}
			if target == nil {
				for i := range accounts {
					if accounts[i].ID == rAcct.ID {
						target = &accounts[i]
						break
					}
				}
			}
			if target != nil {
				mergeTokenTotals(&target.Today, rAcct.Today)
				mergeTokenTotals(&target.Week7d, rAcct.Week7d)
				mergeTokenTotals(&target.Month30d, rAcct.Month30d)
				mergeTokenTotals(&target.AllTime, rAcct.AllTime)
				target.SyncedHosts = appendUniqueStr(target.SyncedHosts, rHost)
			}
		}
		// Map remote tool ID to matching local tool ID via email if needed
		acctIDFor := func(toolID, email string) string {
			if email != "" {
				for _, a := range accounts {
					if strings.EqualFold(a.Email, email) {
						return a.ID
					}
				}
			}
			return toolID
		}
		for _, p := range rPay.Projects {
			p.ToolID = acctIDFor(p.ToolID, p.Email)
			if p.Host == "" {
				p.Host = rHost
			}
			projects = append(projects, p)
		}
		for _, m := range rPay.Models {
			m.ToolID = acctIDFor(m.ToolID, m.Email)
			k := m.ToolID + "|" + m.Model
			if cur, ok := modelMap[k]; !ok {
				cp := m
				modelMap[k] = &cp
			} else {
				mergeTokenTotals(&cur.AITokenTotals, m.AITokenTotals)
			}
		}
		for _, s := range rPay.Sessions {
			s.ToolID = acctIDFor(s.ToolID, s.Email)
			if s.Host == "" {
				s.Host = rHost
			}
			sessions = append(sessions, s)
		}
		for _, pt := range rPay.Daily {
			cur, ok := dailyMap[pt.Date]
			if !ok {
				cur = &AIDailyPoint{Date: pt.Date, ByTool: map[string]float64{}}
				dailyMap[pt.Date] = cur
			}
			cur.Cost += pt.Cost
			cur.Tokens += pt.Tokens
			for k, v := range pt.ByTool {
				cur.ByTool[k] += v
			}
		}
	}

	models = models[:0]
	for _, m := range modelMap {
		models = append(models, *m)
	}

	// Count projects & sessions per account
	projCnt := map[string]int{}
	sessCnt := map[string]int{}
	for _, p := range projects {
		projCnt[p.ToolID]++
		sessCnt[p.ToolID] += p.Sessions
	}
	for i := range accounts {
		if accounts[i].Kind == "claude" {
			accounts[i].ProjectsCount = projCnt[accounts[i].ID]
			accounts[i].SessionsCount = sessCnt[accounts[i].ID]
		}
	}

	now := time.Now()
	daily := make([]AIDailyPoint, 0, 14)
	for d := 13; d >= 0; d-- {
		key := now.AddDate(0, 0, -d).Format("2006-01-02")
		if pt, ok := dailyMap[key]; ok {
			daily = append(daily, *pt)
		} else {
			daily = append(daily, AIDailyPoint{Date: key})
		}
	}

	sort.Slice(projects, func(i, j int) bool { return projects[i].CostUSD > projects[j].CostUSD })
	sort.Slice(models, func(i, j int) bool { return models[i].CostUSD > models[j].CostUSD })
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].UpdatedAt > sessions[j].UpdatedAt })
	if len(sessions) > 30 {
		sessions = sessions[:30]
	}

	var syncedHosts []string
	for h := range hostSet {
		syncedHosts = append(syncedHosts, h)
	}
	sort.Strings(syncedHosts)

	allCached := len(accounts) > 0
	for _, a := range accounts {
		if !a.QuotaCached {
			allCached = false
			break
		}
	}
	hist := recordAIQuotaSnapshot(accounts)
	rep := AIUsageReport{
		Available:        true,
		UpdatedAt:        time.Now().UTC().Format(time.RFC3339),
		Cached:           allCached,
		AutoPollSec:      int(aiAutoPollInterval / time.Second),
		QuotaCacheTTLSec: int(aiQuotaCacheTTL / time.Second),
		OnlineMacs:       countOnlineMacs(time.Now()),
		SyncedHosts:      syncedHosts,
		Billing:          billing,
		Accounts:         accounts,
		Projects:         projects,
		Models:           models,
		Daily:            daily,
		QuotaHistory:     hist,
		Sessions:         sessions,
		Recommendation:   buildAIRecommendation(accounts),
	}
	applyBillingToReport(&rep)
	return rep
}

func appendUniqueStr(slice []string, v string) []string {
	for _, x := range slice {
		if x == v {
			return slice
		}
	}
	return append(slice, v)
}

func mergeTokenTotals(dst *AITokenTotals, src AITokenTotals) {
	dst.InputTokens += src.InputTokens
	dst.OutputTokens += src.OutputTokens
	dst.CacheCreationTokens += src.CacheCreationTokens
	dst.CacheReadTokens += src.CacheReadTokens
	dst.ThinkingTokens += src.ThinkingTokens
	dst.CostUSD += src.CostUSD
	dst.Messages += src.Messages
}

func buildAIRecommendation(accounts []AIToolAccount) string {
	type cand struct {
		name  string
		score float64
		note  string
	}
	var cands []cand
	for _, a := range accounts {
		if !a.Available || !a.LiveOK || len(a.Windows) == 0 {
			continue
		}
		var maxUsed float64
		var win5h, win7d *AIQuotaWindow
		for i := range a.Windows {
			w := &a.Windows[i]
			if w.UsedPct > maxUsed {
				maxUsed = w.UsedPct
			}
			if w.ID == "5h" || strings.Contains(w.ID, "5h") {
				if win5h == nil || w.UsedPct > win5h.UsedPct {
					win5h = w
				}
			}
			if w.ID == "7d" || strings.Contains(w.ID, "weekly") {
				if win7d == nil || w.UsedPct > win7d.UsedPct {
					win7d = w
				}
			}
		}
		if a.Kind == "agy" {
			for i := range a.Windows {
				w := &a.Windows[i]
				if strings.HasPrefix(w.ID, "3p-weekly") {
					cands = append(cands, cand{
						name:  a.ID + " (Claude/GPT)",
						score: w.RemainingPct,
						note:  fmt.Sprintf("%.0f%% weekly quota remaining", w.RemainingPct),
					})
				} else if strings.HasPrefix(w.ID, "gemini-5h") {
					cands = append(cands, cand{
						name:  a.ID + " (Gemini)",
						score: w.RemainingPct,
						note:  fmt.Sprintf("%.0f%% 5h quota remaining", w.RemainingPct),
					})
				}
			}
			continue
		}
		rem := 100 - maxUsed
		note := fmt.Sprintf("%.0f%% headroom", rem)
		if win7d != nil && win5h != nil {
			note = fmt.Sprintf("5h %.0f%% used · 7d %.0f%% used", win5h.UsedPct, win7d.UsedPct)
		}
		cands = append(cands, cand{name: a.ID, score: rem, note: note})
	}
	if len(cands) == 0 {
		return ""
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].score > cands[j].score })
	best := cands[0]
	msg := fmt.Sprintf("Most quota headroom: %s (%s)", best.name, best.note)
	var warn []string
	for _, a := range accounts {
		for _, w := range a.Windows {
			if w.UsedPct >= 85 {
				warn = append(warn, fmt.Sprintf("%s %s at %.0f%%", a.ID, w.Label, w.UsedPct))
			}
		}
	}
	if len(warn) > 0 {
		msg += " · Watch out: " + strings.Join(warn, ", ")
	}
	return msg
}

func collectClaudeProfile(p aiClaudeProfile, hostName string, refreshQuota bool) (AIToolAccount, []AIModelUsage, []AIProjectUsage, []AISessionSummary, map[string]*AISessionSummary) {
	acct, mList, pList, sList, dMap := collectClaudeTokensOnly(p, hostName)

	var oauthToken string
	if b, err := os.ReadFile(filepath.Join(p.ConfigDir, ".credentials.json")); err == nil {
		var creds struct {
			ClaudeOAuth *struct {
				AccessToken      string `json:"accessToken"`
				SubscriptionType string `json:"subscriptionType"`
			} `json:"claudeAiOauth"`
		}
		if json.Unmarshal(b, &creds) == nil && creds.ClaudeOAuth != nil {
			oauthToken = creds.ClaudeOAuth.AccessToken
			if acct.Plan == "" {
				acct.Plan = creds.ClaudeOAuth.SubscriptionType
			}
		}
	}
	if acct.PlanLabel == "" && acct.Plan != "" {
		acct.PlanLabel = "Claude " + strings.ToUpper(acct.Plan[:1]) + acct.Plan[1:]
	}

	now := time.Now()
	cached, hasCache := getQuotaCacheEntry(p.ID)
	if !shouldFetchLiveQuota(cached, hasCache, refreshQuota, now) {
		applyQuotaCacheEntry(&acct, cached, true, !cached.LiveOK || (!cached.CooldownUntil.IsZero() && now.Before(cached.CooldownUntil)))
		return acct, mList, pList, sList, dMap
	}

	var fetchErr error
	if oauthToken != "" {
		fetchErr = fetchClaudeOAuthUsage(&acct, oauthToken)
	} else {
		fetchErr = fmt.Errorf("No OAuth credentials file found in %s", p.ConfigDir)
	}
	saved := recordQuotaFetchResult(p.ID, &acct, fetchErr, now)
	applyQuotaCacheEntry(&acct, saved, fetchErr != nil, fetchErr != nil)

	return acct, mList, pList, sList, dMap
}

func collectClaudeTokensOnly(p aiClaudeProfile, hostName string) (AIToolAccount, []AIModelUsage, []AIProjectUsage, []AISessionSummary, map[string]*AISessionSummary) {
	acct := AIToolAccount{
		ID:        p.ID,
		Kind:      "claude",
		Label:     p.ID,
		ConfigDir: p.ConfigDir,
		Available: true,
	}

	if b, err := os.ReadFile(filepath.Join(p.ConfigDir, ".credentials.json")); err == nil {
		var creds struct {
			ClaudeOAuth *struct {
				SubscriptionType string `json:"subscriptionType"`
			} `json:"claudeAiOauth"`
		}
		if json.Unmarshal(b, &creds) == nil && creds.ClaudeOAuth != nil {
			acct.Plan = creds.ClaudeOAuth.SubscriptionType
		}
	}

	var cfgData struct {
		OAuthAccount *struct {
			EmailAddress string `json:"emailAddress"`
			OrgName      string `json:"organizationName"`
			OrgType      string `json:"organizationType"`
		} `json:"oauthAccount"`
		Projects map[string]struct {
			LastCost       float64 `json:"lastCost"`
			LastSessionID  string  `json:"lastSessionId"`
			LastModelUsage map[string]struct {
				InputTokens         int64   `json:"inputTokens"`
				OutputTokens        int64   `json:"outputTokens"`
				ThinkingTokens      int64   `json:"thinkingTokens"`
				CacheReadTokens     int64   `json:"cacheReadInputTokens"`
				CacheCreationTokens int64   `json:"cacheCreationInputTokens"`
				CostUSD             float64 `json:"costUSD"`
			} `json:"lastModelUsage"`
		} `json:"projects"`
	}
	if b, err := os.ReadFile(p.JSONPath); err == nil {
		if json.Unmarshal(b, &cfgData) == nil && cfgData.OAuthAccount != nil {
			acct.Email = cfgData.OAuthAccount.EmailAddress
			acct.OrgName = cfgData.OAuthAccount.OrgName
			if acct.Plan == "" {
				acct.Plan = strings.TrimPrefix(cfgData.OAuthAccount.OrgType, "claude_")
			}
		}
	}
	if acct.Plan != "" {
		acct.PlanLabel = "Claude " + strings.ToUpper(acct.Plan[:1]) + acct.Plan[1:]
	}

	modelsMap := map[string]*AIModelUsage{}
	projMap := map[string]*AIProjectUsage{}
	projModelSet := map[string]map[string]bool{}
	var sessions []AISessionSummary
	dailyMap := map[string]*AISessionSummary{}
	seenSessionIDs := map[string]bool{}

	now := time.Now()
	todayStr := now.Format("2006-01-02")
	cut7d := now.AddDate(0, 0, -7)
	cut30d := now.AddDate(0, 0, -30)

	getProj := func(pathKey string) *AIProjectUsage {
		if pu, ok := projMap[pathKey]; ok {
			return pu
		}
		short := filepath.Base(pathKey)
		if short == "" || short == "." || short == string(filepath.Separator) {
			short = pathKey
		}
		pu := &AIProjectUsage{
			Key:     p.ID + "|" + hostName + "|" + pathKey,
			Project: short,
			Path:    pathKey,
			ToolID:  p.ID,
			Host:    hostName,
			Email:   acct.Email,
		}
		projMap[pathKey] = pu
		projModelSet[pathKey] = map[string]bool{}
		return pu
	}

	jsonlFiles, _ := filepath.Glob(filepath.Join(p.ConfigDir, "projects", "*", "*.jsonl"))
	for _, fp := range jsonlFiles {
		sessID := strings.TrimSuffix(filepath.Base(fp), ".jsonl")
		dirSlug := filepath.Base(filepath.Dir(fp))
		msgs, cwd := parseClaudeJSONL(fp)
		if len(msgs) == 0 {
			continue
		}
		seenSessionIDs[sessID] = true

		projPath := cwd
		if projPath == "" {
			projPath = dirSlug
		}
		pu := getProj(projPath)
		pu.Sessions++

		var sCost float64
		var sTok int64
		var sLastModel string
		var sLastTime time.Time

		for _, m := range msgs {
			cost := estimateClaudeCost(m.Model, m.Usage)
			totTok := m.Usage.InputTokens + m.Usage.OutputTokens + m.Usage.CacheCreationTokens + m.Usage.CacheReadTokens

			addTotals(&acct.AllTime, m.Usage, cost)
			addTotals(&pu.AITokenTotals, m.Usage, cost)

			if !m.Time.IsZero() {
				if m.Time.Local().Format("2006-01-02") == todayStr {
					addTotals(&acct.Today, m.Usage, cost)
					pu.TodayCostUSD += cost
				}
				if !m.Time.Before(cut7d) {
					addTotals(&acct.Week7d, m.Usage, cost)
					pu.Week7dCostUSD += cost
				}
				if !m.Time.Before(cut30d) {
					addTotals(&acct.Month30d, m.Usage, cost)
					pu.Month30dCostUSD += cost
				}
				dk := m.Time.Local().Format("2006-01-02")
				dCur, ok := dailyMap[dk]
				if !ok {
					dCur = &AISessionSummary{}
					dailyMap[dk] = dCur
				}
				dCur.CostUSD += cost
				dCur.Tokens += totTok
				if m.Time.After(sLastTime) {
					sLastTime = m.Time
				}
			}

			if m.Model != "" {
				sLastModel = m.Model
				projModelSet[projPath][m.Model] = true
				muRow, ok := modelsMap[m.Model]
				if !ok {
					muRow = &AIModelUsage{Model: m.Model, ToolID: p.ID, Email: acct.Email}
					modelsMap[m.Model] = muRow
				}
				addTotals(&muRow.AITokenTotals, m.Usage, cost)
			}
			sCost += cost
			sTok += totTok
		}

		if sLastTime.IsZero() {
			if st, err := os.Stat(fp); err == nil {
				sLastTime = st.ModTime()
			}
		}
		isoTime := sLastTime.UTC().Format(time.RFC3339)
		if isoTime > pu.LastUsedAt {
			pu.LastUsedAt = isoTime
		}
		if acct.ActiveModel == "" && sLastModel != "" {
			acct.ActiveModel = sLastModel
		}
		sessions = append(sessions, AISessionSummary{
			ID:        sessID,
			ToolID:    p.ID,
			Host:      hostName,
			Email:     acct.Email,
			Project:   pu.Project,
			Path:      projPath,
			Model:     sLastModel,
			UpdatedAt: isoTime,
			Tokens:    sTok,
			CostUSD:   sCost,
			Messages:  len(msgs),
		})
	}

	// Merge .claude.json lastModelUsage only for sessions without JSONL on disk
	for pk, pv := range cfgData.Projects {
		if pv.LastSessionID != "" && seenSessionIDs[pv.LastSessionID] {
			continue
		}
		if pv.LastCost <= 0 && len(pv.LastModelUsage) == 0 {
			continue
		}
		pu := getProj(pk)
		pu.Sessions++
		var projCost float64
		var projTok int64
		var projModel string
		for mName, mUsage := range pv.LastModelUsage {
			u := claudeMsgUsage{
				InputTokens:         mUsage.InputTokens,
				OutputTokens:        mUsage.OutputTokens,
				ThinkingTokens:      mUsage.ThinkingTokens,
				CacheReadTokens:     mUsage.CacheReadTokens,
				CacheCreationTokens: mUsage.CacheCreationTokens,
			}
			c := mUsage.CostUSD
			if c <= 0 {
				c = estimateClaudeCost(mName, u)
			}
			addTotals(&acct.AllTime, u, c)
			addTotals(&acct.Month30d, u, c)
			addTotals(&pu.AITokenTotals, u, c)
			pu.Month30dCostUSD += c
			projModelSet[pk][mName] = true
			muRow, ok := modelsMap[mName]
			if !ok {
				muRow = &AIModelUsage{Model: mName, ToolID: p.ID, Email: acct.Email}
				modelsMap[mName] = muRow
			}
			addTotals(&muRow.AITokenTotals, u, c)
			projCost += c
			projTok += u.InputTokens + u.OutputTokens + u.CacheReadTokens + u.CacheCreationTokens
			projModel = mName
		}
		if projTok > 0 || projCost > 0 {
			sessions = append(sessions, AISessionSummary{
				ID:       pv.LastSessionID,
				ToolID:   p.ID,
				Host:     hostName,
				Email:    acct.Email,
				Project:  pu.Project,
				Path:     pk,
				Model:    projModel,
				Tokens:   projTok,
				CostUSD:  projCost,
				Messages: 1,
			})
		}
	}

	var pList []AIProjectUsage
	for pk, pu := range projMap {
		if pu.CostUSD <= 0 && pu.InputTokens+pu.OutputTokens+pu.CacheReadTokens+pu.CacheCreationTokens == 0 {
			continue
		}
		for m := range projModelSet[pk] {
			pu.Models = append(pu.Models, m)
		}
		sort.Strings(pu.Models)
		pList = append(pList, *pu)
	}
	var mList []AIModelUsage
	for _, m := range modelsMap {
		mList = append(mList, *m)
	}
	return acct, mList, pList, sessions, dailyMap
}

func fetchClaudeOAuthUsage(acct *AIToolAccount, token string) error {
	req, err := http.NewRequest("GET", "https://api.anthropic.com/api/oauth/usage", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-code/2.1")

	resp, err := aiHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != http.StatusOK {
		ra := parseRetryAfterHeader(resp.Header.Get("Retry-After"), time.Now())
		return &aiQuotaHTTPError{
			StatusCode: resp.StatusCode,
			RetryAfter: ra,
			Message:    fmt.Sprintf("API HTTP %d", resp.StatusCode),
		}
	}

	var raw struct {
		FiveHour *struct {
			Utilization        float64  `json:"utilization"`
			UtilizationPrecise *float64 `json:"utilization_precise"`
			ResetsAt           string   `json:"resets_at"`
		} `json:"five_hour"`
		SevenDay *struct {
			Utilization        float64  `json:"utilization"`
			UtilizationPrecise *float64 `json:"utilization_precise"`
			ResetsAt           string   `json:"resets_at"`
		} `json:"seven_day"`
		SevenDaySonnet *struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    string  `json:"resets_at"`
		} `json:"seven_day_sonnet"`
		SevenDayOpus *struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    string  `json:"resets_at"`
		} `json:"seven_day_opus"`
		Limits []struct {
			Kind           string   `json:"kind"`
			Percent        float64  `json:"percent"`
			PercentPrecise *float64 `json:"percent_precise"`
			Severity       string   `json:"severity"`
			ResetsAt       string   `json:"resets_at"`
		} `json:"limits"`
		Spend *struct {
			Used struct {
				AmountMinor float64 `json:"amount_minor"`
				Currency    string  `json:"currency"`
				Exponent    int     `json:"exponent"`
			} `json:"used"`
			Limit struct {
				AmountMinor float64 `json:"amount_minor"`
				Currency    string  `json:"currency"`
				Exponent    int     `json:"exponent"`
			} `json:"limit"`
			Percent        float64 `json:"percent"`
			Enabled        bool    `json:"enabled"`
			DisabledReason string  `json:"disabled_reason"`
		} `json:"spend"`
		ExtraUsage *struct {
			IsEnabled      bool    `json:"is_enabled"`
			MonthlyLimit   float64 `json:"monthly_limit"`
			UsedCredits    float64 `json:"used_credits"`
			Utilization    float64 `json:"utilization"`
			Currency       string  `json:"currency"`
			DecimalPlaces  int     `json:"decimal_places"`
			DisabledReason string  `json:"disabled_reason"`
		} `json:"extra_usage"`
		SevenDayBreakdown *struct {
			Rows []struct {
				Key            string  `json:"key"`
				DisplayName    string  `json:"display_name"`
				Percent        float64 `json:"percent"`
				PercentOfLimit float64 `json:"percent_of_limit"`
			} `json:"rows"`
		} `json:"seven_day_breakdown"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return fmt.Errorf("invalid API response")
	}

	sevMap := map[string]string{}
	for _, l := range raw.Limits {
		sevMap[l.Kind] = l.Severity
	}
	if raw.FiveHour != nil {
		used := raw.FiveHour.Utilization
		if raw.FiveHour.UtilizationPrecise != nil {
			used = *raw.FiveHour.UtilizationPrecise
		}
		sev := sevMap["session"]
		if sev == "" {
			sev = pctSeverity(used)
		}
		acct.Windows = append(acct.Windows, AIQuotaWindow{
			ID:           "5h",
			Label:        "5-Hour Window",
			UsedPct:      clampPct(used),
			RemainingPct: clampPct(100 - used),
			ResetsAt:     raw.FiveHour.ResetsAt,
			Severity:     sev,
		})
	}
	if raw.SevenDay != nil {
		used := raw.SevenDay.Utilization
		if raw.SevenDay.UtilizationPrecise != nil {
			used = *raw.SevenDay.UtilizationPrecise
		}
		sev := sevMap["weekly_all"]
		if sev == "" {
			sev = pctSeverity(used)
		}
		acct.Windows = append(acct.Windows, AIQuotaWindow{
			ID:           "7d",
			Label:        "7-Day Weekly",
			UsedPct:      clampPct(used),
			RemainingPct: clampPct(100 - used),
			ResetsAt:     raw.SevenDay.ResetsAt,
			Severity:     sev,
		})
	}
	if raw.SevenDayOpus != nil {
		u := raw.SevenDayOpus.Utilization
		acct.Windows = append(acct.Windows, AIQuotaWindow{
			ID:           "7d-opus",
			Label:        "7-Day Opus",
			UsedPct:      clampPct(u),
			RemainingPct: clampPct(100 - u),
			ResetsAt:     raw.SevenDayOpus.ResetsAt,
			Severity:     pctSeverity(u),
		})
	}
	if raw.SevenDaySonnet != nil {
		u := raw.SevenDaySonnet.Utilization
		acct.Windows = append(acct.Windows, AIQuotaWindow{
			ID:           "7d-sonnet",
			Label:        "7-Day Sonnet",
			UsedPct:      clampPct(u),
			RemainingPct: clampPct(100 - u),
			ResetsAt:     raw.SevenDaySonnet.ResetsAt,
			Severity:     pctSeverity(u),
		})
	}
	if raw.SevenDayBreakdown != nil {
		for _, r := range raw.SevenDayBreakdown.Rows {
			if r.Percent <= 0 && r.PercentOfLimit <= 0 {
				continue
			}
			acct.Breakdown = append(acct.Breakdown, AIBreakdownRow{
				Key:            r.Key,
				Name:           r.DisplayName,
				SharePct:       r.Percent,
				PercentOfLimit: r.PercentOfLimit,
			})
		}
	}
	if raw.Spend != nil {
		cur := raw.Spend.Limit.Currency
		if cur == "" {
			cur = raw.Spend.Used.Currency
		}
		if cur == "" {
			cur = "USD"
		}
		acct.Spend = &AISpendInfo{
			Enabled:        raw.Spend.Enabled,
			Used:           minorToFloat(raw.Spend.Used.AmountMinor, raw.Spend.Used.Exponent),
			Limit:          minorToFloat(raw.Spend.Limit.AmountMinor, raw.Spend.Limit.Exponent),
			Currency:       cur,
			Percent:        raw.Spend.Percent,
			DisabledReason: raw.Spend.DisabledReason,
		}
	} else if raw.ExtraUsage != nil {
		cur := raw.ExtraUsage.Currency
		if cur == "" {
			cur = "USD"
		}
		acct.Spend = &AISpendInfo{
			Enabled:        raw.ExtraUsage.IsEnabled,
			Used:           minorToFloat(raw.ExtraUsage.UsedCredits, raw.ExtraUsage.DecimalPlaces),
			Limit:          minorToFloat(raw.ExtraUsage.MonthlyLimit, raw.ExtraUsage.DecimalPlaces),
			Currency:       cur,
			Percent:        raw.ExtraUsage.Utilization,
			DisabledReason: raw.ExtraUsage.DisabledReason,
		}
	}
	return nil
}

func collectAgyUsage(agyBin string, refreshQuota bool) AIToolAccount {
	acct := AIToolAccount{
		ID:        "agy",
		Kind:      "agy",
		Label:     "Antigravity (agy)",
		Plan:      "consumer",
		PlanLabel: "Antigravity CLI",
		Available: true,
	}

	var cliDir string
	for _, h := range candidateHomes() {
		d := filepath.Join(h, ".gemini", "antigravity-cli")
		if _, err := os.Stat(d); err == nil {
			cliDir = d
			acct.ConfigDir = d
			break
		}
	}
	if cliDir != "" {
		if b, err := os.ReadFile(filepath.Join(cliDir, "antigravity-oauth-token")); err == nil {
			var tok struct {
				Email      string `json:"id_token_email"`
				AuthMethod string `json:"auth_method"`
			}
			if json.Unmarshal(b, &tok) == nil {
				acct.Email = tok.Email
				if tok.AuthMethod != "" {
					acct.Plan = tok.AuthMethod
				}
			}
		}
		if b, err := os.ReadFile(filepath.Join(cliDir, "settings.json")); err == nil {
			var st struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(b, &st) == nil {
				acct.ActiveModel = st.Model
			}
		}
		if dbs, err := filepath.Glob(filepath.Join(cliDir, "conversations", "*.db")); err == nil {
			acct.Conversations = len(dbs)
		}
	}

	now := time.Now()
	cached, hasCache := getQuotaCacheEntry("agy")
	if !shouldFetchLiveQuota(cached, hasCache, refreshQuota, now) {
		applyQuotaCacheEntry(&acct, cached, true, !cached.LiveOK || (!cached.CooldownUntil.IsZero() && now.Before(cached.CooldownUntil)))
		return acct
	}

	err := runAgyUsageCmd(&acct, agyBin, cliDir)
	saved := recordQuotaFetchResult("agy", &acct, err, now)
	applyQuotaCacheEntry(&acct, saved, err != nil, err != nil)
	return acct
}

func runAgyUsageCmd(acct *AIToolAccount, agyBin, cliDir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, agyBin, "usage", "--json")
	if cliDir != "" {
		cmd.Env = append(os.Environ(), "HOME="+filepath.Dir(filepath.Dir(cliDir)))
	}
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return fmt.Errorf("agy usage failed: %v", err)
	}

	var res struct {
		Status  string `json:"status"`
		Command *struct {
			Data *struct {
				Groups []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					Buckets     []struct {
						ID                string  `json:"id"`
						Name              string  `json:"name"`
						Description       string  `json:"description"`
						Window            string  `json:"window"`
						RemainingFraction float64 `json:"remaining_fraction"`
						ResetTime         string  `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	rawOut := string(out)
	if idx := strings.IndexByte(rawOut, '{'); idx > 0 {
		rawOut = rawOut[idx:]
	}
	if err := json.Unmarshal([]byte(rawOut), &res); err != nil || res.Command == nil || res.Command.Data == nil {
		return fmt.Errorf("unable to parse agy usage JSON")
	}

	acct.LiveOK = true
	for _, g := range res.Command.Data.Groups {
		shortGroup := "Gemini"
		if strings.Contains(strings.ToLower(g.Name), "claude") {
			shortGroup = "Claude / GPT"
		}
		for _, b := range g.Buckets {
			rem := clampPct(b.RemainingFraction * 100)
			used := clampPct(100 - rem)
			winLbl := "Weekly"
			if b.Window == "5h" {
				winLbl = "5-Hour"
			}
			reset := b.ResetTime
			if strings.HasPrefix(reset, "1970-01-01") {
				reset = ""
			}
			acct.Windows = append(acct.Windows, AIQuotaWindow{
				ID:           b.ID,
				Label:        shortGroup + " · " + winLbl,
				UsedPct:      used,
				RemainingPct: rem,
				ResetsAt:     reset,
				Severity:     pctSeverity(used),
				Description:  b.Description,
			})
		}
	}
	return nil
}

type claudeMsgUsage struct {
	InputTokens         int64
	OutputTokens        int64
	ThinkingTokens      int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	Cache5mTokens       int64
	Cache1hTokens       int64
}

type claudeParsedMsg struct {
	Model string
	Time  time.Time
	Usage claudeMsgUsage
}

func parseClaudeJSONL(path string) ([]claudeParsedMsg, string) {
	f, err := os.Open(path)
	if err != nil {
		return nil, ""
	}
	defer f.Close()

	byID := map[string]claudeParsedMsg{}
	var order []string
	var cwd string
	anonSeq := 0

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var entry struct {
			Cwd       string `json:"cwd"`
			Timestamp string `json:"timestamp"`
			RequestID string `json:"requestId"`
			Message   *struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage *struct {
					InputTokens        int64 `json:"input_tokens"`
					OutputTokens       int64 `json:"output_tokens"`
					CacheReadTokens    int64 `json:"cache_read_input_tokens"`
					CacheCreationTotal int64 `json:"cache_creation_input_tokens"`
					OutputDetails      *struct {
						ThinkingTokens int64 `json:"thinking_tokens"`
					} `json:"output_tokens_details"`
					CacheCreation *struct {
						Ephemeral5m int64 `json:"ephemeral_5m_input_tokens"`
						Ephemeral1h int64 `json:"ephemeral_1h_input_tokens"`
					} `json:"cache_creation"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil {
			continue
		}
		if cwd == "" && entry.Cwd != "" {
			cwd = entry.Cwd
		}
		if entry.Message == nil || entry.Message.Usage == nil {
			continue
		}
		u := entry.Message.Usage
		if u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadTokens == 0 && u.CacheCreationTotal == 0 {
			continue
		}
		var ts time.Time
		if entry.Timestamp != "" {
			ts, _ = time.Parse(time.RFC3339Nano, entry.Timestamp)
		}
		cu := claudeMsgUsage{
			InputTokens:         u.InputTokens,
			OutputTokens:        u.OutputTokens,
			CacheReadTokens:     u.CacheReadTokens,
			CacheCreationTokens: u.CacheCreationTotal,
		}
		if u.OutputDetails != nil {
			cu.ThinkingTokens = u.OutputDetails.ThinkingTokens
		}
		if u.CacheCreation != nil {
			cu.Cache5mTokens = u.CacheCreation.Ephemeral5m
			cu.Cache1hTokens = u.CacheCreation.Ephemeral1h
		} else {
			cu.Cache5mTokens = u.CacheCreationTotal
		}

		id := entry.Message.ID
		if id == "" {
			id = entry.RequestID
		}
		if id == "" {
			anonSeq++
			id = fmt.Sprintf("anon-%d", anonSeq)
		}
		if prev, exists := byID[id]; !exists {
			order = append(order, id)
			byID[id] = claudeParsedMsg{Model: entry.Message.Model, Time: ts, Usage: cu}
		} else if cu.OutputTokens >= prev.Usage.OutputTokens {
			if ts.IsZero() {
				ts = prev.Time
			}
			mdl := entry.Message.Model
			if mdl == "" {
				mdl = prev.Model
			}
			byID[id] = claudeParsedMsg{Model: mdl, Time: ts, Usage: cu}
		}
	}

	out := make([]claudeParsedMsg, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out, cwd
}

func pricingForModel(model string) aiModelPricing {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "opus-4-0"), strings.Contains(m, "opus-4-1"):
		return aiModelPricing{InPerM: 15, OutPerM: 75, CacheReadPerM: 1.50, CacheWr5mPerM: 18.75, CacheWr1hPerM: 30}
	case strings.Contains(m, "opus"):
		return aiModelPricing{InPerM: 5, OutPerM: 25, CacheReadPerM: 0.50, CacheWr5mPerM: 6.25, CacheWr1hPerM: 10}
	case strings.Contains(m, "haiku-5"):
		return aiModelPricing{InPerM: 0.10, OutPerM: 0.50, CacheReadPerM: 0.01, CacheWr5mPerM: 0.125, CacheWr1hPerM: 0.20}
	case strings.Contains(m, "haiku"):
		return aiModelPricing{InPerM: 1, OutPerM: 5, CacheReadPerM: 0.10, CacheWr5mPerM: 1.25, CacheWr1hPerM: 2.0}
	case strings.Contains(m, "sonnet-5"):
		return aiModelPricing{InPerM: 2, OutPerM: 10, CacheReadPerM: 0.20, CacheWr5mPerM: 2.50, CacheWr1hPerM: 4.0}
	default:
		return aiModelPricing{InPerM: 3, OutPerM: 15, CacheReadPerM: 0.30, CacheWr5mPerM: 3.75, CacheWr1hPerM: 6.0}
	}
}

func estimateClaudeCost(model string, u claudeMsgUsage) float64 {
	p := pricingForModel(model)
	wr5 := u.Cache5mTokens
	wr1 := u.Cache1hTokens
	if wr5 == 0 && wr1 == 0 && u.CacheCreationTokens > 0 {
		wr5 = u.CacheCreationTokens
	}
	const perM = 1_000_000.0
	return (float64(u.InputTokens)*p.InPerM +
		float64(u.OutputTokens)*p.OutPerM +
		float64(u.CacheReadTokens)*p.CacheReadPerM +
		float64(wr5)*p.CacheWr5mPerM +
		float64(wr1)*p.CacheWr1hPerM) / perM
}

func addTotals(dst *AITokenTotals, u claudeMsgUsage, cost float64) {
	dst.InputTokens += u.InputTokens
	dst.OutputTokens += u.OutputTokens
	dst.CacheCreationTokens += u.CacheCreationTokens
	dst.CacheReadTokens += u.CacheReadTokens
	dst.ThinkingTokens += u.ThinkingTokens
	dst.CostUSD += cost
	dst.Messages++
}

func minorToFloat(minor float64, exp int) float64 {
	if exp <= 0 {
		return minor
	}
	div := 1.0
	for i := 0; i < exp; i++ {
		div *= 10
	}
	return minor / div
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return float64(int(v*10+0.5)) / 10
}

func pctSeverity(used float64) string {
	if used >= 90 {
		return "critical"
	}
	if used >= 75 {
		return "warning"
	}
	return "normal"
}
