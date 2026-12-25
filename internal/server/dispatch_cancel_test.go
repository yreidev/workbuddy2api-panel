// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// dispatch_cancel_test.go 钉住「等上游响应头期间客户端取消」不算账号失败：
// 不喂连败、不解绑粘性，请求记录记 interrupted（此前落进网络抖动分支：NoteFailures +
// 解绑粘性，最后写成 http_error 503 no_healthy_account，2026-12-25 实测日志）。
package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/reqlog"
	"github.com/yreidev/workbuddy2api-panel/internal/session"
)

func TestChatClientCancelDuringDispatchNoPenaltyNoStickyUnbind(t *testing.T) {
	fastRotate(t)
	ctx, cancel := context.WithCancel(context.Background())
	u1 := &auth.Auth{UID: "u1", AccessToken: "at", ExpiresAt: 9999999999}
	p := testPoolWith(u1)
	store := newBindStore()
	sess := session.New(session.Config{
		TTL: time.Minute, Store: store,
		Available: p.AvailableUIDs, AvailableForModel: p.WeightedAvailableUIDsForModelRealm,
	})
	sess.Bind("conv-1", "u1")
	up := fullClient(func(*http.Request) (*http.Response, error) {
		cancel() // 等上游响应头期间客户端取消（反代/客户端超时）
		return nil, errors.New(`Post "https://www.workbuddy.cn/v2/chat/completions": context canceled`)
	})
	reqLog := reqlog.New(reqlog.Config{})
	h := NewHandler(Config{Pool: p, Upstream: up, Session: sess, RequestLog: reqLog})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true,"conversation_id":"conv-1"}`)).WithContext(ctx)
	h.ServeHTTP(rec, req)

	s := reqLog.Snapshot()
	if len(s.Recent) != 1 || s.Recent[0].Outcome != reqlog.OutcomeInterrupted {
		t.Fatalf("等响应头期间客户端取消应记 interrupted：%+v", s.Recent)
	}
	if s.Recent[0].Attempts != 1 {
		t.Errorf("attempts=%d want 1", s.Recent[0].Attempts)
	}
	if st, _ := p.Status("u1"); st.ConsecutiveFails != 0 || !st.DegradeUntil.IsZero() {
		t.Fatalf("客户端取消不应喂连败/降权：consecutiveFails=%d degradeUntil=%v", st.ConsecutiveFails, st.DegradeUntil)
	}
	if uid, ok := sess.ResolveForModel("conv-1", "", "", nil); !ok || uid != "u1" {
		t.Fatalf("客户端取消不应解绑粘性：uid=%q ok=%v", uid, ok)
	}
	if st, _ := p.Status("u1"); st.InFlight != 0 {
		t.Fatalf("在途槽位应释放：in_flight=%d", st.InFlight)
	}
}

// TestChatClientCancelDuringRotateBackoffIsInterrupted 已被上游错误分类之后、轮转退避期间
// 客户端取消：最终也归 interrupted，不统计成网关 http_error。
func TestChatClientCancelDuringRotateBackoffIsInterrupted(t *testing.T) {
	oldBase := rotateBackoffBase
	rotateBackoffBase = time.Hour // 退避睡很久，靠客户端 ctx 取消叫醒
	t.Cleanup(func() { rotateBackoffBase = oldBase })

	ctx, cancel := context.WithCancel(context.Background())
	up := fullClient(func(*http.Request) (*http.Response, error) {
		cancel() // 上游已回 429，退避时会看到 ctx 已取消
		return fullJSONResp(429, `{"code":10000,"msg":"slow down"}`), nil
	})
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at", ExpiresAt: 9999999999})
	reqLog := reqlog.New(reqlog.Config{})
	h := NewHandler(Config{Pool: p, Upstream: up, RequestLog: reqLog})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`)).WithContext(ctx)
	h.ServeHTTP(rec, req)

	s := reqLog.Snapshot()
	if len(s.Recent) != 1 || s.Recent[0].Outcome != reqlog.OutcomeInterrupted {
		t.Fatalf("退避期间客户端取消应记 interrupted：%+v", s.Recent)
	}
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("code=%d want 429", rec.Code)
	}
}
