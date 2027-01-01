// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"context"
	"reflect"
	"testing"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/livecfg"
)

// TestWithPaidFallbackCandidates 验证 models.paid_on_rate_limit 的候选展开：
// 只给 WorkBuddy 候选追加 -paid 积分候选（紧跟原候选），不改新平台、不给已带
// -paid 的候选二次后缀、不重复。
func TestWithPaidFallbackCandidates(t *testing.T) {
	h := NewHandler(Config{Live: livecfg.New(livecfg.Snapshot{PaidOnRateLimit: true})})
	in := []string{"cn:deepseek-v4.1-flash", "global:deepseek-v4.1-flash", "workbuddy:cn:deepseek-v4.1-flash", "traework:cn:deepseek-v4.1-flash", "cn:deepseek-v4.1-flash-paid"}
	want := []string{
		"cn:deepseek-v4.1-flash", "cn:deepseek-v4.1-flash-paid",
		"global:deepseek-v4.1-flash", "global:deepseek-v4.1-flash-paid",
		"workbuddy:cn:deepseek-v4.1-flash", "workbuddy:cn:deepseek-v4.1-flash-paid",
		"traework:cn:deepseek-v4.1-flash",
	}
	got := h.withPaidFallbackCandidates(context.Background(), in)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("withPaidFallbackCandidates = %v, want %v", got, want)
	}

	off := NewHandler(Config{Live: livecfg.New(livecfg.Snapshot{})})
	if got := off.withPaidFallbackCandidates(context.Background(), []string{"cn:deepseek-v4.1-flash"}); !reflect.DeepEqual(got, []string{"cn:deepseek-v4.1-flash"}) {
		t.Fatalf("开关关闭时不应改动候选链: %v", got)
	}
}

func TestIsModelRateLimitFailure(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"6004 上游原文", `{"error":{"message":"{\"code\":6004,\"msg\":\"model quota exhausted\"}","code":"rate_limit_exceeded"}}`, true},
		{"14024 模型池限额", `{"error":{"message":"{\"code\":14024,\"msg\":\"model pool limit\"}","code":"rate_limit_exceeded"}}`, true},
		{"模型级冷却网关文案 + hint", `{"error":{"message":"model is unavailable on every account (per-model cooldown), try another model","code":"model_unavailable","gateway_hint":"model_blocked: 1 account(s) cooling down or not taking this model; upstream: 6004 model rate limit"}}`, true},
		{"11115 上下文超限不是限流", `{"error":{"message":"{\"code\":11115,\"msg\":\"prompt is too long\"}","code":"prompt_too_long"}}`, false},
		{"非 JSON", `not-json`, false},
	}
	for _, c := range cases {
		if got := isModelRateLimitFailure([]byte(c.body)); got != c.want {
			t.Errorf("%s: isModelRateLimitFailure = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestPaidFallbackCNOnModelRateLimit 验证国内版：原模型 6004 模型级限流后，
// 同一请求内自动顺延到 cn:deepseek-v4.1-flash-paid 并成功；冷却期内的下一次请求
// 同样先撞原候选（本地模型级阻塞，无上游调用）再解锁积分候选。
func TestPaidFallbackCNOnModelRateLimit(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cu := &candidateTestUpstream{
		cnModels: []string{"deepseek-v4.1-flash"},
		onChat: func(host, model string, _ []byte) (int, string, string) {
			if model == "deepseek-v4.1-flash" {
				return 429, "application/json", `{"code":6004,"msg":"model quota exhausted, reset at 2099-01-01 00:00:00"}`
			}
			return 200, "text/event-stream", sseOK
		},
	}
	cn := &auth.Auth{UID: "cn11111111", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	h := NewHandler(Config{
		Pool:     testPoolWith(cn),
		Upstream: cu.client(t),
		Live:     livecfg.New(livecfg.Snapshot{PaidOnRateLimit: true}),
	})

	req := `{"model":"cn:deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`
	rec := post(h, "/v1/chat/completions", req)
	if rec.Code != 200 {
		t.Fatalf("6004 后应自动走 -paid 积分候选成功: %d %s", rec.Code, rec.Body)
	}
	want := []string{"cn.fake:deepseek-v4.1-flash", "cn.fake:deepseek-v4.1-flash-paid"}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}

	// 原模型的 6004 模型级冷却还在：先撞原候选（本地模型级阻塞，零上游调用）→ 解锁 -paid 成功。
	rec = post(h, "/v1/chat/completions", req)
	if rec.Code != 200 {
		t.Fatalf("冷却期内第二次请求应顺延 -paid 成功: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"cn.fake:deepseek-v4.1-flash-paid"}) {
		t.Fatalf("冷却期内第二次 calls = %v, want 只有 -paid", calls)
	}
}

// TestPaidFallbackGlobalOnModelRateLimit 验证国际版同一规则：global: 前缀原样保留。
func TestPaidFallbackGlobalOnModelRateLimit(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cu := &candidateTestUpstream{
		cnModels: []string{"glm-5.2"},
		glModels: []string{"deepseek-v4.1-flash"},
		onChat: func(host, model string, _ []byte) (int, string, string) {
			if model == "deepseek-v4.1-flash" {
				return 429, "application/json", `{"code":6004,"msg":"model quota exhausted, reset at 2099-01-01 00:00:00"}`
			}
			return 200, "text/event-stream", sseOK
		},
	}
	gl := &auth.Auth{UID: "gl11111111", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
	h := NewHandler(Config{
		Pool:          testPoolWith(gl),
		Upstream:      cu.client(t),
		GlobalEnabled: true,
		Live:          livecfg.New(livecfg.Snapshot{PaidOnRateLimit: true}),
	})

	rec := post(h, "/v1/chat/completions", `{"model":"global:deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code != 200 {
		t.Fatalf("国际版 6004 后应自动走 -paid 积分候选成功: %d %s", rec.Code, rec.Body)
	}
	want := []string{"global.fake:deepseek-v4.1-flash", "global.fake:deepseek-v4.1-flash-paid"}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

// TestPaidFallbackSwitchOff 验证开关关闭（默认）时 6004 不会产生任何 -paid 调用。
func TestPaidFallbackSwitchOff(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cu := &candidateTestUpstream{
		cnModels: []string{"deepseek-v4.1-flash"},
		onChat: func(host, model string, _ []byte) (int, string, string) {
			if model == "deepseek-v4.1-flash" {
				return 429, "application/json", `{"code":6004,"msg":"model quota exhausted"}`
			}
			return 200, "text/event-stream", sseOK
		},
	}
	cn := &auth.Auth{UID: "cn11111111", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	h := NewHandler(Config{Pool: testPoolWith(cn), Upstream: cu.client(t), Live: livecfg.New(livecfg.Snapshot{})})

	rec := post(h, "/v1/chat/completions", `{"model":"cn:deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code == 200 {
		t.Fatalf("开关关闭时 6004 不应成功: %s", rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"cn.fake:deepseek-v4.1-flash"}) {
		t.Fatalf("开关关闭时不应追加 -paid 调用: %v", calls)
	}
}

// TestPaidFallbackOnlyOnModelRateLimit 验证不是模型级限流的错误（11115 上下文超限）
// 不会触发 -paid 积分候选（不能随便花积分）。
func TestPaidFallbackOnlyOnModelRateLimit(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cu := &candidateTestUpstream{
		cnModels: []string{"deepseek-v4.1-flash"},
		onChat: func(host, model string, _ []byte) (int, string, string) {
			return 400, "application/json", `{"code":11115,"msg":"prompt is too long: 100 > 10"}`
		},
	}
	cn := &auth.Auth{UID: "cn11111111", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	h := NewHandler(Config{Pool: testPoolWith(cn), Upstream: cu.client(t), Live: livecfg.New(livecfg.Snapshot{PaidOnRateLimit: true})})

	rec := post(h, "/v1/chat/completions", `{"model":"cn:deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code != 400 {
		t.Fatalf("11115 应原样回 400: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"cn.fake:deepseek-v4.1-flash"}) {
		t.Fatalf("非模型级限流不应触发 -paid: %v", calls)
	}
}

// TestPaidFallbackNoDoubleSuffix 验证本来就是 -paid 的模型名不会再被追加第二次。
func TestPaidFallbackNoDoubleSuffix(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cu := &candidateTestUpstream{
		cnModels: []string{"deepseek-v4.1-flash-paid"},
		onChat: func(host, model string, _ []byte) (int, string, string) {
			return 200, "text/event-stream", sseOK
		},
	}
	cn := &auth.Auth{UID: "cn11111111", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	h := NewHandler(Config{Pool: testPoolWith(cn), Upstream: cu.client(t), Live: livecfg.New(livecfg.Snapshot{PaidOnRateLimit: true})})

	rec := post(h, "/v1/chat/completions", `{"model":"cn:deepseek-v4.1-flash-paid","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code != 200 {
		t.Fatalf("直接请求 -paid 应成功: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"cn.fake:deepseek-v4.1-flash-paid"}) {
		t.Fatalf("不应二次追加 -paid: %v", calls)
	}
}

// TestPaidFallbackCrossRealmBareName 验证 cross_realm 下裸名的 -paid 积分候选仍按
// 原模型的域目录分流（目录里没有 -paid 名，不能因此把积分候选判成只走国内版）。
func TestPaidFallbackCrossRealmBareName(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cu := &candidateTestUpstream{
		cnModels: []string{},
		glModels: []string{"deepseek-v4.1-flash"},
		onChat: func(host, model string, _ []byte) (int, string, string) {
			if model == "deepseek-v4.1-flash" {
				return 429, "application/json", `{"code":6004,"msg":"model quota exhausted"}`
			}
			return 200, "text/event-stream", sseOK
		},
	}
	gl := &auth.Auth{UID: "gl11111111", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
	up := cu.client(t)
	if _, err := up.FetchModels(gl); err != nil { // 预热域目录（跨域分流按目录判域）
		t.Fatalf("global 目录: %v", err)
	}
	h := NewHandler(Config{
		Pool:          testPoolWith(gl),
		Upstream:      up,
		GlobalEnabled: true,
		Live:          livecfg.New(livecfg.Snapshot{PaidOnRateLimit: true, CrossRealm: livecfg.CrossRealmMerge}),
	})

	rec := post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code != 200 {
		t.Fatalf("跨域裸名应能顺延到国际版 -paid: %d %s", rec.Code, rec.Body)
	}
	want := []string{"global.fake:deepseek-v4.1-flash", "global.fake:deepseek-v4.1-flash-paid"}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

// TestPaidFallbackDirectPaidNameWithMultiCandidateRoute 验证用户直接点名 -paid 模型
// （多候选路由链里）不会被当成「没有原候选的积分候选」丢掉。
func TestPaidFallbackDirectPaidNameWithMultiCandidateRoute(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	resetModelsCache(t)

	cu := &candidateTestUpstream{
		cnModels: []string{"deepseek-v4.1-flash-paid", "glm-5.2"},
		onChat: func(host, model string, _ []byte) (int, string, string) {
			return 200, "text/event-stream", sseOK
		},
	}
	cn := &auth.Auth{UID: "cn11111111", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	h := NewHandler(Config{
		Pool:     testPoolWith(cn),
		Upstream: cu.client(t),
		Live: livecfg.New(livecfg.Snapshot{
			PaidOnRateLimit: true,
			ModelRoutes: []livecfg.ModelRoute{{
				Match:           "my-flash",
				Targets:         []string{"cn:deepseek-v4.1-flash-paid", "cn:glm-5.2"},
				OverrideCatalog: true,
			}},
		}),
	})

	rec := post(h, "/v1/chat/completions", `{"model":"my-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	if rec.Code != 200 {
		t.Fatalf("直接点名 -paid 多候选路由应成功: %d %s", rec.Code, rec.Body)
	}
	if calls := cu.takeCalls(); !reflect.DeepEqual(calls, []string{"cn.fake:deepseek-v4.1-flash-paid"}) {
		t.Fatalf("直接点名的 -paid 候选不应被丢弃: %v", calls)
	}
}
