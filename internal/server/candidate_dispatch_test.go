// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/apikeys"
	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/livecfg"
	"github.com/yreidev/workbuddy2api-panel/internal/providers"
	"github.com/yreidev/workbuddy2api-panel/internal/reqlog"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

type candidateTestUpstream struct {
	mu       sync.Mutex
	calls    []string // "host:model"
	onChat   func(host, model string, raw []byte) (status int, ct, body string)
	cnModels []string
	glModels []string
}

func (u *candidateTestUpstream) client(t *testing.T) *upstream.Client {
	t.Helper()
	catalog := func(ids []string) string {
		ms := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			ms = append(ms, map[string]any{"id": id, "supportsImages": true, "supportsToolCall": true})
		}
		b, _ := json.Marshal(map[string]any{
			"code": 0,
			"data": map[string]any{
				"models": ms,
				"agents": []map[string]any{{"name": "cli", "models": ids}},
			},
		})
		return string(b)
	}
	return &upstream.Client{
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			status, ct, body := http.StatusOK, "application/json", ""
			switch {
			case strings.HasSuffix(r.URL.Path, "/chat/completions"):
				raw, _ := io.ReadAll(r.Body)
				var req struct {
					Model string `json:"model"`
				}
				_ = json.Unmarshal(raw, &req)
				u.mu.Lock()
				u.calls = append(u.calls, r.URL.Host+":"+req.Model)
				fn := u.onChat
				u.mu.Unlock()
				if fn != nil {
					status, ct, body = fn(r.URL.Host, req.Model, raw)
				} else {
					ct, body = "text/event-stream", sseOK
				}
			case strings.Contains(r.URL.Path, "search"):
				body = searchReply
			case r.Header.Get("Authorization") == "Bearer at-global":
				body = catalog(u.glModels)
			default:
				body = catalog(u.cnModels)
			}
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{ct}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		})},
		ChatBaseCN:        "https://cn.fake",
		BillingBaseCN:     "https://cn.fake",
		ChatBaseGlobal:    "https://global.fake",
		BillingBaseGlobal: "https://global.fake",
		GlobalEnabled:     true,
	}
}

func (u *candidateTestUpstream) takeCalls() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := append([]string(nil), u.calls...)
	u.calls = nil
	return out
}

// TestCandidateSameAccountFreeToPaidFailover 验证 Issue #24 典型场景：
// 同一国际版账号同时具备限量免费的 deepseek-v4.1-flash 与收费的 deepseek-v4.1-flash-sg；
// 免费模型触发 6004 模型级限额时，同一次请求内自动顺延至该账号的 -sg 模型成功返回，
// 且只产生 1 条请求日志、1 行终端表格日志与 1 次客户端密钥请求计数；冷却期内后续请求零撞错直走 -sg。
func TestCandidateSameAccountFreeToPaidFailover(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	freeLimited := false
	cu := &candidateTestUpstream{
		cnModels: []string{"glm-5.2"},
		glModels: []string{"deepseek-v4.1-flash", "deepseek-v4.1-flash-sg"},
		onChat: func(host, model string, _ []byte) (int, string, string) {
			if host == "global.fake" && model == "deepseek-v4.1-flash" && freeLimited {
				return 429, "application/json", `{"code":6004,"msg":"model quota exhausted, reset at 2099-01-01 00:00:00"}`
			}
			return 200, "text/event-stream", sseOK
		},
	}
	gl := &auth.Auth{UID: "gl11111111", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
	keys, err := apikeys.Open("")
	if err != nil {
		t.Fatal(err)
	}
	clientKey := createKey(t, keys, apikeys.Input{
		Name:           "国际测试密钥",
		Enabled:        true,
		AllowedTargets: []string{"workbuddy:global"},
		DailyLimit:     apikeys.Limits{Requests: 5},
	})
	logs := reqlog.New(reqlog.Config{})
	defer logs.Close()

	h := NewHandler(Config{
		Pool:          testPoolWith(gl),
		Upstream:      cu.client(t),
		GlobalEnabled: true,
		Keys:          keys,
		RequestLog:    logs,
		Live: livecfg.New(livecfg.Snapshot{
			APIKey: "sk-admin",
			ModelRoutes: []livecfg.ModelRoute{{
				Match:           "deepseek-v4.1-flash",
				Targets:         []string{"global:deepseek-v4.1-flash", "global:deepseek-v4.1-flash-sg"},
				OverrideCatalog: true,
			}},
		}),
	})

	reqBody := `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`

	// 1. 免费额度充足：直接命中第一顺位 global:deepseek-v4.1-flash。
	rec := post(h, "/v1/chat/completions", reqBody, "Authorization", "Bearer "+clientKey.Secret)
	if rec.Code != 200 {
		t.Fatalf("first request failed: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"global.fake:deepseek-v4.1-flash"}) {
		t.Fatalf("unexpected calls on healthy free model: %v", calls)
	}

	// 2. 免费模型刚好触发 6004 限额：同一请求内顺延至同一账号的 deepseek-v4.1-flash-sg，只打 1 行流水、扣 1 次配额。
	freeLimited = true
	var tableBuf bytes.Buffer
	prevOut, prevEnabled := chatLogOut, chatLogEnabled
	SetChatLogOutput(&tableBuf)
	chatLogEnabled = true
	defer func() {
		SetChatLogOutput(prevOut)
		chatLogEnabled = prevEnabled
	}()

	rec = post(h, "/v1/chat/completions", reqBody, "Authorization", "Bearer "+clientKey.Secret)
	if rec.Code != 200 {
		t.Fatalf("failover request failed: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"global.fake:deepseek-v4.1-flash", "global.fake:deepseek-v4.1-flash-sg"}) {
		t.Fatalf("expected free -> sg failover calls, got %v", calls)
	}
	lines := strings.Split(strings.TrimSpace(tableBuf.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "| 200 |") {
		t.Fatalf("expected exactly 1 chat table log line, got %d: %q", len(lines), tableBuf.String())
	}
	if acctStatus, _ := h.cfg.Pool.Status("gl11111111"); acctStatus.Cooling || len(acctStatus.RateLimitedModels) != 1 {
		t.Fatalf("expected only model-level cooldown on gl11111111, got %+v", acctStatus)
	}

	// 3. 冷却期内再来第 3 次请求：选前快筛直接跳过被 6004 锁住的免费模型，零撞错直达 -sg。
	rec = post(h, "/v1/chat/completions", reqBody, "Authorization", "Bearer "+clientKey.Secret)
	if rec.Code != 200 {
		t.Fatalf("third request failed: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"global.fake:deepseek-v4.1-flash-sg"}) {
		t.Fatalf("expected pre-flight skip directly to -sg, got %v", calls)
	}

	keySnap, ok := keys.Get(clientKey.ID, time.Now())
	if !ok || keySnap.Today.Requests != 3 {
		t.Fatalf("expected exactly 3 counted requests on client key, got %+v", keySnap.Today)
	}
	recent := logs.Snapshot().Recent
	if len(recent) != 3 ||
		recent[0].Attempts != 1 || recent[0].Model != "global:deepseek-v4.1-flash-sg" ||
		recent[1].Attempts != 2 || recent[1].Model != "global:deepseek-v4.1-flash-sg" ||
		recent[2].Attempts != 1 || recent[2].Model != "global:deepseek-v4.1-flash" {
		t.Fatalf("unexpected reqlog entries (newest first): %+v", recent)
	}
}

// TestCandidateCrossPlatformPrefixWildcardAndLiveness 验证跨平台候选池、trae:* 单 * 前缀剥离（保留大小写）、
// 满载自动溢出、显式渠道前缀规则、三协议入口（Chat / Messages / Responses）及单号测活隔离。
func TestCandidateCrossPlatformPrefixWildcardAndLiveness(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	var traeFail atomic.Bool
	var traeBlock chan struct{}
	var traeEntered chan struct{}
	var providerModels sync.Map

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/ide/v1/get_detail_param":
			fmt.Fprint(w, `{"config_info_list":[{"config_name":"Doubao-Seed-Code","display_config":{"display_name":"Doubao-Seed-Code"}},{"config_name":"deepseek-v4.1-flash","display_config":{"display_name":"deepseek-v4.1-flash"}}]}`)
		case "/api/remote/v1/models":
			fmt.Fprint(w, `{"code":0,"data":{"list":[{"function":"solo_work_remote","models":[{"name":"deepseek-v4.1-flash","config_source":1,"is_preset":true}]}]}}`)
		case "/api/agent/v5/generate":
			payload := unsealTraeV5TestRequest(t, r)
			if rc, ok := payload["run_context"].(map[string]any); ok {
				if ag, ok := rc["agent"].(map[string]any); ok {
					if cfgName, _ := ag["config_name"].(string); cfgName != "" {
						providerModels.Store("last", cfgName)
					}
				}
			}
			if ch := traeBlock; ch != nil {
				if entered := traeEntered; entered != nil {
					select {
					case entered <- struct{}{}:
					default:
					}
				}
				<-ch
			}
			if traeFail.Load() {
				w.WriteHeader(502)
				fmt.Fprint(w, `{"code":500,"message":"trae temporary outage"}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: output_text_delta\ndata: {\"delta\":\"from-trae\"}\n\nevent: token_usage\ndata: {\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\nevent: request_completion\ndata: {\"status\":\"completed\",\"finish_reason\":\"end_turn\"}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	base, _ := url.Parse(backend.URL)
	mgr, err := providers.Open("", &http.Client{Transport: providerTransport{base: base}})
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"traecode:cn", "traework:cn"} {
		if _, err := mgr.Import(t.Context(), providers.AccountInput{
			Target: target,
			Credential: providers.Credential{
				UID:         "trae-u1",
				AccessToken: "trae-at",
				ExpiresAt:   time.Now().Add(time.Hour).Unix(),
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	cu := &candidateTestUpstream{
		cnModels: []string{"Doubao-Seed-Code", "deepseek-v4.1-flash", "glm-5.2"},
		glModels: []string{"deepseek-v4.1-flash", "deepseek-v4.1-flash-sg"},
	}
	cn := &auth.Auth{UID: "cn11111111", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	gl := &auth.Auth{UID: "gl11111111", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}

	h := NewHandler(Config{
		Pool:          testPoolWith(cn, gl),
		Providers:     mgr,
		Upstream:      cu.client(t),
		GlobalEnabled: true,
		Live: livecfg.New(livecfg.Snapshot{
			ModelRoutes: []livecfg.ModelRoute{
				{
					Match:   "trae:*",
					Targets: []string{"traecode:cn:*", "cn:*"},
				},
				{
					Match:           "deepseek-v4.1-flash",
					Targets:         []string{"traework:cn:deepseek-v4.1-flash", "traecode:cn:deepseek-v4.1-flash", "cn:deepseek-v4.1-flash"},
					OverrideCatalog: true,
				},
				{
					Match:           "global:deepseek-v4.1-flash",
					Targets:         []string{"global:deepseek-v4.1-flash", "global:deepseek-v4.1-flash-sg"},
					OverrideCatalog: true,
				},
				{
					Match:  "*",
					Target: "global:deepseek-v4.1-flash-sg",
				},
			},
		}),
	})

	// 1. trae:* 单 * 前缀剥离：保留原始大小写 Doubao-Seed-Code 落到 traecode:cn:Doubao-Seed-Code。
	rec := post(h, "/v1/chat/completions", `{"model":"trae:Doubao-Seed-Code","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "from-trae") {
		t.Fatalf("trae:* wildcard route failed: %d %s", rec.Code, rec.Body)
	}
	if got, _ := providerModels.Load("last"); got != "Doubao-Seed-Code" {
		t.Fatalf("captured model lost case sensitivity: got %v", got)
	}

	// 2. traecode:cn 在途占满（Busy）时，后续请求不等 30s 排队，直接溢出到空闲的 cn:Doubao-Seed-Code。
	traeBlock = make(chan struct{})
	traeEntered = make(chan struct{}, 1)
	doneBg := make(chan struct{})
	go func() {
		defer close(doneBg)
		_ = post(h, "/v1/chat/completions", `{"model":"trae:Doubao-Seed-Code","messages":[{"role":"user","content":"hold"}],"stream":false}`)
	}()
	<-traeEntered
	cu.takeCalls()
	rec = post(h, "/v1/chat/completions", `{"model":"trae:Doubao-Seed-Code","messages":[{"role":"user","content":"spill"}],"stream":false}`)
	close(traeBlock)
	<-doneBg
	traeBlock, traeEntered = nil, nil
	if rec.Code != 200 {
		t.Fatalf("busy spillover failed: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"cn.fake:Doubao-Seed-Code"}) {
		t.Fatalf("expected busy traecode:cn to spill over to cn.fake, got %v", calls)
	}

	// 3. 协议能力预筛（此时 traecode:cn 仍健康空闲）：
	//    (a) 带客户端 tools 的请求请求 deepseek-v4.1-flash -> 自动跳过不支持 tools 的 traework:cn，落到 traecode:cn！
	withTools := `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"echo","parameters":{"type":"object"}}}],"stream":false}`
	rec = post(h, "/v1/chat/completions", withTools)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "from-trae") {
		t.Fatalf("tools request should skip traework:cn and succeed on traecode:cn: %d %s", rec.Code, rec.Body)
	}
	//    (b) 带 image_url 的多模态请求 -> 自动跳过不支持图片的 traework 与 traecode，落到支持图片的 cn:deepseek-v4.1-flash！
	cu.takeCalls()
	withImage := `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}],"stream":false}`
	rec = post(h, "/v1/chat/completions", withImage)
	if rec.Code != 200 {
		t.Fatalf("image request should skip providers and succeed on WorkBuddy CN: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"cn.fake:deepseek-v4.1-flash"}) {
		t.Fatalf("image request calls=%v, want [cn.fake:deepseek-v4.1-flash]", calls)
	}
	//    (c) Claude Code WebSearch 子请求 -> 自动跳过 traework/traecode，使用 cn:deepseek-v4.1-flash 完成联网搜索！
	searchReq := strings.Replace(claudeCodeSearchBody, "glm-5.2", "deepseek-v4.1-flash", 1)
	rec = post(h, "/v1/messages", searchReq)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "web_search_tool_result") {
		t.Fatalf("Claude Code search should skip providers and use WorkBuddy CN: %d %s", rec.Code, rec.Body)
	}

	// 4. traecode:cn 首包前 502 故障时，Claude Code (/v1/messages) 与 Codex (/v1/responses) 入口均顺延至 cn:Doubao-Seed-Code。
	traeFail.Store(true)
	claudeReq := strings.Replace(strings.Replace(claudeBody, "%s", "false", 1), `"glm-5.2"`, `"trae:Doubao-Seed-Code"`, 1)
	if rec := post(h, "/v1/messages", claudeReq); rec.Code != 200 {
		t.Fatalf("/v1/messages cross-platform failover failed: %d %s", rec.Code, rec.Body)
	}
	codexReq := strings.Replace(codexBody, `"glm-5.2"`, `"trae:Doubao-Seed-Code"`, 1)
	if rec := post(h, "/v1/responses", codexReq); rec.Code != 200 {
		t.Fatalf("/v1/responses cross-platform failover failed: %d %s", rec.Code, rec.Body)
	}
	traeFail.Store(false)

	// 5. 显式渠道前缀边界：裸 * 规则不劫持 cn:glm-5.2，而显式配了 global:deepseek-v4.1-flash 的规则正常生效。
	cu.takeCalls()
	if rec := post(h, "/v1/chat/completions", `{"model":"cn:glm-5.2","messages":[{"role":"user","content":"hi"}],"stream":false}`); rec.Code != 200 {
		t.Fatalf("explicit cn:glm-5.2 failed: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"cn.fake:glm-5.2"}) {
		t.Fatalf("bare * rule hijacked explicit cn:glm-5.2: %v", calls)
	}

	// 6. 单号测活隔离：对 cn11111111 测活 deepseek-v4.1-flash 时，不被 override_catalog 路由改道到 traework/traecode。
	cu.takeCalls()
	liveRes, _, err := h.TestAccount(t.Context(), "cn11111111", "deepseek-v4.1-flash", false)
	if err != nil || !liveRes.OK {
		t.Fatalf("TestAccount failed: res=%+v err=%v", liveRes, err)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"cn.fake:deepseek-v4.1-flash"}) {
		t.Fatalf("TestAccount was hijacked by model_routes: calls=%v", calls)
	}
}

// TestCandidateAbortBoundariesAndModelsExposure 验证止损不顺延边界（11115 上下文超限、流式首包已发出断流）
// 与 GET /v1/models 的多目标透出及渠道屏蔽自动回落。
func TestCandidateAbortBoundariesAndModelsExposure(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	mode := "prompt_too_long"
	cu := &candidateTestUpstream{
		cnModels: []string{"glm-5.2"},
		glModels: []string{"deepseek-v4.1-flash", "deepseek-v4.1-flash-sg"},
		onChat: func(host, model string, _ []byte) (int, string, string) {
			switch mode {
			case "prompt_too_long":
				return 400, "application/json", `{"code":11115,"msg":"prompt is too long: 1500000 > 1000000"}`
			case "mid_stream_error":
				if model == "deepseek-v4.1-flash" {
					// 已吐出一帧正文后再吐错误帧：已提交 200 流，绝不能再跨候选重发第二遍。
					return 200, "text/event-stream", "data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\ndata: {\"error\":{\"code\":6004,\"message\":\"mid stream quota\"}}\n\ndata: [DONE]\n\n"
				}
			}
			return 200, "text/event-stream", sseOK
		},
	}

	cn := &auth.Auth{UID: "cn11111111", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	gl := &auth.Auth{UID: "gl11111111", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
	keys, err := apikeys.Open("")
	if err != nil {
		t.Fatal(err)
	}
	clientKey := createKey(t, keys, apikeys.Input{
		Name:           "止损测试密钥",
		Enabled:        true,
		AllowedTargets: []string{"workbuddy:cn", "workbuddy:global"},
		DailyLimit:     apikeys.Limits{Requests: 10},
	})

	live := livecfg.New(livecfg.Snapshot{
		CrossRealm: livecfg.CrossRealmMerge,
		ModelRoutes: []livecfg.ModelRoute{{
			Match:           "my-flash",
			Targets:         []string{"global:deepseek-v4.1-flash", "global:deepseek-v4.1-flash-sg", "cn:glm-5.2"},
			OverrideCatalog: true,
		}},
	})
	h := NewHandler(Config{
		Pool:          testPoolWith(cn, gl),
		Upstream:      cu.client(t),
		GlobalEnabled: true,
		Keys:          keys,
		Live:          live,
	})

	// 1. 11115 上下文超限：首候选命中后立即止损回 400，不继续打后面两个备选，且客户端密钥请求数退回 0。
	rec := post(h, "/v1/chat/completions", `{"model":"my-flash","messages":[{"role":"user","content":"huge"}],"stream":false}`, "Authorization", "Bearer "+clientKey.Secret)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "11115") {
		t.Fatalf("11115 should abort immediately with 400, got %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); len(calls) != 1 {
		t.Fatalf("11115 should not retry subsequent candidates, calls=%v", calls)
	}
	if snap, _ := keys.Get(clientKey.ID, time.Now()); snap.Today.Requests != 0 {
		t.Fatalf("failed 11115 request should refund client key quota, got %+v", snap.Today)
	}

	// 2. 流式已向客户端吐出首帧正文后报错：绝不跨候选重发第二遍。
	mode = "mid_stream_error"
	rec = post(h, "/v1/chat/completions", `{"model":"my-flash","messages":[{"role":"user","content":"hi"}],"stream":true}`, "Authorization", "Bearer "+clientKey.Secret)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "partial") {
		t.Fatalf("expected committed 200 stream with partial chunk, got %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); len(calls) != 1 {
		t.Fatalf("mid-stream error after first chunk must never replay on next candidate, calls=%v", calls)
	}

	// 3. GET /v1/models 多目标透出联动：
	fetchModels := func() map[string]map[string]any {
		t.Helper()
		req := httptest.NewRequest("GET", "/v1/models", nil)
		req.Header.Set("Authorization", "Bearer "+clientKey.Secret)
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		if r.Code != 200 {
			t.Fatalf("GET /v1/models code=%d body=%s", r.Code, r.Body)
		}
		var out struct {
			Data []map[string]any `json:"data"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		m := make(map[string]map[string]any, len(out.Data))
		for _, item := range out.Data {
			m[item["id"].(string)] = item
		}
		return m
	}

	all := fetchModels()
	entry, ok := all["my-flash"]
	if !ok || entry["routed_to"] != "global:deepseek-v4.1-flash" {
		t.Fatalf("my-flash missing or wrong routed_to: %v", entry)
	}
	if targetsList, _ := entry["routed_targets"].([]any); len(targetsList) != 3 {
		t.Fatalf("expected 3 routed_targets on my-flash, got %v", entry["routed_targets"])
	}

	// 屏蔽首候选 global:deepseek-v4.1-flash 后，my-flash 仍可见，且 routed_to 自动落到第 2 候选 global:deepseek-v4.1-flash-sg。
	snap := live.Load()
	snap.ChannelBlocked = livecfg.NormalizeChannelBlocked([]string{"global:deepseek-v4.1-flash"})
	live.Store(snap)
	all = fetchModels()
	entry, ok = all["my-flash"]
	if !ok || entry["routed_to"] != "global:deepseek-v4.1-flash-sg" {
		t.Fatalf("expected my-flash routed_to fallback to -sg, got %v", entry)
	}

	// 全部三个候选都被渠道禁用后，my-flash 自动从 /v1/models 隐藏。
	snap.ChannelBlocked = livecfg.NormalizeChannelBlocked([]string{"global:deepseek-*", "cn:glm-5.2"})
	live.Store(snap)
	all = fetchModels()
	if _, ok := all["my-flash"]; ok {
		t.Fatalf("my-flash should be omitted when all targets are blocked: %v", all["my-flash"])
	}
}

// TestCandidateAntiReplayOnDispatchedAndNonStreamMidFailure 验证防重放与防二次扣费底线：
// 1) traework:cn 会话已创建成功（chat_sessions 返回 200）但拉取事件失败（dispatchedError）时，绝不重放到备选候选；
// 2) WorkBuddy 非流式（stream=false）上游已建流（HTTP 200）但半途吐错（502 stream_error）时，绝不重放到备选候选；
// 3) 新平台非流式（stream=false）已产出部分输出但未正常收尾（502 provider_parse）时，绝不重放到备选候选。
func TestCandidateAntiReplayOnDispatchedAndNonStreamMidFailure(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	var workSessions atomic.Int32
	var codeCalls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/remote/v1/models":
			fmt.Fprint(w, `{"code":0,"data":{"list":[{"function":"solo_work_remote","models":[{"name":"m1","config_source":1,"is_preset":true}]}]}}`)
		case "/api/ide/v1/get_detail_param":
			fmt.Fprint(w, `{"config_info_list":[{"config_name":"m1","display_config":{"display_name":"m1"}}]}`)
		case "/api/remote/v1/chat_sessions":
			workSessions.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"chat_session_id":"s-1","message_id":"m-1"}}`)
		case "/api/remote/v1/chat_sessions/s-1/events":
			w.WriteHeader(500)
			fmt.Fprint(w, `{"code":500,"message":"events broken after session created"}`)
		case "/api/v1/commercial/get_session_usage":
			fmt.Fprint(w, `{"user_usage_group_by_session":{"session_id":"m-1","credits_float":0.01}}`)
		case "/api/agent/v5/generate":
			codeCalls.Add(1)
			// 仅吐出正文片段、缺 request_completion/done 收尾帧 -> 非流式会报 502 provider_parse 且不得回放
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: output_text_delta\ndata: {\"delta\":\"half-done\"}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	base, _ := url.Parse(backend.URL)
	mgr, err := providers.Open("", &http.Client{Transport: providerTransport{base: base}})
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"traework:cn", "traecode:cn"} {
		if _, err := mgr.Import(t.Context(), providers.AccountInput{
			Target: target,
			Credential: providers.Credential{
				UID:         "u-" + target,
				AccessToken: "at",
				ExpiresAt:   time.Now().Add(time.Hour).Unix(),
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	cu := &candidateTestUpstream{
		cnModels: []string{"glm-5.2"},
		glModels: []string{"deepseek-v4.1-flash"},
		onChat: func(host, model string, _ []byte) (int, string, string) {
			if host == "global.fake" && model == "deepseek-v4.1-flash" {
				// 上游 HTTP 200 建流但全程断帧乱码（无 [DONE]）：stream=false 会聚合失败返回 502 upstream_parse。
				return 200, "text/event-stream", "data: {broken-json\n\n"
			}
			return 200, "text/event-stream", sseOK
		},
	}
	cn := &auth.Auth{UID: "cn11111111", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	gl := &auth.Auth{UID: "gl11111111", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}

	h := NewHandler(Config{
		Pool:          testPoolWith(cn, gl),
		Providers:     mgr,
		Upstream:      cu.client(t),
		GlobalEnabled: true,
		Live: livecfg.New(livecfg.Snapshot{
			ModelRoutes: []livecfg.ModelRoute{
				{Match: "work-dispatched", Targets: []string{"traework:cn:m1", "cn:glm-5.2"}, OverrideCatalog: true},
				{Match: "wb-mid-sync", Targets: []string{"global:deepseek-v4.1-flash", "cn:glm-5.2"}, OverrideCatalog: true},
				{Match: "code-half-sync", Targets: []string{"traecode:cn:m1", "cn:glm-5.2"}, OverrideCatalog: true},
			},
		}),
	})

	// 1. traework:cn 已创建计费会话后 events 失败：不得顺延到 cn:glm-5.2。
	rec := post(h, "/v1/chat/completions", `{"model":"work-dispatched","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code == 200 {
		t.Fatalf("dispatchedError should fail instead of falling back to cn:glm-5.2: %d %s", rec.Code, rec.Body)
	}
	if workSessions.Load() != 1 {
		t.Fatalf("expected 1 traework session creation, got %d", workSessions.Load())
	}
	if calls := cu.takeCalls(); len(calls) != 0 {
		t.Fatalf("dispatched traework session must NOT replay onto WorkBuddy fallback, got calls=%v", calls)
	}

	// 2. WorkBuddy stream=false 建流后（HTTP 200）中途报错：不得顺延到 cn:glm-5.2。
	rec = post(h, "/v1/chat/completions", `{"model":"wb-mid-sync","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code == 200 {
		t.Fatalf("mid-stream error on stream=false should fail instead of replaying: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"global.fake:deepseek-v4.1-flash"}) {
		t.Fatalf("WorkBuddy HTTP 200 mid-stream failure must NOT replay onto cn:glm-5.2, got calls=%v", calls)
	}

	// 3. traecode:cn stream=false 已产出部分输出但缺 finish_reason：不得顺延到 cn:glm-5.2。
	rec = post(h, "/v1/chat/completions", `{"model":"code-half-sync","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code != 502 {
		t.Fatalf("incomplete provider stream=false should return 502, got %d %s", rec.Code, rec.Body)
	}
	if codeCalls.Load() != 1 {
		t.Fatalf("expected 1 traecode call, got %d", codeCalls.Load())
	}
	if calls := cu.takeCalls(); len(calls) != 0 {
		t.Fatalf("provider partial output on stream=false must NOT replay onto cn:glm-5.2, got calls=%v", calls)
	}
}

// TestCandidatePureProvidersGroupKeyAndColdCatalogAlias 验证纯新平台部署（Pool == nil, Upstream == nil）：
// 1) 绑定分组的客户端密钥走多目标候选规划不会触发 nil Pool 崩溃；
// 2) 新平台目录尚未拉取（冷启动）时，override_catalog=false 的显式渠道前缀别名规则（如 traecode:cn:claude-*）不会被误跳过。
func TestCandidatePureProvidersGroupKeyAndColdCatalogAlias(t *testing.T) {
	var lastConfig atomic.Value
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/ide/v1/get_detail_param":
			// 路由判定发生在 Execute 拉取此接口之前（冷启动）；Execute 执行时才懒加载目录参数。
			fmt.Fprint(w, `{"config_info_list":[{"config_name":"Doubao-Seed-Code","display_config":{"display_name":"Doubao-Seed-Code"}},{"config_name":"Backup-Model","display_config":{"display_name":"Backup-Model"}}]}`)
		case "/api/agent/v5/generate":
			payload := unsealTraeV5TestRequest(t, r)
			if rc, ok := payload["run_context"].(map[string]any); ok {
				if ag, ok := rc["agent"].(map[string]any); ok {
					if cfgName, _ := ag["config_name"].(string); cfgName != "" {
						lastConfig.Store(cfgName)
					}
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: output_text_delta\ndata: {\"delta\":\"pure-provider-ok\"}\n\nevent: token_usage\ndata: {\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":2,\"total_tokens\":4}}\n\nevent: request_completion\ndata: {\"status\":\"completed\",\"finish_reason\":\"end_turn\"}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	base, _ := url.Parse(backend.URL)
	mgr, err := providers.Open("", &http.Client{Transport: providerTransport{base: base}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Import(t.Context(), providers.AccountInput{
		Target: "traecode:cn",
		Groups: []string{"vip"},
		Credential: providers.Credential{
			UID:         "vip-u1",
			AccessToken: "at",
			ExpiresAt:   time.Now().Add(time.Hour).Unix(),
		},
	}); err != nil {
		t.Fatal(err)
	}

	keys, err := apikeys.Open("")
	if err != nil {
		t.Fatal(err)
	}
	vipKey := createKey(t, keys, apikeys.Input{
		Name:           "纯新平台分组密钥",
		Enabled:        true,
		Groups:         []string{"vip"},
		AllowedTargets: []string{"traecode:cn"},
	})

	h := NewHandler(Config{
		Providers: mgr, // Pool 与 Upstream 均为 nil
		Keys:      keys,
		Live: livecfg.New(livecfg.Snapshot{
			ModelRoutes: []livecfg.ModelRoute{
				{
					Match:   "traecode:cn:claude-*",
					Targets: []string{"traecode:cn:Doubao-Seed-Code", "traecode:cn:Backup-Model"},
				},
				{
					Match:   "team-coding",
					Targets: []string{"traecode:cn:Doubao-Seed-Code", "traecode:cn:Backup-Model"},
				},
			},
		}),
	})

	for _, reqModel := range []string{"traecode:cn:claude-sonnet-4", "team-coding"} {
		rec := post(h, "/v1/chat/completions",
			`{"model":"`+reqModel+`","messages":[{"role":"user","content":"hi"}],"stream":false}`,
			"Authorization", "Bearer "+vipKey.Secret,
		)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "pure-provider-ok") {
			t.Fatalf("model=%s failed on pure providers with group key: %d %s", reqModel, rec.Code, rec.Body)
		}
		if got, _ := lastConfig.Load().(string); got != "Doubao-Seed-Code" {
			t.Fatalf("model=%s hit %q, want Doubao-Seed-Code", reqModel, got)
		}
	}
}

// TestCandidateCaseInsensitivePrefixesAndZeroAttemptErrorPreservation 验证：
// 1) 大写显式渠道前缀（如 GLOBAL:...）不被裸 * 规则劫持，且能正常解析到对应渠道；混合大小写规则前缀可匹配小写请求；
// 2) 首候选因短冷却 0 出站即返回 429（带 Retry-After），而末尾候选 0 号返回 503 时，保留首候选的 429 与 Retry-After。
func TestCandidateCaseInsensitivePrefixesAndZeroAttemptErrorPreservation(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cu := &candidateTestUpstream{
		cnModels: []string{"glm-5.2"},
		glModels: []string{"deepseek-v4.1-flash", "deepseek-v4.1-flash-sg"},
	}
	cn := &auth.Auth{UID: "cn11111111", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	gl := &auth.Auth{UID: "gl11111111", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
	mgr, err := providers.Open("", nil)
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(Config{
		Pool:          testPoolWith(cn, gl),
		Providers:     mgr, // 无 qoder:cn 账号
		Upstream:      cu.client(t),
		GlobalEnabled: true,
		Live: livecfg.New(livecfg.Snapshot{
			ModelRoutes: []livecfg.ModelRoute{
				{
					Match:           "Global:deepseek-v4.1-flash",
					Targets:         []string{"global:deepseek-v4.1-flash", "global:deepseek-v4.1-flash-sg"},
					OverrideCatalog: true,
				},
				{
					Match:           "short-cool",
					Targets:         []string{"global:deepseek-v4.1-flash", "qoder:cn:nonexistent"},
					OverrideCatalog: true,
				},
				{
					Match:  "*",
					Target: "cn:glm-5.2",
				},
			},
		}),
	})

	// 1a. 客户端传大写 GLOBAL:deepseek-v4.1-flash-sg：不被裸 * 劫持到 cn:glm-5.2，直达国际版 -sg。
	rec := post(h, "/v1/chat/completions", `{"model":"GLOBAL:deepseek-v4.1-flash-sg","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code != 200 {
		t.Fatalf("GLOBAL: explicit prefix failed: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"global.fake:deepseek-v4.1-flash-sg"}) {
		t.Fatalf("GLOBAL: explicit prefix hijacked or misrouted: %v", calls)
	}

	// 1b. 规则写 Global:deepseek-v4.1-flash，客户端传小写 global:deepseek-v4.1-flash：正常命中规则。
	rec = post(h, "/v1/chat/completions", `{"model":"global:deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code != 200 {
		t.Fatalf("mixed-case rule match failed: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"global.fake:deepseek-v4.1-flash"}) {
		t.Fatalf("unexpected calls for global:deepseek-v4.1-flash: %v", calls)
	}

	// 2. 将 gl11111111 的 deepseek-v4.1-flash 置入 30s 短时模型限流（0 出站尝试直接回 429 + Retry-After），
	//    候选 2 为 0 账号的 qoder:cn（0 出站尝试回 503）：最终响应应保留首候选的 429 与 Retry-After 头。
	h.cfg.Pool.CooldownModel("gl11111111", "deepseek-v4.1-flash", 30*time.Second, "14003 model busy")
	rec = post(h, "/v1/chat/completions", `{"model":"short-cool","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected primary candidate 429 with Retry-After preserved over trailing 503, got code=%d retry-after=%q body=%s",
			rec.Code, rec.Header().Get("Retry-After"), rec.Body)
	}
}

// TestCandidateMultiTargetSearchRouting 验证联网搜索多候选回退（Claude Code WebSearch 与 POST /v1/search/messages）：
// 自动跳过不支持搜索的新平台与未启用的国际版（GlobalEnabled=false），使用可用国内版账号完成搜索，且响应 model 字段保留客户端请求名。
func TestCandidateMultiTargetSearchRouting(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cu := &candidateTestUpstream{
		cnModels: []string{"glm-5.2"},
		glModels: []string{"deepseek-v4.1-flash"},
	}
	cn := &auth.Auth{UID: "cn11111111", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	gl := &auth.Auth{UID: "gl11111111", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}

	h := NewHandler(Config{
		Pool:          testPoolWith(cn, gl),
		Upstream:      cu.client(t),
		GlobalEnabled: false, // 关闭国际版：搜索候选链必须跳过 global:... 落到 cn:glm-5.2
		Live: livecfg.New(livecfg.Snapshot{
			ModelRoutes: []livecfg.ModelRoute{{
				Match:           "smart-search",
				Targets:         []string{"traecode:cn:Doubao-Seed-Code", "global:deepseek-v4.1-flash", "cn:glm-5.2"},
				OverrideCatalog: true,
			}},
		}),
	})

	// 1. Claude Code /v1/messages WebSearch 子请求（claudeCodeSearchBody 为 stream=true SSE）
	ccBody := strings.Replace(claudeCodeSearchBody, "glm-5.2", "smart-search", 1)
	rec := post(h, "/v1/messages", ccBody)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "web_search_tool_result") {
		t.Fatalf("Claude Code multi-target search failed: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"model":"smart-search"`) || strings.Contains(rec.Body.String(), `"cn:glm-5.2"`) {
		t.Fatalf("Anthropic SSE search response leaked internal target model: %s", rec.Body.String())
	}

	// 2. 直接调用 POST /v1/search/messages
	directBody := `{"model":"smart-search","max_tokens":256,"tools":[{"type":"web_search","name":"web_search"}],"messages":[{"role":"user","content":"golang 1.24 release notes"}]}`
	rec = post(h, "/v1/search/messages", directBody)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "web_search_tool_result") {
		t.Fatalf("POST /v1/search/messages multi-target search failed: %d %s", rec.Code, rec.Body)
	}
	var msgResp struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &msgResp); err != nil || msgResp.Model != "smart-search" {
		t.Fatalf("/v1/search/messages leaked internal target model: got %q (err=%v)", msgResp.Model, err)
	}
}
