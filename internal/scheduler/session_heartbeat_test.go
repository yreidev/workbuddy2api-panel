// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package scheduler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

func TestSessionHeartbeatReportSkipAndPauseBehavior(t *testing.T) {
	var reports, heartbeats atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/plugin/auth/sessions/report":
			reports.Add(1)
			w.WriteHeader(http.StatusOK)
		case "/v2/plugin/auth/sessions/heartbeat":
			heartbeats.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"next_heartbeat_seconds":1800}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := pool.New("")
	p.Add(&auth.Auth{UID: "ok-1", AccessToken: "at-ok", Domain: "www.workbuddy.cn"})
	p.Add(&auth.Auth{UID: "paused-1", AccessToken: "at-paused", Domain: "www.workbuddy.cn"})
	p.Pause("paused-1")
	p.Add(&auth.Auth{UID: "disabled-1", AccessToken: "at-dis", Domain: "www.workbuddy.cn"})
	p.Disable("disabled-1", "12153 session dead")
	p.Add(&auth.Auth{UID: "blocked-1", AccessToken: "at-blk", Domain: "www.workbuddy.cn"})
	p.SetProxyBlocked("blocked-1", "代理不通")

	up := &upstream.Client{HTTP: srv.Client(), ChatBaseCN: srv.URL}
	s := New(Config{Pool: p, Upstream: up})

	// 首轮巡检：ok-1 与 paused-1 各 report 1 次 + heartbeat 1 次；disabled-1 与 blocked-1 跳过。
	s.RunSessionHeartbeatNow(context.Background())
	if reports.Load() != 2 || heartbeats.Load() != 2 {
		t.Fatalf("first run: reports=%d heartbeats=%d, want 2/2", reports.Load(), heartbeats.Load())
	}

	// 立即再跑一轮：由于服务端返回 next_heartbeat_seconds=1800，两号均在计划期内，应全部跳过。
	s.RunSessionHeartbeatNow(context.Background())
	if reports.Load() != 2 || heartbeats.Load() != 2 {
		t.Fatalf("second run should respect next_heartbeat_seconds: reports=%d heartbeats=%d", reports.Load(), heartbeats.Load())
	}

	st, _ := p.Status("ok-1")
	if st.SessionPresence == nil || st.SessionPresence.LastReportAt.IsZero() || st.SessionPresence.LastHeartbeatAt.IsZero() {
		t.Fatalf("unexpected SessionPresence: %+v", st.SessionPresence)
	}
}

func TestSessionLoginNotifyAndRevokedProbe(t *testing.T) {
	oldDelay := sessionLoginReportDelay
	oldWin := sessionStatusProbeWindow
	sessionLoginReportDelay = 0
	sessionStatusProbeWindow = time.Minute
	t.Cleanup(func() {
		sessionLoginReportDelay = oldDelay
		sessionStatusProbeWindow = oldWin
	})

	var reports, heartbeats, statusProbes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/plugin/auth/sessions/report":
			reports.Add(1)
			w.WriteHeader(http.StatusOK)
		case "/v2/plugin/auth/sessions/heartbeat":
			heartbeats.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":12153,"msg":"invalid_grant: refresh token revoked"}`))
		case "/v2/plugin/auth/sessions/status":
			statusProbes.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"reason":"session_revoked","title":"设备已下线","content":"检测到异常会话","revokedAt":"2026-12-27T11:00:00Z"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := pool.New("")
	a := &auth.Auth{UID: "u-login", AccessToken: "at-1", Domain: "www.workbuddy.cn"}
	p.Add(a)
	up := &upstream.Client{HTTP: srv.Client(), ChatBaseCN: srv.URL}
	s := New(Config{Pool: p, Upstream: up})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.StartSessionHeartbeat(ctx, 30*time.Minute)
	s.NotifySessionLogin(a)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := p.Status("u-login"); ok && st.SessionRevoked != nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if reports.Load() != 1 || heartbeats.Load() != 1 || statusProbes.Load() != 1 {
		t.Fatalf("counts: reports=%d heartbeats=%d status=%d, want 1/1/1", reports.Load(), heartbeats.Load(), statusProbes.Load())
	}
	st, _ := p.Status("u-login")
	if st.SessionRevoked == nil || st.SessionRevoked.Reason != "session_revoked" || st.SessionRevoked.Title != "设备已下线" {
		t.Fatalf("unexpected SessionRevoked: %+v", st.SessionRevoked)
	}

	// 冷却窗口内重复异步探测应被去重。
	s.ProbeSessionStatusAsync(a)
	time.Sleep(50 * time.Millisecond)
	if statusProbes.Load() != 1 {
		t.Fatalf("expected status probe cooldown dedup, got %d", statusProbes.Load())
	}
}
