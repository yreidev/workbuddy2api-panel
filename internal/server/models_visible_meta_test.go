// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// models_visible_meta_test.go 验证全局 /v1/models 可见白名单模式（models.visible_mode / models.visible）
// 以及 /v1/models 条目的标准 meta 对象与多平台（含 Raccoon）元数据透出。
package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"github.com/yreidev/workbuddy2api-panel/internal/apikeys"
	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/livecfg"
	"github.com/yreidev/workbuddy2api-panel/internal/providers"
)

// TestModelsVisibleWhitelistMode 全局 /v1/models 可见白名单模式：
//   - whitelist 模式仅展示命中白名单的最终对外 id（支持精确路由别名、跨域裸名、前缀与 * 通配）；
//   - 不拦截未列模型的点名对话与路由调用；
//   - 与客户端密钥权限严格取交集（绝不越权放行）；
//   - whitelist 模式下空名单返回空 JSON 数组 []。
func TestModelsVisibleWhitelistMode(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cn := &auth.Auth{UID: "cn1", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	gl := &auth.Auth{UID: "g1", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
	cu := &crossRealmUpstream{}
	up := cu.client(t, []string{"m-both", "m-cn"}, []string{"m-both", "m-global"})
	if _, err := up.FetchModels(cn); err != nil {
		t.Fatal(err)
	}
	if _, err := up.FetchModels(gl); err != nil {
		t.Fatal(err)
	}

	keys, err := apikeys.Open("")
	if err != nil {
		t.Fatal(err)
	}
	cnOnly := createKey(t, keys, apikeys.Input{
		Name:           "仅国内",
		Enabled:        true,
		AllowedTargets: []string{"workbuddy:cn"},
	})
	live := livecfg.New(livecfg.Snapshot{
		APIKey:     "sk-master",
		CrossRealm: livecfg.CrossRealmMerge,
		ModelRoutes: []livecfg.ModelRoute{
			{Match: "my-global-alias", Target: "global:m-global"},
			{Match: "my-cn-alias", Target: "cn:m-cn"},
		},
		VisibleMode:   livecfg.ModelsVisibleWhitelist,
		VisibleModels: livecfg.NormalizeVisibleModels([]string{"my-*-alias", "m-both"}),
	})
	h := NewHandler(Config{
		Pool: testPoolWith(cn, gl), Upstream: up, GlobalEnabled: true, Keys: keys, Live: live,
	})

	listIDs := func(secret string) []string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /v1/models code=%d body=%s", rec.Code, rec.Body)
		}
		var out struct {
			Data []map[string]any `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(out.Data))
		for _, m := range out.Data {
			ids = append(ids, m["id"].(string))
		}
		sort.Strings(ids)
		return ids
	}

	// 1. 管理员密钥：只列命中的路由别名和裸名 m-both，不列底层 cn:/global: 原名。
	if got, want := listIDs("sk-master"), []string{"m-both", "my-cn-alias", "my-global-alias"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("admin whitelist ids=%v want %v", got, want)
	}

	// 2. 仅允许 workbuddy:cn 的客户端密钥：取交集后看不到指向 global 的 my-global-alias。
	if got, want := listIDs(cnOnly.Secret), []string{"m-both", "my-cn-alias"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("cnOnly whitelist ids=%v want %v", got, want)
	}

	// 3. 白名单不拦截未在列表里的模型点名调用（cn:m-cn 和 global:m-global 均可正常对话）。
	rec := post(h, "/v1/chat/completions", `{"model":"cn:m-cn","messages":[{"role":"user","content":"hi"}],"stream":true}`, "Authorization", "Bearer sk-master")
	if rec.Code != http.StatusOK || cu.lastModel() != "m-cn" || cu.lastChat() != "cn.fake" {
		t.Fatalf("未在可见白名单中的模型仍应允许点名调用: code=%d model=%s host=%s body=%s", rec.Code, cu.lastModel(), cu.lastChat(), rec.Body)
	}
	rec = post(h, "/v1/chat/completions", `{"model":"my-global-alias","messages":[{"role":"user","content":"hi"}],"stream":true}`, "Authorization", "Bearer sk-master")
	if rec.Code != http.StatusOK || cu.lastModel() != "m-global" || cu.lastChat() != "global.fake" {
		t.Fatalf("指向隐藏原名的路由别名应正常转发: code=%d model=%s host=%s body=%s", rec.Code, cu.lastModel(), cu.lastChat(), rec.Body)
	}

	// 4. 白名单模式 + 空名单 → 返回空数组 []，不能是 null。
	snap := live.Load()
	snap.VisibleModels = nil
	live.Store(snap)
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer sk-master")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"data":[]`) {
		t.Fatalf("空白名单应返回空数组: code=%d body=%s", rec.Code, rec.Body)
	}
}

// TestModelsMetaStructuredObject 验证 /v1/models 标准 meta 对象：
//   - WorkBuddy 视觉 + 推理模型、显式纯文本非推理模型、未声明能力模型；
//   - 跨域裸名交集降级同步到 meta；
//   - 精确路由别名继承目标的 meta；
//   - 非 WorkBuddy 多平台（Raccoon）思考档位与纯文本模态同步到顶层与 meta。
func TestModelsMetaStructuredObject(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cn := &auth.Auth{UID: "cn1", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	gl := &auth.Auth{UID: "g1", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
	up := newFakeUpstream(t, func(authz string) (int, string, bool) {
		if strings.Contains(authz, "at-global") {
			return 200, `{"code":0,"data":{"models":[
				{"id":"shared-model","name":"Shared Global","maxInputTokens":500000,"maxOutputTokens":64000,"supportsImages":false,"supportsReasoning":true,"supportsToolCall":true,"reasoning":{"supportedEfforts":["high"],"defaultEffort":"high"}}
			],"agents":[{"name":"cli","models":["shared-model"]}]}}`, false
		}
		return 200, `{"code":0,"data":{"models":[
			{"id":"shared-model","name":"Shared CN","maxInputTokens":1000000,"maxOutputTokens":131072,"supportsImages":true,"supportsReasoning":true,"supportsToolCall":true,"reasoning":{"supportedEfforts":["low","high","max"],"defaultEffort":"high"}},
			{"id":"text-plain","name":"Plain Model","maxInputTokens":65536,"maxOutputTokens":8192,"supportsImages":false,"supportsReasoning":false,"supportsToolCall":false},
			{"id":"unknown-flags","maxInputTokens":32768}
		],"agents":[{"name":"cli","models":["shared-model","text-plain","unknown-flags"]}]}}`, false
	})
	up.GlobalEnabled = true
	up.ChatBaseGlobal = "https://global.fake"
	up.BillingBaseGlobal = "https://global.fake"

	// 挂载一个 Raccoon 平台账号，验证多平台（含思考档位与不支持思考）元数据透出。
	pmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/web/auth/v1/user_info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"id":             "r1",
					"name":           "test-raccoon",
					"trusted_device": map[string]any{"needs_bind": false},
				},
			})
		case "/api/web/llm/v2/model_catalog":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"categories": []any{
						map[string]any{
							"type": "chat",
							"models": []any{
								map[string]any{
									"model_name":  "r-think",
									"description": "Raccoon Think",
									"params": map[string]any{
										"context_window":    256000,
										"max_output_tokens": 32768,
										"raccoon_thinking": map[string]any{
											"managed":       true,
											"supported":     true,
											"can_disable":   true,
											"default_level": "level_4",
											"display_levels": []any{
												map[string]any{"value": "level_4"},
												map[string]any{"value": "level_2"},
											},
										},
									},
								},
								map[string]any{
									"model_name":  "r-nothink",
									"description": "Raccoon Plain",
									"params": map[string]any{
										"context_window": 128000,
										"raccoon_thinking": map[string]any{
											"managed":   false,
											"supported": false,
										},
									},
								},
							},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(pmSrv.Close)

	pmBase, err := url.Parse(pmSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := providers.Open("", &http.Client{Transport: providerTransport{base: pmBase}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pm.Close() })
	if _, err := pm.Import(t.Context(), providers.AccountInput{
		Target: "raccoon:cn",
		Name:   "test-raccoon",
		Credential: providers.Credential{
			AccessToken: makeServerRaccoonJWT(time.Now().Add(time.Hour).Unix()),
			UID:         "r1",
		},
	}); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(Config{
		Pool:          testPoolWith(cn, gl),
		Upstream:      up,
		Providers:     pm,
		GlobalEnabled: true,
		Live: livecfg.New(livecfg.Snapshot{
			CrossRealm: livecfg.CrossRealmMerge,
			ModelRoutes: []livecfg.ModelRoute{
				{Match: "alias-plain", Target: "cn:text-plain"},
			},
		}),
	})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	var out struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, m := range out.Data {
		byID[m["id"].(string)] = m
	}

	// 1. WorkBuddy 视觉 + 多档推理模型。
	cnShared := byID["cn:shared-model"]
	meta, _ := cnShared["meta"].(map[string]any)
	wantSharedMeta := map[string]any{
		"name":              "Shared CN",
		"context_length":    1000000,
		"max_output_tokens": 131072,
		"tool_call":         true,
		"reasoning":         true,
		"reasoning_options": []map[string]any{{"type": "effort", "values": []string{"low", "high", "max"}}},
		"input_modalities":  []string{"text", "image"},
		"output_modalities": []string{"text"},
	}
	if !jsonEqual(meta, wantSharedMeta) {
		t.Errorf("cn:shared-model meta=%v\nwant=%v", meta, wantSharedMeta)
	}

	// 2. 跨域裸名 shared-model：CN 视觉 + Global 纯文本 → 交集降级为纯文本；档位交集为 ["high"]。
	bareShared := byID["shared-model"]
	bareMeta, _ := bareShared["meta"].(map[string]any)
	if !jsonEqual(bareMeta["input_modalities"], []string{"text"}) {
		t.Errorf("跨域裸名 input_modalities 应降级为纯文本: %v", bareMeta["input_modalities"])
	}
	if !jsonEqual(bareMeta["reasoning_options"], []map[string]any{{"type": "effort", "values": []string{"high"}}}) {
		t.Errorf("跨域裸名 reasoning_options 应取档位交集: %v", bareMeta["reasoning_options"])
	}

	// 3. WorkBuddy 显式纯文本 & 非推理模型：顶层保持兼容省略 modalities，meta 显式输出 text & reasoning:false。
	plain := byID["cn:text-plain"]
	if _, hasTopMod := plain["modalities"]; hasTopMod {
		t.Errorf("WorkBuddy 纯文本顶层 modalities 应保持省略以兼容既有调用方: %v", plain["modalities"])
	}
	plainMeta, _ := plain["meta"].(map[string]any)
	if !jsonEqual(plainMeta["input_modalities"], []string{"text"}) || plainMeta["reasoning"] != false {
		t.Errorf("cn:text-plain meta 应带纯文本与 reasoning=false: %v", plainMeta)
	}
	// 路由别名 alias-plain 继承 cn:text-plain 的 meta（含纯文本与 reasoning:false）。
	aliasMeta, _ := byID["alias-plain"]["meta"].(map[string]any)
	if !jsonEqual(aliasMeta, plainMeta) {
		t.Errorf("alias-plain meta=%v want %v", aliasMeta, plainMeta)
	}

	// 4. 上游未下发 supportsImages / supportsReasoning 时，meta 不编造 input_modalities / reasoning。
	unkMeta, _ := byID["cn:unknown-flags"]["meta"].(map[string]any)
	if _, has := unkMeta["input_modalities"]; has {
		t.Errorf("未知视觉能力不应编造 input_modalities: %v", unkMeta)
	}
	if _, has := unkMeta["reasoning"]; has {
		t.Errorf("未知推理能力不应编造 reasoning: %v", unkMeta)
	}
	if unkMeta["context_length"] != float64(32768) {
		t.Errorf("cn:unknown-flags context_length=%v", unkMeta["context_length"])
	}

	// 5. 多平台 Raccoon（可调思考）：顶层 + meta 同步透出排序后的低/高档位、默认档、可关闭与纯文本模态。
	rThink := byID["raccoon:cn:r-think"]
	if rThink["supports_reasoning"] != true || rThink["can_disable_thinking"] != true || rThink["reasoning_default_effort"] != "high" {
		t.Errorf("raccoon:cn:r-think 顶层思考字段异常: %v", rThink)
	}
	if !jsonEqual(rThink["reasoning_supported_efforts"], []string{"low", "high"}) || !jsonEqual(rThink["supported_reasoning_levels"], []string{"low", "high"}) {
		t.Errorf("raccoon:cn:r-think 档位异常: %v", rThink)
	}
	if !jsonEqual(rThink["modalities"], map[string][]string{"input": {"text"}}) {
		t.Errorf("raccoon:cn:r-think modalities=%v", rThink["modalities"])
	}
	rThinkMeta, _ := rThink["meta"].(map[string]any)
	wantRThinkMeta := map[string]any{
		"name":              "Raccoon Think",
		"context_length":    256000,
		"max_output_tokens": 32768,
		"tool_call":         true,
		"reasoning":         true,
		"reasoning_options": []map[string]any{{"type": "effort", "values": []string{"low", "high"}}},
		"input_modalities":  []string{"text"},
		"output_modalities": []string{"text"},
	}
	if !jsonEqual(rThinkMeta, wantRThinkMeta) {
		t.Errorf("raccoon:cn:r-think meta=%v\nwant=%v", rThinkMeta, wantRThinkMeta)
	}

	// 6. 多平台 Raccoon（不支持思考）：顶层与 meta 均为 reasoning=false，不编造 max_output_tokens。
	rNoThink := byID["raccoon:cn:r-nothink"]
	rNoThinkMeta, _ := rNoThink["meta"].(map[string]any)
	if rNoThink["supports_reasoning"] != false || rNoThinkMeta["reasoning"] != false {
		t.Errorf("raccoon:cn:r-nothink 应明确标出不支持思考: top=%v meta=%v", rNoThink, rNoThinkMeta)
	}
	if _, has := rNoThinkMeta["max_output_tokens"]; has {
		t.Errorf("未知输出上限不应编造 max_output_tokens: %v", rNoThinkMeta)
	}
	if !jsonEqual(rNoThinkMeta["input_modalities"], []string{"text"}) {
		t.Errorf("raccoon:cn:r-nothink input_modalities=%v", rNoThinkMeta["input_modalities"])
	}
}

// TestRaccoonImageAcrossAllThreeProtocols 验证 /v1/chat/completions、/v1/messages 与 /v1/responses
// 三条协议入口向商汤小浣熊（raccoon:cn）发图时，均可正确翻译为 OpenAI image_url 并送达上游，
// 且 /v1/models 的 meta.input_modalities 正确透出 ["text","image"]。
func TestRaccoonImageAcrossAllThreeProtocols(t *testing.T) {
	var gotImageURLs []string
	pmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/web/auth/v1/user_info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"user_id": "r-img", "nickname": "小浣熊识图"},
			})
		case "/api/web/auth/v1/devices_current_bind":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"id": "td-img"},
			})
		case "/api/web/llm/v2/model_catalog":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"categories": []any{
						map[string]any{
							"type": "chat",
							"models": []any{
								map[string]any{
									"model_name":  "sn-kimi-k3",
									"description": "Kimi K3 Vision",
									"tags":        []any{"vision"},
									"params":      map[string]any{"context_window": 256000},
								},
							},
						},
					},
				},
			})
		case "/api/web/llm/v2/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			found := ""
			if msgs, ok := body["messages"].([]any); ok {
				for _, m := range msgs {
					mm, _ := m.(map[string]any)
					parts, _ := mm["content"].([]any)
					for _, p := range parts {
						pm, _ := p.(map[string]any)
						if pm["type"] == "image_url" {
							iu, _ := pm["image_url"].(map[string]any)
							found, _ = iu["url"].(string)
						}
					}
				}
			}
			gotImageURLs = append(gotImageURLs, found)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"cmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"sn-kimi-k3\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(pmSrv.Close)

	pmBase, err := url.Parse(pmSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := providers.Open("", &http.Client{Transport: providerTransport{base: pmBase}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pm.Close() })
	if _, err := pm.Import(t.Context(), providers.AccountInput{
		Target: "raccoon:cn",
		Name:   "raccoon-vision",
		Credential: providers.Credential{
			AccessToken: makeServerRaccoonJWT(time.Now().Add(time.Hour).Unix()),
			UID:         "r-img",
		},
	}); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(Config{
		Pool:      testPoolWith(),
		Providers: pm,
	})

	// 1. /v1/models 元数据透出 supports_images 与 input_modalities=["text","image"]。
	mRec := httptest.NewRecorder()
	h.ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if mRec.Code != http.StatusOK {
		t.Fatalf("/v1/models code=%d body=%s", mRec.Code, mRec.Body)
	}
	var mResp struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(mRec.Body.Bytes(), &mResp); err != nil {
		t.Fatal(err)
	}
	if len(mResp.Data) != 1 || mResp.Data[0]["supports_images"] != true {
		t.Fatalf("raccoon 视觉模型未透出 supports_images: %v", mResp.Data)
	}
	meta, _ := mResp.Data[0]["meta"].(map[string]any)
	if !jsonEqual(meta["input_modalities"], []string{"text", "image"}) {
		t.Fatalf("raccoon 视觉模型 meta.input_modalities=%v", meta["input_modalities"])
	}

	// 2. OpenAI /v1/chat/completions
	chatReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(
		`{"model":"raccoon:cn:sn-kimi-k3","messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}]}`,
	))
	chatReq.Header.Set("Content-Type", "application/json")
	chatRec := httptest.NewRecorder()
	h.ServeHTTP(chatRec, chatReq)
	if chatRec.Code != http.StatusOK {
		t.Fatalf("/v1/chat/completions code=%d body=%s", chatRec.Code, chatRec.Body)
	}

	// 3. Anthropic /v1/messages（Claude base64 image 块）
	msgReq := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(
		`{"model":"raccoon:cn:sn-kimi-k3","max_tokens":64,"messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}]}]}`,
	))
	msgReq.Header.Set("Content-Type", "application/json")
	msgRec := httptest.NewRecorder()
	h.ServeHTTP(msgRec, msgReq)
	if msgRec.Code != http.StatusOK {
		t.Fatalf("/v1/messages code=%d body=%s", msgRec.Code, msgRec.Body)
	}

	// 4. Codex /v1/responses（Responses input_image 块）
	respReq := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(
		`{"model":"raccoon:cn:sn-kimi-k3","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"},{"type":"input_image","image_url":"data:image/png;base64,iVBORw0KGgo="}]}]}`,
	))
	respReq.Header.Set("Content-Type", "application/json")
	respRec := httptest.NewRecorder()
	h.ServeHTTP(respRec, respReq)
	if respRec.Code != http.StatusOK {
		t.Fatalf("/v1/responses code=%d body=%s", respRec.Code, respRec.Body)
	}

	if len(gotImageURLs) != 3 {
		t.Fatalf("应收到 3 次上游带图请求，实际 %d: %v", len(gotImageURLs), gotImageURLs)
	}
	for i, got := range gotImageURLs {
		if got != "data:image/png;base64,iVBORw0KGgo=" {
			t.Fatalf("第 %d 条协议未将 image_url 送达上游: got=%q", i+1, got)
		}
	}
}

// TestRaccoonToolResultImageAcrossAllThreeProtocols 验证 #58：
// Claude /v1/messages（tool_result 数组与对象）、Codex /v1/responses（function_call_output 数组与 JSON 字符串）
// 以及 OpenAI /v1/chat/completions（role=tool 数组）向 raccoon:cn 传图时，
// 均可放行并统一中继为「role=tool 纯文本占位 + 紧随 role=user 携带 image_url」的官方 Box-Agent 形态，
// 同时继续拦截文档/PDF/非法图片，且多候选路由可自动跳过 Trae 落到小浣熊。
func TestRaccoonToolResultImageAcrossAllThreeProtocols(t *testing.T) {
	var seenBodies []map[string]any
	pmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/web/auth/v1/user_info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"user_id": "r-tool-img", "nickname": "小浣熊工具识图"},
			})
		case "/api/web/auth/v1/devices_current_bind":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"id": "td-tool-img"},
			})
		case "/api/web/llm/v2/model_catalog":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"categories": []any{
						map[string]any{
							"type": "chat",
							"models": []any{
								map[string]any{
									"model_name": "sn-kimi-k3",
									"tags":       []any{"vision"},
									"params":     map[string]any{"context_window": 256000},
								},
							},
						},
					},
				},
			})
		case "/api/web/llm/v2/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			seenBodies = append(seenBodies, body)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"cmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"sn-kimi-k3\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"看到了图片\"},\"finish_reason\":\"stop\"}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(pmSrv.Close)

	pmBase, err := url.Parse(pmSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := providers.Open("", &http.Client{Transport: providerTransport{base: pmBase}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pm.Close() })
	if _, err := pm.Import(t.Context(), providers.AccountInput{
		Target: "raccoon:cn",
		Name:   "raccoon-tool-vision",
		Credential: providers.Credential{
			AccessToken: makeServerRaccoonJWT(time.Now().Add(time.Hour).Unix()),
			UID:         "r-tool-img",
		},
	}); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(Config{
		Pool:      testPoolWith(),
		Providers: pm,
		Live: livecfg.New(livecfg.Snapshot{
			ModelRoutes: []livecfg.ModelRoute{{
				Match:   "vision-fallback",
				Targets: []string{"traecode:cn:doubao-seed-code", "raccoon:cn:sn-kimi-k3"},
			}},
		}),
	})

	cases := []struct {
		name string
		path string
		body string
	}{
		{
			name: "Claude工具结果纯图数组",
			path: "/v1/messages",
			body: `{"model":"raccoon:cn:sn-kimi-k3","max_tokens":64,"messages":[{"role":"user","content":"看图"},{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"Read","input":{"path":"a.png"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}]}]}]}`,
		},
		{
			name: "Claude工具结果单对象图",
			path: "/v1/messages",
			body: `{"model":"raccoon:cn:sn-kimi-k3","max_tokens":64,"messages":[{"role":"user","content":"看图"},{"role":"assistant","content":[{"type":"tool_use","id":"tu_2","name":"Read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_2","content":{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}}]}]}`,
		},
		{
			name: "Codex工具结果数组图",
			path: "/v1/responses",
			body: `{"model":"raccoon:cn:sn-kimi-k3","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"看图"}]},{"type":"function_call","call_id":"fc_1","name":"Read","arguments":"{}"},{"type":"function_call_output","call_id":"fc_1","output":[{"type":"input_text","text":"已读取"},{"type":"input_image","image_url":"data:image/png;base64,iVBORw0KGgo="}]}]}`,
		},
		{
			name: "OpenAI直连tool数组图",
			path: "/v1/chat/completions",
			body: `{"model":"raccoon:cn:sn-kimi-k3","messages":[{"role":"user","content":"看图"},{"role":"assistant","content":"","tool_calls":[{"id":"c_1","type":"function","function":{"name":"Read","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c_1","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}]}`,
		},
		{
			name: "多候选跳过Trae落到小浣熊",
			path: "/v1/messages",
			body: `{"model":"vision-fallback","max_tokens":64,"messages":[{"role":"user","content":"看图"},{"role":"assistant","content":[{"type":"tool_use","id":"tu_3","name":"Read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_3","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}]}]}]}`,
		},
	}
	for i, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s 应返回 200，实际 %d: %s", tc.name, rec.Code, rec.Body)
		}
		if len(seenBodies) != i+1 {
			t.Fatalf("%s 未送达上游", tc.name)
		}
		msgs, _ := seenBodies[i]["messages"].([]any)
		sawToolString := false
		sawUserImage := false
		for _, m := range msgs {
			mm, _ := m.(map[string]any)
			switch mm["role"] {
			case "tool":
				if _, isStr := mm["content"].(string); !isStr {
					t.Fatalf("%s 上游 tool.content 必须为纯字符串，实际 %T (%v)", tc.name, mm["content"], mm["content"])
				}
				sawToolString = true
			case "user":
				if parts, ok := mm["content"].([]any); ok {
					for _, p := range parts {
						pm, _ := p.(map[string]any)
						if pm["type"] == "image_url" {
							iu, _ := pm["image_url"].(map[string]any)
							if iu["url"] == "data:image/png;base64,iVBORw0KGgo=" {
								sawUserImage = true
							}
						}
					}
				}
			}
		}
		if !sawToolString || !sawUserImage {
			t.Fatalf("%s 未按官方 Box-Agent 形态发送（tool string + user image_url）: msgs=%+v", tc.name, msgs)
		}
	}

	// 文档/文件/非法图片块仍必须被 400 拒绝，避免被翻译器静默降级成纯文本。
	for _, bad := range []struct {
		name, path, body string
	}{
		{
			name: "Claude工具结果文档",
			path: "/v1/messages",
			body: `{"model":"raccoon:cn:sn-kimi-k3","max_tokens":64,"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_d","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"AA=="}}]}]}]}`,
		},
		{
			name: "Claude工具结果缺少media_type的坏图",
			path: "/v1/messages",
			body: `{"model":"raccoon:cn:sn-kimi-k3","max_tokens":64,"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_bad","content":[{"type":"image","source":{"type":"base64","data":"AA=="}}]}]}]}`,
		},
		{
			name: "Codex工具结果文件",
			path: "/v1/responses",
			body: `{"model":"raccoon:cn:sn-kimi-k3","input":[{"type":"function_call_output","call_id":"fc_f","output":[{"type":"input_file","file_id":"f-1"}]}]}`,
		},
	} {
		req := httptest.NewRequest(http.MethodPost, bad.path, strings.NewReader(bad.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s 应被 400 拦截，实际 %d: %s", bad.name, rec.Code, rec.Body)
		}
	}
}

// TestTraeCodeModelsMetaAndBridgeUserImages 验证 Trae Code（traecode:cn）按 multimodal.enable 透出视觉元数据、
// 三协议入口用户 base64 图片桥接进入选号、当前轮远程图前置返回 400 image_remote、以及工具结果图片（含 OpenAI role=tool）继续被拒绝。
func TestTraeCodeModelsMetaAndBridgeUserImages(t *testing.T) {
	pmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/ide/v1/get_detail_param":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"config_info_list": []any{
					map[string]any{
						"config_name":    "Doubao-Seed-Code",
						"display_config": map[string]any{"display_name": "Doubao-Seed-Code"},
						"context_window_tokens": map[string]any{
							"dev": 128000,
						},
						"display_contact_config": `{"multimodal":{"enable":true}}`,
					},
					map[string]any{
						"config_name":    "GLM-5.2",
						"display_config": map[string]any{"display_name": "GLM-5.2"},
						"context_window_tokens": map[string]any{
							"dev": 128000,
						},
						"display_contact_config": `{"multimodal":{"enable":false}}`,
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(pmSrv.Close)

	pmBase, err := url.Parse(pmSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := providers.Open("", &http.Client{Transport: providerTransport{base: pmBase}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pm.Close() })
	if _, err := pm.Import(t.Context(), providers.AccountInput{
		Target: "traecode:cn",
		Name:   "traecode-vision",
		Credential: providers.Credential{
			AccessToken: "trae-at",
			UID:         "tc-img-1",
		},
	}); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(Config{
		Pool:      testPoolWith(),
		Providers: pm,
	})

	// 1. /v1/models 按 multimodal.enable 区分视觉模型与纯文本模型。
	mRec := httptest.NewRecorder()
	h.ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if mRec.Code != http.StatusOK {
		t.Fatalf("/v1/models code=%d body=%s", mRec.Code, mRec.Body)
	}
	var mResp struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(mRec.Body.Bytes(), &mResp); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, item := range mResp.Data {
		if id, _ := item["id"].(string); id != "" {
			byID[id] = item
		}
	}
	doubao := byID["traecode:cn:Doubao-Seed-Code"]
	glm := byID["traecode:cn:GLM-5.2"]
	if doubao == nil || doubao["supports_images"] != true {
		t.Fatalf("Doubao-Seed-Code 未正确透出 supports_images=true: %+v", doubao)
	}
	meta, _ := doubao["meta"].(map[string]any)
	if !jsonEqual(meta["input_modalities"], []string{"text", "image"}) {
		t.Fatalf("Doubao-Seed-Code meta.input_modalities=%v want [text image]", meta["input_modalities"])
	}
	if glm == nil || glm["supports_images"] != nil {
		t.Fatalf("GLM-5.2（multimodal.enable=false）不应透出 supports_images: %+v", glm)
	}
	glmMeta, _ := glm["meta"].(map[string]any)
	if !jsonEqual(glmMeta["input_modalities"], []string{"text"}) {
		t.Fatalf("GLM-5.2 meta.input_modalities=%v want [text]", glmMeta["input_modalities"])
	}

	// 2. 三协议用户 base64 图片均桥接为 image_url 并通过 ValidateChat 进入选号（空池返 503）。
	const dataURL = "data:image/png;base64,iVBORw0KGgo="
	bridgeCases := []struct {
		name   string
		path   string
		format sdktranslator.Format
		body   string
	}{
		{
			name: "OpenAI用户图片",
			path: "/v1/chat/completions",
			body: `{"model":"traecode:cn:Doubao-Seed-Code","messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"` + dataURL + `"}}]}]}`,
		},
		{
			name:   "Claude用户图片",
			path:   "/v1/messages",
			format: sdktranslator.FormatClaude,
			body:   `{"model":"traecode:cn:Doubao-Seed-Code","max_tokens":64,"messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}]}]}`,
		},
		{
			name:   "Responses用户图片",
			path:   "/v1/responses",
			format: sdktranslator.FormatOpenAIResponse,
			body:   `{"model":"traecode:cn:Doubao-Seed-Code","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"},{"type":"input_image","image_url":"` + dataURL + `"}]}]}`,
		},
	}
	emptyPM, err := providers.Open("", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = emptyPM.Close() })
	hNoAcct := NewHandler(Config{
		Pool:      testPoolWith(),
		Providers: emptyPM,
	})

	for _, tc := range bridgeCases {
		t.Run(tc.name, func(t *testing.T) {
			openAIBody := []byte(tc.body)
			if tc.format != "" {
				env := translators.TranslateRequestEnvelope(t.Context(), tc.format, sdktranslator.FormatOpenAI, sdktranslator.RequestEnvelope{
					Format: tc.format, Model: "Doubao-Seed-Code", Body: openAIBody,
				})
				if env.Err != nil {
					t.Fatalf("桥接翻译失败: %v", env.Err)
				}
				openAIBody = env.Body
			}
			if err := providers.ValidateChat("traecode:cn", openAIBody); err != nil {
				t.Fatalf("桥接后 ValidateChat 应放行: %v body=%s", err, openAIBody)
			}
			rec := post(hNoAcct, tc.path, tc.body)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("HTTP 入口应通过校验进入选号（预期 503），实际 %d: %s", rec.Code, rec.Body)
			}
		})
	}

	// 3. 当前轮远程图片 URL 与非法 file:// URL 均在入站阶段直接 400（无需消耗选号），远程图保留 image_remote 错码。
	remoteRec := post(hNoAcct, "/v1/chat/completions", `{"model":"traecode:cn:Doubao-Seed-Code","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`)
	if remoteRec.Code != http.StatusBadRequest || !strings.Contains(remoteRec.Body.String(), "image_remote") {
		t.Fatalf("当前轮远程图应前置返回 400 image_remote，实际 %d: %s", remoteRec.Code, remoteRec.Body)
	}
	for _, bad := range []struct {
		name, path, body string
	}{
		{
			name: "OpenAI非法file协议图片",
			path: "/v1/chat/completions",
			body: `{"model":"traecode:cn:Doubao-Seed-Code","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"file:///etc/passwd"}}]}]}`,
		},
		{
			name: "Claude非法file协议图片",
			path: "/v1/messages",
			body: `{"model":"traecode:cn:Doubao-Seed-Code","max_tokens":64,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"file:///etc/passwd"}}]}]}`,
		},
		{
			name: "Responses非法file协议图片",
			path: "/v1/responses",
			body: `{"model":"traecode:cn:Doubao-Seed-Code","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"file:///etc/passwd"}]}]}`,
		},
	} {
		rec := post(h, bad.path, bad.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s 应被 400 拦截，实际 %d: %s", bad.name, rec.Code, rec.Body)
		}
	}

	// 4. 工具结果图片（含 OpenAI role=tool 直传、Claude tool_result 与 Responses function_call_output）对 traecode:cn 一律 400 拦截。
	for _, toolImg := range []struct {
		name, path, body string
	}{
		{
			name: "OpenAI工具结果图片禁止走traecode",
			path: "/v1/chat/completions",
			body: `{"model":"traecode:cn:Doubao-Seed-Code","messages":[{"role":"user","content":"看图"},{"role":"tool","tool_call_id":"call_1","content":[{"type":"image_url","image_url":{"url":"` + dataURL + `"}}]}]}`,
		},
		{
			name: "Claude工具结果图片仍禁止走traecode",
			path: "/v1/messages",
			body: `{"model":"traecode:cn:Doubao-Seed-Code","max_tokens":64,"messages":[{"role":"user","content":"看图"},{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"Read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}]}]}]}`,
		},
		{
			name: "Responses工具结果图片仍禁止走traecode",
			path: "/v1/responses",
			body: `{"model":"traecode:cn:Doubao-Seed-Code","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"看图"}]},{"type":"function_call","call_id":"fc_1","name":"Read","arguments":"{}"},{"type":"function_call_output","call_id":"fc_1","output":[{"type":"input_image","image_url":"` + dataURL + `"}]}]}`,
		},
	} {
		rec := post(h, toolImg.path, toolImg.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s 应被 400 拦截，实际 %d: %s", toolImg.name, rec.Code, rec.Body)
		}
	}
}
