// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// stream_interrupted_test.go 钉住「空闲看门狗掐流不是客户端断开」以及「首字节前客户端
// 取消不罚号不轮转」：客户端请求 ctx 完好时（读错误是 context canceled）按上游断流记
// stream_error 并补 finish_reason=length 截断终态（零字节时回 503）；客户端请求 ctx 已取消
// 时按 interrupted（未开流时 499）记，不补终态也不罚健康账号。
package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/reqlog"
	"github.com/yreidev/workbuddy2api-panel/internal/session"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

const sseIdleCutFirstFrame = "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"glm-5.2\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"前半段\"},\"finish_reason\":null}]}\n\n"

// idleCutBody 模拟真实 Transport 的 resp.Body：可选先交付一帧 SSE，随后阻塞在请求派生的
// 上游 ctx 上，直到它被取消（空闲看门狗掐流 / 客户端断开）再把 ctx 的错误还给 Read。
type idleCutBody struct {
	ctx     context.Context
	first   string
	stage   int
	entered sync.Once
	blocked chan struct{} // 非空时，进入阻塞段就 close（测试用它确认首帧已交付）
}

func (b *idleCutBody) Read(p []byte) (int, error) {
	if b.stage == 0 && b.first != "" {
		b.stage = 1
		return copy(p, b.first), nil
	}
	if b.blocked != nil {
		b.entered.Do(func() { close(b.blocked) })
	}
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (b *idleCutBody) Close() error { return nil }

// idleCutUpstream 上游响应 200 + 可选首帧后静默：IdleTimeout 到点由看门狗取消派生的上游 ctx。
func idleCutUpstream(idle time.Duration, first string, blocked chan struct{}) *upstream.Client {
	return &upstream.Client{
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       &idleCutBody{ctx: r.Context(), first: first, blocked: blocked},
			}, nil
		})},
		ChatBaseCN:    "https://fake.example",
		BillingBaseCN: "https://fake.example",
		IdleTimeout:   idle,
	}
}

// TestStreamIdleWatchdogNotClientGone 空闲看门狗掐流：请求 ctx 完好、读错误为
// context canceled。不能当成客户端断开记成功；要记 stream_error，并给客户端补
// finish_reason=length 的截断终态 + [DONE]，请求记录写明是看门狗掐的流。
func TestStreamIdleWatchdogNotClientGone(t *testing.T) {
	reqLog := reqlog.New(reqlog.Config{})
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
	h := NewHandler(Config{
		Pool:       p,
		Upstream:   idleCutUpstream(30*time.Millisecond, sseIdleCutFirstFrame, nil),
		RequestLog: reqLog,
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","stream":true,"messages":[{"role":"user","content":"hi"}]}`)))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "前半段") {
		t.Fatalf("首帧应照常透传：%q", body)
	}
	finishAt := strings.Index(body, `"finish_reason":"length"`)
	if finishAt < 0 {
		t.Fatalf("看门狗掐流后应补 finish_reason=length 的截断终态：%q", body)
	}
	doneAt := strings.Index(body, "data: [DONE]")
	if doneAt < finishAt || strings.Count(body, "data: [DONE]") != 1 {
		t.Fatalf("截断终态之后应补恰好一个 data: [DONE]：%q", body)
	}
	s := reqLog.Snapshot()
	if len(s.Recent) != 1 {
		t.Fatalf("请求记录条数=%d，应为 1", len(s.Recent))
	}
	e := s.Recent[0]
	if e.Outcome != reqlog.OutcomeStreamError {
		t.Fatalf("outcome=%q，应为 stream_error（上游断流不是客户端断开）", e.Outcome)
	}
	if !strings.Contains(e.Error, "idle watchdog") {
		t.Fatalf("请求记录应写明是空闲看门狗掐的流：%q", e.Error)
	}
	if st, ok := p.Status("u1"); !ok || st.SuccessCount != 0 {
		t.Fatalf("上游断流不应记 NoteSuccess：%+v", st)
	}
}

// TestStreamIdleWatchdogBeforeAnyByteReturnsUpstreamTimeout 上游返回 200 后一字节都未吐
// 即被空闲看门狗掐流：响应头尚未提交，回 503 upstream_timeout JSON 错误。
func TestStreamIdleWatchdogBeforeAnyByteReturnsUpstreamTimeout(t *testing.T) {
	reqLog := reqlog.New(reqlog.Config{})
	h := NewHandler(Config{
		Pool:       testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999}),
		Upstream:   idleCutUpstream(30*time.Millisecond, "", nil),
		RequestLog: reqLog,
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","stream":true,"messages":[{"role":"user","content":"hi"}]}`)))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"upstream_timeout"`) {
		t.Fatalf("零字节断流应回 upstream_timeout：%s", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type=%q，应回 JSON 错误", ct)
	}
	s := reqLog.Snapshot()
	if len(s.Recent) != 1 || s.Recent[0].Outcome != reqlog.OutcomeHTTPError || s.Recent[0].Status != http.StatusServiceUnavailable {
		t.Fatalf("请求记录应为 503 http_error：%+v", s.Recent)
	}
}

// TestStreamClientCancelStaysInterrupted 请求 ctx 已取消（客户端断开）：读错误同样
// 是 context canceled，但这是客户端走了——记 interrupted，不补截断终态。
func TestStreamClientCancelStaysInterrupted(t *testing.T) {
	reqLog := reqlog.New(reqlog.Config{})
	blocked := make(chan struct{})
	h := NewHandler(Config{
		Pool:       testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999}),
		Upstream:   idleCutUpstream(time.Hour, sseIdleCutFirstFrame, blocked),
		RequestLog: reqLog,
	})
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","stream":true,"messages":[{"role":"user","content":"hi"}]}`)).WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(rec, req)
		close(done)
	}()
	select {
	case <-blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("首帧交付后 handler 应阻塞在读下一帧上")
	}
	cancel() // 客户端断开
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("客户端取消后 handler 应尽快返回")
	}
	body := rec.Body.String()
	if strings.Contains(body, `"finish_reason":"length"`) || strings.Contains(body, "data: [DONE]") {
		t.Fatalf("客户端已断开时不应补截断终态：%q", body)
	}
	s := reqLog.Snapshot()
	if len(s.Recent) != 1 || s.Recent[0].Outcome != reqlog.OutcomeInterrupted {
		t.Fatalf("客户端断开的请求记录 outcome 应为 interrupted：%+v", s.Recent)
	}
}

// TestNonStreamIdleWatchdogReturnsUpstreamTimeout 非流式聚合中途被看门狗掐流：
// 客户端还在等，回 503 upstream_timeout，不能混成 502 upstream_parse。
func TestNonStreamIdleWatchdogReturnsUpstreamTimeout(t *testing.T) {
	reqLog := reqlog.New(reqlog.Config{})
	h := NewHandler(Config{
		Pool:       testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999}),
		Upstream:   idleCutUpstream(30*time.Millisecond, sseIdleCutFirstFrame, nil),
		RequestLog: reqLog,
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","stream":false,"messages":[{"role":"user","content":"hi"}]}`)))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"upstream_timeout"`) {
		t.Fatalf("应回 upstream_timeout：%s", rec.Body.String())
	}
	s := reqLog.Snapshot()
	if len(s.Recent) != 1 || s.Recent[0].Outcome != reqlog.OutcomeHTTPError {
		t.Fatalf("请求记录 outcome 应为 http_error：%+v", s.Recent)
	}
}

// TestNonStreamClientCancelStaysInterrupted 非流式聚合中途客户端断开：记 499 interrupted，
// 不写 502/503 错误响应。
func TestNonStreamClientCancelStaysInterrupted(t *testing.T) {
	reqLog := reqlog.New(reqlog.Config{})
	blocked := make(chan struct{})
	h := NewHandler(Config{
		Pool:       testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999}),
		Upstream:   idleCutUpstream(time.Hour, sseIdleCutFirstFrame, blocked),
		RequestLog: reqLog,
	})
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","stream":false,"messages":[{"role":"user","content":"hi"}]}`)).WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(rec, req)
		close(done)
	}()
	select {
	case <-blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("应阻塞在聚合读流上")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("客户端取消后 handler 应尽快返回")
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("客户端已断开不应再写错误体：%q", rec.Body.String())
	}
	s := reqLog.Snapshot()
	if len(s.Recent) != 1 || s.Recent[0].Status != 499 || s.Recent[0].Outcome != reqlog.OutcomeInterrupted {
		t.Fatalf("请求记录应为 499 interrupted：%+v", s.Recent)
	}
}

// TestPreHeaderClientCancelDoesNotPenalizeOrRotate 复现 issue #35：等上游响应头期间
// 客户端（或反代）先取消请求，返回 context canceled。此时不应给健康账号记连败、
// 不应解绑粘性、不应换号重试或进 rotateBackoff，请求记录记 499 interrupted。
func TestPreHeaderClientCancelDoesNotPenalizeOrRotate(t *testing.T) {
	reqLog := reqlog.New(reqlog.Config{})
	p := testPoolWith(
		&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999},
		&auth.Auth{UID: "u2", AccessToken: "at2", ExpiresAt: 9999999999},
	)
	store := newBindStore()
	sess := session.New(session.Config{
		TTL: time.Minute, Store: store,
		Available:         p.AvailableUIDs,
		AvailableForModel: p.WeightedAvailableUIDsForModelRealm,
	})
	sess.Bind("conv-preheader", "u1")

	var calls atomic.Int32
	inFlight := make(chan struct{})
	up := &upstream.Client{
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				close(inFlight)
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})},
		ChatBaseCN:    "https://fake.example",
		BillingBaseCN: "https://fake.example",
	}
	h := NewHandler(Config{Pool: p, Upstream: up, Session: sess, RequestLog: reqLog})

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","stream":true,"conversation_id":"conv-preheader","messages":[{"role":"user","content":"hi"}]}`)).WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(rec, req)
		close(done)
	}()
	select {
	case <-inFlight:
	case <-time.After(3 * time.Second):
		t.Fatal("请求应进入上游传输层等待")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("客户端取消后 handler 应立即返回")
	}

	if got := calls.Load(); got != 1 {
		t.Fatalf("客户端取消后不应换号重试：upstream calls=%d，want 1", got)
	}
	if st, ok := p.Status("u1"); !ok || st.ConsecutiveFails != 0 || st.BreakerFails != 0 || st.ErrTotal != 0 {
		t.Fatalf("客户端取消不应给健康账号记失败或连败：%+v", st)
	}
	if uid, ok := sess.ResolveForModel("conv-preheader", "", "", nil); !ok || uid != "u1" {
		t.Fatalf("客户端取消不应解绑原粘性号：uid=%q ok=%v", uid, ok)
	}
	s := reqLog.Snapshot()
	if len(s.Recent) != 1 || s.Recent[0].Status != 499 || s.Recent[0].Outcome != reqlog.OutcomeInterrupted {
		t.Fatalf("请求记录应为 499 interrupted：%+v", s.Recent)
	}
}

// TestBridgeMessagesStreamIdleWatchdogCompletesCleanly Anthropic /v1/messages 流式入口
// 遇到空闲看门狗掐流时，合成的 finish_reason=length 与 [DONE] 应正常翻成 Anthropic 终态事件。
func TestBridgeMessagesStreamIdleWatchdogCompletesCleanly(t *testing.T) {
	reqLog := reqlog.New(reqlog.Config{})
	h := NewHandler(Config{
		Pool:       testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999}),
		Upstream:   idleCutUpstream(30*time.Millisecond, sseIdleCutFirstFrame, nil),
		RequestLog: reqLog,
	})
	rec := post(h, "/v1/messages", strings.Replace(claudeBody, "%s", "true", 1))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"前半段", "max_tokens", "event: message_stop"} {
		if !strings.Contains(body, want) {
			t.Fatalf("Anthropic 流式截断终态缺少 %q：%s", want, body)
		}
	}
	s := reqLog.Snapshot()
	if len(s.Recent) != 1 || s.Recent[0].Outcome != reqlog.OutcomeStreamError {
		t.Fatalf("请求记录 outcome 应为 stream_error：%+v", s.Recent)
	}
}
