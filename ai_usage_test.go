package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseClaudeJSONLDeduplicationAndCost(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "sess-1.jsonl")
	lines := "" +
		`{"type":"assistant","cwd":"/Users/thonguyen/Documents/Code/Server monitor","timestamp":"2026-12-04T12:00:01Z","requestId":"r1","message":{"id":"msg_01","model":"claude-sonnet-5","usage":{"input_tokens":100,"output_tokens":50,"cache_read_input_tokens":1000,"cache_creation_input_tokens":0}}}` + "\n" +
		`{"type":"assistant","cwd":"/Users/thonguyen/Documents/Code/Server monitor","timestamp":"2026-12-04T12:00:02Z","requestId":"r1","message":{"id":"msg_01","model":"claude-sonnet-5","usage":{"input_tokens":100,"output_tokens":200,"cache_read_input_tokens":1000,"cache_creation_input_tokens":0}}}` + "\n" +
		`{"type":"assistant","timestamp":"2026-12-04T12:00:03Z","requestId":"r2","message":{"id":"msg_02","model":"claude-haiku-5-5","usage":{"input_tokens":1198,"output_tokens":237,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n"
	if err := os.WriteFile(fp, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	msgs, cwd := parseClaudeJSONL(fp)
	if cwd != "/Users/thonguyen/Documents/Code/Server monitor" {
		t.Fatalf("unexpected cwd: %q", cwd)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 deduplicated messages, got %d", len(msgs))
	}
	if msgs[0].Usage.OutputTokens != 200 {
		t.Fatalf("expected final streamed output_tokens=200, got %d", msgs[0].Usage.OutputTokens)
	}
	c2 := estimateClaudeCost(msgs[1].Model, msgs[1].Usage)
	if math.Abs(c2-0.0002383) > 1e-9 {
		t.Fatalf("haiku-5-5 cost got %.10f, want 0.0002383", c2)
	}
}

func TestMinorToFloatAndBilling(t *testing.T) {
	if got := minorToFloat(13000, 2); math.Abs(got-130.0) > 1e-6 {
		t.Fatalf("expected 130.0, got %v", got)
	}
	if got := pctSeverity(98.0); got != "critical" {
		t.Fatalf("expected critical, got %s", got)
	}
	if got := pctSeverity(80.0); got != "warning" {
		t.Fatalf("expected warning, got %s", got)
	}
}

func TestRecordAIQuotaSnapshotAndPrune(t *testing.T) {
	oldDir := dataDir
	dataDir = t.TempDir()
	defer func() { dataDir = oldDir }()

	aiHistMu.Lock()
	aiQuotaHist = nil
	aiHistSavedAt = time.Time{}
	aiHistMu.Unlock()

	accts := []AIToolAccount{
		{
			ID: "claude", Kind: "claude", LiveOK: true,
			Windows: []AIQuotaWindow{{ID: "5h", UsedPct: 76.7}, {ID: "7d", UsedPct: 87}},
		},
		{
			ID: "agy", Kind: "agy", LiveOK: true,
			Windows: []AIQuotaWindow{{ID: "gemini-5h", UsedPct: 48.0}},
		},
	}
	pts := recordAIQuotaSnapshot(accts)
	if len(pts) != 1 || pts[0].Values["claude 5h"] != 76.7 || pts[0].Values["agy Gemini 5h"] != 48.0 {
		t.Fatalf("unexpected initial quota snapshot: %+v", pts)
	}
	pts = recordAIQuotaSnapshot(accts)
	if len(pts) != 1 {
		t.Fatalf("expected deduplicated snapshot count 1, got %d", len(pts))
	}
	accts[0].Windows[0].UsedPct = 78.2
	pts = recordAIQuotaSnapshot(accts)
	if len(pts) != 2 {
		t.Fatalf("expected 2 snapshots after delta, got %d", len(pts))
	}
}

func TestRemoteHostIngestIdempotency(t *testing.T) {
	oldDir := dataDir
	dataDir = t.TempDir()
	defer func() { dataDir = oldDir }()

	p := AIRemoteHostPayload{
		Host: "mac-air",
		Projects: []AIProjectUsage{
			{Key: "k1", Project: "Server monitor", Path: "/code/sm", ToolID: "claude", Host: "mac-air", Sessions: 2, AITokenTotals: AITokenTotals{InputTokens: 1000, CostUSD: 1.5}},
		},
	}
	if err := upsertAIRemoteHost(p); err != nil {
		t.Fatal(err)
	}
	p.Projects[0].CostUSD = 2.25
	if err := upsertAIRemoteHost(p); err != nil {
		t.Fatal(err)
	}
	m := loadAIRemoteHosts()
	if len(m) != 1 || len(m["mac-air"].Projects) != 1 || math.Abs(m["mac-air"].Projects[0].CostUSD-2.25) > 1e-6 {
		t.Fatalf("unexpected idempotent remote store: %+v", m)
	}
}

func TestParseRetryAfterAndCooldown(t *testing.T) {
	now := time.Now()
	if d := parseRetryAfterHeader("750", now); d != 750*time.Second {
		t.Fatalf("expected 750s Retry-After, got %v", d)
	}
	if d := parseRetryAfterHeader("", now); d != 0 {
		t.Fatalf("expected 0 for empty Retry-After, got %v", d)
	}
	if c := compute429Cooldown(750*time.Second, 1); c != 765*time.Second {
		t.Fatalf("expected 765s cooldown (Retry-After + 15s), got %v", c)
	}
	if c := compute429Cooldown(10*time.Second, 1); c != 5*time.Minute {
		t.Fatalf("expected 5m minimum clamp, got %v", c)
	}
	if c := compute429Cooldown(7200*time.Second, 1); c != 60*time.Minute {
		t.Fatalf("expected 60m max clamp, got %v", c)
	}
	if c := compute429Cooldown(0, 1); c != 10*time.Minute {
		t.Fatalf("expected 10m backoff on 1st 429 without header, got %v", c)
	}
	if c := compute429Cooldown(0, 2); c != 20*time.Minute {
		t.Fatalf("expected 20m backoff on 2nd 429 without header, got %v", c)
	}
}

func TestQuota429CooldownPreservesLastGoodAndBlocksRetry(t *testing.T) {
	oldDir := dataDir
	dataDir = t.TempDir()
	aiQuotaCacheMu.Lock()
	oldMap := aiQuotaCacheMap
	aiQuotaCacheMap = map[string]aiQuotaCacheEntry{}
	aiQuotaCacheMu.Unlock()
	defer func() {
		dataDir = oldDir
		aiQuotaCacheMu.Lock()
		aiQuotaCacheMap = oldMap
		aiQuotaCacheMu.Unlock()
	}()

	now := time.Now()
	good := AIToolAccount{
		ID:     "claude",
		Kind:   "claude",
		Email:  "tu@example.com",
		LiveOK: true,
		Windows: []AIQuotaWindow{
			{ID: "5h", Label: "5-Hour Window", UsedPct: 42, RemainingPct: 58},
		},
	}
	recordQuotaFetchResult("claude", &good, nil, now)

	// Cached immediately within TTL; manual sync within 60s blocked too
	e, ok := getQuotaCacheEntry("claude")
	if !ok || shouldFetchLiveQuota(e, ok, false, now.Add(5*time.Second)) {
		t.Fatalf("expected TTL cache hit without external call")
	}
	if !shouldFetchLiveQuota(e, ok, true, now.Add(90*time.Second)) {
		t.Fatalf("expected manual sync allowed after 60s when not rate-limited")
	}

	// Simulate HTTP 429 with Retry-After: 750
	err429 := &aiQuotaHTTPError{StatusCode: http.StatusTooManyRequests, RetryAfter: 750 * time.Second, Message: "API HTTP 429"}
	freshBlank := AIToolAccount{ID: "claude", Kind: "claude"}
	saved := recordQuotaFetchResult("claude", &freshBlank, err429, now.Add(2*time.Minute))

	if !saved.RateLimited || len(saved.Windows) != 1 || saved.Windows[0].UsedPct != 42 {
		t.Fatalf("expected last-known-good quota window preserved during 429, got %+v", saved)
	}
	if shouldFetchLiveQuota(saved, true, false, now.Add(5*time.Minute)) {
		t.Fatalf("expected auto refresh blocked during 429 cooldown")
	}
	if shouldFetchLiveQuota(saved, true, true, now.Add(5*time.Minute)) {
		t.Fatalf("expected forced refresh ALSO blocked during 429 cooldown")
	}
	if !shouldFetchLiveQuota(saved, true, false, now.Add(20*time.Minute)) {
		t.Fatalf("expected refresh allowed after cooldown expires")
	}

	// Verify disk persistence across restart
	aiQuotaCacheMu.Lock()
	aiQuotaCacheMap = map[string]aiQuotaCacheEntry{}
	aiQuotaCacheMu.Unlock()
	loadAIQuotaCache()
	reloaded, ok := getQuotaCacheEntry("claude")
	if !ok || !reloaded.RateLimited || len(reloaded.Windows) != 1 || reloaded.Windows[0].UsedPct != 42 {
		t.Fatalf("expected persisted 429 cooldown & quota bars across restart, got %+v", reloaded)
	}

	var applied AIToolAccount
	applyQuotaCacheEntry(&applied, reloaded, true, true)
	if !applied.LiveOK || !applied.RateLimited || !applied.QuotaStale || applied.QuotaRetryAt == "" {
		t.Fatalf("unexpected applied quota state: %+v", applied)
	}
}

func TestMacSyncSignalAndInstallScript(t *testing.T) {
	oldDir := dataDir
	dataDir = t.TempDir()
	oldKey := aiIngestKeyVal
	defer func() {
		dataDir = oldDir
		aiIngestKeyVal = oldKey
		aiMacSyncMu.Lock()
		aiMacPresenceMap = map[string]*aiMacPresence{}
		aiMacSyncMu.Unlock()
	}()

	key := ensureAIIngestKey()
	if key == "" {
		t.Fatal("expected generated ingest key")
	}

	// Unauthorized request blocked
	reqUnauth := httptest.NewRequest("GET", "/api/ai/mac-install.sh?key=wrong", nil)
	recUnauth := httptest.NewRecorder()
	handleAIMacInstallScript(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong key, got %d", recUnauth.Code)
	}

	// Authorized script served cleanly
	reqOK := httptest.NewRequest("GET", "https://hub.example.com/api/ai/mac-install.sh?key="+key, nil)
	reqOK.Header.Set("X-Forwarded-Proto", "https")
	reqOK.Host = "hub.example.com"
	recOK := httptest.NewRecorder()
	handleAIMacInstallScript(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid install script, got %d", recOK.Code)
	}
	body := recOK.Body.String()
	if !strings.Contains(body, "https://hub.example.com") || !strings.Contains(body, "-ai-daemon") || !strings.Contains(body, "contabo-ai-sync") || !strings.Contains(body, key) {
		t.Fatalf("unexpected installer script contents:\n%s", body)
	}

	// Long-poll wakeup on sync-macs trigger
	done := make(chan int64, 1)
	startEpoch := aiMacSyncEpoch.Load()
	go func() {
		r := httptest.NewRequest("GET", fmt.Sprintf("/api/ai/sync-signal?since=%d&host=mac-test&arch=arm64&os=darwin&ver=1.3.10&wait=5", startEpoch), nil)
		r.Header.Set("X-TNS-Ingest-Key", key)
		rec := httptest.NewRecorder()
		handleAISyncSignal(rec, r)
		var out struct {
			SyncEpoch int64 `json:"syncEpoch"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		done <- out.SyncEpoch
	}()

	// Wait briefly for listener registration
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && countOnlineMacs(time.Now()) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if countOnlineMacs(time.Now()) != 1 {
		t.Fatalf("expected 1 online mac registered")
	}

	epoch, _, _, _ := triggerMacSyncAndWait(20 * time.Millisecond)
	gotEpoch := <-done
	if gotEpoch < epoch {
		t.Fatalf("expected sync signal wakeup >= %d, got %d", epoch, gotEpoch)
	}
}

func TestResolveIngestKeyFileFallback(t *testing.T) {
	tmpHome := t.TempDir()
	oldHome := os.Getenv("HOME")
	oldEnvKey := os.Getenv("TNS_INGEST_KEY")
	_ = os.Setenv("HOME", tmpHome)
	_ = os.Unsetenv("TNS_INGEST_KEY")
	defer func() {
		_ = os.Setenv("HOME", oldHome)
		if oldEnvKey != "" {
			_ = os.Setenv("TNS_INGEST_KEY", oldEnvKey)
		}
	}()

	tnsDir := filepath.Join(tmpHome, ".tns")
	if err := os.MkdirAll(tnsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tnsDir, "ai-ingest-key"), []byte("legacykey\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveIngestKey(""); got != "legacykey" {
		t.Fatalf("expected legacy .tns fallback key, got %q", got)
	}
	cmDir := filepath.Join(tmpHome, ".contabo-monitor")
	if err := os.MkdirAll(cmDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmDir, "ai-ingest-key"), []byte("newkey123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveIngestKey(""); got != "newkey123" {
		t.Fatalf("expected .contabo-monitor key priority, got %q", got)
	}
}
