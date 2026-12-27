// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/session"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

type capturedChatAttempt struct {
	uid             string
	convID          string
	convReqID       string
	rootReqID       string
	msgID           string
	reqID           string
	traceID         string
	b3TraceID       string
	traceparent     string
	b3              string
	baggage         string
	promptCacheKey  string
	contextWindowID string
	initiator       string
	interactionType string
}

func parseCapturedChat(t *testing.T, r *http.Request) capturedChatAttempt {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	ev, _ := obj["extra_vars"].(map[string]any)
	hmStr, _ := ev["harnessMetadata"].(string)
	var hm struct {
		ContextWindowID string `json:"contextWindowId"`
	}
	_ = json.Unmarshal([]byte(hmStr), &hm)
	pck, _ := obj["prompt_cache_key"].(string)
	initVal, _ := ev["initiator"].(string)
	interType, _ := ev["interactionType"].(string)
	return capturedChatAttempt{
		uid:             r.Header.Get("X-User-Id"),
		convID:          r.Header.Get("X-Conversation-ID"),
		convReqID:       r.Header.Get("X-Conversation-Request-ID"),
		rootReqID:       r.Header.Get("X-Root-Request-ID"),
		msgID:           r.Header.Get("X-Conversation-Message-ID"),
		reqID:           r.Header.Get("X-Request-ID"),
		traceID:         r.Header.Get("X-Trace-ID"),
		b3TraceID:       r.Header.Get("X-B3-TraceId"),
		traceparent:     r.Header.Get("traceparent"),
		b3:              r.Header.Get("b3"),
		baggage:         r.Header.Get("baggage"),
		promptCacheKey:  pck,
		contextWindowID: hm.ContextWindowID,
		initiator:       initVal,
		interactionType: interType,
	}
}

// TestChatAccountRotationIsolatesHeadersAndBody 验证换号重试时会话头族、链路头、baggage、
// extra_vars.harnessMetadata.contextWindowId 与客户端显式 prompt_cache_key 全部按账号严格隔离，
// 绝不把上一账号的标识复用给下一个账号。
func TestChatAccountRotationIsolatesHeadersAndBody(t *testing.T) {
	var mu sync.Mutex
	var attempts []capturedChatAttempt
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap := parseCapturedChat(t, r)
		mu.Lock()
		attempts = append(attempts, cap)
		n := len(attempts)
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"first account failed"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"id\":\"cmpl-1\",\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	p := pool.New("")
	p.Add(&auth.Auth{UID: "uid-a", Nickname: "A", AccessToken: "at-a", RefreshToken: "rt-a", Domain: "www.workbuddy.cn", ExpiresAt: time.Now().Add(time.Hour).Unix()})
	p.Add(&auth.Auth{UID: "uid-b", Nickname: "B", AccessToken: "at-b", RefreshToken: "rt-b", Domain: "www.workbuddy.cn", ExpiresAt: time.Now().Add(time.Hour).Unix()})

	up := &upstream.Client{HTTP: srv.Client(), ChatHTTP: srv.Client(), ChatBaseCN: srv.URL}
	h := NewHandler(Config{Pool: p, Upstream: up, Session: session.New(session.Config{TTL: 30 * time.Minute}), MaxRotate: 3})

	reqBody := `{"model":"glm-5.2","stream":false,"prompt_cache_key":"client-pck-1","metadata":{"conversation_id":"client-conv-1"},"messages":[{"role":"user","content":"hello"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(reqBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Conversation-Request-ID", "019a00000000700080000000000000aa")
	req.Header.Set("X-Trace-ID", "019a00000000700080000000000000bb")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(attempts) != 2 {
		t.Fatalf("应尝试 2 个账号，实际 %d 次", len(attempts))
	}
	a, b := attempts[0], attempts[1]
	if a.uid == b.uid {
		t.Fatalf("应换号重试，实际同号 %q", a.uid)
	}
	// 首号原样透传客户端显式值。
	if a.convID != "client-conv-1" || a.convReqID != "019a00000000700080000000000000aa" ||
		a.traceID != "019a00000000700080000000000000bb" || a.promptCacheKey != "client-pck-1" {
		t.Fatalf("首号应原样透传显式标识: %+v", a)
	}
	// 换号后的第二个账号必须全面隔离。
	if b.convID == a.convID || b.convID == "" {
		t.Fatalf("换号后 X-Conversation-ID 未隔离: a=%q b=%q", a.convID, b.convID)
	}
	if b.convReqID == a.convReqID || b.rootReqID == a.rootReqID || b.rootReqID != b.convReqID {
		t.Fatalf("换号后轮次/根请求 ID 未隔离: a=%q/%q b=%q/%q", a.convReqID, a.rootReqID, b.convReqID, b.rootReqID)
	}
	if b.msgID == a.msgID || b.reqID == a.reqID || b.msgID != b.reqID {
		t.Fatalf("换号后消息 ID 未隔离: a=%q b=%q", a.msgID, b.msgID)
	}
	if b.traceID == a.traceID || b.b3TraceID == a.b3TraceID || b.traceparent == a.traceparent || b.b3 == a.b3 {
		t.Fatalf("换号后链路头未隔离: a=%+v b=%+v", a, b)
	}
	if strings.Contains(b.baggage, a.convID) || strings.Contains(b.baggage, a.convReqID) {
		t.Fatalf("换号后 baggage 泄露了上一账号的会话/轮次 ID: b.baggage=%q", b.baggage)
	}
	if !strings.Contains(b.baggage, "codebuddy.session_id="+b.convID) || !strings.Contains(b.baggage, "codebuddy.conversation_request_id="+b.convReqID) {
		t.Fatalf("换号后 baggage 未跟随新号 ID: b.baggage=%q", b.baggage)
	}
	if b.contextWindowID == "" || b.contextWindowID == a.contextWindowID {
		t.Fatalf("换号后 extra_vars.harnessMetadata.contextWindowId 未隔离: a=%q b=%q", a.contextWindowID, b.contextWindowID)
	}
	if b.promptCacheKey == "" || b.promptCacheKey == a.promptCacheKey {
		t.Fatalf("换号后 prompt_cache_key 未隔离: a=%q b=%q", a.promptCacheKey, b.promptCacheKey)
	}
	if b.initiator != "user" || b.interactionType != "prompt" {
		t.Fatalf("5.13.x extra_vars 字段异常: initiator=%q interactionType=%q", b.initiator, b.interactionType)
	}
}

// TestChatSameAccount401RefreshKeepsStableIDs 验证同一账号内遇 401 按需刷新后原位重发，
// 会话/轮次/消息 ID、contextWindowId 与 prompt_cache_key 均保持稳定一致。
func TestChatSameAccount401RefreshKeepsStableIDs(t *testing.T) {
	var mu sync.Mutex
	var attempts []capturedChatAttempt
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/plugin/auth/token/refresh":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"accessToken":"at-new","refreshToken":"rt-new","expiresIn":3600}}`))
			return
		case "/v2/plugin/account":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"uid":"uid-same","nickname":"同号"}}`))
			return
		}
		cap := parseCapturedChat(t, r)
		mu.Lock()
		attempts = append(attempts, cap)
		n := len(attempts)
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<html><title>401 Authorization Required</title></html>`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"id\":\"cmpl-2\",\"choices\":[{\"delta\":{\"content\":\"recovered\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	p := pool.New("")
	p.Add(&auth.Auth{UID: "uid-same", Nickname: "同号", AccessToken: "at-old", RefreshToken: "rt-old", Domain: "www.workbuddy.cn", ExpiresAt: time.Now().Add(time.Hour).Unix()})

	up := &upstream.Client{HTTP: srv.Client(), ChatHTTP: srv.Client(), ChatBaseCN: srv.URL, BillingBaseCN: srv.URL}
	h := NewHandler(Config{Pool: p, Upstream: up, Session: session.New(session.Config{TTL: 30 * time.Minute}), MaxRotate: 2})

	reqBody := `{"model":"glm-5.2","stream":false,"prompt_cache_key":"same-pck","metadata":{"conversation_id":"same-conv"},"messages":[{"role":"user","content":"ping"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(attempts) != 2 {
		t.Fatalf("应在同一账号内重试 2 次，实际 %d 次", len(attempts))
	}
	a, b := attempts[0], attempts[1]
	if a.uid != b.uid || a.convID != b.convID || a.convReqID != b.convReqID || a.msgID != b.msgID ||
		a.contextWindowID != b.contextWindowID || a.promptCacheKey != b.promptCacheKey {
		t.Fatalf("同号 401 刷新重试应复用同一组会话/消息/窗口/缓存键: first=%+v retry=%+v", a, b)
	}
}

// TestSearchCrossRestartConversationIsolation 验证网关重启后若 sessions 历史记录该显式会话 ID
// 曾由账号 A 使用，新号 B 接手携带同一 X-Conversation-ID 的搜索请求时绝不复用原值。
func TestSearchCrossRestartConversationIsolation(t *testing.T) {
	var gotConvID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotConvID = r.Header.Get("X-Conversation-ID")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"provider":"bing","results":[{"title":"Go","url":"https://go.dev","snippet":"ok"}],"total_results":1,"response_time_ms":10}`))
	}))
	defer srv.Close()

	router := session.New(session.Config{TTL: 30 * time.Minute})
	router.Bind("conv-restart-search", "uid-old")

	p := pool.New("")
	p.Add(&auth.Auth{UID: "uid-new", Nickname: "新号", AccessToken: "at-new", RefreshToken: "rt-new", Domain: "www.workbuddy.cn", ExpiresAt: time.Now().Add(time.Hour).Unix()})

	up := &upstream.Client{HTTP: srv.Client(), ChatHTTP: srv.Client(), ChatBaseCN: srv.URL}
	// 新建 Handler（模拟重启后 explicitIDs 内存清空，仅靠 router.WarmUIDs 保留历史用号）。
	h := NewHandler(Config{Pool: p, Upstream: up, Session: router, MaxRotate: 2})

	req := httptest.NewRequest(http.MethodPost, "/v1/search/messages", bytes.NewBufferString(
		`{"model":"glm-5.2","tools":[{"type":"web_search_20250305","name":"web_search"}],"messages":[{"role":"user","content":"Perform a web search for the query: golang"}]}`,
	))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Conversation-ID", "conv-restart-search")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotConvID == "" || gotConvID == "conv-restart-search" {
		t.Fatalf("跨重启换号搜索不得复用历史号用过的显式 X-Conversation-ID，got %q", gotConvID)
	}
}
