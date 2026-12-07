package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func setupTestAIRouter(t *testing.T) {
	t.Helper()
	dataDir = t.TempDir()
	aiRouterMu.Lock()
	aiRouterCfg = defaultAIRouterConfig()
	aiRouterRR = map[string]uint64{}
	aiRouterMu.Unlock()
	aiRouterLogsMu.Lock()
	aiRouterLogs = nil
	aiRouterLogsMu.Unlock()
	aiRouterRateMu.Lock()
	aiRouterKeyHits = map[string][]time.Time{}
	aiRouterRateMu.Unlock()
}

func TestAIRouterKeyAuthAndCustomKey(t *testing.T) {
	setupTestAIRouter(t)

	// Create custom API key via admin handler
	body := `{"name":"My Custom Key","key":"sk-custom-9router-secret","allowedProviders":["claude","google"],"rateLimitRpm":2}`
	req := httptest.NewRequest(http.MethodPost, "/api/ai-router/keys", strings.NewReader(body))
	rec := httptest.NewRecorder()
	handleAIRouterKeyUpsert(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create key status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Missing key -> 401
	r0 := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	w0 := httptest.NewRecorder()
	handleAIRouterModels(w0, r0)
	if w0.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing key, got %d", w0.Code)
	}

	// Wrong key -> 401
	r1 := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	r1.Header.Set("Authorization", "Bearer wrong-key")
	w1 := httptest.NewRecorder()
	handleAIRouterModels(w1, r1)
	if w1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong key, got %d", w1.Code)
	}

	// Valid key via Bearer (hit 1) -> 200
	r2 := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	r2.Header.Set("Authorization", "Bearer sk-custom-9router-secret")
	w2 := httptest.NewRecorder()
	handleAIRouterModels(w2, r2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid Bearer key, got %d body=%s", w2.Code, w2.Body.String())
	}

	// Valid key via x-api-key (hit 2) -> 200
	r3 := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	r3.Header.Set("x-api-key", "sk-custom-9router-secret")
	w3 := httptest.NewRecorder()
	handleAIRouterModels(w3, r3)
	if w3.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid x-api-key, got %d", w3.Code)
	}

	// Hit 3 exceeds RPM=2 -> 429
	r4 := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	r4.Header.Set("Authorization", "Bearer sk-custom-9router-secret")
	w4 := httptest.NewRecorder()
	handleAIRouterModels(w4, r4)
	if w4.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when exceeding RPM, got %d", w4.Code)
	}
}

func TestAIRouterFailoverAndAnthropicTranslation(t *testing.T) {
	setupTestAIRouter(t)

	var failHits atomic.Int32
	var okHits atomic.Int32

	// Primary Claude mock returns 429 (triggers failover + cooldown)
	claudeFailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		failHits.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limit hit"}}`))
	}))
	defer claudeFailSrv.Close()

	// Secondary Claude mock returns valid Anthropic response
	claudeOKSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		okHits.Add(1)
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer sk-ant-oat01-backup" {
			t.Errorf("expected OAuth Bearer header, got %q", r.Header.Get("Authorization"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if stream, _ := body["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_s1\",\"usage\":{\"input_tokens\":12}}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello \"}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"world!\"}}\n\n")
			_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n")
			_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "msg_test_1",
			"type": "message",
			"role": "assistant",
			"model": "claude-sonnet-4-6",
			"stop_reason": "end_turn",
			"content": [{"type": "text", "text": "Hello from backup Claude!"}],
			"usage": {"input_tokens": 15, "output_tokens": 7}
		}`))
	}))
	defer claudeOKSrv.Close()

	aiRouterMu.Lock()
	aiRouterCfg.Settings.Strategy = "fill-first"
	aiRouterCfg.Accounts = []AIRouterAccount{
		{
			ID:       "acc_1",
			Label:    "Claude Primary",
			Provider: "claude",
			AuthMode: "api_key",
			APIKey:   "sk-ant-primary",
			BaseURL:  claudeFailSrv.URL,
			Tier:     1,
			Weight:   1,
			Enabled:  true,
		},
		{
			ID:          "acc_2",
			Label:       "Claude Backup OAuth",
			Provider:    "claude",
			AuthMode:    "oauth",
			AccessToken: "sk-ant-oat01-backup",
			BaseURL:     claudeOKSrv.URL,
			Tier:        2,
			Weight:      1,
			Enabled:     true,
		},
	}
	aiRouterCfg.APIKeys = []AIRouterAPIKey{
		{ID: "k1", Name: "TestClient", Key: "sk-tns-test-key", Enabled: true},
	}
	aiRouterMu.Unlock()

	// 1. Non-streaming OpenAI Chat request routed to Claude (fails over from acc_1 -> acc_2)
	reqBody := `{"model":"claude/claude-sonnet-4-6","messages":[{"role":"system","content":"Be brief"},{"role":"user","content":"Hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer sk-tns-test-key")
	rec := httptest.NewRecorder()
	handleAIRouterChatCompletions(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after failover, got %d body=%s", rec.Code, rec.Body.String())
	}
	if failHits.Load() != 1 || okHits.Load() != 1 {
		t.Fatalf("expected 1 fail hit + 1 ok hit, got fail=%d ok=%d", failHits.Load(), okHits.Load())
	}
	var respObj struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &respObj); err != nil {
		t.Fatalf("unmarshal OpenAI response: %v", err)
	}
	if len(respObj.Choices) != 1 || respObj.Choices[0].Message.Content != "Hello from backup Claude!" {
		t.Fatalf("unexpected translated content: %+v", respObj)
	}
	if respObj.Usage.PromptTokens != 15 || respObj.Usage.CompletionTokens != 7 {
		t.Fatalf("unexpected token usage: %+v", respObj.Usage)
	}

	// 2. Streaming OpenAI Chat request should skip acc_1 (in cooldown) and translate Anthropic SSE -> OpenAI SSE
	streamBody := `{"model":"claude-sonnet-4-6","stream":true,"messages":[{"role":"user","content":"Stream please"}]}`
	sReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(streamBody))
	sReq.Header.Set("Authorization", "Bearer sk-tns-test-key")
	sRec := httptest.NewRecorder()
	handleAIRouterChatCompletions(sRec, sReq)

	if sRec.Code != http.StatusOK {
		t.Fatalf("stream status=%d body=%s", sRec.Code, sRec.Body.String())
	}
	if failHits.Load() != 1 {
		t.Fatalf("expected cooling-down account to be skipped, failHits=%d", failHits.Load())
	}
	sOut := sRec.Body.String()
	if !strings.Contains(sOut, `"content":"Hello "`) || !strings.Contains(sOut, `"content":"world!"`) || !strings.Contains(sOut, "data: [DONE]") {
		t.Fatalf("unexpected OpenAI translated SSE output:\n%s", sOut)
	}
}

func TestAIRouterAnthropicClientToGoogleFallbackCombo(t *testing.T) {
	setupTestAIRouter(t)

	// Mock Google OpenAI-compat endpoint
	googleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected google path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer AIza-mock-google" {
			t.Errorf("unexpected google auth %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "chatcmpl-g1",
			"object": "chat.completion",
			"choices": [{"index": 0, "message": {"role": "assistant", "content": "Served by Gemini!"}, "finish_reason": "stop"}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 4, "total_tokens": 14}
		}`))
	}))
	defer googleSrv.Close()

	aiRouterMu.Lock()
	aiRouterCfg.Accounts = []AIRouterAccount{
		{
			ID:       "acc_g",
			Label:    "Google Gemini #1",
			Provider: "google",
			AuthMode: "api_key",
			APIKey:   "AIza-mock-google",
			BaseURL:  googleSrv.URL,
			Tier:     1,
			Weight:   1,
			Enabled:  true,
		},
	}
	aiRouterCfg.APIKeys = []AIRouterAPIKey{
		{ID: "k1", Name: "ClaudeCode", Key: "sk-tns-cc", Enabled: true},
	}
	aiRouterMu.Unlock()

	// Claude Code sends Anthropic /v1/messages with model="auto" -> cascades past Claude/Codex (none configured) to Google Gemini!
	antBody := map[string]any{
		"model":      "auto",
		"max_tokens": 256,
		"messages":   []map[string]any{{"role": "user", "content": "Hello"}},
	}
	b, _ := json.Marshal(antBody)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(b))
	req.Header.Set("x-api-key", "sk-tns-cc")
	rec := httptest.NewRecorder()
	handleAIRouterAnthropicMessages(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var antResp struct {
		Type    string `json:"type"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &antResp); err != nil {
		t.Fatalf("decode anthropic response: %v", err)
	}
	if antResp.Type != "message" || len(antResp.Content) == 0 || antResp.Content[0].Text != "Served by Gemini!" {
		t.Fatalf("unexpected anthropic response: %+v", antResp)
	}
	if antResp.Usage.InputTokens != 10 || antResp.Usage.OutputTokens != 4 {
		t.Fatalf("unexpected usage: %+v", antResp.Usage)
	}
}

func TestAIRouterStateRedactsUpstreamSecrets(t *testing.T) {
	setupTestAIRouter(t)

	aiRouterMu.Lock()
	aiRouterCfg.Accounts = []AIRouterAccount{
		{
			ID:           "acc_sec",
			Label:        "Secret Claude",
			Provider:     "claude",
			AuthMode:     "oauth",
			AccessToken:  "sk-ant-oat01-SUPER-SECRET-TOKEN-1234567890",
			RefreshToken: "sk-ant-ort01-SUPER-SECRET-REFRESH-0987654321",
			Tier:         1,
			Weight:       1,
			Enabled:      true,
		},
	}
	aiRouterMu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/api/ai-router/state", nil)
	rec := httptest.NewRecorder()
	handleAIRouterState(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("state status=%d", rec.Code)
	}
	out := rec.Body.String()
	if strings.Contains(out, "SUPER-SECRET-TOKEN") || strings.Contains(out, "SUPER-SECRET-REFRESH") {
		t.Fatalf("raw upstream secrets leaked in /api/ai-router/state response!")
	}
	if !strings.Contains(out, `"hasRefreshToken":true`) {
		t.Fatalf("expected hasRefreshToken=true in redacted state")
	}
}

func makeFakeIDToken(claims map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	b, _ := json.Marshal(claims)
	pay := base64.RawURLEncoding.EncodeToString(b)
	return hdr + "." + pay + ".sig"
}

func TestAIRouterOAuthStartAndExchangeClaude(t *testing.T) {
	setupTestAIRouter(t)

	var seenVerifier, seenCode, seenState string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenVerifier = body["code_verifier"]
		seenCode = body["code"]
		seenState = body["state"]
		writeJSON(w, map[string]any{
			"access_token":  "sk-ant-oat01-mock-access",
			"refresh_token": "sk-ant-ort01-mock-refresh",
			"expires_in":    3600,
			"account": map[string]string{
				"email_address": "tu.claude@example.com",
			},
		})
	}))
	defer srv.Close()
	oldTokURL := claudeOAuthTokenURL
	claudeOAuthTokenURL = srv.URL
	defer func() { claudeOAuthTokenURL = oldTokURL }()

	startReq := httptest.NewRequest(http.MethodPost, "/api/ai-router/oauth/start", strings.NewReader(`{"provider":"claude","tier":1}`))
	startRec := httptest.NewRecorder()
	handleAIRouterOAuthStart(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start status=%d body=%s", startRec.Code, startRec.Body.String())
	}
	var startRes struct {
		FlowID   string `json:"flowId"`
		AuthURL  string `json:"authUrl"`
		FlowType string `json:"flowType"`
	}
	if err := json.Unmarshal(startRec.Body.Bytes(), &startRes); err != nil {
		t.Fatal(err)
	}
	if startRes.FlowID == "" || startRes.FlowType != "paste_code" || !strings.Contains(startRes.AuthURL, "code_challenge=") {
		t.Fatalf("unexpected start response: %+v", startRes)
	}
	u, _ := url.Parse(startRes.AuthURL)
	flowState := u.Query().Get("state")

	// Reject state mismatch cleanly
	badBody, _ := json.Marshal(map[string]string{
		"flowId": startRes.FlowID,
		"code":   "authcode123#wrongstate",
	})
	badRec := httptest.NewRecorder()
	handleAIRouterOAuthExchange(badRec, httptest.NewRequest(http.MethodPost, "/api/ai-router/oauth/exchange", bytes.NewReader(badBody)))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on state mismatch, got %d", badRec.Code)
	}

	// Valid Anthropic code#state paste
	okBody, _ := json.Marshal(map[string]string{
		"flowId": startRes.FlowID,
		"code":   "authcode123#" + flowState,
	})
	okRec := httptest.NewRecorder()
	handleAIRouterOAuthExchange(okRec, httptest.NewRequest(http.MethodPost, "/api/ai-router/oauth/exchange", bytes.NewReader(okBody)))
	if okRec.Code != http.StatusOK {
		t.Fatalf("exchange status=%d body=%s", okRec.Code, okRec.Body.String())
	}
	if seenCode != "authcode123" || seenState != flowState || seenVerifier == "" {
		t.Fatalf("missing PKCE parameters sent to token endpoint")
	}

	var exRes struct {
		Account AIRouterAccountPublic `json:"account"`
	}
	if err := json.Unmarshal(okRec.Body.Bytes(), &exRes); err != nil {
		t.Fatal(err)
	}
	if exRes.Account.Email != "tu.claude@example.com" || !exRes.Account.HasRefreshToken || exRes.Account.Provider != "claude" {
		t.Fatalf("unexpected saved claude account: %+v", exRes.Account)
	}
}

func TestAIRouterOAuthCallbackAndJWTMetadata(t *testing.T) {
	setupTestAIRouter(t)

	codexTok := makeFakeIDToken(map[string]any{
		"email": "tu.codex@example.com",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct_cgpt_999",
		},
	})
	googleTok := makeFakeIDToken(map[string]any{
		"email": "tu.google@example.com",
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		q, _ := url.ParseQuery(string(b))
		if q.Get("client_id") == "google-client-1" {
			writeJSON(w, map[string]any{
				"access_token":  "ya29.mock-google",
				"refresh_token": "1//mock-google-rt",
				"id_token":      googleTok,
				"expires_in":    3600,
			})
			return
		}
		writeJSON(w, map[string]any{
			"access_token":  "eyJ.mock-codex",
			"refresh_token": "rt-mock-codex",
			"id_token":      codexTok,
			"expires_in":    3600,
		})
	}))
	defer srv.Close()

	oldCodex := codexOAuthTokenURL
	oldGoogle := googleOAuthTokenURL
	codexOAuthTokenURL = srv.URL
	googleOAuthTokenURL = srv.URL
	defer func() {
		codexOAuthTokenURL = oldCodex
		googleOAuthTokenURL = oldGoogle
	}()

	// 1. Codex callback URL paste
	cxStart := httptest.NewRecorder()
	handleAIRouterOAuthStart(cxStart, httptest.NewRequest(http.MethodPost, "/api/ai-router/oauth/start", strings.NewReader(`{"provider":"codex"}`)))
	var cxRes struct {
		FlowID  string `json:"flowId"`
		AuthURL string `json:"authUrl"`
	}
	_ = json.Unmarshal(cxStart.Body.Bytes(), &cxRes)
	cxU, _ := url.Parse(cxRes.AuthURL)
	pastedURL := "http://localhost:1455/auth/callback?code=cx_code_1&state=" + cxU.Query().Get("state")
	cxExBody, _ := json.Marshal(map[string]string{"flowId": cxRes.FlowID, "code": pastedURL})
	cxExRec := httptest.NewRecorder()
	handleAIRouterOAuthExchange(cxExRec, httptest.NewRequest(http.MethodPost, "/api/ai-router/oauth/exchange", bytes.NewReader(cxExBody)))
	if cxExRec.Code != http.StatusOK {
		t.Fatalf("codex exchange failed: %d %s", cxExRec.Code, cxExRec.Body.String())
	}
	var cxSaved struct {
		Account AIRouterAccountPublic `json:"account"`
	}
	_ = json.Unmarshal(cxExRec.Body.Bytes(), &cxSaved)
	if cxSaved.Account.Email != "tu.codex@example.com" || cxSaved.Account.AccountID != "acct_cgpt_999" {
		t.Fatalf("expected JWT email & chatgpt_account_id extracted, got %+v", cxSaved.Account)
	}

	// 2. Google web callback redirect (unauthenticated redirect with cryptographic state)
	gReq := httptest.NewRequest(http.MethodPost, "https://contabo_manager.thonguyenstudio.io.vn/api/ai-router/oauth/start",
		strings.NewReader(`{"provider":"google","clientId":"google-client-1","clientSecret":"sec-1"}`))
	gReq.Header.Set("X-Forwarded-Proto", "https")
	gReq.Host = "contabo_manager.thonguyenstudio.io.vn"
	gStart := httptest.NewRecorder()
	handleAIRouterOAuthStart(gStart, gReq)
	if gStart.Code != http.StatusOK {
		t.Fatalf("google start failed: %d %s", gStart.Code, gStart.Body.String())
	}
	var gRes struct {
		FlowID      string `json:"flowId"`
		AuthURL     string `json:"authUrl"`
		RedirectURI string `json:"redirectUri"`
		FlowType    string `json:"flowType"`
	}
	_ = json.Unmarshal(gStart.Body.Bytes(), &gRes)
	if gRes.FlowType != "web_callback" || gRes.RedirectURI != "https://contabo_manager.thonguyenstudio.io.vn/api/ai-router/oauth/callback" {
		t.Fatalf("unexpected google start response: %+v", gRes)
	}
	gU, _ := url.Parse(gRes.AuthURL)
	cbRec := httptest.NewRecorder()
	handleAIRouterOAuthCallback(cbRec, httptest.NewRequest(http.MethodGet, "/api/ai-router/oauth/callback?code=g_code_1&state="+gU.Query().Get("state"), nil))
	if cbRec.Code != http.StatusOK || !strings.Contains(cbRec.Body.String(), "AI Account Connected") {
		t.Fatalf("expected HTML confirmation on callback, got %d %s", cbRec.Code, cbRec.Body.String())
	}
	stRec := httptest.NewRecorder()
	handleAIRouterOAuthStatus(stRec, httptest.NewRequest(http.MethodGet, "/api/ai-router/oauth/status?flowId="+gRes.FlowID, nil))
	var stOut struct {
		Done    bool                   `json:"done"`
		Account *AIRouterAccountPublic `json:"account"`
	}
	_ = json.Unmarshal(stRec.Body.Bytes(), &stOut)
	if !stOut.Done || stOut.Account == nil || stOut.Account.Email != "tu.google@example.com" {
		t.Fatalf("expected completed flow status with Google email, got %+v", stOut)
	}
}

func TestAIRouterGoogleAppConfigAndLoopbackRelay(t *testing.T) {
	setupTestAIRouter(t)
	oldKey := aiIngestKeyVal
	defer func() { aiIngestKeyVal = oldKey }()
	ingestKey := ensureAIIngestKey()

	tokSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"access_token":  "ya29.loopback-google",
			"refresh_token": "1//loopback-rt",
			"id_token":      makeFakeIDToken(map[string]any{"email": "loopback@example.com"}),
			"expires_in":    3600,
		})
	}))
	defer tokSrv.Close()
	oldGoogle := googleOAuthTokenURL
	googleOAuthTokenURL = tokSrv.URL
	defer func() { googleOAuthTokenURL = oldGoogle }()

	// Save default Google OAuth Client ID/Secret cleanly and verify state redacts secret
	saveRec := httptest.NewRecorder()
	handleAIRouterGoogleAppSave(saveRec, httptest.NewRequest(http.MethodPost, "/api/ai-router/google-oauth-app",
		strings.NewReader(`{"clientId":"desk-client-id-123456.apps.googleusercontent.com","clientSecret":"SUPER_SECRET_SHOULD_NOT_LEAK"}`)))
	if saveRec.Code != http.StatusOK {
		t.Fatalf("google-oauth-app save failed: %d %s", saveRec.Code, saveRec.Body.String())
	}

	stateRec := httptest.NewRecorder()
	handleAIRouterState(stateRec, httptest.NewRequest(http.MethodGet, "/api/ai-router/state", nil))
	stateStr := stateRec.Body.String()
	if strings.Contains(stateStr, "SUPER_SECRET_SHOULD_NOT_LEAK") || strings.Contains(stateStr, "desk-client-id-123456") {
		t.Fatalf("leaked raw Google OAuth client credentials in state response: %s", stateStr)
	}
	if !strings.Contains(stateStr, `"googleOAuthConfigured":true`) {
		t.Fatalf("expected googleOAuthConfigured=true in state")
	}

	// Start Google OAuth using saved defaults + loopback redirectMode without passing clientId
	startRec := httptest.NewRecorder()
	handleAIRouterOAuthStart(startRec, httptest.NewRequest(http.MethodPost, "/api/ai-router/oauth/start",
		strings.NewReader(`{"provider":"google","redirectMode":"loopback"}`)))
	if startRec.Code != http.StatusOK {
		t.Fatalf("start failed: %d %s", startRec.Code, startRec.Body.String())
	}
	var gRes struct {
		FlowID      string `json:"flowId"`
		AuthURL     string `json:"authUrl"`
		RedirectURI string `json:"redirectUri"`
	}
	_ = json.Unmarshal(startRec.Body.Bytes(), &gRes)
	if gRes.RedirectURI != "http://localhost:8085/oauth2callback" {
		t.Fatalf("expected loopback redirect URI, got %s", gRes.RedirectURI)
	}
	gU, _ := url.Parse(gRes.AuthURL)

	// Simulate contabo-ai-sync relay forwarding browser callback from localhost:8085 -> /api/ai/oauth-relay
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ai/oauth-relay" {
			handleAIRouterOAuthRelay(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	defer hubSrv.Close()

	relayHandler := newOAuthLoopbackRelayHandler(hubSrv.URL, ingestKey)
	cbRec := httptest.NewRecorder()
	relayHandler.ServeHTTP(cbRec, httptest.NewRequest(http.MethodGet, "/oauth2callback?code=g_loop_1&state="+gU.Query().Get("state"), nil))
	if cbRec.Code != http.StatusOK || !strings.Contains(cbRec.Body.String(), "AI Account Connected") {
		t.Fatalf("relay HTML response unexpected: %d %s", cbRec.Code, cbRec.Body.String())
	}

	stRec := httptest.NewRecorder()
	handleAIRouterOAuthStatus(stRec, httptest.NewRequest(http.MethodGet, "/api/ai-router/oauth/status?flowId="+gRes.FlowID, nil))
	var stOut struct {
		Done    bool                   `json:"done"`
		Account *AIRouterAccountPublic `json:"account"`
	}
	_ = json.Unmarshal(stRec.Body.Bytes(), &stOut)
	if !stOut.Done || stOut.Account == nil || stOut.Account.Email != "loopback@example.com" {
		t.Fatalf("expected completed loopback relay flow, got %+v", stOut)
	}
}
