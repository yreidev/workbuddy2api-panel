// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fakeJWT(exp int64, iss string) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	claims := map[string]any{"exp": exp}
	if iss != "" {
		claims["iss"] = iss
	}
	raw, _ := json.Marshal(claims)
	return hdr + "." + base64.RawURLEncoding.EncodeToString(raw) + ".sig"
}

func newTestRaccoonManager(t *testing.T, path string, handler http.HandlerFunc) (*Manager, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	m, err := Open(path, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	m.adapters["raccoon"] = &Raccoon{HTTP: srv.Client(), Base: srv.URL}
	return m, srv
}

func TestRaccoonLoopbackLoginBindDesktopRewardAndReauthKeepsDevice(t *testing.T) {
	var bindDeviceIDs []string
	var heartbeats, desktopGrants, balanceCalls atomic.Int32
	exp := time.Now().Add(2 * time.Hour).Unix()

	m, _ := newTestRaccoonManager(t, filepath.Join(t.TempDir(), "providers.json"), func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/web/auth/v1/login_with_authorization_code":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["authorization_code"] == "" {
				w.WriteHeader(400)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"access_token":    fakeJWT(exp, ""),
					"refresh_token":   fakeJWT(exp+86400, ""),
					"office_identity": "",
				},
			})
		case "/api/web/auth/v1/user_info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"id":              "900001",
					"name":            "测试小浣熊",
					"office_identity": "",
				},
			})
		case "/api/web/auth/v1/devices_current_bind":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["application"] != "desktop" || body["client_platform"] != "desktop-linux" || r.Header.Get("X-Client-Device-ID") == "" {
				t.Errorf("绑定设备请求头或请求体异常: header=%v body=%v", r.Header, body)
			}
			bindDeviceIDs = append(bindDeviceIDs, r.Header.Get("X-Client-Device-ID"))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"device_id": "dev-fixture-01", "trusted_device": true},
			})
		case "/api/web/auth/v1/devices_current_heartbeat":
			heartbeats.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"device_id": "dev-fixture-01", "trusted_device": true},
			})
		case "/api/web/desktop/v1/login/points/grant":
			if r.Header.Get("X-Client-Version") != "v1.3.2" || r.Header.Get("X-Client-Platform") != "desktop-linux" {
				t.Errorf("桌面登录领分头偏离官方: %v", r.Header)
			}
			n := desktopGrants.Add(1)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{
						"granted": true,
						"popup": map[string]any{
							"display_name": "桌面端登录奖励",
							"points":       3000,
							"source":       "desktop_login",
							"expire_at":    "2027-12-14T00:00:00+08:00",
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"granted": false, "popup": nil},
			})
		case "/api/web/points/v1/balance":
			balanceCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"available_points": 6000,
					"reward_points":    6000,
					"daily_points":     0,
					"monthly_points":   0,
					"topup_points":     0,
				},
			})
		default:
			w.WriteHeader(404)
		}
	})

	view, err := m.StartLoginWithMode("raccoon:cn", "", "", "loopback")
	if err != nil {
		t.Fatal(err)
	}
	if !view.Pending || !view.LocalCallback || !strings.Contains(view.URL, "/authorize?") || !strings.Contains(view.URL, "desktop_callback=loopback") {
		t.Fatalf("Loopback 登录启动视图异常: %+v", view)
	}
	parsed, err := url.Parse(view.URL)
	if err != nil {
		t.Fatal(err)
	}
	cbURL := parsed.Query().Get("redirect") + "?code=auth-code-1&state=" + view.State
	done, err := m.CompleteLogin(context.Background(), view.State, cbURL)
	if err != nil {
		t.Fatal(err)
	}
	if done.Pending || done.AccountID == "" {
		t.Fatalf("登录未完成: %+v", done)
	}
	if done.DesktopReward == nil || done.DesktopReward.Status != "granted" || done.DesktopReward.Points != 3000 {
		t.Fatalf("登录后未自动领取桌面端奖励: %+v", done.DesktopReward)
	}
	if heartbeats.Load() != 1 || balanceCalls.Load() != 1 {
		t.Fatalf("期望首次心跳 1 次、自动刷新额度 1 次，实际 hb=%d bal=%d", heartbeats.Load(), balanceCalls.Load())
	}
	list := m.List()
	if len(list) != 1 || list[0].Quota == nil || list[0].Quota.Snapshot == nil || list[0].Quota.Snapshot.Balance == nil || *list[0].Quota.Snapshot.Balance != 6000 {
		t.Fatalf("账号列表额度快照异常: %+v", list)
	}
	// 普通列表不得泄露敏感凭证或设备 ID。
	rawList, _ := json.Marshal(list)
	if strings.Contains(string(rawList), "dev-fixture-01") || strings.Contains(string(rawList), bindDeviceIDs[0]) {
		t.Fatalf("AccountView 泄露设备身份: %s", rawList)
	}

	// 同一账号再次授权时必须沿用原持久化 DeviceID，且桌面领分幂等返回 already_granted。
	view2, err := m.StartLoginWithMode("raccoon:cn", "", "", "loopback")
	if err != nil {
		t.Fatal(err)
	}
	parsed2, _ := url.Parse(view2.URL)
	done2, err := m.CompleteLogin(context.Background(), view2.State, parsed2.Query().Get("redirect")+"?code=auth-code-2&state="+view2.State)
	if err != nil {
		t.Fatal(err)
	}
	if done2.AccountID != done.AccountID {
		t.Fatalf("同一账号重登派发出不同 ID: %s vs %s", done2.AccountID, done.AccountID)
	}
	if len(bindDeviceIDs) != 2 || bindDeviceIDs[0] != bindDeviceIDs[1] {
		t.Fatalf("重登更换了账号持久化 DeviceID: %v", bindDeviceIDs)
	}
	if done2.DesktopReward == nil || done2.DesktopReward.Status != "already_granted" {
		t.Fatalf("第二次登录桌面奖励应幂等返回 already_granted: %+v", done2.DesktopReward)
	}
}

func TestRaccoonQRLoginFlow(t *testing.T) {
	var polls atomic.Int32
	exp := time.Now().Add(2 * time.Hour).Unix()

	m, _ := newTestRaccoonManager(t, filepath.Join(t.TempDir(), "providers.json"), func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/web/auth/v1/login_with_qrcode_code":
			n := polls.Add(1)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"status": "pending"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"status":        "success",
					"access_token":  fakeJWT(exp, ""),
					"refresh_token": fakeJWT(exp+86400, ""),
				},
			})
		case "/api/web/auth/v1/user_info":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"id": "900002", "name": "扫码号"}})
		case "/api/web/auth/v1/devices_current_bind":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"device_id": "dev-qr-01", "trusted_device": true}})
		case "/api/web/auth/v1/devices_current_heartbeat":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"device_id": "dev-qr-01", "trusted_device": true}})
		case "/api/web/desktop/v1/login/points/grant":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"granted": false}})
		default:
			w.WriteHeader(404)
		}
	})

	view, err := m.StartLoginWithMode("raccoon:cn", "", "", "qr")
	if err != nil {
		t.Fatal(err)
	}
	if view.Mode != "qr" || !strings.Contains(view.URL, "/login/mp?appname=") && !strings.Contains(view.URL, "/login/mp?code=") {
		t.Fatalf("QR 登录 URL 异常: %+v", view)
	}
	v1, err := m.CompleteLogin(context.Background(), view.State, "")
	if err != nil || !v1.Pending {
		t.Fatalf("首次轮询应为 pending: v1=%+v err=%v", v1, err)
	}
	// 绕过 2 秒轮询节流以加速单测。
	m.mu.Lock()
	m.logins[view.State].lastPoll = time.Time{}
	m.mu.Unlock()
	v2, err := m.CompleteLogin(context.Background(), view.State, "")
	if err != nil || v2.Pending || v2.AccountID == "" {
		t.Fatalf("扫码确认后应完成登录: v2=%+v err=%v", v2, err)
	}
}

func TestRaccoonModelsCatalogChatToolsThinkingAndRateLimit(t *testing.T) {
	exp := time.Now().Add(2 * time.Hour).Unix()
	var seenSessions []string
	var lastChatBody map[string]any
	var returnRateLimit atomic.Bool

	m, _ := newTestRaccoonManager(t, filepath.Join(t.TempDir(), "providers.json"), func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/web/llm/v2/model_catalog":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"categories": []any{
						map[string]any{
							"type":          "chat",
							"default_model": "raccoon-090dd3",
							"models": []any{
								map[string]any{
									"model_name":  "raccoon-090dd3",
									"description": "Raccoon",
									"visible":     false,
									"params": map[string]any{
										"context_window": 1000000,
										"raccoon_thinking": map[string]any{
											"managed":       true,
											"supported":     true,
											"can_disable":   false,
											"default_level": "level_1",
											"display_levels": []any{
												map[string]any{"label": "Minimal", "value": "level_1"},
												map[string]any{"label": "Medium", "value": "level_3"},
												map[string]any{"label": "Max", "value": "level_5"},
											},
										},
									},
								},
								map[string]any{
									"model_name":  "sn-sensenova-6-9-flash",
									"description": "SenseNova 6.9 Flash",
									"visible":     true,
									"params": map[string]any{
										"context_window": 1000000,
										"raccoon_thinking": map[string]any{
											"managed":       true,
											"supported":     true,
											"can_disable":   true,
											"default_level": "off",
											"display_levels": []any{
												map[string]any{"label": "Low", "value": "level_1"},
												map[string]any{"label": "High", "value": "level_3"},
												map[string]any{"label": "Max", "value": "level_5"},
											},
										},
									},
								},
							},
						},
					},
				},
			})
		case "/api/web/llm/v2/chat/completions":
			if r.Header.Get("User-Agent") != raccoonAgentUA ||
				r.Header.Get("x-client-name") != raccoonClientName ||
				r.Header.Get("x-client-version") != "v1.3.2" ||
				r.Header.Get("X-RACCOON-Title") != "Box-Agent" ||
				!strings.HasPrefix(r.Header.Get("X-RACCOON-Session-ID"), "acp-v1-") ||
				r.Header.Get("X-Stainless-Raw-Response") != "true" {
				t.Errorf("推理请求头偏离官方 box-agent 指纹: %v", r.Header)
			}
			seenSessions = append(seenSessions, r.Header.Get("X-RACCOON-Session-ID"))
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &lastChatBody)
			if returnRateLimit.Load() {
				w.WriteHeader(429)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 200109, "message": "rate limited"})
				return
			}
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			flusher, _ := w.(http.Flusher)
			chunks := []string{
				`data: {"id":"resp_1","object":"chat.completion.chunk","created":1797250015,"model":"raccoon-090dd3","choices":[{"index":0,"delta":{"role":"assistant","content":"OK"}}]}`,
				// 官方返回的纯元数据扩展帧，应被过滤器丢弃、不得漏给客户端
				`data: {"id":"resp_1","object":"chat.completion.chunk","created":1797250015,"model":"raccoon-090dd3","choices":[{"index":0,"delta":{"provider_specific_fields":{"phase":"final_answer"}}}]}`,
				`data: {"id":"resp_1","object":"chat.completion.chunk","created":1797250015,"model":"raccoon-090dd3","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_code","arguments":"{\"k\":\"v\"}"}}]}}]}`,
				`data: {"id":"resp_1","object":"chat.completion.chunk","created":1797250015,"model":"raccoon-090dd3","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
				`data: {"id":"resp_1","object":"chat.completion.chunk","created":1797250015,"model":"raccoon-090dd3","choices":[],"usage":{"prompt_tokens":14,"completion_tokens":5,"total_tokens":19}}`,
				`data: [DONE]`,
			}
			for _, c := range chunks {
				_, _ = fmt.Fprintf(w, "%s\n\n", c)
				if flusher != nil {
					flusher.Flush()
				}
			}
		default:
			w.WriteHeader(404)
		}
	})

	id, err := m.Import(context.Background(), AccountInput{
		Target: "raccoon:cn",
		Name:   "测试小浣熊",
		Credential: Credential{
			AccessToken:  fakeJWT(exp, ""),
			RefreshToken: fakeJWT(exp+86400, ""),
			ExpiresAt:    exp,
			UID:          "900003",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	models, err := m.Models(context.Background(), id, "raccoon:cn", true)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, md := range models {
		ids = append(ids, md.ID)
	}
	if !slices.Contains(ids, "raccoon-090dd3") || !slices.Contains(ids, "sn-sensenova-6-9-flash") {
		t.Fatalf("目录未保留内部默认与公开模型: %v", ids)
	}

	// 1) 验证思考档位规范化（can_disable=false 时 off 兜底 level_1）+ 噪声帧过滤 + 工具调用 + usage
	var emitted []map[string]any
	res, err := m.Execute(context.Background(), Request{
		Target:    "raccoon:cn",
		Model:     "raccoon-090dd3",
		Session:   "sticky-sess-1",
		RequestID: "req-1",
		Body:      []byte(`{"model":"raccoon:cn:raccoon-090dd3","messages":[{"role":"developer","content":"sys"},{"role":"user","content":"hi"}],"reasoning_effort":"off"}`),
	}, func(frame map[string]any) error {
		emitted = append(emitted, frame)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.TokensKnown || res.PromptTokens != 14 || res.CompletionTokens != 5 {
		t.Fatalf("token 计量异常: %+v", res)
	}
	if lastChatBody["raccoon_thinking_level"] != "level_1" {
		t.Fatalf("can_disable=false 模型应将 off 兜底到 level_1，实际=%v", lastChatBody["raccoon_thinking_level"])
	}
	if _, stillHas := lastChatBody["reasoning_effort"]; stillHas {
		t.Fatalf("已转换为 raccoon_thinking_level 后不应残留 reasoning_effort")
	}
	if msgs, _ := lastChatBody["messages"].([]any); len(msgs) != 2 || object(msgs[0])["role"] != "system" {
		t.Fatalf("developer 角色未映射为 system: %v", lastChatBody["messages"])
	}
	for _, f := range emitted {
		raw, _ := json.Marshal(f)
		if strings.Contains(string(raw), "provider_specific_fields") {
			t.Fatalf("向客户端泄露了内部元数据帧: %s", raw)
		}
	}

	// 2) 同粘性会话再次调用复用同一 X-RACCOON-Session-ID，且 reasoning_effort=high 就近向上对齐到 level_5（该模型支持 level_1/level_3/level_5）
	_, err = m.Execute(context.Background(), Request{
		Target:    "raccoon:cn",
		Model:     "raccoon-090dd3",
		Session:   "sticky-sess-1",
		RequestID: "req-2",
		Body:      []byte(`{"model":"raccoon:cn:raccoon-090dd3","messages":[{"role":"user","content":"next"}],"reasoning_effort":"high"}`),
	}, func(map[string]any) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(seenSessions) != 2 || seenSessions[0] != seenSessions[1] {
		t.Fatalf("同一粘性会话未复用 X-RACCOON-Session-ID: %v", seenSessions)
	}
	if lastChatBody["raccoon_thinking_level"] != "level_5" {
		t.Fatalf("high(level_4) 在 [level_1,level_3,level_5] 中应向上对齐到 level_5，实际=%v", lastChatBody["raccoon_thinking_level"])
	}

	// 3) 429 / 200109 触发账号冷却，不原地死循环重试
	returnRateLimit.Store(true)
	_, err = m.Execute(context.Background(), Request{
		Target:    "raccoon:cn",
		Model:     "raccoon-090dd3",
		RequestID: "req-3",
		Body:      []byte(`{"model":"raccoon:cn:raccoon-090dd3","messages":[{"role":"user","content":"hi"}]}`),
	}, func(map[string]any) error { return nil })
	if err == nil {
		t.Fatal("429 限流应返回错误")
	}
	if list := m.List(); len(list) != 1 || list[0].CoolUntil.IsZero() {
		t.Fatalf("429/200109 未触发账号冷却: %+v", list)
	}
}

func TestRaccoonManualMobileRewardAndKeepalive(t *testing.T) {
	exp := time.Now().Add(2 * time.Hour).Unix()
	var bindCalls, mobileCalls, heartbeats atomic.Int32
	var mobileHeaders http.Header

	m, _ := newTestRaccoonManager(t, filepath.Join(t.TempDir(), "providers.json"), func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/web/auth/v1/devices_current_bind":
			bindCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"device_id": "dev-keep-1", "trusted_device": true}})
		case "/api/web/auth/v1/devices_current_heartbeat":
			heartbeats.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"device_id": "dev-keep-1", "trusted_device": true}})
		case "/api/web/mobile/v1/login/points/grant":
			mobileCalls.Add(1)
			mobileHeaders = r.Header.Clone()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"granted": true,
					"popup": map[string]any{
						"display_name": "移动端登录奖励",
						"points":       3000,
						"source":       "mobile_login",
						"expire_at":    "2027-12-14T20:00:00+08:00",
					},
				},
			})
		case "/api/web/points/v1/balance":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"available_points": 9000, "reward_points": 9000},
			})
		default:
			w.WriteHeader(404)
		}
	})

	// 另导入一个非小浣熊号以校验错误类型。
	qoderID, err := m.Import(context.Background(), AccountInput{
		Target: "qoder:cn",
		Name:   "Qoder测试号",
		Credential: Credential{
			AccessToken: "q-tok",
			ExpiresAt:   exp,
			UID:         "q-uid-1",
			UserType:    "free",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ClaimRaccoonMobileReward(context.Background(), qoderID); !errors.Is(err, ErrMobileRewardUnsupported) {
		t.Fatalf("非小浣熊号应返回 ErrMobileRewardUnsupported，实际: %v", err)
	}

	id, err := m.Import(context.Background(), AccountInput{
		Target: "raccoon:cn",
		Name:   "小浣熊测试号",
		Credential: Credential{
			AccessToken:     fakeJWT(exp, ""),
			RefreshToken:    fakeJWT(exp+86400, ""),
			ExpiresAt:       exp,
			UID:             "900004",
			DeviceID:        "11111111-1111-4111-8111-111111111111",
			TrustedDeviceID: "dev-desktop-fixed",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	reward, err := m.ClaimRaccoonMobileReward(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if reward.Status != "granted" || reward.Points != 3000 || reward.Source != "mobile_login" {
		t.Fatalf("移动端奖励结果异常: %+v", reward)
	}
	if bindCalls.Load() != 0 {
		t.Fatalf("手动领移动奖励不应触碰桌面端 devices_current_bind，实际调用 %d 次", bindCalls.Load())
	}
	if mobileHeaders.Get("X-Client-Platform") != "app-android" ||
		mobileHeaders.Get("X-Client-Version") != "v1.1.4" ||
		mobileHeaders.Get("Origin") != "https://localhost" ||
		mobileHeaders.Get("X-Requested-With") != raccoonMobileAppID ||
		mobileHeaders.Get("X-Client-Device-ID") == "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("移动端领奖请求头异常或混用了桌面 DeviceID: %v", mobileHeaders)
	}
	list := m.List()
	var gotView *AccountView
	for i := range list {
		if list[i].ID == id {
			gotView = &list[i]
		}
	}
	if gotView == nil || gotView.MobileReward == nil || gotView.MobileReward.Status != "granted" ||
		gotView.Quota == nil || gotView.Quota.Snapshot == nil || *gotView.Quota.Snapshot.Balance != 9000 {
		t.Fatalf("领奖后未持久化奖励状态或自动刷新额度: %+v", gotView)
	}

	// 验证低频保活心跳
	m.RunRaccoonKeepalive(context.Background(), false)
	if heartbeats.Load() != 1 {
		t.Fatalf("期望保活心跳 1 次，实际 %d", heartbeats.Load())
	}
}

func TestRaccoonRefreshAndIAMReject(t *testing.T) {
	newExp := time.Now().Add(4 * time.Hour).Unix()
	m, _ := newTestRaccoonManager(t, filepath.Join(t.TempDir(), "providers.json"), func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/web/auth/v1/refresh":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"access_token":  fakeJWT(newExp, ""),
					"refresh_token": fakeJWT(newExp+86400, ""),
				},
			})
		case "/api/web/auth/v1/user_info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"id": "900005", "name": "刷新测试号"},
			})
		default:
			w.WriteHeader(404)
		}
	})
	id, err := m.Import(context.Background(), AccountInput{
		Target: "raccoon:cn",
		Credential: Credential{
			AccessToken:  fakeJWT(time.Now().Add(time.Hour).Unix(), ""),
			RefreshToken: "old-refresh",
			ExpiresAt:    time.Now().Add(time.Hour).Unix(),
			UID:          "900005",
			DeviceID:     "22222222-2222-4222-8222-222222222222",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 强制即将过期触发刷新，确认原 DeviceID 不变。
	m.data.Accounts[0].Credential.ExpiresAt = 1
	fresh, err := m.credential(context.Background(), id, "raccoon:cn")
	if err != nil {
		t.Fatal(err)
	}
	if fresh.DeviceID != "22222222-2222-4222-8222-222222222222" || fresh.ExpiresAt != newExp {
		t.Fatalf("刷新后设备身份或新过期时间异常: %+v", fresh)
	}

	// IAM Token 不允许自动刷新
	r := m.adapters["raccoon"].(*Raccoon)
	if _, err := r.Refresh(context.Background(), "raccoon:cn", Credential{
		AccessToken: fakeJWT(1, "https://xiaohuanxiong.com/iam"),
		TokenKind:   "iam",
	}); err == nil {
		t.Fatal("企业 IAM Token 应拒绝自动刷新")
	}
}

func TestRaccoonReviewRegressions(t *testing.T) {
	exp := time.Now().Add(2 * time.Hour).Unix()
	var mobileGrantCalls atomic.Int32
	var chatMode atomic.Int32 // 0=empty-delta+200109, 1=http200-json-200109, 2=done-without-finish
	var lastChatReq map[string]any
	var mu sync.Mutex
	storePath := filepath.Join(t.TempDir(), "providers.json")

	m, _ := newTestRaccoonManager(t, storePath, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/web/auth/v1/user_info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"id": "900010", "name": "回归号", "office_identity": "personal"},
			})
		case "/api/web/llm/v2/model_catalog":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"categories": []any{map[string]any{
						"type": "chat",
						"models": []any{
							map[string]any{
								"model_name": "unsorted-think",
								"params": map[string]any{
									"raccoon_thinking": map[string]any{
										"managed":     true,
										"supported":   true,
										"can_disable": false,
										"display_levels": []any{
											map[string]any{"value": "level_4"},
											map[string]any{"value": "level_2"},
										},
									},
								},
							},
							map[string]any{
								"model_name": "no-think",
								"params": map[string]any{
									"raccoon_thinking": map[string]any{
										"managed":   false,
										"supported": false,
									},
								},
							},
						},
					}},
				},
			})
		case "/api/web/llm/v2/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastChatReq = body
			mu.Unlock()
			switch chatMode.Load() {
			case 0:
				// 空字符串 content 不得触发 Started=true，随后遇到 200109 应返回可重试 429。
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\",\"reasoning_content\":\"\"}}]}\n\n")
				_, _ = fmt.Fprint(w, "data: {\"code\":200109,\"message\":\"rate limited\"}\n\n")
			case 1:
				// HTTP 200 + application/json 业务错码 200109 应按限流错误解析。
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"code":200109,"message":"busy"}`)
			case 2:
				// 有正文但漏发 finish_reason 时，[DONE] 应兜底补发 stop。
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"code\":\"\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello\"}}]}\n\n")
				_, _ = fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\n")
				_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			}
		case "/api/web/mobile/v1/login/points/grant":
			mobileGrantCalls.Add(1)
			time.Sleep(40 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"granted": true,
					"popup":   map[string]any{"points": 3000, "source": "mobile_login"},
				},
			})
		case "/api/web/points/v1/balance":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"available_points": 6000, "reward_points": 6000},
			})
		default:
			w.WriteHeader(404)
		}
	})

	// 1) 无 UID 重导入已有账号时必须保留原有持久化设备画像，且个人号清空旧 OrgCode。
	origDev := "33333333-3333-4333-8333-333333333333"
	id, err := m.Import(context.Background(), AccountInput{
		Target: "raccoon:cn",
		Credential: Credential{
			AccessToken:     fakeJWT(exp, ""),
			RefreshToken:    "rt-old",
			UID:             "900010",
			DeviceID:        origDev,
			TrustedDeviceID: "td-orig-1",
			MachineOS:       "macos",
			MachineType:     "arm64",
			OSVersion:       "14.5.0",
			MachineHostname: "studio-mac",
			OrgCode:         "old-org",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	id2, err := m.Import(context.Background(), AccountInput{
		Target: "raccoon:cn",
		Credential: Credential{
			AccessToken:  fakeJWT(exp+3600, ""),
			RefreshToken: "rt-brand-new",
			// 刻意不传 UID 和设备字段，模拟重导入官方 auth.json。
		},
	})
	if err != nil || id2 != id {
		t.Fatalf("无 UID 重导入失败: id2=%s err=%v", id2, err)
	}
	gotCred := m.data.Accounts[0].Credential
	if gotCred.DeviceID != origDev || gotCred.TrustedDeviceID != "td-orig-1" || gotCred.MachineOS != "macos" || gotCred.MachineType != "arm64" || gotCred.MachineHostname != "studio-mac" {
		t.Fatalf("无 UID 重导入覆盖了原有设备画像: %+v", gotCred)
	}
	if gotCred.OrgCode != "" {
		t.Fatalf("user_info 返回 personal 后应清空旧 OrgCode，实际=%q", gotCred.OrgCode)
	}

	// 2) decodeRaccoonAuthData 从 iam 切回 jwt 与无 exp 时更新过期时间。
	switched, err := decodeRaccoonAuthData(Credential{
		TokenKind: "iam",
		ExpiresAt: 1,
		OrgCode:   "old-org",
	}, map[string]any{
		"access_token":    "opaque-non-jwt-token",
		"refresh_token":   "rt-1",
		"office_identity": "personal",
	})
	if err != nil || switched.TokenKind != "jwt" || switched.ExpiresAt <= time.Now().Unix() || switched.OrgCode != "" {
		t.Fatalf("decodeRaccoonAuthData 状态切换残留脏字段: %+v err=%v", switched, err)
	}

	// 3) 乱序 display_levels 正确排序 + 不支持思考的模型剥离思考字段。
	chatMode.Store(2)
	res, err := m.Execute(context.Background(), Request{
		Target:    "raccoon:cn",
		Model:     "unsorted-think",
		Session:   "s-sort",
		RequestID: "r-sort",
		Body:      []byte(`{"model":"raccoon:cn:unsorted-think","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"off"}`),
	}, func(map[string]any) error { return nil })
	if err != nil || !res.TokensKnown {
		t.Fatalf("[DONE] 兜底补 stop 或空字符串 code 处理失败: res=%+v err=%v", res, err)
	}
	mu.Lock()
	if lastChatReq["raccoon_thinking_level"] != "level_2" {
		t.Fatalf("乱序 display_levels 应先升序再选最低档 level_2，实际=%v", lastChatReq["raccoon_thinking_level"])
	}
	mu.Unlock()

	_, err = m.Execute(context.Background(), Request{
		Target:    "raccoon:cn",
		Model:     "no-think",
		Session:   "s-nothink",
		RequestID: "r-nothink",
		Body:      []byte(`{"model":"raccoon:cn:no-think","messages":[{"role":"user","content":"hi"}],"raccoon_thinking_level":"LEVEL_9","reasoning_effort":"high"}`),
	}, func(map[string]any) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if _, has1 := lastChatReq["raccoon_thinking_level"]; has1 {
		t.Fatalf("不支持思考的模型应剥离 raccoon_thinking_level: %v", lastChatReq["raccoon_thinking_level"])
	}
	if _, has2 := lastChatReq["reasoning_effort"]; has2 {
		t.Fatalf("不支持思考的模型应剥离 reasoning_effort: %v", lastChatReq["reasoning_effort"])
	}
	mu.Unlock()

	// 4) 空字符串 delta 不应置 Started=true；HTTP 200 JSON 200109 返回 429 可重试。
	for _, mode := range []int32{0, 1} {
		chatMode.Store(mode)
		m.running[id].coolUntil = time.Time{}
		res, err := m.Execute(context.Background(), Request{
			Target:    "raccoon:cn",
			Model:     "no-think",
			Session:   fmt.Sprintf("s-mode-%d", mode),
			RequestID: fmt.Sprintf("r-mode-%d", mode),
			Body:      []byte(`{"model":"raccoon:cn:no-think","messages":[{"role":"user","content":"hi"}]}`),
		}, func(map[string]any) error { return nil })
		var uerr *Error
		if !errors.As(err, &uerr) || uerr.Status != http.StatusTooManyRequests || res.Started {
			t.Fatalf("mode=%d 预期 Started=false 且返回 429，实际 started=%v err=%v", mode, res.Started, err)
		}
	}

	// 5) 并发 ClaimRaccoonMobileReward 单飞合并，只打 1 次上游。
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = m.ClaimRaccoonMobileReward(context.Background(), id)
		}(i)
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("并发领分[%d]失败: %v", i, e)
		}
	}
	if mobileGrantCalls.Load() != 1 {
		t.Fatalf("并发移动端领分未单飞合并，上游调用次数=%d", mobileGrantCalls.Load())
	}

	// 6) 过期 IAM 令牌触发 m.credential 不得写入 .refresh- 保护文件。
	if !isRaccoonIAMToken("iam_test_prefix_token") {
		t.Fatal("应防卫性识别 iam_ 前缀令牌")
	}
	iamID, err := m.Import(context.Background(), AccountInput{
		Target: "raccoon:cn",
		Credential: Credential{
			AccessToken: fakeJWT(time.Now().Add(time.Hour).Unix(), "https://xiaohuanxiong.com/iam"),
			UID:         "900011",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.data.Accounts {
		if m.data.Accounts[i].ID == iamID {
			m.data.Accounts[i].Credential.ExpiresAt = 1
		}
	}
	if _, err := m.credential(context.Background(), iamID, "raccoon:cn"); err == nil {
		t.Fatal("过期 IAM 令牌应返回错误")
	}
	guardPath := filepath.Join(filepath.Dir(storePath), ".refresh-"+iamID)
	if _, statErr := os.Stat(guardPath); !os.IsNotExist(statErr) {
		t.Fatalf("过期 IAM 令牌不应写入刷新保护文件 %s", guardPath)
	}
	if m.running[iamID].blocked {
		t.Fatal("过期 IAM 令牌不应被误置为刷新保护 blocked")
	}
}

// TestRaccoonImageValidationAndChatPassthrough 验证商汤小浣熊通道的图片输入校验与透传：
//  1. ValidateChat("raccoon:cn", ...) 放行合法的 data:image/...;base64,... 与 http(s):// image_url，
//     同时拒绝缺失 url、非 base64 data URI、file:// 或其他多模态段；
//  2. Trae / Qoder 仍严格保持纯文本拦截，不受影响；
//  3. Manager.Execute 将含文本与 image_url 的 messages 完整透传到 /api/web/llm/v2/chat/completions。
func TestRaccoonImageValidationAndChatPassthrough(t *testing.T) {
	validBodies := []string{
		`{"messages":[{"role":"user","content":[{"type":"text","text":"看看图里有什么"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,/9j/4AAQ","detail":"high"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/chart.png","detail":"auto"}}]}]}`,
	}
	for _, body := range validBodies {
		if err := ValidateChat("raccoon:cn", []byte(body)); err != nil {
			t.Fatalf("合法小浣熊图片请求应放行，body=%s err=%v", body, err)
		}
	}

	invalidBodies := []string{
		`{"messages":[{"role":"user","content":[{"type":"image_url"}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":""}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png,raw"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,   "}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"file:///etc/passwd"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png","detail":123}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"abc"}}]}]}`,
	}
	for _, body := range invalidBodies {
		if err := ValidateChat("raccoon:cn", []byte(body)); err == nil {
			t.Fatalf("非法小浣熊多模态请求应被拒绝，body=%s", body)
		}
	}

	// 其他未开放图片的多平台仍保持纯文本限制（traecode:cn 已另行开放用户消息 base64 image_url）。
	for _, target := range []string{"traework:cn", "qoder:cn", "qoder:global"} {
		if err := ValidateChat(target, []byte(validBodies[0])); err == nil {
			t.Fatalf("%s 不应放行图片请求", target)
		}
	}

	var gotBody map[string]any
	m, _ := newTestRaccoonManager(t, filepath.Join(t.TempDir(), "providers.json"), func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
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
									"description": "Kimi K3",
									"tags":        []any{"vision", "code"},
									"params":      map[string]any{"context_window": 256000},
								},
								map[string]any{
									"model_name":  "sn-kimi-k3-text-only",
									"description": "Kimi K3 Text",
									"tags":        []any{"code"},
									"params":      map[string]any{"context_window": 256000},
								},
								map[string]any{
									"model_name":  "sn-deepseek-v4.1-flash",
									"description": "DeepSeek Flash",
									"params":      map[string]any{"context_window": 128000},
								},
								map[string]any{
									"model_name":  "sn-deepseek-v4-pro",
									"description": "DeepSeek Pro",
									"params":      map[string]any{"context_window": 128000},
								},
								map[string]any{
									"model_name":   "custom-explicit-vision",
									"description":  "Custom Vision",
									"tags":         []any{},
									"capabilities": map[string]any{"image_input": true},
									"params":       map[string]any{"context_window": 128000},
								},
							},
						},
					},
				},
			})
		case "/api/web/llm/v2/chat/completions":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"id\":\"cmpl-img\",\"object\":\"chat.completion.chunk\",\"model\":\"sn-kimi-k3\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"看到了一张测试图\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	})
	if _, err := m.Import(context.Background(), AccountInput{
		Target: "raccoon:cn",
		Credential: Credential{
			AccessToken: fakeJWT(time.Now().Add(time.Hour).Unix(), "https://xiaohuanxiong.com"),
			UID:         "u-vision-1",
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 验证目录视觉能力解析与 CatalogDetails 输出。
	details, errs := m.CatalogDetails(context.Background(), nil, true)
	if len(errs) != 0 {
		t.Fatalf("CatalogDetails errors=%v", errs)
	}
	byID := map[string]map[string]any{}
	for _, d := range details {
		byID[text(d["id"])] = d
	}
	wantVision := map[string]bool{
		"raccoon:cn:sn-kimi-k3":             true,  // tags 含 vision
		"raccoon:cn:sn-kimi-k3-text-only":   false, // tags 不含 vision 覆盖白名单
		"raccoon:cn:sn-deepseek-v4.1-flash": true,  // 缺 tags 回落官方视觉白名单
		"raccoon:cn:sn-deepseek-v4-pro":     false, // 纯文本模型不误判视觉
		"raccoon:cn:custom-explicit-vision": true,  // 显式 capabilities.image_input=true 最优先
	}
	for id, want := range wantVision {
		entry := byID[id]
		if entry == nil {
			t.Fatalf("缺少模型条目 %s", id)
		}
		got := entry["supports_images"] == true
		if got != want {
			t.Fatalf("%s supports_images=%v want=%v (entry=%v)", id, got, want, entry)
		}
		mods, _ := entry["modalities"].(map[string][]string)
		hasImgMod := slices.Contains(mods["input"], "image")
		if hasImgMod != want {
			t.Fatalf("%s modalities=%v want image=%v", id, mods, want)
		}
	}

	// 验证带图对话原样透传 image_url 到上游。
	var textOut strings.Builder
	_, err := m.Execute(context.Background(), Request{
		Target: "raccoon:cn",
		Model:  "sn-kimi-k3",
		Body:   []byte(`{"model":"raccoon:cn:sn-kimi-k3","messages":[{"role":"user","content":[{"type":"text","text":"描述图片"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}]}`),
	}, func(frame map[string]any) error {
		if choices, ok := frame["choices"].([]any); ok && len(choices) > 0 {
			delta := object(object(choices[0])["delta"])
			textOut.WriteString(text(delta["content"]))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("带图对话失败: %v", err)
	}
	if textOut.String() != "看到了一张测试图" {
		t.Fatalf("输出文本不符: %q", textOut.String())
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("上游 messages=%v", gotBody["messages"])
	}
	parts, _ := object(msgs[0])["content"].([]any)
	if len(parts) != 2 || text(object(parts[1])["type"]) != "image_url" ||
		text(object(object(parts[1])["image_url"])["url"]) != "data:image/png;base64,iVBORw0KGgo=" {
		t.Fatalf("上游未完整收到 image_url 段: %#v", parts)
	}
}

func TestNormalizeRaccoonMessagesToolImageRelay(t *testing.T) {
	// 并行两个 tool 消息含图 + 紧随其后的 user 文本，应保持 assistant -> tool -> tool -> user（合并图+文）的合法顺序。
	in := []any{
		map[string]any{"role": "developer", "content": "sys"},
		map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{"id": "c1"}, map[string]any{"id": "c2"}}},
		map[string]any{"role": "tool", "tool_call_id": "c1", "content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAA="}},
		}},
		map[string]any{"role": "tool", "tool_call_id": "c2", "content": []any{
			map[string]any{"type": "text", "text": "第二张图说明"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/jpeg;base64,BBB="}},
		}},
		map[string]any{"role": "user", "content": "请对比这两张图"},
	}
	out := normalizeRaccoonMessages(in)
	if len(out) != 5 {
		t.Fatalf("期望 5 条消息，实际 %d: %#v", len(out), out)
	}
	if text(object(out[0])["role"]) != "system" {
		t.Fatalf("developer 未映射为 system: %#v", out[0])
	}
	if got := object(out[2])["content"]; got != raccoonToolImagePlaceholder {
		t.Fatalf("纯图 tool 消息应填占位文本: %#v", got)
	}
	if got := object(out[3])["content"]; got != "第二张图说明" {
		t.Fatalf("图文混合 tool 消息应保留文本为字符串: %#v", got)
	}
	userMsg := object(out[4])
	if text(userMsg["role"]) != "user" {
		t.Fatalf("并行 tool 后应紧跟 user: %#v", userMsg)
	}
	parts, _ := userMsg["content"].([]any)
	if len(parts) != 4 ||
		text(object(parts[0])["text"]) != raccoonToolImageRelayNotice ||
		text(object(object(parts[1])["image_url"])["url"]) != "data:image/png;base64,AAA=" ||
		text(object(object(parts[2])["image_url"])["url"]) != "data:image/jpeg;base64,BBB=" ||
		text(object(parts[3])["text"]) != "请对比这两张图" {
		t.Fatalf("中继后 user 消息内容段不符: %#v", parts)
	}

	// tool 结尾无后续 user 时，应在末尾插入一条新 user 消息携带中继图片。
	tailOnly := normalizeRaccoonMessages([]any{
		map[string]any{"role": "tool", "tool_call_id": "c3", "content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/a.png"}},
		}},
	})
	if len(tailOnly) != 2 || text(object(tailOnly[1])["role"]) != "user" {
		t.Fatalf("末尾 tool 含图未追加 user 中继消息: %#v", tailOnly)
	}
}
