// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

// TestCatalogRefresh12153PropagatesSessionDead 目录探测 401 后按需刷新拿到 12153 时，
// fetchV3ConfigModelMap / fetchEnterpriseModels 必须把 ErrSessionDead 透出（不能只打 WARN
// 后返回普通 401 错误），供调用方禁用该号（issue #53）。
func TestCatalogRefresh12153PropagatesSessionDead(t *testing.T) {
	t.Run("v3/config", func(t *testing.T) {
		f := newUpFake(t)
		f.onFunc(http.MethodGet, "/v3/config", func(*upReq) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     http.Header{"Content-Type": []string{"text/html"}},
				Body:       newStringReadCloser(apisix401HTML),
			}, nil
		})
		f.on(http.MethodPost, "/v2/plugin/auth/token/refresh", 401, `{"code":12153,"msg":"12153:refresh token revoked"}`)

		a := &auth.Auth{UID: "u-v3-12153", AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: time.Now().Add(time.Hour).Unix()}
		_, err := upClient(f).fetchV3ConfigModelMap(a)
		var ue *Error
		if !errors.As(err, &ue) || ue.Kind != ErrSessionDead {
			t.Fatalf("fetchV3ConfigModelMap want ErrSessionDead, got %v", err)
		}
	})

	t.Run("enterprise_models", func(t *testing.T) {
		f := newUpFake(t)
		f.onFunc(http.MethodGet, entModelsPath("ent-1"), func(*upReq) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     http.Header{"Content-Type": []string{"text/html"}},
				Body:       newStringReadCloser(apisix401HTML),
			}, nil
		})
		f.on(http.MethodPost, "/v2/plugin/auth/token/refresh", 401, `{"code":12153,"msg":"12153:refresh token revoked"}`)

		a := fullEntAuth()
		a.AccessToken, a.RefreshToken, a.ExpiresAt = "at-old", "rt-old", time.Now().Add(time.Hour).Unix()
		_, err := upClient(f).fetchEnterpriseModels(a)
		var ue *Error
		if !errors.As(err, &ue) || ue.Kind != ErrSessionDead {
			t.Fatalf("fetchEnterpriseModels want ErrSessionDead, got %v", err)
		}
	})
}

// TestRefreshAfter401SessionDeadBlocksUntilRTChanges 验证 12153 的负缓存按 RT 永久阻断：
// 短冷却窗口早已过去也不再打 /token/refresh；换新 RT（重新登录）才恢复。
func TestRefreshAfter401SessionDeadBlocksUntilRTChanges(t *testing.T) {
	origCooldown := refreshAfter401Cooldown
	refreshAfter401Cooldown = time.Nanosecond
	t.Cleanup(func() { refreshAfter401Cooldown = origCooldown })

	var refreshCalls atomic.Int32
	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(r *upReq) (*http.Response, error) {
		refreshCalls.Add(1)
		if r.header.Get("X-Refresh-Token") == "rt-new" {
			return jsonResp(200, `{"code":0,"data":{"accessToken":"new-at","refreshToken":"rt-new-2","expiresIn":3600}}`), nil
		}
		return jsonResp(401, `{"code":12153,"msg":"12153:refresh token revoked"}`), nil
	})
	f.on(http.MethodGet, "/v2/plugin/account", 200, `{"code":0,"data":{"uid":"u-dead-rt"}}`)

	a := &auth.Auth{UID: "u-dead-rt", AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	c := upClient(f)

	if ok, err := c.RefreshAfter401(a, "at-old"); ok || err == nil {
		t.Fatalf("first RefreshAfter401: ok=%v err=%v, want ErrSessionDead", ok, err)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("refreshCalls = %d, want 1", got)
	}
	time.Sleep(time.Millisecond) // 让 1ns 短冷却窗口彻底过期
	if ok, err := c.RefreshAfter401(a, "at-old"); ok || err == nil {
		t.Fatalf("second RefreshAfter401 after cooldown: ok=%v err=%v, want cached ErrSessionDead", ok, err)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("12153 dead RT should not be retried after short cooldown: refreshCalls=%d", got)
	}

	a.RefreshToken = "rt-new" // 重新登录换发新 RT
	if ok, err := c.RefreshAfter401(a, "at-old"); !ok || err != nil {
		t.Fatalf("new RT should bypass dead cache: ok=%v err=%v", ok, err)
	}
	if got := refreshCalls.Load(); got != 2 {
		t.Fatalf("refreshCalls after new RT = %d, want 2", got)
	}
}
