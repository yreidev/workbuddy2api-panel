// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/apikeys"
	"github.com/yreidev/workbuddy2api-panel/internal/providers"
	"github.com/yreidev/workbuddy2api-panel/internal/reqlog"
)

func makeServerRaccoonJWT(exp int64) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	body, _ := json.Marshal(map[string]any{"exp": exp})
	return hdr + "." + base64.RawURLEncoding.EncodeToString(body) + ".sig"
}

func TestServerRaccoonThreeProtocolsToolsAndPermissions(t *testing.T) {
	var chats atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/web/auth/v1/user_info":
			_, _ = w.Write([]byte(`{"code":0,"data":{"id":"rac-srv-1","name":"小浣熊服务端测试","trusted_device":{"needs_bind":false}}}`))
		case "/api/web/llm/v2/model_catalog":
			_, _ = w.Write([]byte(`{"code":0,"data":{"categories":[{"type":"chat","models":[{"model_name":"raccoon-090dd3","description":"默认模型","visible":false,"thinking":true,"params":{"context_window":200000,"max_output_tokens":32768}},{"model_name":"glm-5","description":"GLM-5","visible":true,"thinking":true,"params":{"context_window":200000,"max_output_tokens":32768}}]}]}}`))
		case "/api/web/llm/v2/chat/completions":
			chats.Add(1)
			if r.Header.Get("X-Raccoon-Title") != "Box-Agent" || !strings.HasPrefix(r.Header.Get("X-Raccoon-Session-Id"), "acp-v1-") || r.Header.Get("User-Agent") != "AsyncOpenAI/Python 2.8.0" {
				t.Errorf("小浣熊推理指纹头异常: title=%q sid=%q ua=%q", r.Header.Get("X-Raccoon-Title"), r.Header.Get("X-Raccoon-Session-Id"), r.Header.Get("User-Agent"))
			}
			var req struct {
				Model      string           `json:"model"`
				Messages   []map[string]any `json:"messages"`
				Tools      []map[string]any `json:"tools"`
				ExtraBody  any              `json:"extra_body"`
				ThinkingLv string           `json:"raccoon_thinking_level"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("解析推理请求体失败: %v", err)
				w.WriteHeader(400)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			// 夹杂上游噪声空帧（仅含 provider_specific_fields / content_filters），确认三协议不泄噪且正常结束。
			fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{},\"provider_specific_fields\":{},\"content_filters\":null}]}\n\n")
			if len(req.Tools) > 0 {
				fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"tool_calls\":[{\"index\":0,\"id\":\"call_rac_1\",\"type\":\"function\",\"function\":{\"name\":\"lookup\",\"arguments\":\"{\\\"q\\\":\\\"ok\\\"}\"}}]}}]}\n\n")
				fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
			} else {
				fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"reasoning_content\":\"思考中\"}}]}\n\n")
				fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"你好小浣熊\"}}]}\n\n")
				fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
			}
			fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":6,\"total_tokens\":18}}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		default:
			t.Errorf("未预期的上游路径: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer backend.Close()

	base, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := providers.Open("", &http.Client{Transport: providerTransport{base: base}})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()

	_, err = manager.Import(context.Background(), providers.AccountInput{
		Target: "raccoon:cn",
		Groups: []string{"allowed"},
		Credential: providers.Credential{
			UID:         "rac-srv-1",
			AccessToken: makeServerRaccoonJWT(time.Now().Add(time.Hour).Unix()),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	h, keys, wbCalls := keyRig(t, "sk-admin")
	h.cfg.Providers = manager
	logs := reqlog.New(reqlog.Config{})
	defer logs.Close()
	h.cfg.RequestLog = logs

	// 1) /v1/models 列出全部模型（含 visible:false 的默认内部模型）
	racKey := createKey(t, keys, apikeys.Input{
		Name:           "raccoon-all",
		Enabled:        true,
		AllowedTargets: []string{"raccoon:cn"},
		DefaultTarget:  "raccoon:cn",
		Groups:         []string{"allowed"},
	})
	modelsReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	modelsReq.Header.Set("Authorization", "Bearer "+racKey.Secret)
	modelsResp := httptest.NewRecorder()
	h.ServeHTTP(modelsResp, modelsReq)
	if modelsResp.Code != 200 || !strings.Contains(modelsResp.Body.String(), `"raccoon:cn:raccoon-090dd3"`) || !strings.Contains(modelsResp.Body.String(), `"raccoon:cn:glm-5"`) {
		t.Fatalf("/v1/models 未返回全部小浣熊模型: code=%d body=%s", modelsResp.Code, modelsResp.Body.String())
	}

	// 2) 三协议流式与非流式正文 + 思考
	wbBeforeChat := *wbCalls
	for _, stream := range []bool{false, true} {
		for _, path := range []string{"/v1/chat/completions", "/v1/messages", "/v1/responses"} {
			var body string
			switch path {
			case "/v1/chat/completions":
				body = fmt.Sprintf(`{"model":"raccoon-090dd3","stream":%t,"messages":[{"role":"user","content":"hi"}]}`, stream)
			case "/v1/messages":
				body = fmt.Sprintf(`{"model":"raccoon:cn:raccoon-090dd3","stream":%t,"max_tokens":100,"messages":[{"role":"user","content":"hi"}]}`, stream)
			case "/v1/responses":
				body = fmt.Sprintf(`{"model":"raccoon:cn:glm-5","stream":%t,"input":[{"role":"user","content":[{"type":"input_text","text":"hi"}]}]}`, stream)
			}
			resp := post(h, path, body, "Authorization", "Bearer "+racKey.Secret)
			if resp.Code != 200 || !strings.Contains(resp.Body.String(), "你好小浣熊") {
				t.Fatalf("path=%s stream=%v 失败: code=%d body=%s", path, stream, resp.Code, resp.Body.String())
			}
			if stream && path == "/v1/messages" && !strings.Contains(resp.Body.String(), "message_stop") {
				t.Fatalf("Anthropic 流缺少 message_stop: %s", resp.Body.String())
			}
			if stream && path == "/v1/responses" && !strings.Contains(resp.Body.String(), "response.completed") {
				t.Fatalf("Responses 流缺少 response.completed: %s", resp.Body.String())
			}
		}
	}

	// 3) 工具调用（Chat Completions 与 Anthropic Messages）
	toolResp := post(h, "/v1/chat/completions", `{"model":"raccoon:cn:raccoon-090dd3","stream":false,"messages":[{"role":"user","content":"查一下"}],"tools":[{"type":"function","function":{"name":"lookup","description":"查","parameters":{"type":"object","properties":{"q":{"type":"string"}}}}}]}`, "Authorization", "Bearer "+racKey.Secret)
	if toolResp.Code != 200 || !strings.Contains(toolResp.Body.String(), `"call_rac_1"`) || !strings.Contains(toolResp.Body.String(), `"lookup"`) {
		t.Fatalf("Chat 工具调用失败: code=%d body=%s", toolResp.Code, toolResp.Body.String())
	}
	claudeToolResp := post(h, "/v1/messages", `{"model":"raccoon:cn:raccoon-090dd3","stream":true,"max_tokens":100,"messages":[{"role":"user","content":"查一下"}],"tools":[{"name":"lookup","description":"查","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}]}`, "Authorization", "Bearer "+racKey.Secret)
	if claudeToolResp.Code != 200 || !strings.Contains(claudeToolResp.Body.String(), `"call_rac_1"`) || !strings.Contains(claudeToolResp.Body.String(), `"tool_use"`) {
		t.Fatalf("Anthropic 工具调用失败: code=%d body=%s", claudeToolResp.Code, claudeToolResp.Body.String())
	}

	// 4) 权限隔离：未授权 raccoon:cn 的旧密钥不能调用
	legacyKey := createKey(t, keys, apikeys.Input{Name: "legacy-wb", Enabled: true, Models: []string{"*"}})
	before := chats.Load()
	denyResp := post(h, "/v1/chat/completions", `{"model":"raccoon:cn:raccoon-090dd3","messages":[{"role":"user","content":"hi"}]}`, "Authorization", "Bearer "+legacyKey.Secret)
	if denyResp.Code != 403 || chats.Load() != before {
		t.Fatalf("旧密钥越权访问小浣熊: code=%d body=%s", denyResp.Code, denyResp.Body.String())
	}
	if *wbCalls != wbBeforeChat {
		t.Fatalf("小浣熊推理请求不应泄漏到 WorkBuddy: before=%d after=%d", wbBeforeChat, *wbCalls)
	}
}
