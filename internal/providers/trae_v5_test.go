// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

func testUnsealV5(t *testing.T, body, pin, at string) map[string]any {
	t.Helper()
	baseKey, err := hex.DecodeString(traeV5BaseKeyHex)
	if err != nil {
		t.Fatal(err)
	}
	salt, err := hex.DecodeString(pin)
	if err != nil || len(salt) != 8 {
		t.Fatalf("pin 无效: %q (%v)", pin, err)
	}
	key := make([]byte, 32)
	copy(key, baseKey)
	for i := 0; i < 8; i++ {
		key[i] ^= salt[i]
	}
	blob, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if err != nil || len(blob) < 28 {
		t.Fatalf("密文无效: len=%d err=%v", len(blob), err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := aead.Open(nil, blob[:12], blob[12:], []byte(at))
	if err != nil {
		t.Fatalf("解密失败: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(plain, &out); err != nil {
		t.Fatalf("明文非 JSON: %v", err)
	}
	return out
}

func TestTraeV5SealRoundTrip(t *testing.T) {
	orig := map[string]any{"hello": "world", "nested": map[string]any{"n": float64(42)}}
	raw, _ := json.Marshal(orig)
	sealed, err := sealV5(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(sealed.Pin) != 16 || sealed.At == "" || sealed.Body == "" {
		t.Fatalf("封装字段不完整: %+v", sealed)
	}
	got := testUnsealV5(t, sealed.Body, sealed.Pin, sealed.At)
	if text(got["hello"]) != "world" || number(object(got["nested"])["n"]) != 42 {
		t.Fatalf("解密往返不一致: %+v", got)
	}
}

func TestTraeV5TextReasoningHeadersAndPromptNoDuplicate(t *testing.T) {
	var seenBody map[string]any
	var seenHeader http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != traeV5GeneratePath {
			t.Errorf("意外路径: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		seenHeader = r.Header.Clone()
		raw, _ := io.ReadAll(r.Body)
		seenBody = testUnsealV5(t, string(raw), r.Header.Get("X-Request-Pin"), r.Header.Get("X-Requested-At"))
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: context_config\ndata: {\"context_id\":\"ctx-1\"}\n\n")
		fmt.Fprint(w, "event: reasoning_delta\ndata: {\"delta\":\"先思考\"}\n\n")
		fmt.Fprint(w, "event: output_text_delta\ndata: {\"delta\":\"你好\"}\n\n")
		fmt.Fprint(w, "event: output_text_delta\ndata: {\"delta\":\"世界\"}\n\n")
		fmt.Fprint(w, "event: token_usage\ndata: {\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\n")
		// 验证上游在 request_completion 后直接 EOF（无 done 事件）也能正常完成。
		fmt.Fprint(w, "event: request_completion\ndata: {\"status\":\"completed\",\"finish_reason\":\"end_turn\"}\n\n")
	}))
	defer srv.Close()

	tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL}
	cred := Credential{AccessToken: "fixture-tok", UID: "u-1", DeviceID: "1234567890123456", MachineID: "m-1"}
	body := `{"messages":[{"role":"system","content":"你是助手"},{"role":"user","content":"独一无二的用户问题"}]}`

	var textBuf, reasonBuf strings.Builder
	var finish string
	var gotPrompt, gotComp int64
	err := tr.Chat(context.Background(), "traecode:cn", cred, Model{ID: "doubao-seed-code"}, []byte(body), "sess-1", func(frame map[string]any) error {
		if u := object(frame["usage"]); u != nil {
			gotPrompt = number(u["prompt_tokens"])
			gotComp = number(u["completion_tokens"])
		}
		if choices, ok := frame["choices"].([]any); ok && len(choices) > 0 {
			ch := object(choices[0])
			if d := object(ch["delta"]); d != nil {
				textBuf.WriteString(text(d["content"]))
				reasonBuf.WriteString(text(d["reasoning_content"]))
			}
			if fr, ok := ch["finish_reason"].(string); ok && fr != "" {
				finish = fr
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("v5Chat 失败: %v", err)
	}
	if textBuf.String() != "你好世界" || reasonBuf.String() != "先思考" || finish != "stop" || gotPrompt != 10 || gotComp != 5 {
		t.Fatalf("输出/用量异常: text=%q reason=%q finish=%q usage=%d/%d", textBuf.String(), reasonBuf.String(), finish, gotPrompt, gotComp)
	}
	// 确认 Linux TTNet 请求头一致性，不出现 Windows/83DG。
	if !strings.Contains(seenHeader.Get("User-Agent"), "Cronet/TTNetVersion:") ||
		seenHeader.Get("Accept-Encoding") != "gzip, deflate" ||
		seenHeader.Get("X-Device-Type") != "linux" ||
		seenHeader.Get("X-OS-Version") != "Linux" ||
		seenHeader.Get("X-Lscbd-Platform") != "linux" ||
		seenHeader.Get("X-Device-Brand") != "" ||
		seenHeader.Get("X-Ide-Version") != traeVersion ||
		seenHeader.Get("X-Ide-Version-Code") != traeV5VersionCode ||
		seenHeader.Get("X-Harness") != "1" {
		t.Fatalf("V5 请求头未与 Linux TTNet 对齐: %v", seenHeader)
	}
	rc := object(seenBody["run_context"])
	agent := object(rc["agent"])
	if text(agent["agent_type"]) != traeV5AgentType || text(agent["config_name"]) != "doubao-seed-code" || number(agent["mode_type"]) != traeV5ModeType {
		t.Fatalf("agent 字段错误: %+v", agent)
	}
	// 验证 prompt 不把最后一条 user 消息重复拼两遍。
	msgs := object(object(seenBody["input"])["user_message"])["messages"].([]any)
	promptText := text(object(msgs[0])["text_content"])
	if c := strings.Count(promptText, "独一无二的用户问题"); c != 1 {
		t.Fatalf("prompt 不应重复拼接 user 消息: count=%d prompt=%q", c, promptText)
	}
}

func TestTraeV5BuildPromptToolTailNoStaleUser(t *testing.T) {
	src := map[string]any{
		"messages": []any{
			map[string]any{"role": "user", "content": "请先读文件"},
			map[string]any{
				"role": "assistant",
				"tool_calls": []any{
					map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "Read", "arguments": `{"path":"a.go"}`}},
				},
			},
			map[string]any{"role": "tool", "tool_call_id": "call_1", "content": "package main"},
		},
	}
	_, prompt := buildV5Prompt(src, false)
	if strings.Count(prompt, "请先读文件") != 1 {
		t.Fatalf("工具结果尾部不应再次粘贴旧 user 指令: %q", prompt)
	}
	if !strings.HasSuffix(strings.TrimSpace(prompt), "Tool result(call_1): package main") {
		t.Fatalf("prompt 应以最新工具结果收尾: %q", prompt)
	}
}

func TestTraeV5ToolSearchInvokeAndDeferExecute(t *testing.T) {
	var genRounds, invokeCalls atomic.Int32
	var seenMCPDesc string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := testUnsealV5(t, string(raw), r.Header.Get("X-Request-Pin"), r.Header.Get("X-Requested-At"))
		switch r.URL.Path {
		case traeV5GeneratePath:
			n := genRounds.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			if n == 1 {
				rc := object(body["run_context"])
				caps := object(rc["capabilities"])
				if tools, ok := caps["mcp_tools"].([]any); ok && len(tools) > 0 {
					seenMCPDesc = text(object(tools[0])["description"])
				}
				fmt.Fprint(w, "event: context_config\ndata: {\"context_id\":\"ctx-tool\"}\n\n")
				fmt.Fprint(w, "event: history\ndata: {\"history\":{\"history_id\":\"h-1\"}}\n\n")
				fmt.Fprint(w, "event: tool_call_delta\ndata: {\"tool_call_id\":\"tc-search\",\"tool_name\":\"ToolSearch\",\"target\":\"cloud\",\"arguments_delta\":{\"tool_names\":[\"mcp_local_get_weather\"]}}\n\n")
				fmt.Fprint(w, "event: tool_call_done\ndata: {\"tool_call_id\":\"tc-search\"}\n\n")
				fmt.Fprint(w, "event: token_usage\ndata: {\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":4}}\n\n")
				fmt.Fprint(w, "event: request_completion\ndata: {\"status\":\"completed\",\"finish_reason\":\"tool_use\"}\n\n")
				return
			}
			if text(body["context_id"]) != "ctx-tool" {
				t.Errorf("第 2 轮缺少 context_id: %+v", body)
			}
			fmt.Fprint(w, "event: tool_call_delta\ndata: {\"tool_call_id\":\"tc-defer\",\"tool_name\":\"DeferExecuteTool\",\"target\":\"harness\",\"arguments_delta\":{\"toolName\":\"mcp_local_get_weather\",\"params\":{\"city\":\"Bei\"}}}\n\n")
			fmt.Fprint(w, "event: tool_call_delta\ndata: {\"tool_call_id\":\"tc-defer\",\"arguments_delta\":{\"params\":{\"city\":\"jing\"}}}\n\n")
			fmt.Fprint(w, "event: tool_call_done\ndata: {\"tool_call_id\":\"tc-defer\"}\n\n")
			fmt.Fprint(w, "event: token_usage\ndata: {\"usage\":{\"prompt_tokens\":30,\"completion_tokens\":6}}\n\n")
			fmt.Fprint(w, "event: request_completion\ndata: {\"status\":\"completed\",\"finish_reason\":\"tool_use\"}\n\n")
		case traeV5InvokePath:
			invokeCalls.Add(1)
			if text(body["tool_name"]) != traeV5ToolSearch {
				t.Errorf("invoke 期望 ToolSearch，实际 %+v", body)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"code":0,"tool_result":{"tool_call_id":"tc-search","tool_name":"ToolSearch","status":"success","content":"loaded","is_truncated":false}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL, V5InvokeRetryDelay: time.Millisecond}
	cred := Credential{AccessToken: "fixture-tok", UID: "u-1"}
	body := `{"messages":[{"role":"user","content":"北京天气如何？"}],"tools":[{"type":"function","function":{"name":"get_weather","description":"查天气","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}]}`

	var gotCalls []map[string]any
	var finish string
	err := tr.Chat(context.Background(), "traecode:cn", cred, Model{ID: "doubao-seed-code"}, []byte(body), "sess-tool", func(frame map[string]any) error {
		if choices, ok := frame["choices"].([]any); ok && len(choices) > 0 {
			ch := object(choices[0])
			if d := object(ch["delta"]); d != nil {
				if tcs, ok := d["tool_calls"].([]any); ok {
					for _, raw := range tcs {
						gotCalls = append(gotCalls, object(raw))
					}
				}
			}
			if fr, ok := ch["finish_reason"].(string); ok && fr != "" {
				finish = fr
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("V5 工具闭环失败: %v", err)
	}
	if genRounds.Load() != 2 || invokeCalls.Load() != 1 || finish != "tool_calls" || len(gotCalls) != 1 {
		t.Fatalf("轮次或结果异常: rounds=%d invokes=%d finish=%q calls=%+v", genRounds.Load(), invokeCalls.Load(), finish, gotCalls)
	}
	if strings.Contains(strings.ToLower(seenMCPDesc), "trae-mouth") || seenMCPDesc != "local client tools" {
		t.Fatalf("mcp_tools.description 应为中性描述: %q", seenMCPDesc)
	}
	fn := object(gotCalls[0]["function"])
	if text(fn["name"]) != "get_weather" || text(fn["arguments"]) != `{"city":"Beijing"}` {
		t.Fatalf("工具还原或增量合并错误: %+v", fn)
	}
}

func TestTraeV5ErrorClassification4011RotationAndDispatchedSafety(t *testing.T) {
	t.Run("普通4011退避重试1次成功", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"code":4011,"message":"rate limited"}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: output_text_delta\ndata: {\"delta\":\"ok\"}\n\n")
			fmt.Fprint(w, "event: request_completion\ndata: {\"status\":\"completed\",\"finish_reason\":\"end_turn\"}\n\n")
		}))
		defer srv.Close()
		tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL, V5Plain4011RetryDelay: time.Millisecond}
		var out strings.Builder
		err := tr.Chat(context.Background(), "traecode:cn", Credential{AccessToken: "tok"}, Model{ID: "m"}, []byte(plainChat), "s", func(frame map[string]any) error {
			ch := object(frame["choices"].([]any)[0])
			out.WriteString(text(object(ch["delta"])["content"]))
			return nil
		})
		if err != nil || calls.Load() != 2 || out.String() != "ok" {
			t.Fatalf("普通 4011 重试异常: err=%v calls=%d out=%q", err, calls.Load(), out.String())
		}
	})

	t.Run("普通4011耗尽后返回Retry=true触发账号池换号", func(t *testing.T) {
		var firstCalls, secondCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/ide/v1/get_detail_param":
				fmt.Fprint(w, `{"config_info_list":[{"config_name":"m"}]}`)
			case traeV5GeneratePath:
				if r.Header.Get("X-Uid") == "first" {
					firstCalls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprint(w, `{"code":4011,"message":"rate limited"}`)
					return
				}
				secondCalls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "event: output_text_delta\ndata: {\"delta\":\"from-second\"}\n\n")
				fmt.Fprint(w, "event: request_completion\ndata: {\"status\":\"completed\",\"finish_reason\":\"end_turn\"}\n\n")
			}
		}))
		defer srv.Close()

		m, err := Open("", srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Close() })
		m.adapters["traecode"] = &Trae{HTTP: srv.Client(), CodeBase: srv.URL, V5Plain4011RetryDelay: time.Millisecond}
		first := importFake(t, m, "traecode:cn", "first")
		second := importFake(t, m, "traecode:cn", "second")

		var got strings.Builder
		res, err := m.Execute(t.Context(), Request{Target: "traecode:cn", Model: "m", Body: []byte(plainChat)}, func(frame map[string]any) error {
			ch := object(frame["choices"].([]any)[0])
			got.WriteString(text(object(ch["delta"])["content"]))
			return nil
		})
		if err != nil || res.AccountID != second || res.Attempts != 2 || got.String() != "from-second" || firstCalls.Load() != 2 || secondCalls.Load() != 1 {
			t.Fatalf("4011 未正确切号: res=%+v err=%v got=%q first=%d second=%d", res, err, got.String(), firstCalls.Load(), secondCalls.Load())
		}
		if m.running[first].coolUntil.IsZero() {
			t.Fatal("首个 4011 账号应进入冷却")
		}
	})

	t.Run("部分输出后遇4011绝不重试且不重复输出", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: output_text_delta\ndata: {\"delta\":\"partial-\"}\n\n")
			fmt.Fprint(w, "event: error\ndata: {\"code\":4011,\"message\":\"midstream rate limit\"}\n\n")
		}))
		defer srv.Close()
		tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL, V5Plain4011RetryDelay: time.Millisecond}
		var out strings.Builder
		err := tr.Chat(context.Background(), "traecode:cn", Credential{AccessToken: "tok"}, Model{ID: "m"}, []byte(plainChat), "s", func(frame map[string]any) error {
			ch := object(frame["choices"].([]any)[0])
			out.WriteString(text(object(ch["delta"])["content"]))
			return nil
		})
		var disp *dispatchedError
		var pe *Error
		if !errors.As(err, &disp) || !errors.As(err, &pe) || pe.Retry || calls.Load() != 1 || out.String() != "partial-" {
			t.Fatalf("部分输出后 4011 应立即停止且不重复输出: err=%v calls=%d out=%q", err, calls.Load(), out.String())
		}
	})

	t.Run("4011_U002不重试且脱敏", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"code":4011,"message":"access_rejected [U002] internal-secret-detail"}`)
		}))
		defer srv.Close()
		tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL, V5Plain4011RetryDelay: time.Millisecond}
		err := tr.Chat(context.Background(), "traecode:cn", Credential{AccessToken: "tok"}, Model{ID: "m"}, []byte(plainChat), "s", discardFrame)
		var pe *Error
		if !errors.As(err, &pe) || pe.Status != http.StatusForbidden || pe.Retry || calls.Load() != 1 || strings.Contains(pe.Error(), "internal-secret-detail") {
			t.Fatalf("4011 U002 分类或脱敏错误: err=%v calls=%d", err, calls.Load())
		}
	})

	t.Run("4026上下文超限与5200000重试", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"code":4026,"message":"V5_COMPACTION_REQUIRED [U001]"}`)
		}))
		defer srv.Close()
		tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL}
		err := tr.Chat(context.Background(), "traecode:cn", Credential{AccessToken: "tok"}, Model{ID: "m"}, []byte(plainChat), "s", discardFrame)
		var pe *Error
		if !errors.As(err, &pe) || pe.Status != http.StatusBadRequest || pe.Code != "context_length_exceeded" || pe.Retry {
			t.Fatalf("4026 分类错误: %v", err)
		}
	})

	t.Run("ToolSearch已执行后第2轮4011或代理错误禁止换号重放", func(t *testing.T) {
		var mu sync.Mutex
		seenUIDs := []string{}
		var genCalls atomic.Int32
		transport := qoderEndpointTransport(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			switch r.URL.Path {
			case "/api/ide/v1/get_detail_param":
				fmt.Fprint(w, `{"config_info_list":[{"config_name":"m"}]}`)
			case traeV5GeneratePath:
				mu.Lock()
				seenUIDs = append(seenUIDs, r.Header.Get("X-Uid"))
				mu.Unlock()
				if genCalls.Add(1) == 1 {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "event: context_config\ndata: {\"context_id\":\"ctx-disp\"}\n\n")
					fmt.Fprint(w, "event: tool_call_delta\ndata: {\"tool_call_id\":\"tc-1\",\"tool_name\":\"ToolSearch\",\"target\":\"cloud\",\"arguments_delta\":{\"tool_names\":[\"mcp_local_read\"]}}\n\n")
					fmt.Fprint(w, "event: request_completion\ndata: {\"status\":\"completed\",\"finish_reason\":\"tool_use\"}\n\n")
					return w.Result(), nil
				}
				return nil, &upstream.RouteError{Proxy: "private-proxy", Err: io.ErrUnexpectedEOF}
			case traeV5InvokePath:
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"code":0,"tool_result":{"tool_call_id":"tc-1","tool_name":"ToolSearch","status":"success","content":"ok"}}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
			return w.Result(), nil
		})
		client := &http.Client{Transport: transport}
		m, err := Open("", client)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Close() })
		m.adapters["traecode"] = &Trae{HTTP: client, CodeBase: "https://route-fixture.invalid", V5InvokeRetryDelay: time.Millisecond}
		first := importFake(t, m, "traecode:cn", "first")
		importFake(t, m, "traecode:cn", "second")

		toolBody := `{"messages":[{"role":"user","content":"读文件"}],"tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object"}}}]}`
		res, err := m.Execute(t.Context(), Request{Target: "traecode:cn", Model: "m", Body: []byte(toolBody)}, discardFrame)
		var pe *Error
		if !errors.As(err, &pe) || pe.Status != http.StatusServiceUnavailable || pe.Code != "proxy_not_available" ||
			res.AccountID != first || res.Attempts != 1 || !res.Dispatched || len(seenUIDs) != 2 || seenUIDs[0] != "first" || seenUIDs[1] != "first" {
			t.Fatalf("V5 已受理后故障不应换号重放: res=%+v err=%v uids=%v", res, err, seenUIDs)
		}
	})

	t.Run("多轮ToolSearch期间权限被收回立即中止", func(t *testing.T) {
		var allowed atomic.Bool
		allowed.Store(true)
		var genCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case traeV5GeneratePath:
				if genCalls.Add(1) == 1 {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "event: context_config\ndata: {\"context_id\":\"ctx-perm\"}\n\n")
					fmt.Fprint(w, "event: tool_call_delta\ndata: {\"tool_call_id\":\"tc-1\",\"tool_name\":\"ToolSearch\",\"target\":\"cloud\",\"arguments_delta\":{\"tool_names\":[\"mcp_local_read\"]}}\n\n")
					fmt.Fprint(w, "event: request_completion\ndata: {\"status\":\"completed\",\"finish_reason\":\"tool_use\"}\n\n")
					return
				}
				t.Error("权限已收回不应再发第 2 轮 generate")
			case traeV5InvokePath:
				allowed.Store(false)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"code":0,"tool_result":{"tool_call_id":"tc-1","tool_name":"ToolSearch","status":"success","content":"ok"}}`)
			}
		}))
		defer srv.Close()

		ctx := context.WithValue(context.Background(), dispatchCheckKey{}, func() error {
			if !allowed.Load() {
				return &Error{Status: http.StatusForbidden, Code: "target_not_allowed"}
			}
			return nil
		})
		tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL, V5InvokeRetryDelay: time.Millisecond}
		toolBody := `{"messages":[{"role":"user","content":"读文件"}],"tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object"}}}]}`
		err := tr.Chat(ctx, "traecode:cn", Credential{AccessToken: "tok"}, Model{ID: "m"}, []byte(toolBody), "s", discardFrame)
		var pe *Error
		var disp *dispatchedError
		if !errors.As(err, &pe) || pe.Code != "target_not_allowed" || !errors.As(err, &disp) || genCalls.Load() != 1 {
			t.Fatalf("权限收回后未立即中止: err=%v genCalls=%d", err, genCalls.Load())
		}
	})

	t.Run("V5拒绝未声明的Brotli响应", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "br")
			var buf bytes.Buffer
			bw := brotli.NewWriter(&buf)
			_, _ = io.WriteString(bw, "event: done\ndata: {}\n\n")
			_ = bw.Close()
			_, _ = w.Write(buf.Bytes())
		}))
		defer srv.Close()
		tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL}
		err := tr.Chat(context.Background(), "traecode:cn", Credential{AccessToken: "tok"}, Model{ID: "m"}, []byte(plainChat), "s", discardFrame)
		if err == nil || !strings.Contains(err.Error(), "未声明的压缩编码") {
			t.Fatalf("V5 未拒绝未声明的 Brotli: %v", err)
		}
	})
}
