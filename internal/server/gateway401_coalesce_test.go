// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

// 验证同一账号在短窗口内的并发 401（非 12153）只合并计一次连败，避免并发请求瞬间触发降权出池；
// 跨窗口的持续 401 仍正常累计并触发降权；非 401 的普通 ErrClient 不合并。
func TestGateway401CoalescingWindow(t *testing.T) {
	p := pool.New("")
	p.SetDegrade(3, 5*time.Minute, 30*time.Minute)
	p.Add(&auth.Auth{UID: "u-401", AccessToken: "at", RefreshToken: "rt", Domain: "www.workbuddy.cn"})
	p.Add(&auth.Auth{UID: "u-400", AccessToken: "at", RefreshToken: "rt", Domain: "www.workbuddy.cn"})

	h := NewHandler(Config{Pool: p, Upstream: &upstream.Client{}})
	h.err401Window = 40 * time.Millisecond

	err401 := &upstream.Error{Kind: upstream.ErrClient, Status: http.StatusUnauthorized, Msg: "unauthorized"}
	for range 5 {
		h.applyErrorPolicy("u-401", upstream.ErrClient, err401.Msg, "glm-5.2", err401)
	}
	st, ok := p.Status("u-401")
	if !ok {
		t.Fatal("missing u-401")
	}
	if st.ConsecutiveFails != 1 {
		t.Fatalf("同窗口 5 次并发 401 应合并为 1 次连败，实际 %d", st.ConsecutiveFails)
	}
	if !st.DegradeUntil.IsZero() {
		t.Fatalf("同窗口并发 401 不应瞬间触发降权: %v", st.DegradeUntil)
	}

	// 跨过第二个窗口累计到 2 次（未达阈值 3），第三个窗口达到阈值触发降权。
	time.Sleep(50 * time.Millisecond)
	h.applyErrorPolicy("u-401", upstream.ErrClient, err401.Msg, "glm-5.2", err401)
	st, _ = p.Status("u-401")
	if st.ConsecutiveFails != 2 || !st.DegradeUntil.IsZero() {
		t.Fatalf("跨 2 个窗口后应累计 2 次连败且未降权: %+v", st)
	}
	time.Sleep(50 * time.Millisecond)
	h.applyErrorPolicy("u-401", upstream.ErrClient, err401.Msg, "glm-5.2", err401)

	st, _ = p.Status("u-401")
	if st.DegradeUntil.IsZero() {
		t.Fatal("跨 3 个窗口达到降权阈值后应进入降权状态")
	}

	// 非 401 的普通 4xx 不走 401 合并门控，3 次立即触发降权。
	err400 := &upstream.Error{Kind: upstream.ErrClient, Status: http.StatusBadRequest, Msg: "bad request"}
	for range 3 {
		h.applyErrorPolicy("u-400", upstream.ErrClient, err400.Msg, "glm-5.2", err400)
	}
	st400, _ := p.Status("u-400")
	if st400.DegradeUntil.IsZero() {
		t.Fatalf("非 401 的 ErrClient 应照常逐次累计并触发降权: %+v", st400)
	}
}

// 验证真实并发 goroutine 同窗撞 401 仅放行 1 次，且 12153（ErrSessionDead）绝不被 401 短窗合并吞掉。
func TestGateway401CoalescingConcurrentAnd12153Bypass(t *testing.T) {
	p := pool.New("")
	p.SetDegrade(3, 5*time.Minute, 30*time.Minute)
	p.Add(&auth.Auth{UID: "u-conc", AccessToken: "at", RefreshToken: "rt", Domain: "www.workbuddy.cn"})
	h := NewHandler(Config{Pool: p, Upstream: &upstream.Client{}})
	h.err401Window = 200 * time.Millisecond

	err401 := &upstream.Error{Kind: upstream.ErrClient, Status: http.StatusUnauthorized, Msg: "unauthorized"}
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.applyErrorPolicy("u-conc", upstream.ErrClient, err401.Msg, "glm-5.2", err401)
		}()
	}
	wg.Wait()
	st, _ := p.Status("u-conc")
	if st.ConsecutiveFails != 1 {
		t.Fatalf("12 路并发 401 应只计 1 次连败，实际 %d", st.ConsecutiveFails)
	}

	// 同一窗口内紧接着收到 12153（ErrSessionDead）必须立即禁用，绝不被 401 合并门控吞掉。
	errDead := &upstream.Error{Kind: upstream.ErrSessionDead, Status: http.StatusUnauthorized, Msg: "12153:session revoked"}
	h.applyErrorPolicy("u-conc", upstream.ErrSessionDead, errDead.Msg, "glm-5.2", errDead)
	st, _ = p.Status("u-conc")
	if !st.Disabled {
		t.Fatalf("12153 ErrSessionDead 必须立即禁用账号，不得受 401 合并窗口影响: %+v", st)
	}
}
