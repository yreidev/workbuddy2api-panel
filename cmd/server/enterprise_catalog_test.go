// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestRefreshEnterpriseCatalogsOnce 只给国内版企业号拉目录；目录还新鲜时不重拉，过期才重拉；
// 被代理池拦着时不拉、保留；账号禁用后它的目录被清掉。
func TestRefreshEnterpriseCatalogsOnce(t *testing.T) {
	var calls atomic.Int32
	up := &upstream.Client{
		HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			body := `{"code":0,"data":{"models":[{"id":"claude-x"}],"agents":[{"name":"cli","models":["claude-x"]}]}}`
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})},
		ChatBaseCN:    "https://cn.fake",
		BillingBaseCN: "https://cn.fake",
	}
	p := pool.New("")
	p.Add(&auth.Auth{UID: "ent1", EnterpriseID: "ent-1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"})
	p.Add(&auth.Auth{UID: "per1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"})
	ctx := context.Background()
	now := time.Now()

	refreshEnterpriseCatalogsOnce(ctx, up, p, now)
	if _, ok := up.AccountCatalogFetched("ent1"); !ok {
		t.Fatal("企业号应拉到目录")
	}
	if _, ok := up.AccountCatalogFetched("per1"); ok {
		t.Fatal("个人号不单独拉目录")
	}
	first := calls.Load()
	if first == 0 {
		t.Fatal("应向上游拉目录")
	}

	refreshEnterpriseCatalogsOnce(ctx, up, p, now.Add(time.Minute))
	if calls.Load() != first {
		t.Error("目录还新鲜时不应重拉")
	}
	// 被代理池拦着：请求出不去，不拉也不清，留着上次的目录。
	p.SetProxyBlocked("ent1", "代理「甲」连不上")
	refreshEnterpriseCatalogsOnce(ctx, up, p, now.Add(enterpriseCatalogMaxAge+time.Minute))
	if _, ok := up.AccountCatalogFetched("ent1"); !ok || calls.Load() != first {
		t.Error("被拦的企业号不拉目录、保留上次的")
	}
	p.SetProxyBlocked("ent1", "")
	refreshEnterpriseCatalogsOnce(ctx, up, p, now.Add(enterpriseCatalogMaxAge+time.Minute))
	if calls.Load() == first {
		t.Error("目录过期后应重拉")
	}

	p.Disable("ent1", "test")
	refreshEnterpriseCatalogsOnce(ctx, up, p, time.Now())
	if _, ok := up.AccountCatalogFetched("ent1"); ok {
		t.Error("禁用的企业号目录应被清掉")
	}
}

// TestCatalogRefreshSessionDeadDisablesAndRotates 验证 Issue #53 后台模型目录刷新闭环：
//  1. CN / Global 首个候选账号遇 401 -> 刷新返回 12153 时，立即按 refresh session dead 禁用、
//     触发 onSessionDead 回调，并在同一轮立刻切换到其他正常账号拉回目录；
//  2. 后续周期不再复打已吊销账号的 /v3/config 或 /token/refresh；
//  3. 非 12153 失败（如 500）给单号加短退避，下一轮自动轮换到池里其他正常账号。
func TestCatalogRefreshSessionDeadDisablesAndRotates(t *testing.T) {
	var deadRefreshCalls, deadV3Calls atomic.Int32
	up := &upstream.Client{
		HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/v2/plugin/auth/token/refresh":
				deadRefreshCalls.Add(1)
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"code":12153,"msg":"invalid_grant: refresh token revoked"}`)),
				}, nil
			case "/v3/config":
				switch r.Header.Get("Authorization") {
				case "Bearer at-cn-dead", "Bearer at-gl-dead":
					deadV3Calls.Add(1)
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Header:     http.Header{"Content-Type": []string{"text/html"}},
						Body:       io.NopCloser(strings.NewReader(`<html>401 Authorization Required</html>`)),
					}, nil
				case "Bearer at-cn-500":
					return &http.Response{
						StatusCode: http.StatusInternalServerError,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"code":500}`)),
					}, nil
				default:
					body := `{"code":0,"data":{"models":[{"id":"glm-5.2"}],"agents":[{"name":"cli","models":["glm-5.2"]}]}}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
					}, nil
				}
			default:
				return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			}
		})},
		ChatBaseCN:        "https://cn.fake",
		BillingBaseCN:     "https://cn.fake",
		ChatBaseGlobal:    "https://gl.fake",
		BillingBaseGlobal: "https://gl.fake",
		GlobalEnabled:     true,
	}
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })

	p := pool.New("")
	p.Add(&auth.Auth{UID: "a1-cn-dead", AccessToken: "at-cn-dead", RefreshToken: "rt-cn-dead", ExpiresAt: 9999999999, Domain: "www.workbuddy.cn"})
	p.Add(&auth.Auth{UID: "a2-cn-ok", AccessToken: "at-cn-ok", RefreshToken: "rt-cn-ok", ExpiresAt: 9999999999, Domain: "www.workbuddy.cn"})
	p.Add(&auth.Auth{UID: "g1-gl-dead", AccessToken: "at-gl-dead", RefreshToken: "rt-gl-dead", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"})
	p.Add(&auth.Auth{UID: "g2-gl-ok", AccessToken: "at-gl-ok", RefreshToken: "rt-gl-ok", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"})

	hooked := map[string]int{}
	st := newCatalogRefresh()
	st.onSessionDead = func(a *auth.Auth) { hooked[a.UID]++ }

	t0 := time.Now()
	st.once(context.Background(), up, p, t0)

	// 死号立刻被隔离并触发回调，同轮由健康号拉回双域目录。
	for _, uid := range []string{"a1-cn-dead", "g1-gl-dead"} {
		accSt, ok := p.Status(uid)
		if !ok || !accSt.Disabled || accSt.DisabledReason != "refresh session dead" {
			t.Fatalf("%s 应被 refresh session dead 禁用，got %+v", uid, accSt)
		}
		if hooked[uid] != 1 {
			t.Fatalf("%s onSessionDead 应触发 1 次，got %d", uid, hooked[uid])
		}
	}
	if !up.RealmHasModel("cn", "glm-5.2") {
		t.Fatal("CN 域应在同轮切到 a2-cn-ok 拉回目录")
	}
	if !up.RealmHasModel("global", "glm-5.2") {
		t.Fatal("Global 域应在同轮切到 g2-gl-ok 拉回目录")
	}
	if got := deadRefreshCalls.Load(); got != 2 {
		t.Fatalf("两个死号合计应只刷 2 次 /token/refresh，实际 %d", got)
	}

	// 过 catalogMaxAge 再跑多轮，死号已禁用，不得再产生任何请求。
	st.once(context.Background(), up, p, t0.Add(catalogMaxAge+time.Minute))
	if got := deadRefreshCalls.Load(); got != 2 {
		t.Fatalf("后续周期不得再对已禁用死号发起刷新，实际 %d", got)
	}
	if got := deadV3Calls.Load(); got != 2 {
		t.Fatalf("后续周期不得再对已禁用死号发起 /v3/config，实际 %d", got)
	}

	// 非 12153 故障（500）：第 1 轮失败后记单号退避，第 2 轮自动切到另一个健康号恢复。
	p2 := pool.New("")
	p2.Add(&auth.Auth{UID: "c1-500", AccessToken: "at-cn-500", RefreshToken: "rt-500", ExpiresAt: 9999999999, Domain: "www.workbuddy.cn"})
	p2.Add(&auth.Auth{UID: "c2-ok", AccessToken: "at-cn-ok", RefreshToken: "rt-ok", ExpiresAt: 9999999999, Domain: "www.workbuddy.cn"})
	up2 := &upstream.Client{HTTP: up.HTTP, ChatBaseCN: "https://cn.fake", BillingBaseCN: "https://cn.fake"}
	st2 := newCatalogRefresh()
	st2.once(context.Background(), up2, p2, t0)
	if up2.RealmHasModel("cn", "glm-5.2") {
		t.Fatal("500 不应在同轮放大到其余账号")
	}
	st2.once(context.Background(), up2, p2, t0.Add(time.Minute))
	if !up2.RealmHasModel("cn", "glm-5.2") {
		t.Fatal("下一轮应跳过退避中的 c1-500，切到 c2-ok 拉回目录")
	}
}

// TestRefreshEnterpriseCatalogsSessionDeadDisablesAndPrunes 验证企业号目录定时刷新遇 12153 时：
// 立即按 refresh session dead 禁用账号、触发 onSessionDead 回调并清理其企业目录缓存。
func TestRefreshEnterpriseCatalogsSessionDeadDisablesAndPrunes(t *testing.T) {
	var failDead atomic.Bool
	var refreshCalls atomic.Int32
	up := &upstream.Client{
		HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/v2/plugin/auth/token/refresh" {
				refreshCalls.Add(1)
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"code":12153,"msg":"invalid_grant: refresh token revoked"}`)),
				}, nil
			}
			if failDead.Load() {
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"Content-Type": []string{"text/html"}},
					Body:       io.NopCloser(strings.NewReader(`<html>401 Authorization Required</html>`)),
				}, nil
			}
			if strings.HasSuffix(r.URL.Path, "/v3/config") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"models":[{"id":"claude-x"}],"agents":[{"name":"cli","models":["claude-x"]}]}}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":[{"id":"claude-x","tags":["chat"]}]}`)),
			}, nil
		})},
		ChatBaseCN:    "https://cn.fake",
		BillingBaseCN: "https://cn.fake",
	}
	p := pool.New("")
	p.Add(&auth.Auth{UID: "ent-dead", EnterpriseID: "ent-1", AccessToken: "at-ent", RefreshToken: "rt-ent", ExpiresAt: 9999999999, Domain: "www.workbuddy.cn"})
	now := time.Now()
	var hooked atomic.Int32
	refreshEnterpriseCatalogsOnceWithHook(context.Background(), up, p, now, func(*auth.Auth) { hooked.Add(1) })
	if _, ok := up.AccountCatalogFetched("ent-dead"); !ok {
		t.Fatal("首轮应拉到企业号目录")
	}

	failDead.Store(true)
	refreshEnterpriseCatalogsOnceWithHook(context.Background(), up, p, now.Add(enterpriseCatalogMaxAge+time.Minute), func(*auth.Auth) { hooked.Add(1) })
	st, ok := p.Status("ent-dead")
	if !ok || !st.Disabled || st.DisabledReason != "refresh session dead" {
		t.Fatalf("企业号目录遇 12153 应立即禁用，got %+v", st)
	}
	if hooked.Load() != 1 {
		t.Fatalf("onSessionDead 应触发 1 次，got %d", hooked.Load())
	}
	if _, ok := up.AccountCatalogFetched("ent-dead"); ok {
		t.Fatal("企业号因 12153 禁用后应立刻清理其企业目录缓存")
	}
	if refreshCalls.Load() != 1 {
		t.Fatalf("企业号双路并发遇 401 单飞刷新应只请求 1 次 /token/refresh，got %d", refreshCalls.Load())
	}
}
