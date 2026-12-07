package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
)

var aiRouterHTTPClient = &http.Client{
	Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   20,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
	},
}

type routerTarget struct {
	Provider string
	Model    string
}

type routerExecResult struct {
	Status       int
	InputTokens  int64
	OutputTokens int64
	ReplyText    string
	ErrMsg       string
	RetryAfter   time.Duration
	HeadersSent  bool
}

func setRouterCORS(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, x-api-key, anthropic-version, anthropic-beta, x-goog-api-key")
}

func handleAIRouterOptions(w http.ResponseWriter, r *http.Request) {
	setRouterCORS(w)
	w.WriteHeader(http.StatusNoContent)
}

func writeRouterError(w http.ResponseWriter, protocol string, status int, msg string) {
	setRouterCORS(w)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if protocol == "anthropic-messages" {
		errType := "api_error"
		switch status {
		case http.StatusUnauthorized:
			errType = "authentication_error"
		case http.StatusForbidden:
			errType = "permission_error"
		case http.StatusTooManyRequests:
			errType = "rate_limit_error"
		case http.StatusBadRequest:
			errType = "invalid_request_error"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    errType,
				"message": msg,
			},
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    "router_error",
			"code":    status,
		},
	})
}

// ---------- /v1/models ----------

func handleAIRouterModels(w http.ResponseWriter, r *http.Request) {
	setRouterCORS(w)
	apiKey, code, msg := authenticateRouterRequest(r)
	if code != 0 {
		writeRouterError(w, "openai-chat", code, msg)
		return
	}

	aiRouterMu.RLock()
	models := buildRouterModelsCatalogLocked()
	aiRouterMu.RUnlock()

	now := time.Now().Unix()
	var data []map[string]any
	for _, m := range models {
		if apiKey != nil {
			if strings.Contains(m, "/") {
				p := strings.SplitN(m, "/", 2)[0]
				if !keyAllowsProvider(apiKey, p) {
					continue
				}
			}
			if !keyAllowsModel(apiKey, m, m) {
				continue
			}
		}
		owner := "tns-ai-router"
		if strings.Contains(m, "/") {
			owner = strings.SplitN(m, "/", 2)[0]
		}
		data = append(data, map[string]any{
			"id":       m,
			"object":   "model",
			"created":  now,
			"owned_by": owner,
		})
	}
	if data == nil {
		data = []map[string]any{}
	}
	writeJSON(w, map[string]any{
		"object": "list",
		"data":   data,
	})
}

// ---------- Target & Account Resolution ----------

func parseProviderModel(raw string) []routerTarget {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.Contains(raw, "/") {
		parts := strings.SplitN(raw, "/", 2)
		if p := normalizeProvider(parts[0]); p != "" && strings.TrimSpace(parts[1]) != "" {
			return []routerTarget{{Provider: p, Model: strings.TrimSpace(parts[1])}}
		}
	}
	low := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(low, "claude"):
		return []routerTarget{{Provider: "claude", Model: raw}}
	case strings.HasPrefix(low, "gemini"), strings.HasPrefix(low, "models/gemini"):
		return []routerTarget{{Provider: "google", Model: strings.TrimPrefix(raw, "models/")}}
	case strings.Contains(low, "codex"):
		return []routerTarget{
			{Provider: "codex", Model: raw},
			{Provider: "openai", Model: raw},
		}
	case strings.HasPrefix(low, "gpt-"), strings.HasPrefix(low, "o1"), strings.HasPrefix(low, "o3"), strings.HasPrefix(low, "o4-"):
		return []routerTarget{
			{Provider: "openai", Model: raw},
			{Provider: "codex", Model: raw},
		}
	default:
		// Check if any enabled account explicitly claims this model
		aiRouterMu.RLock()
		var matched []routerTarget
		seen := map[string]bool{}
		for _, a := range aiRouterCfg.Accounts {
			if !a.Enabled {
				continue
			}
			if strings.EqualFold(a.DefaultModel, raw) {
				if !seen[a.Provider] {
					seen[a.Provider] = true
					matched = append(matched, routerTarget{Provider: a.Provider, Model: raw})
				}
				continue
			}
			for _, m := range a.Models {
				if strings.EqualFold(m, raw) {
					if !seen[a.Provider] {
						seen[a.Provider] = true
						matched = append(matched, routerTarget{Provider: a.Provider, Model: raw})
					}
					break
				}
			}
		}
		aiRouterMu.RUnlock()
		if len(matched) > 0 {
			return matched
		}
		return []routerTarget{
			{Provider: "custom", Model: raw},
			{Provider: "openai", Model: raw},
			{Provider: "claude", Model: raw},
			{Provider: "google", Model: raw},
		}
	}
}

func resolveRouterTargets(requestedModel string, apiKey *AIRouterAPIKey) []routerTarget {
	req := strings.TrimSpace(requestedModel)
	aiRouterMu.RLock()
	combos := make([]AIRouterCombo, len(aiRouterCfg.Combos))
	copy(combos, aiRouterCfg.Combos)
	defCombo := aiRouterCfg.Settings.DefaultCombo
	aiRouterMu.RUnlock()

	if req == "" || strings.EqualFold(req, "auto") || strings.EqualFold(req, "default") {
		if apiKey != nil && apiKey.DefaultCombo != "" {
			req = apiKey.DefaultCombo
		} else if defCombo != "" {
			req = defCombo
		} else {
			req = "auto"
		}
	}

	// Match enabled combo by name
	for _, c := range combos {
		if c.Enabled && strings.EqualFold(c.Name, req) {
			var out []routerTarget
			for _, t := range c.Targets {
				out = append(out, parseProviderModel(t)...)
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	return parseProviderModel(req)
}

func accountSupportsModel(a AIRouterAccount, model string) bool {
	if len(a.Models) == 0 {
		return true
	}
	for _, m := range a.Models {
		m = strings.TrimSpace(m)
		if m == "*" || strings.EqualFold(m, model) || strings.EqualFold(m, a.Provider+"/"+model) {
			return true
		}
		if strings.HasSuffix(m, "*") && strings.HasPrefix(strings.ToLower(model), strings.ToLower(strings.TrimSuffix(m, "*"))) {
			return true
		}
	}
	return false
}

func selectCandidateAccounts(provider, model string, apiKey *AIRouterAPIKey) (healthy []AIRouterAccount, cooling []AIRouterAccount) {
	now := time.Now()
	aiRouterMu.Lock()
	defer aiRouterMu.Unlock()

	strategy := aiRouterCfg.Settings.Strategy
	for _, a := range aiRouterCfg.Accounts {
		if !a.Enabled || a.Provider != provider || accountSecret(a) == "" {
			continue
		}
		if !keyAllowsProvider(apiKey, a.Provider) {
			continue
		}
		if !accountSupportsModel(a, model) {
			continue
		}
		if accountCooldownRemaining(a, now) > 0 {
			cooling = append(cooling, a)
		} else {
			healthy = append(healthy, a)
		}
	}

	// Order healthy accounts by routing strategy
	switch strategy {
	case "least-used":
		sort.Slice(healthy, func(i, j int) bool {
			if healthy[i].TotalRequests != healthy[j].TotalRequests {
				return healthy[i].TotalRequests < healthy[j].TotalRequests
			}
			return healthy[i].Tier < healthy[j].Tier
		})
	case "fill-first":
		sort.Slice(healthy, func(i, j int) bool {
			if healthy[i].Tier != healthy[j].Tier {
				return healthy[i].Tier < healthy[j].Tier
			}
			return healthy[i].CreatedAt.Before(healthy[j].CreatedAt)
		})
	case "round-robin":
		if len(healthy) > 1 {
			sort.Slice(healthy, func(i, j int) bool { return healthy[i].ID < healthy[j].ID })
			idx := int(aiRouterRR[provider] % uint64(len(healthy)))
			aiRouterRR[provider]++
			healthy = append(healthy[idx:], healthy[:idx]...)
		}
	default: // "priority-rr": group by Tier 1..3, round-robin inside each tier
		byTier := map[int][]AIRouterAccount{}
		for _, a := range healthy {
			t := a.Tier
			if t < 1 || t > 3 {
				t = 1
			}
			byTier[t] = append(byTier[t], a)
		}
		healthy = healthy[:0]
		for t := 1; t <= 3; t++ {
			grp := byTier[t]
			if len(grp) == 0 {
				continue
			}
			if len(grp) > 1 {
				sort.Slice(grp, func(i, j int) bool { return grp[i].ID < grp[j].ID })
				rk := fmt.Sprintf("%s|t%d", provider, t)
				idx := int(aiRouterRR[rk] % uint64(len(grp)))
				aiRouterRR[rk]++
				grp = append(grp[idx:], grp[:idx]...)
			}
			healthy = append(healthy, grp...)
		}
	}

	// Sort cooling accounts by earliest expiry so least-penalized is tried first if needed
	sort.Slice(cooling, func(i, j int) bool {
		return cooling[i].CooldownUntil < cooling[j].CooldownUntil
	})
	return healthy, cooling
}

func recordAccountAttempt(acctID string, keyID string, ok bool, status int, errMsg string, retryAfter time.Duration, inTok, outTok int64, costUSD float64) {
	now := time.Now().UTC()
	aiRouterMu.Lock()
	baseCD := aiRouterCfg.Settings.CooldownSec
	if baseCD <= 0 {
		baseCD = aiRouterDefaultCD
	}
	for i := range aiRouterCfg.Accounts {
		if aiRouterCfg.Accounts[i].ID == acctID {
			a := &aiRouterCfg.Accounts[i]
			a.TotalRequests++
			a.LastUsedAt = now.Format(time.RFC3339)
			a.LastStatus = status
			if ok {
				a.SuccessRequests++
				a.InputTokens += inTok
				a.OutputTokens += outTok
				a.CostUSD += costUSD
				a.LastError = ""
				a.CooldownUntil = ""
				a.ConsecutiveErrs = 0
			} else {
				a.ErrorRequests++
				a.LastError = truncateRouterErr(errMsg)
				a.ConsecutiveErrs++
				if isRetryableStatus(status) || status == 0 {
					cd := time.Duration(baseCD) * time.Second
					if retryAfter > cd {
						cd = retryAfter
					} else if a.ConsecutiveErrs > 1 {
						mult := 1 << minInt(a.ConsecutiveErrs-1, 4)
						cd = time.Duration(baseCD*mult) * time.Second
						if cd > 30*time.Minute {
							cd = 30 * time.Minute
						}
					}
					a.CooldownUntil = now.Add(cd).Format(time.RFC3339)
				}
			}
			break
		}
	}
	if keyID != "" && ok {
		for i := range aiRouterCfg.APIKeys {
			if aiRouterCfg.APIKeys[i].ID == keyID {
				k := &aiRouterCfg.APIKeys[i]
				k.TotalRequests++
				k.InputTokens += inTok
				k.OutputTokens += outTok
				k.CostUSD += costUSD
				k.LastUsedAt = now.Format(time.RFC3339)
				break
			}
		}
	}
	aiRouterMu.Unlock()
	scheduleAIRouterStatsSave()
}

func isRetryableStatus(code int) bool {
	return code == 0 || code == 401 || code == 403 || code == 429 || code == 500 || code == 502 || code == 503 || code == 504 || code == 529
}

func truncateRouterErr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 260 {
		return s[:260] + "…"
	}
	return s
}

// ---------- Main Proxy Handlers ----------

func handleAIRouterChatCompletions(w http.ResponseWriter, r *http.Request) {
	handleAIRouterDispatch(w, r, "openai-chat")
}

func handleAIRouterAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	handleAIRouterDispatch(w, r, "anthropic-messages")
}

func handleAIRouterAnthropicCountTokens(w http.ResponseWriter, r *http.Request) {
	setRouterCORS(w)
	_, code, msg := authenticateRouterRequest(r)
	if code != 0 {
		writeRouterError(w, "anthropic-messages", code, msg)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeRouterError(w, "anthropic-messages", 400, "failed to read body")
		return
	}
	// Rough fast token estimate (chars / 4) for compatibility when routed across heterogeneous providers
	est := len(raw) / 4
	if est < 1 {
		est = 1
	}
	writeJSON(w, map[string]any{"input_tokens": est})
}

func handleAIRouterResponses(w http.ResponseWriter, r *http.Request) {
	handleAIRouterDispatch(w, r, "openai-responses")
}

func handleAIRouterDispatch(w http.ResponseWriter, r *http.Request, protocol string) {
	setRouterCORS(w)
	start := time.Now()
	apiKey, code, msg := authenticateRouterRequest(r)
	if code != 0 {
		writeRouterError(w, protocol, code, msg)
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 20<<20))
	if err != nil {
		writeRouterError(w, protocol, 400, "failed to read request body")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		writeRouterError(w, protocol, 400, "invalid JSON request body")
		return
	}

	reqModel, _ := payload["model"].(string)
	reqModel = strings.TrimSpace(reqModel)
	stream, _ := payload["stream"].(bool)

	if apiKey != nil && reqModel != "" && !keyAllowsModel(apiKey, reqModel, reqModel) {
		writeRouterError(w, protocol, http.StatusForbidden, "model not allowed for this API key: "+reqModel)
		return
	}

	targets := resolveRouterTargets(reqModel, apiKey)
	if len(targets) == 0 {
		writeRouterError(w, protocol, http.StatusBadRequest, "model is required")
		return
	}

	type attemptPlan struct {
		target routerTarget
		acct   AIRouterAccount
	}
	var healthyPlan []attemptPlan
	var coolingPlan []attemptPlan

	for _, t := range targets {
		h, c := selectCandidateAccounts(t.Provider, t.Model, apiKey)
		for _, a := range h {
			healthyPlan = append(healthyPlan, attemptPlan{target: t, acct: a})
		}
		for _, a := range c {
			coolingPlan = append(coolingPlan, attemptPlan{target: t, acct: a})
		}
	}
	plan := append(healthyPlan, coolingPlan...)

	if len(plan) == 0 {
		errMsg := fmt.Sprintf("No enabled accounts available for model %q (check AI Router accounts pool)", reqModel)
		appendRouterLog(AIRouterLogEntry{
			KeyID:          keyIDOf(apiKey),
			KeyName:        keyNameOf(apiKey),
			Protocol:       protocol,
			RequestedModel: reqModel,
			Status:         http.StatusServiceUnavailable,
			LatencyMs:      time.Since(start).Milliseconds(),
			Stream:         stream,
			Error:          errMsg,
		})
		writeRouterError(w, protocol, http.StatusServiceUnavailable, errMsg)
		return
	}

	var lastRes routerExecResult
	var lastPlan attemptPlan
	attempts := 0

	for _, step := range plan {
		attempts++
		lastPlan = step
		acct := step.acct
		res := executeUpstreamAttempt(r.Context(), w, protocol, payload, step.target.Model, acct, stream)

		// If 401 and OAuth account has refresh token, refresh once and retry immediately
		if res.Status == http.StatusUnauthorized && !res.HeadersSent && acct.AuthMode == "oauth" && strings.TrimSpace(acct.RefreshToken) != "" {
			if newTok, rerr := refreshAccountOAuthToken(r.Context(), acct.ID); rerr == nil && newTok != "" {
				acct.AccessToken = newTok
				res = executeUpstreamAttempt(r.Context(), w, protocol, payload, step.target.Model, acct, stream)
			}
		}

		lastRes = res
		cost := estimateRouterCostUSD(acct.Provider, step.target.Model, res.InputTokens, res.OutputTokens)
		ok := res.Status >= 200 && res.Status < 300 && res.ErrMsg == ""
		recordAccountAttempt(acct.ID, keyIDOf(apiKey), ok, res.Status, res.ErrMsg, res.RetryAfter, res.InputTokens, res.OutputTokens, cost)

		if ok || res.HeadersSent {
			appendRouterLog(AIRouterLogEntry{
				KeyID:          keyIDOf(apiKey),
				KeyName:        keyNameOf(apiKey),
				Protocol:       protocol,
				RequestedModel: reqModel,
				ResolvedModel:  step.target.Model,
				Provider:       acct.Provider,
				AccountID:      acct.ID,
				AccountLabel:   acct.Label,
				Status:         res.Status,
				LatencyMs:      time.Since(start).Milliseconds(),
				Stream:         stream,
				InputTokens:    res.InputTokens,
				OutputTokens:   res.OutputTokens,
				CostUSD:        cost,
				Attempts:       attempts,
				Error:          res.ErrMsg,
			})
			return
		}

		// Stop failing over on non-retryable client 400 errors unless model mismatch
		if !isRetryableStatus(res.Status) && res.Status != http.StatusNotFound {
			break
		}
	}

	finalStatus := lastRes.Status
	if finalStatus == 0 {
		finalStatus = http.StatusBadGateway
	}
	errMsg := lastRes.ErrMsg
	if errMsg == "" {
		errMsg = fmt.Sprintf("upstream returned HTTP %d", finalStatus)
	}
	appendRouterLog(AIRouterLogEntry{
		KeyID:          keyIDOf(apiKey),
		KeyName:        keyNameOf(apiKey),
		Protocol:       protocol,
		RequestedModel: reqModel,
		ResolvedModel:  lastPlan.target.Model,
		Provider:       lastPlan.acct.Provider,
		AccountID:      lastPlan.acct.ID,
		AccountLabel:   lastPlan.acct.Label,
		Status:         finalStatus,
		LatencyMs:      time.Since(start).Milliseconds(),
		Stream:         stream,
		Attempts:       attempts,
		Error:          truncateRouterErr(errMsg),
	})
	writeRouterError(w, protocol, finalStatus, errMsg)
}

func keyIDOf(k *AIRouterAPIKey) string {
	if k == nil {
		return ""
	}
	return k.ID
}

func keyNameOf(k *AIRouterAPIKey) string {
	if k == nil {
		return "no-key"
	}
	return k.Name
}

// ---------- Upstream Execution & Protocol Adapters ----------

func upstreamKindForAccount(a AIRouterAccount) string {
	switch a.Provider {
	case "claude":
		return "anthropic"
	case "codex":
		if a.AuthMode == "oauth" && !strings.Contains(strings.ToLower(a.BaseURL), "api.openai.com") {
			return "codex-oauth"
		}
		return "openai"
	case "google":
		if a.AuthMode == "oauth" && !strings.Contains(strings.ToLower(a.BaseURL), "/openai") {
			return "google-native"
		}
		return "openai"
	default:
		return "openai"
	}
}

func executeUpstreamAttempt(ctx context.Context, w http.ResponseWriter, clientProto string, clientPayload map[string]any, model string, acct AIRouterAccount, stream bool) routerExecResult {
	upKind := upstreamKindForAccount(acct)
	switch clientProto {
	case "openai-chat":
		switch upKind {
		case "openai":
			return execOpenAIChatDirect(ctx, w, clientPayload, model, acct, stream)
		case "anthropic":
			return execOpenAIChatViaAnthropic(ctx, w, clientPayload, model, acct, stream)
		case "codex-oauth":
			return execOpenAIChatViaCodex(ctx, w, clientPayload, model, acct, stream)
		case "google-native":
			return execOpenAIChatViaGoogleNative(ctx, w, clientPayload, model, acct, stream)
		}
	case "anthropic-messages":
		switch upKind {
		case "anthropic":
			return execAnthropicDirect(ctx, w, clientPayload, model, acct, stream)
		case "openai":
			return execAnthropicViaOpenAI(ctx, w, clientPayload, model, acct, stream)
		case "codex-oauth":
			oaPayload := anthropicToOpenAIChatReq(clientPayload, model)
			return execTranslatedViaOpenAIIntermediate(ctx, w, clientProto, oaPayload, model, acct, stream)
		case "google-native":
			oaPayload := anthropicToOpenAIChatReq(clientPayload, model)
			return execTranslatedViaOpenAIIntermediate(ctx, w, clientProto, oaPayload, model, acct, stream)
		}
	case "openai-responses":
		switch upKind {
		case "openai", "codex-oauth":
			return execOpenAIResponsesDirect(ctx, w, clientPayload, model, acct, stream)
		default:
			oaPayload := responsesToOpenAIChatReq(clientPayload, model)
			return execResponsesViaChat(ctx, w, oaPayload, model, acct, stream)
		}
	}
	return routerExecResult{Status: 500, ErrMsg: "unsupported routing path"}
}

func cloneMap(in map[string]any) map[string]any {
	b, _ := json.Marshal(in)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func doUpstreamJSON(ctx context.Context, urlStr string, headers map[string]string, body any) (*http.Response, routerExecResult) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, routerExecResult{Status: 500, ErrMsg: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(b))
	if err != nil {
		return nil, routerExecResult{Status: 500, ErrMsg: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := aiRouterHTTPClient.Do(req)
	if err != nil {
		return nil, routerExecResult{Status: 0, ErrMsg: err.Error()}
	}
	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		resp.Body.Close()
		ra := parseRetryAfterHeader(resp.Header.Get("Retry-After"), time.Now())
		return nil, routerExecResult{
			Status:     resp.StatusCode,
			ErrMsg:     extractUpstreamErrMessage(errBody, resp.StatusCode),
			RetryAfter: ra,
		}
	}
	return resp, routerExecResult{Status: resp.StatusCode}
}

func extractUpstreamErrMessage(b []byte, code int) string {
	var m map[string]any
	if json.Unmarshal(b, &m) == nil {
		if eo, ok := m["error"].(map[string]any); ok {
			if msg, ok := eo["message"].(string); ok && msg != "" {
				return fmt.Sprintf("HTTP %d: %s", code, msg)
			}
		}
		if msg, ok := m["message"].(string); ok && msg != "" {
			return fmt.Sprintf("HTTP %d: %s", code, msg)
		}
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return fmt.Sprintf("upstream HTTP %d", code)
	}
	if len(s) > 280 {
		s = s[:280] + "…"
	}
	return fmt.Sprintf("HTTP %d: %s", code, s)
}

func claudeHeaders(acct AIRouterAccount) map[string]string {
	h := map[string]string{
		"anthropic-version": "2023-06-01",
	}
	sec := accountSecret(acct)
	if acct.AuthMode == "oauth" {
		h["Authorization"] = "Bearer " + sec
		h["anthropic-beta"] = "oauth-2025-04-20,claude-code-20250219,interleaved-thinking-2025-05-14"
	} else {
		h["x-api-key"] = sec
	}
	return h
}

func codexHeaders(acct AIRouterAccount) map[string]string {
	h := map[string]string{
		"Authorization": "Bearer " + accountSecret(acct),
		"originator":    "codex_cli_rs",
	}
	if acct.AccountID != "" {
		h["chatgpt-account-id"] = acct.AccountID
	}
	return h
}

// ---------- 1. OpenAI Chat Direct ----------

func execOpenAIChatDirect(ctx context.Context, w http.ResponseWriter, payload map[string]any, model string, acct AIRouterAccount, stream bool) routerExecResult {
	reqBody := cloneMap(payload)
	reqBody["model"] = model
	if stream {
		if _, has := reqBody["stream_options"]; !has {
			reqBody["stream_options"] = map[string]any{"include_usage": true}
		}
	}
	urlStr := effectiveAccountBaseURL(acct) + "/chat/completions"
	headers := map[string]string{
		"Authorization": "Bearer " + accountSecret(acct),
	}
	resp, res := doUpstreamJSON(ctx, urlStr, headers, reqBody)
	if resp == nil {
		return res
	}
	defer resp.Body.Close()

	if !stream {
		rb, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
		if err != nil {
			return routerExecResult{Status: 502, ErrMsg: err.Error()}
		}
		inTok, outTok, txt := parseOpenAIUsageAndText(rb)
		if w != nil {
			setRouterCORS(w)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-TNS-Router-Account", acct.Label)
			w.Header().Set("X-TNS-Router-Provider", acct.Provider)
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(rb)
		}
		return routerExecResult{Status: resp.StatusCode, InputTokens: inTok, OutputTokens: outTok, ReplyText: txt, HeadersSent: w != nil}
	}

	// Stream SSE passthrough with usage extraction
	if w != nil {
		setRouterCORS(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-TNS-Router-Account", acct.Label)
		w.Header().Set("X-TNS-Router-Provider", acct.Provider)
		w.WriteHeader(resp.StatusCode)
	}
	flusher, _ := w.(http.Flusher)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var inTok, outTok int64
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") {
			d := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			if d != "" && d != "[DONE]" {
				var chunk struct {
					Usage *struct {
						PromptTokens     int64 `json:"prompt_tokens"`
						CompletionTokens int64 `json:"completion_tokens"`
					} `json:"usage"`
				}
				if json.Unmarshal([]byte(d), &chunk) == nil && chunk.Usage != nil {
					if chunk.Usage.PromptTokens > 0 {
						inTok = chunk.Usage.PromptTokens
					}
					if chunk.Usage.CompletionTokens > 0 {
						outTok = chunk.Usage.CompletionTokens
					}
				}
			}
		}
		if w != nil {
			_, _ = io.WriteString(w, line+"\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
	return routerExecResult{Status: resp.StatusCode, InputTokens: inTok, OutputTokens: outTok, HeadersSent: w != nil}
}

func parseOpenAIUsageAndText(b []byte) (int64, int64, string) {
	var parsed struct {
		Choices []struct {
			Message struct {
				Content any `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
			InputTokens      int64 `json:"input_tokens"`
			OutputTokens     int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &parsed) != nil {
		return 0, 0, ""
	}
	var inTok, outTok int64
	if parsed.Usage != nil {
		inTok = parsed.Usage.PromptTokens
		if inTok == 0 {
			inTok = parsed.Usage.InputTokens
		}
		outTok = parsed.Usage.CompletionTokens
		if outTok == 0 {
			outTok = parsed.Usage.OutputTokens
		}
	}
	var txt string
	if len(parsed.Choices) > 0 {
		txt = contentToString(parsed.Choices[0].Message.Content)
	}
	return inTok, outTok, txt
}

// ---------- 2. Anthropic Direct ----------

func execAnthropicDirect(ctx context.Context, w http.ResponseWriter, payload map[string]any, model string, acct AIRouterAccount, stream bool) routerExecResult {
	reqBody := cloneMap(payload)
	reqBody["model"] = model
	if _, ok := reqBody["max_tokens"]; !ok {
		reqBody["max_tokens"] = 4096
	}
	urlStr := effectiveAccountBaseURL(acct) + "/v1/messages"
	resp, res := doUpstreamJSON(ctx, urlStr, claudeHeaders(acct), reqBody)
	if resp == nil {
		return res
	}
	defer resp.Body.Close()

	if !stream {
		rb, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
		if err != nil {
			return routerExecResult{Status: 502, ErrMsg: err.Error()}
		}
		inTok, outTok, txt := parseAnthropicUsageAndText(rb)
		if w != nil {
			setRouterCORS(w)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-TNS-Router-Account", acct.Label)
			w.Header().Set("X-TNS-Router-Provider", acct.Provider)
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(rb)
		}
		return routerExecResult{Status: resp.StatusCode, InputTokens: inTok, OutputTokens: outTok, ReplyText: txt, HeadersSent: w != nil}
	}

	if w != nil {
		setRouterCORS(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-TNS-Router-Account", acct.Label)
		w.Header().Set("X-TNS-Router-Provider", acct.Provider)
		w.WriteHeader(resp.StatusCode)
	}
	flusher, _ := w.(http.Flusher)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var inTok, outTok int64
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") {
			d := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			var ev struct {
				Message *struct {
					Usage *struct {
						InputTokens  int64 `json:"input_tokens"`
						OutputTokens int64 `json:"output_tokens"`
					} `json:"usage"`
				} `json:"message"`
				Usage *struct {
					InputTokens  int64 `json:"input_tokens"`
					OutputTokens int64 `json:"output_tokens"`
				} `json:"usage"`
			}
			if json.Unmarshal([]byte(d), &ev) == nil {
				if ev.Message != nil && ev.Message.Usage != nil {
					if ev.Message.Usage.InputTokens > 0 {
						inTok = ev.Message.Usage.InputTokens
					}
					if ev.Message.Usage.OutputTokens > 0 {
						outTok = ev.Message.Usage.OutputTokens
					}
				}
				if ev.Usage != nil {
					if ev.Usage.InputTokens > 0 {
						inTok = ev.Usage.InputTokens
					}
					if ev.Usage.OutputTokens > 0 {
						outTok = ev.Usage.OutputTokens
					}
				}
			}
		}
		if w != nil {
			_, _ = io.WriteString(w, line+"\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
	return routerExecResult{Status: resp.StatusCode, InputTokens: inTok, OutputTokens: outTok, HeadersSent: w != nil}
}

func parseAnthropicUsageAndText(b []byte) (int64, int64, string) {
	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage *struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &parsed) != nil {
		return 0, 0, ""
	}
	var inTok, outTok int64
	if parsed.Usage != nil {
		inTok = parsed.Usage.InputTokens
		outTok = parsed.Usage.OutputTokens
	}
	var sb strings.Builder
	for _, c := range parsed.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}
	return inTok, outTok, sb.String()
}

// ---------- 3. OpenAI Chat <-> Anthropic Translation ----------

func contentToString(c any) string {
	switch v := c.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func openAIChatToAnthropicReq(oa map[string]any, model string, stream bool) map[string]any {
	req := map[string]any{
		"model":      model,
		"max_tokens": 4096,
		"stream":     stream,
	}
	if mt, ok := oa["max_tokens"]; ok && mt != nil {
		req["max_tokens"] = mt
	} else if mt, ok := oa["max_completion_tokens"]; ok && mt != nil {
		req["max_tokens"] = mt
	}
	if temp, ok := oa["temperature"]; ok && temp != nil {
		req["temperature"] = temp
	}
	if topP, ok := oa["top_p"]; ok && topP != nil {
		req["top_p"] = topP
	}

	var sysParts []string
	var antMsgs []map[string]any

	if rawMsgs, ok := oa["messages"].([]any); ok {
		for _, item := range rawMsgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			if role == "system" || role == "developer" {
				if s := contentToString(m["content"]); s != "" {
					sysParts = append(sysParts, s)
				}
				continue
			}
			if role == "tool" {
				tid, _ := m["tool_call_id"].(string)
				antMsgs = append(antMsgs, map[string]any{
					"role": "user",
					"content": []map[string]any{{
						"type":        "tool_result",
						"tool_use_id": tid,
						"content":     contentToString(m["content"]),
					}},
				})
				continue
			}
			if role != "user" && role != "assistant" {
				role = "user"
			}
			var blocks []map[string]any
			if txt := contentToString(m["content"]); txt != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": txt})
			}
			if tcs, ok := m["tool_calls"].([]any); ok {
				for _, tci := range tcs {
					tc, ok := tci.(map[string]any)
					if !ok {
						continue
					}
					fn, _ := tc["function"].(map[string]any)
					name, _ := fn["name"].(string)
					argStr, _ := fn["arguments"].(string)
					var argObj any = map[string]any{}
					if argStr != "" {
						_ = json.Unmarshal([]byte(argStr), &argObj)
					}
					blocks = append(blocks, map[string]any{
						"type":  "tool_use",
						"id":    tc["id"],
						"name":  name,
						"input": argObj,
					})
				}
			}
			if len(blocks) == 0 {
				blocks = append(blocks, map[string]any{"type": "text", "text": ""})
			}
			antMsgs = append(antMsgs, map[string]any{
				"role":    role,
				"content": blocks,
			})
		}
	}
	if len(sysParts) > 0 {
		req["system"] = strings.Join(sysParts, "\n\n")
	}
	req["messages"] = antMsgs

	if rawTools, ok := oa["tools"].([]any); ok && len(rawTools) > 0 {
		var antTools []map[string]any
		for _, ti := range rawTools {
			tm, ok := ti.(map[string]any)
			if !ok {
				continue
			}
			fn, _ := tm["function"].(map[string]any)
			if fn == nil {
				continue
			}
			schema := fn["parameters"]
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			antTools = append(antTools, map[string]any{
				"name":         fn["name"],
				"description":  fn["description"],
				"input_schema": schema,
			})
		}
		if len(antTools) > 0 {
			req["tools"] = antTools
		}
	}
	return req
}

func execOpenAIChatViaAnthropic(ctx context.Context, w http.ResponseWriter, oaPayload map[string]any, model string, acct AIRouterAccount, stream bool) routerExecResult {
	antReq := openAIChatToAnthropicReq(oaPayload, model, stream)
	urlStr := effectiveAccountBaseURL(acct) + "/v1/messages"
	resp, res := doUpstreamJSON(ctx, urlStr, claudeHeaders(acct), antReq)
	if resp == nil {
		return res
	}
	defer resp.Body.Close()

	if !stream {
		rb, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
		if err != nil {
			return routerExecResult{Status: 502, ErrMsg: err.Error()}
		}
		var ant struct {
			ID         string `json:"id"`
			Model      string `json:"model"`
			StopReason string `json:"stop_reason"`
			Content    []struct {
				Type  string         `json:"type"`
				Text  string         `json:"text"`
				ID    string         `json:"id"`
				Name  string         `json:"name"`
				Input map[string]any `json:"input"`
			} `json:"content"`
			Usage struct {
				InputTokens  int64 `json:"input_tokens"`
				OutputTokens int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(rb, &ant); err != nil {
			return routerExecResult{Status: 502, ErrMsg: "failed to decode anthropic response"}
		}
		var sb strings.Builder
		var toolCalls []map[string]any
		for _, c := range ant.Content {
			switch c.Type {
			case "text":
				sb.WriteString(c.Text)
			case "tool_use":
				argB, _ := json.Marshal(c.Input)
				toolCalls = append(toolCalls, map[string]any{
					"id":   c.ID,
					"type": "function",
					"function": map[string]any{
						"name":      c.Name,
						"arguments": string(argB),
					},
				})
			}
		}
		finish := "stop"
		if ant.StopReason == "max_tokens" {
			finish = "length"
		} else if ant.StopReason == "tool_use" || len(toolCalls) > 0 {
			finish = "tool_calls"
		}
		msgObj := map[string]any{
			"role":    "assistant",
			"content": sb.String(),
		}
		if len(toolCalls) > 0 {
			msgObj["tool_calls"] = toolCalls
		}
		out := map[string]any{
			"id":      "chatcmpl-" + ant.ID,
			"object":  "chat.completion",
			"created": time.Now().Unix(),
			"model":   model,
			"choices": []map[string]any{{
				"index":         0,
				"message":       msgObj,
				"finish_reason": finish,
			}},
			"usage": map[string]any{
				"prompt_tokens":     ant.Usage.InputTokens,
				"completion_tokens": ant.Usage.OutputTokens,
				"total_tokens":      ant.Usage.InputTokens + ant.Usage.OutputTokens,
			},
		}
		if w != nil {
			setRouterCORS(w)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-TNS-Router-Account", acct.Label)
			w.Header().Set("X-TNS-Router-Provider", acct.Provider)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(out)
		}
		return routerExecResult{
			Status:       http.StatusOK,
			InputTokens:  ant.Usage.InputTokens,
			OutputTokens: ant.Usage.OutputTokens,
			ReplyText:    sb.String(),
			HeadersSent:  w != nil,
		}
	}

	// Translate Anthropic SSE stream -> OpenAI chat.completion.chunk SSE stream
	if w != nil {
		setRouterCORS(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-TNS-Router-Account", acct.Label)
		w.Header().Set("X-TNS-Router-Provider", acct.Provider)
		w.WriteHeader(http.StatusOK)
	}
	flusher, _ := w.(http.Flusher)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	chatID := "chatcmpl-" + genRouterID("cl")
	created := time.Now().Unix()
	var inTok, outTok int64
	toolIdx := -1
	sendChunk := func(delta map[string]any, finish any, usage map[string]any) {
		if w == nil {
			return
		}
		chunk := map[string]any{
			"id":      chatID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []map[string]any{{
				"index":         0,
				"delta":         delta,
				"finish_reason": finish,
			}},
		}
		if usage != nil {
			chunk["usage"] = usage
		}
		b, _ := json.Marshal(chunk)
		_, _ = io.WriteString(w, "data: "+string(b)+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}

	sendChunk(map[string]any{"role": "assistant"}, nil, nil)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		d := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		var ev map[string]any
		if json.Unmarshal([]byte(d), &ev) != nil {
			continue
		}
		evType, _ := ev["type"].(string)
		switch evType {
		case "message_start":
			if msg, ok := ev["message"].(map[string]any); ok {
				if id, ok := msg["id"].(string); ok && id != "" {
					chatID = "chatcmpl-" + id
				}
				if u, ok := msg["usage"].(map[string]any); ok {
					if v, ok := u["input_tokens"].(float64); ok {
						inTok = int64(v)
					}
				}
			}
		case "content_block_start":
			if cb, ok := ev["content_block"].(map[string]any); ok && cb["type"] == "tool_use" {
				toolIdx++
				sendChunk(map[string]any{
					"tool_calls": []map[string]any{{
						"index": toolIdx,
						"id":    cb["id"],
						"type":  "function",
						"function": map[string]any{
							"name":      cb["name"],
							"arguments": "",
						},
					}},
				}, nil, nil)
			}
		case "content_block_delta":
			if delta, ok := ev["delta"].(map[string]any); ok {
				switch delta["type"] {
				case "text_delta":
					if t, ok := delta["text"].(string); ok && t != "" {
						sendChunk(map[string]any{"content": t}, nil, nil)
					}
				case "input_json_delta":
					if pj, ok := delta["partial_json"].(string); ok && pj != "" && toolIdx >= 0 {
						sendChunk(map[string]any{
							"tool_calls": []map[string]any{{
								"index":    toolIdx,
								"function": map[string]any{"arguments": pj},
							}},
						}, nil, nil)
					}
				}
			}
		case "message_delta":
			if u, ok := ev["usage"].(map[string]any); ok {
				if v, ok := u["output_tokens"].(float64); ok {
					outTok = int64(v)
				}
			}
			finish := "stop"
			if delta, ok := ev["delta"].(map[string]any); ok {
				if sr, _ := delta["stop_reason"].(string); sr == "max_tokens" {
					finish = "length"
				} else if sr == "tool_use" {
					finish = "tool_calls"
				}
			}
			sendChunk(map[string]any{}, finish, map[string]any{
				"prompt_tokens":     inTok,
				"completion_tokens": outTok,
				"total_tokens":      inTok + outTok,
			})
		}
	}
	if w != nil {
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
	return routerExecResult{Status: http.StatusOK, InputTokens: inTok, OutputTokens: outTok, HeadersSent: w != nil}
}

// ---------- 4. Anthropic Messages -> OpenAI Chat Translation ----------

func anthropicToOpenAIChatReq(ant map[string]any, model string) map[string]any {
	oa := map[string]any{
		"model": model,
	}
	if mt, ok := ant["max_tokens"]; ok && mt != nil {
		oa["max_tokens"] = mt
	}
	if temp, ok := ant["temperature"]; ok && temp != nil {
		oa["temperature"] = temp
	}
	if topP, ok := ant["top_p"]; ok && topP != nil {
		oa["top_p"] = topP
	}
	if st, ok := ant["stream"]; ok {
		oa["stream"] = st
	}

	var msgs []map[string]any
	if sys := contentToString(ant["system"]); sys != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": sys})
	}
	if rawMsgs, ok := ant["messages"].([]any); ok {
		for _, item := range rawMsgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			switch content := m["content"].(type) {
			case string:
				msgs = append(msgs, map[string]any{"role": role, "content": content})
			case []any:
				var textParts []string
				var toolCalls []map[string]any
				for _, bi := range content {
					b, ok := bi.(map[string]any)
					if !ok {
						continue
					}
					switch b["type"] {
					case "text":
						if t, ok := b["text"].(string); ok {
							textParts = append(textParts, t)
						}
					case "tool_use":
						argB, _ := json.Marshal(b["input"])
						toolCalls = append(toolCalls, map[string]any{
							"id":   b["id"],
							"type": "function",
							"function": map[string]any{
								"name":      b["name"],
								"arguments": string(argB),
							},
						})
					case "tool_result":
						msgs = append(msgs, map[string]any{
							"role":         "tool",
							"tool_call_id": b["tool_use_id"],
							"content":      contentToString(b["content"]),
						})
					}
				}
				if len(textParts) > 0 || len(toolCalls) > 0 {
					nm := map[string]any{"role": role, "content": strings.Join(textParts, "\n")}
					if len(toolCalls) > 0 {
						nm["tool_calls"] = toolCalls
					}
					msgs = append(msgs, nm)
				}
			}
		}
	}
	oa["messages"] = msgs

	if rawTools, ok := ant["tools"].([]any); ok && len(rawTools) > 0 {
		var oaTools []map[string]any
		for _, ti := range rawTools {
			t, ok := ti.(map[string]any)
			if !ok {
				continue
			}
			oaTools = append(oaTools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t["name"],
					"description": t["description"],
					"parameters":  t["input_schema"],
				},
			})
		}
		if len(oaTools) > 0 {
			oa["tools"] = oaTools
		}
	}
	return oa
}

func execAnthropicViaOpenAI(ctx context.Context, w http.ResponseWriter, antPayload map[string]any, model string, acct AIRouterAccount, stream bool) routerExecResult {
	oaReq := anthropicToOpenAIChatReq(antPayload, model)
	oaReq["stream"] = stream
	if stream {
		oaReq["stream_options"] = map[string]any{"include_usage": true}
	}
	urlStr := effectiveAccountBaseURL(acct) + "/chat/completions"
	headers := map[string]string{
		"Authorization": "Bearer " + accountSecret(acct),
	}
	resp, res := doUpstreamJSON(ctx, urlStr, headers, oaReq)
	if resp == nil {
		return res
	}
	defer resp.Body.Close()

	if !stream {
		rb, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
		if err != nil {
			return routerExecResult{Status: 502, ErrMsg: err.Error()}
		}
		var oa struct {
			ID      string `json:"id"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Message      struct {
					Content   any `json:"content"`
					ToolCalls []struct {
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
			Usage struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(rb, &oa); err != nil {
			return routerExecResult{Status: 502, ErrMsg: "failed to decode OpenAI response"}
		}
		var content []map[string]any
		stopReason := "end_turn"
		var replyTxt string
		if len(oa.Choices) > 0 {
			ch := oa.Choices[0]
			if ch.FinishReason == "length" {
				stopReason = "max_tokens"
			} else if ch.FinishReason == "tool_calls" {
				stopReason = "tool_use"
			}
			if txt := contentToString(ch.Message.Content); txt != "" {
				replyTxt = txt
				content = append(content, map[string]any{"type": "text", "text": txt})
			}
			for _, tc := range ch.Message.ToolCalls {
				var inp any = map[string]any{}
				if tc.Function.Arguments != "" {
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &inp)
				}
				content = append(content, map[string]any{
					"type":  "tool_use",
					"id":    tc.ID,
					"name":  tc.Function.Name,
					"input": inp,
				})
			}
		}
		if len(content) == 0 {
			content = append(content, map[string]any{"type": "text", "text": ""})
		}
		out := map[string]any{
			"id":            "msg_" + genRouterID("oa"),
			"type":          "message",
			"role":          "assistant",
			"model":         model,
			"content":       content,
			"stop_reason":   stopReason,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":  oa.Usage.PromptTokens,
				"output_tokens": oa.Usage.CompletionTokens,
			},
		}
		if w != nil {
			setRouterCORS(w)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-TNS-Router-Account", acct.Label)
			w.Header().Set("X-TNS-Router-Provider", acct.Provider)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(out)
		}
		return routerExecResult{
			Status:       http.StatusOK,
			InputTokens:  oa.Usage.PromptTokens,
			OutputTokens: oa.Usage.CompletionTokens,
			ReplyText:    replyTxt,
			HeadersSent:  w != nil,
		}
	}

	// Stream OpenAI SSE -> Anthropic SSE
	if w != nil {
		setRouterCORS(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-TNS-Router-Account", acct.Label)
		w.Header().Set("X-TNS-Router-Provider", acct.Provider)
		w.WriteHeader(http.StatusOK)
	}
	flusher, _ := w.(http.Flusher)
	writeAntEv := func(evName string, obj any) {
		if w == nil {
			return
		}
		b, _ := json.Marshal(obj)
		_, _ = io.WriteString(w, "event: "+evName+"\ndata: "+string(b)+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
	msgID := "msg_" + genRouterID("oa")
	writeAntEv("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": msgID, "type": "message", "role": "assistant", "model": model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": 0, "output_tokens": 0},
		},
	})
	textOpened := false
	var inTok, outTok int64
	stopReason := "end_turn"
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		d := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		if d == "" || d == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(d), &chunk) != nil {
			continue
		}
		if chunk.Usage != nil {
			if chunk.Usage.PromptTokens > 0 {
				inTok = chunk.Usage.PromptTokens
			}
			if chunk.Usage.CompletionTokens > 0 {
				outTok = chunk.Usage.CompletionTokens
			}
		}
		if len(chunk.Choices) > 0 {
			ch := chunk.Choices[0]
			if ch.Delta.Content != "" {
				if !textOpened {
					textOpened = true
					writeAntEv("content_block_start", map[string]any{
						"type": "content_block_start", "index": 0,
						"content_block": map[string]any{"type": "text", "text": ""},
					})
				}
				writeAntEv("content_block_delta", map[string]any{
					"type": "content_block_delta", "index": 0,
					"delta": map[string]any{"type": "text_delta", "text": ch.Delta.Content},
				})
			}
			if ch.FinishReason == "length" {
				stopReason = "max_tokens"
			} else if ch.FinishReason == "tool_calls" {
				stopReason = "tool_use"
			}
		}
	}
	if textOpened {
		writeAntEv("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
	}
	writeAntEv("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": outTok},
	})
	writeAntEv("message_stop", map[string]any{"type": "message_stop"})
	return routerExecResult{Status: http.StatusOK, InputTokens: inTok, OutputTokens: outTok, HeadersSent: w != nil}
}

// ---------- 5. Codex OAuth & OpenAI /v1/responses ----------

func execOpenAIResponsesDirect(ctx context.Context, w http.ResponseWriter, payload map[string]any, model string, acct AIRouterAccount, stream bool) routerExecResult {
	reqBody := cloneMap(payload)
	reqBody["model"] = model
	var urlStr string
	var headers map[string]string
	if upstreamKindForAccount(acct) == "codex-oauth" {
		urlStr = effectiveAccountBaseURL(acct) + "/responses"
		headers = codexHeaders(acct)
		reqBody["store"] = false
	} else {
		urlStr = effectiveAccountBaseURL(acct) + "/responses"
		headers = map[string]string{"Authorization": "Bearer " + accountSecret(acct)}
	}
	resp, res := doUpstreamJSON(ctx, urlStr, headers, reqBody)
	if resp == nil {
		return res
	}
	defer resp.Body.Close()

	if !stream {
		rb, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
		if err != nil {
			return routerExecResult{Status: 502, ErrMsg: err.Error()}
		}
		inTok, outTok, txt := parseResponsesUsageAndText(rb)
		if w != nil {
			setRouterCORS(w)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-TNS-Router-Account", acct.Label)
			w.Header().Set("X-TNS-Router-Provider", acct.Provider)
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(rb)
		}
		return routerExecResult{Status: resp.StatusCode, InputTokens: inTok, OutputTokens: outTok, ReplyText: txt, HeadersSent: w != nil}
	}

	if w != nil {
		setRouterCORS(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-TNS-Router-Account", acct.Label)
		w.Header().Set("X-TNS-Router-Provider", acct.Provider)
		w.WriteHeader(resp.StatusCode)
	}
	flusher, _ := w.(http.Flusher)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var inTok, outTok int64
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") {
			d := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			var ev struct {
				Response *struct {
					Usage *struct {
						InputTokens  int64 `json:"input_tokens"`
						OutputTokens int64 `json:"output_tokens"`
					} `json:"usage"`
				} `json:"response"`
			}
			if json.Unmarshal([]byte(d), &ev) == nil && ev.Response != nil && ev.Response.Usage != nil {
				inTok = ev.Response.Usage.InputTokens
				outTok = ev.Response.Usage.OutputTokens
			}
		}
		if w != nil {
			_, _ = io.WriteString(w, line+"\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
	return routerExecResult{Status: resp.StatusCode, InputTokens: inTok, OutputTokens: outTok, HeadersSent: w != nil}
}

func parseResponsesUsageAndText(b []byte) (int64, int64, string) {
	var parsed struct {
		OutputText string `json:"output_text"`
		Output     []struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage *struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &parsed) != nil {
		return 0, 0, ""
	}
	var inTok, outTok int64
	if parsed.Usage != nil {
		inTok = parsed.Usage.InputTokens
		outTok = parsed.Usage.OutputTokens
	}
	txt := parsed.OutputText
	if txt == "" {
		var sb strings.Builder
		for _, o := range parsed.Output {
			for _, c := range o.Content {
				if c.Text != "" {
					sb.WriteString(c.Text)
				}
			}
		}
		txt = sb.String()
	}
	return inTok, outTok, txt
}

func execOpenAIChatViaCodex(ctx context.Context, w http.ResponseWriter, oaPayload map[string]any, model string, acct AIRouterAccount, stream bool) routerExecResult {
	var instructions []string
	var input []map[string]any
	if rawMsgs, ok := oaPayload["messages"].([]any); ok {
		for _, item := range rawMsgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			txt := contentToString(m["content"])
			if role == "system" || role == "developer" {
				if txt != "" {
					instructions = append(instructions, txt)
				}
				continue
			}
			if role != "user" && role != "assistant" {
				role = "user"
			}
			input = append(input, map[string]any{
				"role":    role,
				"content": txt,
			})
		}
	}
	codexReq := map[string]any{
		"model":        model,
		"instructions": strings.Join(instructions, "\n\n"),
		"input":        input,
		"store":        false,
		"stream":       true,
	}
	urlStr := effectiveAccountBaseURL(acct) + "/responses"
	resp, res := doUpstreamJSON(ctx, urlStr, codexHeaders(acct), codexReq)
	if resp == nil {
		return res
	}
	defer resp.Body.Close()

	chatID := "chatcmpl-" + genRouterID("cx")
	created := time.Now().Unix()
	var flusher http.Flusher
	if stream && w != nil {
		setRouterCORS(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-TNS-Router-Account", acct.Label)
		w.Header().Set("X-TNS-Router-Provider", acct.Provider)
		w.WriteHeader(http.StatusOK)
		flusher, _ = w.(http.Flusher)
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var sb strings.Builder
	var inTok, outTok int64
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		d := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		if d == "" || d == "[DONE]" {
			continue
		}
		var ev struct {
			Type     string `json:"type"`
			Delta    string `json:"delta"`
			Response *struct {
				Usage *struct {
					InputTokens  int64 `json:"input_tokens"`
					OutputTokens int64 `json:"output_tokens"`
				} `json:"usage"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(d), &ev) != nil {
			continue
		}
		if ev.Type == "response.output_text.delta" && ev.Delta != "" {
			sb.WriteString(ev.Delta)
			if stream && w != nil {
				chunk, _ := json.Marshal(map[string]any{
					"id": chatID, "object": "chat.completion.chunk", "created": created, "model": model,
					"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": ev.Delta}, "finish_reason": nil}},
				})
				_, _ = io.WriteString(w, "data: "+string(chunk)+"\n\n")
				if flusher != nil {
					flusher.Flush()
				}
			}
		} else if ev.Type == "response.completed" && ev.Response != nil && ev.Response.Usage != nil {
			inTok = ev.Response.Usage.InputTokens
			outTok = ev.Response.Usage.OutputTokens
		}
	}

	if stream {
		if w != nil {
			fin, _ := json.Marshal(map[string]any{
				"id": chatID, "object": "chat.completion.chunk", "created": created, "model": model,
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": inTok, "completion_tokens": outTok, "total_tokens": inTok + outTok},
			})
			_, _ = io.WriteString(w, "data: "+string(fin)+"\n\ndata: [DONE]\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
		return routerExecResult{Status: http.StatusOK, InputTokens: inTok, OutputTokens: outTok, ReplyText: sb.String(), HeadersSent: w != nil}
	}

	if w != nil {
		setRouterCORS(w)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-TNS-Router-Account", acct.Label)
		w.Header().Set("X-TNS-Router-Provider", acct.Provider)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": chatID, "object": "chat.completion", "created": created, "model": model,
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": sb.String()},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":     inTok,
				"completion_tokens": outTok,
				"total_tokens":      inTok + outTok,
			},
		})
	}
	return routerExecResult{Status: http.StatusOK, InputTokens: inTok, OutputTokens: outTok, ReplyText: sb.String(), HeadersSent: w != nil}
}

// ---------- 6. Google Native (OAuth) ----------

func execOpenAIChatViaGoogleNative(ctx context.Context, w http.ResponseWriter, oaPayload map[string]any, model string, acct AIRouterAccount, stream bool) routerExecResult {
	var sysParts []string
	var contents []map[string]any
	if rawMsgs, ok := oaPayload["messages"].([]any); ok {
		for _, item := range rawMsgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			txt := contentToString(m["content"])
			if role == "system" || role == "developer" {
				if txt != "" {
					sysParts = append(sysParts, txt)
				}
				continue
			}
			gRole := "user"
			if role == "assistant" {
				gRole = "model"
			}
			contents = append(contents, map[string]any{
				"role":  gRole,
				"parts": []map[string]any{{"text": txt}},
			})
		}
	}
	gReq := map[string]any{"contents": contents}
	if len(sysParts) > 0 {
		gReq["systemInstruction"] = map[string]any{
			"parts": []map[string]any{{"text": strings.Join(sysParts, "\n\n")}},
		}
	}
	genCfg := map[string]any{}
	if temp, ok := oaPayload["temperature"]; ok && temp != nil {
		genCfg["temperature"] = temp
	}
	if mt, ok := oaPayload["max_tokens"]; ok && mt != nil {
		genCfg["maxOutputTokens"] = mt
	}
	if len(genCfg) > 0 {
		gReq["generationConfig"] = genCfg
	}

	action := "generateContent"
	if stream {
		action = "streamGenerateContent?alt=sse"
	}
	urlStr := fmt.Sprintf("%s/models/%s:%s", effectiveAccountBaseURL(acct), model, action)
	headers := map[string]string{
		"Authorization": "Bearer " + accountSecret(acct),
	}
	if acct.AccountID != "" {
		headers["x-goog-user-project"] = acct.AccountID
	}
	resp, res := doUpstreamJSON(ctx, urlStr, headers, gReq)
	if resp == nil {
		return res
	}
	defer resp.Body.Close()

	chatID := "chatcmpl-" + genRouterID("gm")
	created := time.Now().Unix()

	if !stream {
		rb, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
		if err != nil {
			return routerExecResult{Status: 502, ErrMsg: err.Error()}
		}
		txt, inTok, outTok := parseGeminiNativeResp(rb)
		if w != nil {
			setRouterCORS(w)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-TNS-Router-Account", acct.Label)
			w.Header().Set("X-TNS-Router-Provider", acct.Provider)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": chatID, "object": "chat.completion", "created": created, "model": model,
				"choices": []map[string]any{{
					"index":         0,
					"message":       map[string]any{"role": "assistant", "content": txt},
					"finish_reason": "stop",
				}},
				"usage": map[string]any{
					"prompt_tokens":     inTok,
					"completion_tokens": outTok,
					"total_tokens":      inTok + outTok,
				},
			})
		}
		return routerExecResult{Status: http.StatusOK, InputTokens: inTok, OutputTokens: outTok, ReplyText: txt, HeadersSent: w != nil}
	}

	if w != nil {
		setRouterCORS(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-TNS-Router-Account", acct.Label)
		w.Header().Set("X-TNS-Router-Provider", acct.Provider)
		w.WriteHeader(http.StatusOK)
	}
	flusher, _ := w.(http.Flusher)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var inTok, outTok int64
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		d := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		txt, it, ot := parseGeminiNativeResp([]byte(d))
		if it > 0 {
			inTok = it
		}
		if ot > 0 {
			outTok = ot
		}
		if txt != "" && w != nil {
			chunk, _ := json.Marshal(map[string]any{
				"id": chatID, "object": "chat.completion.chunk", "created": created, "model": model,
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": txt}, "finish_reason": nil}},
			})
			_, _ = io.WriteString(w, "data: "+string(chunk)+"\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
	if w != nil {
		fin, _ := json.Marshal(map[string]any{
			"id": chatID, "object": "chat.completion.chunk", "created": created, "model": model,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": inTok, "completion_tokens": outTok, "total_tokens": inTok + outTok},
		})
		_, _ = io.WriteString(w, "data: "+string(fin)+"\n\ndata: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
	return routerExecResult{Status: http.StatusOK, InputTokens: inTok, OutputTokens: outTok, HeadersSent: w != nil}
}

func parseGeminiNativeResp(b []byte) (string, int64, int64) {
	var g struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata *struct {
			PromptTokenCount     int64 `json:"promptTokenCount"`
			CandidatesTokenCount int64 `json:"candidatesTokenCount"`
		} `json:"usageMetadata"`
	}
	if json.Unmarshal(b, &g) != nil {
		return "", 0, 0
	}
	var sb strings.Builder
	for _, c := range g.Candidates {
		for _, p := range c.Content.Parts {
			sb.WriteString(p.Text)
		}
	}
	var it, ot int64
	if g.UsageMetadata != nil {
		it = g.UsageMetadata.PromptTokenCount
		ot = g.UsageMetadata.CandidatesTokenCount
	}
	return sb.String(), it, ot
}

// ---------- Cross-protocol helpers ----------

func execTranslatedViaOpenAIIntermediate(ctx context.Context, w http.ResponseWriter, clientProto string, oaPayload map[string]any, model string, acct AIRouterAccount, stream bool) routerExecResult {
	// Execute non-streamed to upstream (codex-oauth or google-native), then emit in clientProto format
	var res routerExecResult
	if upstreamKindForAccount(acct) == "codex-oauth" {
		res = execOpenAIChatViaCodex(ctx, nil, oaPayload, model, acct, false)
	} else {
		res = execOpenAIChatViaGoogleNative(ctx, nil, oaPayload, model, acct, false)
	}
	if res.Status >= 400 || res.ErrMsg != "" {
		return res
	}
	if clientProto == "anthropic-messages" && w != nil {
		setRouterCORS(w)
		w.Header().Set("X-TNS-Router-Account", acct.Label)
		w.Header().Set("X-TNS-Router-Provider", acct.Provider)
		if !stream {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_" + genRouterID("tr"), "type": "message", "role": "assistant", "model": model,
				"content":     []map[string]any{{"type": "text", "text": res.ReplyText}},
				"stop_reason": "end_turn", "stop_sequence": nil,
				"usage": map[string]any{"input_tokens": res.InputTokens, "output_tokens": res.OutputTokens},
			})
		} else {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			writeEv := func(ev string, obj any) {
				b, _ := json.Marshal(obj)
				_, _ = io.WriteString(w, "event: "+ev+"\ndata: "+string(b)+"\n\n")
			}
			writeEv("message_start", map[string]any{
				"type": "message_start",
				"message": map[string]any{
					"id": "msg_" + genRouterID("tr"), "type": "message", "role": "assistant", "model": model,
					"content": []any{}, "usage": map[string]any{"input_tokens": res.InputTokens, "output_tokens": 0},
				},
			})
			writeEv("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
			writeEv("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": res.ReplyText}})
			writeEv("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
			writeEv("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn"}, "usage": map[string]any{"output_tokens": res.OutputTokens}})
			writeEv("message_stop", map[string]any{"type": "message_stop"})
		}
		res.HeadersSent = true
	}
	return res
}

func responsesToOpenAIChatReq(respReq map[string]any, model string) map[string]any {
	var msgs []map[string]any
	if inst, ok := respReq["instructions"].(string); ok && inst != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": inst})
	}
	switch inp := respReq["input"].(type) {
	case string:
		msgs = append(msgs, map[string]any{"role": "user", "content": inp})
	case []any:
		for _, item := range inp {
			if m, ok := item.(map[string]any); ok {
				role, _ := m["role"].(string)
				if role == "" {
					role = "user"
				}
				msgs = append(msgs, map[string]any{"role": role, "content": contentToString(m["content"])})
			}
		}
	}
	out := map[string]any{"model": model, "messages": msgs}
	if mt, ok := respReq["max_output_tokens"]; ok && mt != nil {
		out["max_tokens"] = mt
	}
	return out
}

func execResponsesViaChat(ctx context.Context, w http.ResponseWriter, oaPayload map[string]any, model string, acct AIRouterAccount, stream bool) routerExecResult {
	var res routerExecResult
	switch upstreamKindForAccount(acct) {
	case "anthropic":
		res = execOpenAIChatViaAnthropic(ctx, nil, oaPayload, model, acct, false)
	case "google-native":
		res = execOpenAIChatViaGoogleNative(ctx, nil, oaPayload, model, acct, false)
	default:
		res = execOpenAIChatDirect(ctx, nil, oaPayload, model, acct, false)
	}
	if res.Status >= 400 || res.ErrMsg != "" {
		return res
	}
	if w != nil {
		setRouterCORS(w)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-TNS-Router-Account", acct.Label)
		w.Header().Set("X-TNS-Router-Provider", acct.Provider)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "resp_" + genRouterID("r"),
			"object":      "response",
			"status":      "completed",
			"model":       model,
			"output_text": res.ReplyText,
			"output": []map[string]any{{
				"type":    "message",
				"role":    "assistant",
				"content": []map[string]any{{"type": "output_text", "text": res.ReplyText}},
			}},
			"usage": map[string]any{
				"input_tokens":  res.InputTokens,
				"output_tokens": res.OutputTokens,
				"total_tokens":  res.InputTokens + res.OutputTokens,
			},
		})
		res.HeadersSent = true
	}
	return res
}

// ---------- Admin Test Account & Playground ----------

func handleAIRouterAccountTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID    string `json:"id"`
		Model string `json:"model"`
	}
	if err := readJSON(r, &req); err != nil || req.ID == "" {
		httpErr(w, 400, "account id is required")
		return
	}
	aiRouterMu.RLock()
	var acct *AIRouterAccount
	for i := range aiRouterCfg.Accounts {
		if aiRouterCfg.Accounts[i].ID == req.ID {
			cp := aiRouterCfg.Accounts[i]
			acct = &cp
			break
		}
	}
	aiRouterMu.RUnlock()
	if acct == nil {
		httpErr(w, 404, "account not found")
		return
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = acct.DefaultModel
	}
	if model == "" {
		if sp, ok := providerSpecByID(acct.Provider); ok {
			model = sp.DefaultModel
		}
	}
	if model == "" {
		model = "gpt-4o-mini"
	}

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	start := time.Now()
	testPayload := map[string]any{
		"model":      model,
		"max_tokens": 32,
		"messages": []any{
			map[string]any{"role": "user", "content": "Reply with exactly: OK"},
		},
	}
	res := executeUpstreamAttempt(ctx, nil, "openai-chat", testPayload, model, *acct, false)
	if res.Status == http.StatusUnauthorized && acct.AuthMode == "oauth" && strings.TrimSpace(acct.RefreshToken) != "" {
		if newTok, err := refreshAccountOAuthToken(ctx, acct.ID); err == nil && newTok != "" {
			acct.AccessToken = newTok
			res = executeUpstreamAttempt(ctx, nil, "openai-chat", testPayload, model, *acct, false)
		}
	}
	ok := res.Status >= 200 && res.Status < 300 && res.ErrMsg == ""
	cost := estimateRouterCostUSD(acct.Provider, model, res.InputTokens, res.OutputTokens)
	recordAccountAttempt(acct.ID, "", ok, res.Status, res.ErrMsg, res.RetryAfter, res.InputTokens, res.OutputTokens, cost)

	writeJSON(w, map[string]any{
		"ok":           ok,
		"status":       res.Status,
		"model":        model,
		"latencyMs":    time.Since(start).Milliseconds(),
		"reply":        strings.TrimSpace(res.ReplyText),
		"inputTokens":  res.InputTokens,
		"outputTokens": res.OutputTokens,
		"error":        res.ErrMsg,
	})
}

func handleAIRouterTestChat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model  string `json:"model"`
		System string `json:"system"`
		Prompt string `json:"prompt"`
	}
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		prompt = "Say hello in one short sentence and state your model name."
	}
	targets := resolveRouterTargets(req.Model, nil)
	if len(targets) == 0 {
		httpErr(w, 400, "no model target resolved")
		return
	}
	var msgs []any
	if strings.TrimSpace(req.System) != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": strings.TrimSpace(req.System)})
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": prompt})

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	start := time.Now()
	attempts := 0
	var lastErr string

	for _, t := range targets {
		h, c := selectCandidateAccounts(t.Provider, t.Model, nil)
		for _, acct := range append(h, c...) {
			attempts++
			payload := map[string]any{
				"model":      t.Model,
				"max_tokens": 512,
				"messages":   msgs,
			}
			res := executeUpstreamAttempt(ctx, nil, "openai-chat", payload, t.Model, acct, false)
			if res.Status == http.StatusUnauthorized && acct.AuthMode == "oauth" && strings.TrimSpace(acct.RefreshToken) != "" {
				if newTok, err := refreshAccountOAuthToken(ctx, acct.ID); err == nil && newTok != "" {
					acct.AccessToken = newTok
					res = executeUpstreamAttempt(ctx, nil, "openai-chat", payload, t.Model, acct, false)
				}
			}
			ok := res.Status >= 200 && res.Status < 300 && res.ErrMsg == ""
			cost := estimateRouterCostUSD(acct.Provider, t.Model, res.InputTokens, res.OutputTokens)
			recordAccountAttempt(acct.ID, "", ok, res.Status, res.ErrMsg, res.RetryAfter, res.InputTokens, res.OutputTokens, cost)
			if ok {
				appendRouterLog(AIRouterLogEntry{
					KeyName:        "console-test",
					Protocol:       "openai-chat",
					RequestedModel: req.Model,
					ResolvedModel:  t.Model,
					Provider:       acct.Provider,
					AccountID:      acct.ID,
					AccountLabel:   acct.Label,
					Status:         res.Status,
					LatencyMs:      time.Since(start).Milliseconds(),
					InputTokens:    res.InputTokens,
					OutputTokens:   res.OutputTokens,
					CostUSD:        cost,
					Attempts:       attempts,
				})
				writeJSON(w, map[string]any{
					"ok":           true,
					"provider":     acct.Provider,
					"accountLabel": acct.Label,
					"model":        t.Model,
					"attempts":     attempts,
					"latencyMs":    time.Since(start).Milliseconds(),
					"inputTokens":  res.InputTokens,
					"outputTokens": res.OutputTokens,
					"costUsd":      cost,
					"reply":        res.ReplyText,
				})
				return
			}
			lastErr = fmt.Sprintf("[%s/%s] %s", acct.Provider, acct.Label, res.ErrMsg)
		}
	}
	if lastErr == "" {
		lastErr = "No enabled accounts matched the requested model/combo"
	}
	writeJSON(w, map[string]any{
		"ok":        false,
		"attempts":  attempts,
		"latencyMs": time.Since(start).Milliseconds(),
		"error":     lastErr,
	})
}
