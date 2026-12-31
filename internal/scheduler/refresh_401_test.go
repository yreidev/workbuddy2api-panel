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

// TestRunBalanceRefresh401RecoveryAndRevokedSessionDead 验证余额刷新遇到 APISIX 401 时：
//  1. refreshToken 有效 → 按需刷新一次并更新池内积分；
//  2. refreshToken 已吊销（12153）→ 与保活一致按连续 3 次 12153 自动禁用。
func TestRunBalanceRefresh401RecoveryAndRevokedSessionDead(t *testing.T) {
	var refreshGood, refreshDead atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/plugin/auth/token/refresh":
			if r.Header.Get("X-Refresh-Token") == "rt-good" {
				refreshGood.Add(1)
				_, _ = w.Write([]byte(`{"code":0,"data":{"accessToken":"at-fresh","refreshToken":"rt-good-2","expiresIn":3600}}`))
				return
			}
			refreshDead.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":12153,"msg":"12153:refresh token failed:idsvc token: invalid_grant: refresh token revoked (http 401)"}`))
		case "/v2/plugin/account":
			_, _ = w.Write([]byte(`{"code":0,"data":{"uid":"u-good"}}`))
		case "/billing/meter/get-user-resource-summary":
			if r.Header.Get("Authorization") == "Bearer at-fresh" {
				_, _ = w.Write([]byte(`{"code":0,"data":{"Packages":[{"PackageCode":"TCACA_code_007","CycleTotalCapacity":"200","CycleRemainCapacity":"150"}]}}`))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<html><head><title>401 Authorization Required</title></head><body>openresty APISIX</body></html>`))
		case "/billing/meter/get-user-resource-paid-packages", "/billing/meter/get-user-resource-free-packages":
			if r.Header.Get("Authorization") == "Bearer at-fresh" {
				_, _ = w.Write([]byte(`{"code":0,"data":{"Accounts":[]}}`))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<html><head><title>401 Authorization Required</title></head><body>openresty APISIX</body></html>`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := pool.New("")
	p.Add(&auth.Auth{UID: "u-good", AccessToken: "at-stale", RefreshToken: "rt-good", ExpiresAt: time.Now().Add(time.Hour).Unix()})
	p.Add(&auth.Auth{UID: "u-dead", AccessToken: "at-dead", RefreshToken: "rt-dead", ExpiresAt: time.Now().Add(time.Hour).Unix()})

	up := &upstream.Client{
		HTTP:          srv.Client(),
		ChatBaseCN:    srv.URL,
		BillingBaseCN: srv.URL,
		WebBaseCN:     srv.URL,
	}
	s := New(Config{Pool: p, Upstream: up})

	// 第 1 轮：好号自愈拿到 150 积分，死号计第 1 次 12153（不禁用）。
	s.RunBalanceRefreshNow()
	stGood, _ := p.Status("u-good")
	if stGood.Credits != 150 || refreshGood.Load() != 1 {
		t.Fatalf("u-good should recover credits after 401 refresh: st=%+v refreshGood=%d", stGood, refreshGood.Load())
	}
	if stDead, _ := p.Status("u-dead"); stDead.Disabled {
		t.Fatalf("第 1 次 12153 不应禁用: %+v", stDead)
	}

	// 第 2 轮（命中 30s 负缓存，不再重复打 /token/refresh，仍记第 2 次 12153）。
	s.RunBalanceRefreshNow()
	if stDead, _ := p.Status("u-dead"); stDead.Disabled {
		t.Fatalf("第 2 次 12153 不应禁用: %+v", stDead)
	}

	// 第 3 轮：连续第 3 次 12153 → 自动禁用。
	s.RunBalanceRefreshNow()
	stDead, _ := p.Status("u-dead")
	if !stDead.Disabled || stDead.DisabledReason != "12153 session dead" {
		t.Fatalf("第 3 次 12153 应禁用: %+v", stDead)
	}
	if refreshDead.Load() != 1 {
		t.Fatalf("30s 负缓存窗口内 dead 号应只请求 1 次 /token/refresh，实际 %d", refreshDead.Load())
	}
}

// TestRunCheckinSessionDeadSkipsBalanceAndDisables 验证签到遇 401 -> 刷新返回 12153 时：
// 同一轮不再继续查询余额，同 RT 全程只打 1 次 /token/refresh，连续 3 轮后自动禁用。
func TestRunCheckinSessionDeadSkipsBalanceAndDisables(t *testing.T) {
	var refreshCalls, resourceCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/plugin/auth/token/refresh":
			refreshCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":12153,"msg":"invalid_grant: refresh token revoked"}`))
		case "/v2/billing/meter/daily-checkin":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<html>401 Authorization Required</html>`))
		case "/billing/meter/get-user-resource-summary",
			"/billing/meter/get-user-resource-paid-packages",
			"/billing/meter/get-user-resource-free-packages":
			resourceCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<html>401 Authorization Required</html>`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := pool.New("")
	p.Add(&auth.Auth{UID: "u-ck-dead", AccessToken: "at-dead", RefreshToken: "rt-dead", ExpiresAt: time.Now().Add(time.Hour).Unix()})
	up := &upstream.Client{
		HTTP:          srv.Client(),
		ChatBaseCN:    srv.URL,
		BillingBaseCN: srv.URL,
		WebBaseCN:     srv.URL,
	}
	s := New(Config{Pool: p, Upstream: up})

	for round := 1; round <= 3; round++ {
		s.RunCheckinNow()
		st, _ := p.Status("u-ck-dead")
		if round < 3 && st.Disabled {
			t.Fatalf("第 %d 轮签到 12153 不应提前禁用: %+v", round, st)
		}
		if round == 3 && (!st.Disabled || st.DisabledReason != "12153 session dead") {
			t.Fatalf("第 3 轮签到 12153 应自动禁用: %+v", st)
		}
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("revoked RT 应全程只打 1 次 /token/refresh，实际 %d", got)
	}
	if got := resourceCalls.Load(); got != 0 {
		t.Fatalf("签到已遇 12153 时同轮不应再查余额，实际 %d 次", got)
	}
}

// TestRefreshBalanceAsyncGuardsAndDedupe 验证跌破积分保底触发的 RefreshBalanceAsync：
//  1. 跳过已禁用与被代理拦截的账号（零上游请求）；
//  2. 同账号在途去重不叠发；
//  3. 查询成功同步清除连续 12153 计数并原子更新余额。
func TestRefreshBalanceAsyncGuardsAndDedupe(t *testing.T) {
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	var summaryCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/billing/meter/get-user-resource-summary":
			summaryCalls.Add(1)
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			_, _ = w.Write([]byte(`{"code":0,"data":{"Packages":[{"PackageCode":"TCACA_code_007","CycleTotalCapacity":"300","CycleRemainCapacity":"240"}]}}`))
		case "/billing/meter/get-user-resource-paid-packages", "/billing/meter/get-user-resource-free-packages":
			_, _ = w.Write([]byte(`{"code":0,"data":{"Accounts":[]}}`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := pool.New("")
	p.Add(&auth.Auth{UID: "u-dis", AccessToken: "at", RefreshToken: "rt", ExpiresAt: time.Now().Add(time.Hour).Unix()})
	p.Disable("u-dis", "manual")
	p.Add(&auth.Auth{UID: "u-blk", AccessToken: "at", RefreshToken: "rt", ExpiresAt: time.Now().Add(time.Hour).Unix()})
	p.SetProxyBlocked("u-blk", "代理连不上")
	p.Add(&auth.Auth{UID: "u-ok", AccessToken: "at", RefreshToken: "rt", ExpiresAt: time.Now().Add(time.Hour).Unix()})
	p.NoteSessionDead("u-ok")

	up := &upstream.Client{
		HTTP:          srv.Client(),
		ChatBaseCN:    srv.URL,
		BillingBaseCN: srv.URL,
		WebBaseCN:     srv.URL,
	}
	s := New(Config{Pool: p, Upstream: up})

	// 已禁用 / 被代理拦截的号不得触发上游请求。
	s.RefreshBalanceAsync("u-dis")
	s.RefreshBalanceAsync("u-blk")

	// 正常号并发触发两次：在途去重，只应发出 1 次查询。
	s.RefreshBalanceAsync("u-ok")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("u-ok balance refresh never started")
	}
	s.RefreshBalanceAsync("u-ok")
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := p.Status("u-ok"); ok && st.Credits == 240 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	st, _ := p.Status("u-ok")
	if st.Credits != 240 {
		t.Fatalf("u-ok credits = %d, want 240", st.Credits)
	}
	if got := summaryCalls.Load(); got != 1 {
		t.Fatalf("summaryCalls = %d, want 1 (disabled/blocked skipped and in-flight deduped)", got)
	}
	// ClearSessionDead 已被调用：再来 2 次 12153 不应提前禁用（阈值 3）。
	for i := 1; i <= 2; i++ {
		if p.NoteSessionDead("u-ok") {
			t.Fatalf("RefreshBalanceAsync 成功后应已清零 sessionDeadFails，第 %d 次 12153 不应提前禁用", i)
		}
	}
}

// TestRunKeepaliveSkipsDeadRTAutoOnly 验证开启 include_disabled_in_tasks 时：
// 已在 RefreshAfter401 判死（12153）的 RT 会被自动定时保活跳过（force=false），
// 而面板手动保活（RunKeepaliveNow，force=true）仍允许人工尝试一次。
func TestRunKeepaliveSkipsDeadRTAutoOnly(t *testing.T) {
	var refreshCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/plugin/auth/token/refresh":
			refreshCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":12153,"msg":"invalid_grant: refresh token revoked"}`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := pool.New("")
	a := &auth.Auth{
		UID:          "u-ka-dead",
		AccessToken:  "at-dead",
		RefreshToken: "rt-dead",
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
		Domain:       "www.workbuddy.cn",
	}
	p.Add(a)
	p.Disable("u-ka-dead", "refresh session dead")

	up := &upstream.Client{HTTP: srv.Client(), ChatBaseCN: srv.URL, BillingBaseCN: srv.URL}
	// 先通过 RefreshAfter401 确认 rt-dead 为 12153 吊销态。
	if ok, err := up.RefreshAfter401(a, "at-dead"); ok || !upstream.IsSessionDead(err) {
		t.Fatalf("seed RefreshAfter401: ok=%v err=%v", ok, err)
	}
	if refreshCalls.Load() != 1 {
		t.Fatalf("seed calls = %d, want 1", refreshCalls.Load())
	}

	s := New(Config{
		Pool:                   p,
		Upstream:               up,
		IncludeDisabledInTasks: true,
		KeepaliveRenewBefore:   24 * time.Hour,
	})

	// 自动定时保活（force=false）应跳过已判死 RT，不增加刷新请求。
	s.runKeepalive(context.Background(), false)
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("自动保活应跳过已判死 RT，实际 refreshCalls=%d", got)
	}

	// 手动全量保活（force=true）仍允许人工尝试。
	s.RunKeepaliveNow()
	if got := refreshCalls.Load(); got != 2 {
		t.Fatalf("手动保活应允许尝试刷新，实际 refreshCalls=%d want 2", got)
	}
}
