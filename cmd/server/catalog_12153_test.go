// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package main

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

// TestCatalogRefresh12153DisablesAndRotates issue #53：CN 目录探测遇 12153 时立即禁用该号，
// 同一轮换下一个可用号重试（不再每分钟钉着同一个死号空刷）。
func TestCatalogRefresh12153DisablesAndRotates(t *testing.T) {
	var v3Calls atomic.Int32
	up := &upstream.Client{
		HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/v3/config"):
				v3Calls.Add(1)
				if r.Header.Get("Authorization") == "Bearer at-1" {
					return fakeResp(401, "<html><title>401 Authorization Required</title></html>"), nil
				}
				return fakeResp(200, `{"code":0,"data":{"models":[{"id":"glm-5.2"}],"agents":[{"name":"cli","models":["glm-5.2"]}]}}`), nil
			case strings.HasSuffix(r.URL.Path, "/v2/plugin/auth/token/refresh"):
				return fakeResp(401, `{"code":12153,"msg":"12153:refresh token revoked"}`), nil
			}
			return fakeResp(404, "not found"), nil
		})},
		ChatBaseCN:    "https://cn.fake",
		BillingBaseCN: "https://cn.fake",
	}
	p := pool.New("")
	p.Add(&auth.Auth{UID: "cn1", AccessToken: "at-1", RefreshToken: "rt-1", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"})
	p.Add(&auth.Auth{UID: "cn2", AccessToken: "at-2", RefreshToken: "rt-2", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"})

	newCatalogRefresh().once(context.Background(), up, p, time.Now())

	if st, _ := p.Status("cn1"); !st.Disabled || st.DisabledReason != "refresh session dead" {
		t.Fatalf("cn1 应被禁用（refresh session dead）: %+v", st)
	}
	if st, _ := p.Status("cn2"); st.Disabled {
		t.Fatal("cn2 不应被禁用")
	}
	if got := v3Calls.Load(); got != 2 {
		t.Fatalf("v3/config calls = %d, want 2（cn1 12153 后同一轮应换 cn2 重试）", got)
	}
	if !up.RealmHasModel("cn", "glm-5.2") {
		t.Fatal("换号后应拉到目录")
	}
}

// TestRefreshEnterpriseCatalogsOnce12153Disables 企业号目录探测遇 12153 同样禁用该号。
func TestRefreshEnterpriseCatalogsOnce12153Disables(t *testing.T) {
	up := &upstream.Client{
		HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/v3/config"):
				return fakeResp(401, "<html><title>401 Authorization Required</title></html>"), nil
			case strings.Contains(r.URL.Path, "/console/enterprises/"):
				return fakeResp(401, "<html><title>401 Authorization Required</title></html>"), nil
			case strings.HasSuffix(r.URL.Path, "/v2/plugin/auth/token/refresh"):
				return fakeResp(401, `{"code":12153,"msg":"12153:refresh token revoked"}`), nil
			}
			return fakeResp(404, "not found"), nil
		})},
		ChatBaseCN:    "https://cn.fake",
		BillingBaseCN: "https://cn.fake",
	}
	p := pool.New("")
	p.Add(&auth.Auth{UID: "ent1", EnterpriseID: "ent-1", AccessToken: "at-1", RefreshToken: "rt-1", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"})

	refreshEnterpriseCatalogsOnce(context.Background(), up, p, time.Now())

	if st, _ := p.Status("ent1"); !st.Disabled || st.DisabledReason != "refresh session dead" {
		t.Fatalf("ent1 应被禁用（refresh session dead）: %+v", st)
	}
}

// TestCatalogRefreshGlobal12153Disables 国际版目录探测遇 12153 只禁用产生该错误的账号，
// 同轮下一账号仍能真正探测成功（不能被 Client 级共享负缓存误伤）。
func TestCatalogRefreshGlobal12153Disables(t *testing.T) {
	g1 := &auth.Auth{UID: "g1", AccessToken: "at-1", RefreshToken: "rt-1", ExpiresAt: 9999999999}
	g2 := &auth.Auth{UID: "g2", AccessToken: "at-2", RefreshToken: "rt-2", ExpiresAt: 9999999999}
	for _, g := range []*auth.Auth{g1, g2} {
		if _, err := auth.BackfillRealmFor(g, "global"); err != nil {
			t.Fatal(err)
		}
	}
	var v3Calls atomic.Int32
	up := &upstream.Client{
		HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/v3/config"):
				v3Calls.Add(1)
				if r.Header.Get("Authorization") == "Bearer at-1" {
					return fakeResp(401, "<html><title>401 Authorization Required</title></html>"), nil
				}
				return fakeResp(200, `{"code":0,"data":{"models":[{"id":"gpt-5.5"}],"agents":[{"name":"cli","models":["gpt-5.5"]}]}}`), nil
			case strings.HasSuffix(r.URL.Path, "/v2/plugin/auth/token/refresh"):
				return fakeResp(401, `{"code":12153,"msg":"12153:refresh token revoked"}`), nil
			}
			return fakeResp(404, "not found"), nil
		})},
		ChatBaseCN:     "https://cn.fake",
		BillingBaseCN:  "https://cn.fake",
		ChatBaseGlobal: "https://global.fake",
		GlobalEnabled:  true,
	}
	p := pool.New("")
	p.Add(g1)
	p.Add(g2)

	newCatalogRefresh().once(context.Background(), up, p, time.Now())

	if st, _ := p.Status("g1"); !st.Disabled || st.DisabledReason != "refresh session dead" {
		t.Fatalf("g1 应被禁用（refresh session dead）: %+v", st)
	}
	if st, _ := p.Status("g2"); st.Disabled {
		t.Fatal("g2 不应被 g1 的 12153 误伤禁用")
	}
	if got := v3Calls.Load(); got != 2 {
		t.Fatalf("v3/config calls = %d, want 2（g1 12153 后同一轮应换 g2 真正探测）", got)
	}
	if !up.RealmHasModel("global", "gpt-5.5") {
		t.Fatal("换号后应拉到 global 目录")
	}
}
