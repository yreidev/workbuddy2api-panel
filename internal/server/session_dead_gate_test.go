// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

// session_dead_gate_test.go 短窗连续多号 12153 止损熔断门测试：
// 覆盖状态机本身（单号不触发、阈值激活、不续期、剪枝、按域+出口隔离、成功提前解除），
// 以及对话、联网搜索、单号测活豁免与恢复、已禁用号复测防误触和多候选降级。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/livecfg"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

func TestSessionDeadGateSameAccountNeverTriggers(t *testing.T) {
	var g sessionDeadGate
	key := sessionDeadKey{realm: "cn", exit: ""}
	for i := 0; i < 5; i++ {
		if active, _ := g.note(key, "", "u1"); active {
			t.Fatalf("第 %d 次单号 12153 不应触发熔断", i+1)
		}
	}
	if active, _ := g.active(key); active {
		t.Fatal("单号反复 12153 不应处于激活态")
	}
}

func TestSessionDeadGateThresholdWindowAndNoExtend(t *testing.T) {
	var g sessionDeadGate
	key := sessionDeadKey{realm: "cn", exit: ""}

	// 窗外旧命中应被惰性剪枝，不与本次合并激活。
	g.hits = map[sessionDeadKey]map[string]time.Time{
		key: {"stale": time.Now().Add(-2 * sessionDeadBurstWindow)},
	}
	if active, _ := g.note(key, "", "u1"); active {
		t.Fatal("窗外旧命中应被剪枝，仅 1 个新号不应激活")
	}
	if _, ok := g.hits[key]["stale"]; ok {
		t.Fatal("窗外旧命中应被删除")
	}

	// 窗内第 2 个不同号触发激活并清空判定窗。
	active, until := g.note(key, "", "u2")
	if !active || until.IsZero() {
		t.Fatalf("第 2 个不同号应激活熔断: active=%v until=%v", active, until)
	}
	if _, ok := g.hits[key]; ok {
		t.Fatalf("激活后应清空判定窗: %+v", g.hits[key])
	}

	// 激活期内新命中不续期、不记账。
	active2, until2 := g.note(key, "", "u3")
	if !active2 || !until2.Equal(until) {
		t.Fatalf("激活期内新命中不应续期: %v -> %v", until, until2)
	}
	if len(g.hits[key]) != 0 {
		t.Fatalf("激活期内不应重新记账: %+v", g.hits[key])
	}

	// 到期后自然解除。
	g.until[key] = time.Now().Add(-time.Second)
	if ok, _ := g.active(key); ok {
		t.Fatal("过期后应自然解除")
	}
}

func TestSessionDeadGateIsolatedByRealmAndExit(t *testing.T) {
	var g sessionDeadGate
	cnA := sessionDeadKey{realm: "cn", exit: "ip:A"}
	cnB := sessionDeadKey{realm: "cn", exit: "ip:B"}
	glA := sessionDeadKey{realm: "global", exit: "ip:A"}

	if active, _ := g.note(cnA, "代理「甲」", "u1"); active {
		t.Fatal("首次命中不应激活")
	}
	// 同出口不同域、同域不同出口互不累加。
	if active, _ := g.note(glA, "代理「甲」", "g1"); active {
		t.Fatal("同出口国际版不应与国内版合并计数")
	}
	if active, _ := g.note(cnB, "代理「乙」", "u2"); active {
		t.Fatal("同域不同出口不应合并计数")
	}
	// cn/ip:A 第 2 个号触发，仅熔断 cn/ip:A。
	if active, _ := g.note(cnA, "代理「甲」", "u3"); !active {
		t.Fatal("同域同出口第 2 个号应激活")
	}
	if ok, _ := g.active(cnA); !ok {
		t.Fatal("cn/ip:A 应激活")
	}
	if ok, _ := g.active(cnB); ok {
		t.Fatal("cn/ip:B 不应受影响")
	}
	if ok, _ := g.active(glA); ok {
		t.Fatal("global/ip:A 不应受影响")
	}

	// 成功请求可提前解除对应 (realm, exit) 熔断并清零计数。
	if !g.clear(cnA, "代理「甲」", "test(u4)") {
		t.Fatal("clear 应返回 true 表示解除了激活态")
	}
	if ok, _ := g.active(cnA); ok {
		t.Fatal("clear 后 cn/ip:A 应立即解除")
	}
}

// TestChatSessionDeadBurstStopsRotationAndBlocksSubsequentRetries 复现线上「发对话即 401 + 12153」场景：
// 池内 5 个健康号、MaxRotate=5；第 1 笔请求连掉 2 号立即止损，保住后 3 个健康号；
// 紧接着客户端自动重试的第 2、3 笔请求直接事前拦截（0 上游请求），不再逐号送死。
func TestChatSessionDeadBurstStopsRotationAndBlocksSubsequentRetries(t *testing.T) {
	fastRotate(t)
	var mu sync.Mutex
	chatCalls := map[string]int{}
	refreshCalls := map[string]int{}

	up := &upstream.Client{
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			switch r.URL.Path {
			case "/v2/chat/completions":
				chatCalls[r.Header.Get("Authorization")]++
				mu.Unlock()
				return textResp(http.StatusUnauthorized, "text/html", serverAPISIX401HTML), nil
			case "/v2/plugin/auth/token/refresh":
				refreshCalls[r.Header.Get("X-Refresh-Token")]++
				mu.Unlock()
				return textResp(http.StatusUnauthorized, "application/json",
					`{"code":12153,"msg":"12153:refresh token failed:idsvc token: invalid_grant: refresh token revoked (http 401)"}`), nil
			default:
				mu.Unlock()
				return textResp(http.StatusNotFound, "application/json", `{"code":404}`), nil
			}
		})},
		ChatBaseCN:    "https://fake.example",
		BillingBaseCN: "https://fake.example",
	}

	p := testPoolWith(
		&auth.Auth{UID: "u1", AccessToken: "at1", RefreshToken: "rt1", ExpiresAt: 9999999999},
		&auth.Auth{UID: "u2", AccessToken: "at2", RefreshToken: "rt2", ExpiresAt: 9999999999},
		&auth.Auth{UID: "u3", AccessToken: "at3", RefreshToken: "rt3", ExpiresAt: 9999999999},
		&auth.Auth{UID: "u4", AccessToken: "at4", RefreshToken: "rt4", ExpiresAt: 9999999999},
		&auth.Auth{UID: "u5", AccessToken: "at5", RefreshToken: "rt5", ExpiresAt: 9999999999},
	)
	for uid, c := range map[string]int64{"u1": 5000, "u2": 4000, "u3": 3000, "u4": 2000, "u5": 1000} {
		p.SetCredits(uid, c, c)
	}

	h := NewHandler(Config{Pool: p, Upstream: up, MaxRotate: 5})

	// 第 1 笔请求：最多消耗 2 个号即触发止损熔断，保留 12153 原文并返回 Retry-After。
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"stream":true}`)))
	if rec1.Code != http.StatusServiceUnavailable {
		t.Fatalf("req1 status=%d body=%s", rec1.Code, rec1.Body)
	}
	msg1, code1, hint1 := fullErrorBody(t, rec1)
	if code1 != sessionDeadCircuitCode {
		t.Fatalf("req1 code=%q want %q (body=%s)", code1, sessionDeadCircuitCode, rec1.Body)
	}
	if !strings.Contains(msg1, "12153") || !strings.Contains(hint1, sessionDeadCircuitCode) {
		t.Fatalf("req1 应保留上游 12153 原文并带止损 hint: msg=%q hint=%q", msg1, hint1)
	}
	if rec1.Header().Get("Retry-After") == "" {
		t.Fatal("req1 触发止损应附带 Retry-After 头")
	}

	mu.Lock()
	totalChatAfterReq1 := 0
	for _, n := range chatCalls {
		totalChatAfterReq1 += n
	}
	totalRefreshAfterReq1 := 0
	for _, n := range refreshCalls {
		totalRefreshAfterReq1 += n
	}
	mu.Unlock()
	if totalChatAfterReq1 != 2 || totalRefreshAfterReq1 != 2 {
		t.Fatalf("第 1 笔请求应在 2 号 12153 后立即止损: chatCalls=%v refreshCalls=%v", chatCalls, refreshCalls)
	}

	// 客户端紧接着重试第 2、3 笔请求：必须事前 0 上游请求拦截，保住剩下的 3 个健康号！
	for attempt := 2; attempt <= 3; attempt++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"stream":true}`)))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("req%d status=%d body=%s", attempt, rec.Code, rec.Body)
		}
		_, code, hint := fullErrorBody(t, rec)
		if code != sessionDeadCircuitCode || !strings.Contains(hint, sessionDeadCircuitCode) {
			t.Fatalf("req%d 应由熔断门事前挡回: code=%q hint=%q body=%s", attempt, code, hint, rec.Body)
		}
		if rec.Header().Get("Retry-After") == "" {
			t.Fatalf("req%d 应带 Retry-After", attempt)
		}
	}

	mu.Lock()
	totalChatAfterRetries := 0
	for _, n := range chatCalls {
		totalChatAfterRetries += n
	}
	mu.Unlock()
	if totalChatAfterRetries != 2 {
		t.Fatalf("熔断激活期内客户端重试不得再发出任何上游请求: chatCalls=%v", chatCalls)
	}

	disabledCnt, healthyCnt := 0, 0
	for _, st := range p.List() {
		if st.Disabled {
			disabledCnt++
		} else {
			healthyCnt++
		}
	}
	if disabledCnt != 2 || healthyCnt != 3 {
		t.Fatalf("应仅禁用 2 个号、完好保住其余 3 个健康号: disabled=%d healthy=%d", disabledCnt, healthyCnt)
	}
}

// TestChatSessionDeadDirect12153AndNeedsRefreshBurst 验证对话直出 12153 与临期提前刷新 12153 同样触发止损门。
func TestChatSessionDeadDirect12153AndNeedsRefreshBurst(t *testing.T) {
	fastRotate(t)
	var mu sync.Mutex
	calls := 0
	up := fullClient(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return fullJSONResp(http.StatusUnauthorized, `{"code":12153,"msg":"Offline user session not found"}`), nil
	})
	// u1 走提前刷新（NeedsRefresh），u2 走对话直出 12153，u3 应被熔断门保住不被打。
	p := testPoolWith(
		&auth.Auth{UID: "u1", AccessToken: "at1", RefreshToken: "rt1", ExpiresAt: time.Now().Add(time.Minute).Unix()},
		&auth.Auth{UID: "u2", AccessToken: "at2", ExpiresAt: 9999999999},
		&auth.Auth{UID: "u3", AccessToken: "at3", ExpiresAt: 9999999999},
	)
	p.SetCredits("u1", 5000, 5000)
	p.SetCredits("u2", 4000, 4000)
	p.SetCredits("u3", 1000, 1000)

	h := NewHandler(Config{Pool: p, Upstream: up, MaxRotate: 5})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	if _, code, _ := fullErrorBody(t, rec); code != sessionDeadCircuitCode {
		t.Fatalf("code=%q want %q", code, sessionDeadCircuitCode)
	}
	if st, _ := p.Status("u3"); st.Disabled {
		t.Fatalf("u3 应被止损熔断门保护未触碰: %+v", st)
	}
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("仅应打 2 次上游（u1 刷新 + u2 对话），实际 %d", gotCalls)
	}
}

// TestChatSessionDeadRotatesToOtherExitAndRealm 验证按出口与按域隔离：
// 出口 A 熔断时跳过同出口剩余号、切到出口 B 成功；cn_first 模式下国内版熔断时保护国内剩余号、切去国际版。
func TestChatSessionDeadRotatesToOtherExitAndRealm(t *testing.T) {
	fastRotate(t)

	t.Run("同域多出口切换不误伤熔断出口余号", func(t *testing.T) {
		var mu sync.Mutex
		calls := map[string]int{}
		up := newFakeUpstream(t, func(authz string) (int, string, bool) {
			mu.Lock()
			calls[authz]++
			mu.Unlock()
			if authz == "Bearer at-b" {
				return 200, sseOK, true
			}
			return 401, `{"code":12153,"msg":"Offline user session not found"}`, false
		})
		p := testPoolWith(
			&auth.Auth{UID: "a1", AccessToken: "at-a1", ExpiresAt: 9999999999},
			&auth.Auth{UID: "a2", AccessToken: "at-a2", ExpiresAt: 9999999999},
			&auth.Auth{UID: "a3", AccessToken: "at-a3", ExpiresAt: 9999999999},
			&auth.Auth{UID: "b1", AccessToken: "at-b", ExpiresAt: 9999999999},
		)
		for uid, c := range map[string]int64{"a1": 5000, "a2": 4000, "a3": 3000, "b1": 1000} {
			p.SetCredits(uid, c, c)
		}
		p.SetExitKey(func(uid string) (string, string) {
			if uid == "b1" {
				return "ip:B", "代理「乙」"
			}
			return "ip:A", "代理「甲」"
		})
		h := NewHandler(Config{Pool: p, Upstream: up, MaxRotate: 5})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("出口 A 熔断后应切到出口 B 成功: code=%d body=%s", rec.Code, rec.Body)
		}
		if calls["Bearer at-a3"] != 0 || calls["Bearer at-b"] != 1 {
			t.Fatalf("出口 A 余号 a3 不应被试，应直接切 b1: calls=%v", calls)
		}
		if st, _ := p.Status("a3"); st.Disabled {
			t.Fatalf("a3 应保持健康未禁用: %+v", st)
		}
	})

	t.Run("cn_first 国内版熔断自动切国际版并保护国内余号", func(t *testing.T) {
		auth.SetGlobalEnabled(true)
		t.Cleanup(func() { auth.SetGlobalEnabled(true) })
		var mu sync.Mutex
		calls := map[string]int{}
		catalogJSON := `{"code":0,"data":{"models":[{"id":"m-both"}],"agents":[{"name":"cli","models":["m-both"]}]}}`
		up := &upstream.Client{
			HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/chat/completions") {
					authz := r.Header.Get("Authorization")
					mu.Lock()
					calls[authz]++
					mu.Unlock()
					if authz == "Bearer at-gl" {
						return textResp(http.StatusOK, "text/event-stream", sseOK), nil
					}
					return textResp(http.StatusUnauthorized, "application/json", `{"code":12153,"msg":"Offline user session not found"}`), nil
				}
				return textResp(http.StatusOK, "application/json", catalogJSON), nil
			})},
			ChatBaseCN:        "https://cn.fake",
			BillingBaseCN:     "https://cn.fake",
			ChatBaseGlobal:    "https://global.fake",
			BillingBaseGlobal: "https://global.fake",
			GlobalEnabled:     true,
		}
		cn1 := &auth.Auth{UID: "cn1", AccessToken: "at-cn1", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
		cn2 := &auth.Auth{UID: "cn2", AccessToken: "at-cn2", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
		cn3 := &auth.Auth{UID: "cn3", AccessToken: "at-cn3", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
		gl1 := &auth.Auth{UID: "gl1", AccessToken: "at-gl", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
		p := testPoolWith(cn1, cn2, cn3, gl1)
		for uid, c := range map[string]int64{"cn1": 5000, "cn2": 4000, "cn3": 3000, "gl1": 1000} {
			p.SetCredits(uid, c, c)
		}
		if _, err := up.FetchModels(cn1); err != nil {
			t.Fatalf("cn catalog: %v", err)
		}
		if _, err := up.FetchModels(gl1); err != nil {
			t.Fatalf("global catalog: %v", err)
		}
		h := NewHandler(Config{
			Pool:          p,
			Upstream:      up,
			MaxRotate:     5,
			GlobalEnabled: true,
			Live:          livecfg.New(livecfg.Snapshot{CrossRealm: livecfg.CrossRealmCNFirst}),
		})

		// 第 1 笔：cn1、cn2 触发国内版熔断，跳过 cn3 直接切国际版 gl1 成功。
		if rec := serveCrossRealm(h, "m-both", ""); rec.Code != http.StatusOK {
			t.Fatalf("req1 应切国际版成功: code=%d body=%s", rec.Code, rec.Body)
		}
		// 第 2 笔：国内版仍在熔断期，事前直接跳过 cn3 命中 gl1。
		if rec := serveCrossRealm(h, "m-both", ""); rec.Code != http.StatusOK {
			t.Fatalf("req2 应直接走国际版成功: code=%d body=%s", rec.Code, rec.Body)
		}
		if calls["Bearer at-cn3"] != 0 || calls["Bearer at-gl"] != 2 {
			t.Fatalf("cn3 不应被触碰，两次都应切到 gl1: calls=%v", calls)
		}
		if st, _ := p.Status("cn3"); st.Disabled {
			t.Fatalf("cn3 应完好保留: %+v", st)
		}
	})
}

// TestChatSessionDeadLivenessProbeBypassAndEarlyResume 验证熔断激活期内单号测活放行，
// 且测通后立即提前解除熔断门恢复普通对话。
func TestChatSessionDeadLivenessProbeBypassAndEarlyResume(t *testing.T) {
	fastRotate(t)
	var mu sync.Mutex
	failDead := true
	up := newFakeUpstream(t, func(authz string) (int, string, bool) {
		mu.Lock()
		bad := failDead
		mu.Unlock()
		if bad {
			return 401, `{"code":12153,"msg":"Offline user session not found"}`, false
		}
		return 200, sseOK, true
	})
	p := testPoolWith(
		&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999},
		&auth.Auth{UID: "u2", AccessToken: "at2", ExpiresAt: 9999999999},
		&auth.Auth{UID: "u3", AccessToken: "at3", ExpiresAt: 9999999999},
	)
	for uid, c := range map[string]int64{"u1": 5000, "u2": 4000, "u3": 1000} {
		p.SetCredits(uid, c, c)
	}
	h := NewHandler(Config{Pool: p, Upstream: up, MaxRotate: 5})

	// 先触发熔断。
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`)))
	if _, code, _ := fullErrorBody(t, rec); code != sessionDeadCircuitCode {
		t.Fatalf("应已触发熔断: status=%d body=%s", rec.Code, rec.Body)
	}

	// 管理员修好配置后，对 u3 发起单号测活应放行并成功解除熔断门。
	mu.Lock()
	failDead = false
	mu.Unlock()
	res, _, err := h.TestAccount(context.Background(), "u3", "m", false)
	if err != nil || !res.OK {
		t.Fatalf("单号测活应不受熔断门阻塞并成功: res=%+v err=%v", res, err)
	}

	// 解除后普通对话立即恢复 200 OK。
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("单号测活通过后普通请求应立即恢复 200: status=%d body=%s", rec2.Code, rec2.Body)
	}
}

// TestChatSessionDeadDisabledAccountLivenessDoesNotTriggerGate 验证手动复测两个本来就已禁用的号回 12153，
// 绝不会误触发止损熔断门影响同出口健康号。
func TestChatSessionDeadDisabledAccountLivenessDoesNotTriggerGate(t *testing.T) {
	fastRotate(t)
	up := newFakeUpstream(t, func(authz string) (int, string, bool) {
		if authz == "Bearer at-ok" {
			return 200, sseOK, true
		}
		return 401, `{"code":12153,"msg":"Offline user session not found"}`, false
	})
	p := testPoolWith(
		&auth.Auth{UID: "d1", AccessToken: "at-d1", ExpiresAt: 9999999999},
		&auth.Auth{UID: "d2", AccessToken: "at-d2", ExpiresAt: 9999999999},
		&auth.Auth{UID: "ok", AccessToken: "at-ok", ExpiresAt: 9999999999},
	)
	p.Disable("d1", "12153 session dead")
	p.Disable("d2", "12153 session dead")

	h := NewHandler(Config{Pool: p, Upstream: up})
	_, _, _ = h.TestAccount(context.Background(), "d1", "m", false)
	_, _, _ = h.TestAccount(context.Background(), "d2", "m", false)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("复测已禁用号不应触发熔断门: code=%d body=%s", rec.Code, rec.Body)
	}
}

// TestSearchSessionDeadBurstFailFastAndBlocksRetry 验证联网搜索遇连续多号 12153 同样立即止损，
// 且熔断期内后续搜索 0 上游请求直接拦回。
func TestSearchSessionDeadBurstFailFastAndBlocksRetry(t *testing.T) {
	fastRotate(t)
	var mu sync.Mutex
	searchCalls := map[string]int{}
	rig := &searchRig{
		reply: map[string]func() (*http.Response, error){
			"at1": func() (*http.Response, error) {
				mu.Lock()
				searchCalls["at1"]++
				mu.Unlock()
				return textResp(http.StatusUnauthorized, "application/json", `{"code":12153,"msg":"Offline user session not found"}`), nil
			},
			"at2": func() (*http.Response, error) {
				mu.Lock()
				searchCalls["at2"]++
				mu.Unlock()
				return textResp(http.StatusUnauthorized, "application/json", `{"code":12153,"msg":"Offline user session not found"}`), nil
			},
			"at3": func() (*http.Response, error) {
				mu.Lock()
				searchCalls["at3"]++
				mu.Unlock()
				return textResp(http.StatusUnauthorized, "application/json", `{"code":12153,"msg":"Offline user session not found"}`), nil
			},
		},
	}
	p := testPoolWith(
		&auth.Auth{UID: "s1", AccessToken: "at1", ExpiresAt: 9999999999},
		&auth.Auth{UID: "s2", AccessToken: "at2", ExpiresAt: 9999999999},
		&auth.Auth{UID: "s3", AccessToken: "at3", ExpiresAt: 9999999999},
	)
	for uid, c := range map[string]int64{"s1": 5000, "s2": 4000, "s3": 1000} {
		p.SetCredits(uid, c, c)
	}
	h := NewHandler(Config{Pool: p, Upstream: rig.client(), MaxRotate: 5})

	// 第 1 次搜索：s1、s2 12153 后立刻止损，保住 s3。
	st1 := &chatStat{start: time.Now()}
	_, fail1 := h.runSearch(context.Background(), upstream.SearchQuery{Query: "go"}, "m", upstream.ChatMeta{}, st1)
	if fail1 == nil || fail1.code != sessionDeadCircuitCode {
		t.Fatalf("search1 应触发止损: fail=%+v", fail1)
	}
	if searchCalls["at3"] != 0 {
		t.Fatalf("s3 不应被请求: calls=%v", searchCalls)
	}

	// 第 2 次搜索重试：事前 0 请求拦截。
	st2 := &chatStat{start: time.Now()}
	_, fail2 := h.runSearch(context.Background(), upstream.SearchQuery{Query: "go"}, "m", upstream.ChatMeta{}, st2)
	if fail2 == nil || fail2.code != sessionDeadCircuitCode {
		t.Fatalf("search2 应被事前拦截: fail=%+v", fail2)
	}
	if searchCalls["at3"] != 0 {
		t.Fatalf("search2 不得触碰 s3: calls=%v", searchCalls)
	}
	if st, _ := p.Status("s3"); st.Disabled {
		t.Fatalf("s3 应保持健康: %+v", st)
	}
}

// TestCandidateTierDemotesSessionDeadCircuit 验证国内版处于 12153 止损熔断期时，
// 多候选调度将其降为冷层，优先选中健康的国际版备选模型。
func TestCandidateTierDemotesSessionDeadCircuit(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	cn := &auth.Auth{UID: "cn1", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	gl := &auth.Auth{UID: "gl1", AccessToken: "at-gl", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
	p := testPoolWith(cn, gl)
	h := NewHandler(Config{Pool: p, GlobalEnabled: true})

	// 熔断国内版默认出口。
	keyCN := sessionDeadKey{realm: "cn", exit: ""}
	h.sessionDead.note(keyCN, "", "c-a")
	h.sessionDead.note(keyCN, "", "c-b")

	live := h.loadLive()
	triedBase := map[string]bool{}
	if tier := h.classifyCandidateTier(context.Background(), live, triedBase, "cn:m", "workbuddy:cn", "m", false); tier != candTierCold {
		t.Fatalf("国内版处于 12153 熔断期时应降为 candTierCold，实际 %d", tier)
	}
	if tier := h.classifyCandidateTier(context.Background(), live, triedBase, "global:m", "workbuddy:global", "m", false); tier != candTierIdle {
		t.Fatalf("国际版不受影响，应保持 candTierIdle，实际 %d", tier)
	}
}
