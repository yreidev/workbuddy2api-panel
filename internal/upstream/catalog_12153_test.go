// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"errors"
	"net/http"
	"path/filepath"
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

	t.Run("v3/config direct 12153", func(t *testing.T) {
		f := newUpFake(t)
		f.on(http.MethodGet, "/v3/config", 401, `{"code":12153,"msg":"12153:refresh token revoked"}`)
		var refreshCalls atomic.Int32
		f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(*upReq) (*http.Response, error) {
			refreshCalls.Add(1)
			return jsonResp(200, `{}`), nil
		})
		a := &auth.Auth{UID: "u-v3-direct", AccessToken: "at", RefreshToken: "rt", ExpiresAt: time.Now().Add(time.Hour).Unix()}
		_, err := upClient(f).fetchV3ConfigModelMap(a)
		var ue *Error
		if !errors.As(err, &ue) || ue.Kind != ErrSessionDead {
			t.Fatalf("direct 12153 want ErrSessionDead, got %v", err)
		}
		if refreshCalls.Load() != 0 {
			t.Fatal("direct 12153 must not try token refresh")
		}
	})

	t.Run("enterprise_models direct 12153", func(t *testing.T) {
		f := newUpFake(t)
		f.on(http.MethodGet, entModelsPath("ent-1"), 401, `{"code":12153,"msg":"12153:refresh token revoked"}`)
		a := fullEntAuth()
		a.AccessToken, a.RefreshToken, a.ExpiresAt = "at", "rt", time.Now().Add(time.Hour).Unix()
		_, err := upClient(f).fetchEnterpriseModels(a)
		var ue *Error
		if !errors.As(err, &ue) || ue.Kind != ErrSessionDead {
			t.Fatalf("direct 12153 want ErrSessionDead, got %v", err)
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

// TestProbeGlobalModelsPrefersSessionDead 国际版企业号双路探测中任一路明确 12153 时，
// 要在普通错误合并/降级成功前优先返回 ErrSessionDead（与 CN probeCatalog 一致）。
func TestProbeGlobalModelsPrefersSessionDead(t *testing.T) {
	t.Run("v3 普通错 + 企业 12153", func(t *testing.T) {
		f := newUpFake(t)
		f.on(http.MethodGet, gmV3Path, 500, `{"code":500,"msg":"v3 boom"}`)
		f.on(http.MethodGet, gmEntPath, 401, `{"code":12153,"msg":"12153:refresh token revoked"}`)
		_, _, _, _, err := upClient(f).probeGlobalModels(globalEntAuth())
		var ue *Error
		if !errors.As(err, &ue) || ue.Kind != ErrSessionDead {
			t.Fatalf("want ErrSessionDead, got %v", err)
		}
	})

	t.Run("v3 12153 + 企业成功", func(t *testing.T) {
		f := newUpFake(t)
		f.on(http.MethodGet, gmV3Path, 401, `{"code":12153,"msg":"12153:refresh token revoked"}`)
		f.on(http.MethodGet, gmEntPath, 200, entModelsJSON(`{"id":"ent-only","tags":["chat"]}`))
		_, _, _, _, err := upClient(f).probeGlobalModels(globalEntAuth())
		var ue *Error
		if !errors.As(err, &ue) || ue.Kind != ErrSessionDead {
			t.Fatalf("want ErrSessionDead, got %v", err)
		}
	})
}

// TestIsRefreshTokenDead 定时保活用的 dead 判断：12153 后 true，换新 RT 后 false。
func TestIsRefreshTokenDead(t *testing.T) {
	orig := refreshAfter401Cooldown
	refreshAfter401Cooldown = time.Nanosecond
	t.Cleanup(func() { refreshAfter401Cooldown = orig })

	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(*upReq) (*http.Response, error) {
		return jsonResp(401, `{"code":12153,"msg":"12153:refresh token revoked"}`), nil
	})
	a := &auth.Auth{UID: "u-dead-check", AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	c := upClient(f)
	if c.IsRefreshTokenDead(a) {
		t.Fatal("before 12153: should not be dead")
	}
	if ok, err := c.RefreshAfter401(a, "at-old"); ok || err == nil {
		t.Fatalf("RefreshAfter401: ok=%v err=%v", ok, err)
	}
	if !c.IsRefreshTokenDead(a) {
		t.Fatal("after 12153: should be dead")
	}
	a.RefreshToken = "rt-new"
	if c.IsRefreshTokenDead(a) {
		t.Fatal("new RT should not be dead")
	}
}

// TestRefreshAfter401DeadCacheAdoptsDiskTokens dead 缓存命中时，若磁盘已有另一进程写入的新 RT，
// 先采纳磁盘凭证并继续刷新流程（不再被旧 RT 的 dead 记录挡住）。
func TestRefreshAfter401DeadCacheAdoptsDiskTokens(t *testing.T) {
	orig := refreshAfter401Cooldown
	refreshAfter401Cooldown = time.Nanosecond
	t.Cleanup(func() { refreshAfter401Cooldown = orig })

	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(*upReq) (*http.Response, error) {
		return jsonResp(401, `{"code":12153,"msg":"12153:refresh token revoked"}`), nil
	})
	fp := filepath.Join(t.TempDir(), "u-dead-disk.json")
	a := &auth.Auth{UID: "u-dead-disk", AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: time.Now().Add(time.Hour).Unix(), FilePath: fp}
	if err := a.SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	c := upClient(f)
	if ok, err := c.RefreshAfter401(a, "at-old"); ok || err == nil {
		t.Fatalf("first RefreshAfter401: ok=%v err=%v", ok, err)
	}
	// 模拟另一进程把新 RT 写入磁盘（内存仍是旧 RT）。
	disk := &auth.Auth{UID: a.UID, AccessToken: "at-disk", RefreshToken: "rt-disk", ExpiresAt: a.ExpiresAt + 60, FilePath: fp}
	if err := disk.SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	ok, err := c.RefreshAfter401(a, "at-old")
	if !ok || err != nil {
		t.Fatalf("dead cache hit should adopt disk tokens: ok=%v err=%v", ok, err)
	}
	if a.RefreshTokenValue() != "rt-disk" || a.AccessTokenValue() != "at-disk" {
		t.Fatalf("disk tokens not adopted: rt=%q at=%q", a.RefreshTokenValue(), a.AccessTokenValue())
	}
}

// TestIsRefreshTokenDeadNoDeadDoesNotAdoptDisk 无 dead 记录的普通账号不得读盘采纳
// （写盘失败遗留的旧 RT 会被装回内存，见 CodeRabbit 复审意见）。
func TestIsRefreshTokenDeadNoDeadDoesNotAdoptDisk(t *testing.T) {
	fp := filepath.Join(t.TempDir(), "u-nodead.json")
	if err := (&auth.Auth{UID: "u-nodead", AccessToken: "at-old", RefreshToken: "rt-old", FilePath: fp}).SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	a := &auth.Auth{UID: "u-nodead", AccessToken: "at-new", RefreshToken: "rt-new", FilePath: fp}
	c := upClient(newUpFake(t))
	if c.IsRefreshTokenDead(a) {
		t.Fatal("no dead record: should be false")
	}
	if got := a.RefreshTokenValue(); got != "rt-new" {
		t.Fatalf("no dead record must not adopt disk token, got %q", got)
	}
}

// TestIsRefreshTokenDeadAdoptsDiskAfterDead 命中 dead 记录时才采纳磁盘新 RT，并用新 RT 重新判断。
func TestIsRefreshTokenDeadAdoptsDiskAfterDead(t *testing.T) {
	orig := refreshAfter401Cooldown
	refreshAfter401Cooldown = time.Nanosecond
	t.Cleanup(func() { refreshAfter401Cooldown = orig })

	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(*upReq) (*http.Response, error) {
		return jsonResp(401, `{"code":12153,"msg":"12153:refresh token revoked"}`), nil
	})
	fp := filepath.Join(t.TempDir(), "u-dead-adopt.json")
	a := &auth.Auth{UID: "u-dead-adopt", AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: time.Now().Add(time.Hour).Unix(), FilePath: fp}
	if err := a.SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	c := upClient(f)
	if ok, err := c.RefreshAfter401(a, "at-old"); ok || err == nil {
		t.Fatalf("RefreshAfter401: ok=%v err=%v", ok, err)
	}
	disk := &auth.Auth{UID: a.UID, AccessToken: "at-disk", RefreshToken: "rt-disk", ExpiresAt: a.ExpiresAt + 60, FilePath: fp}
	if err := disk.SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	if c.IsRefreshTokenDead(a) {
		t.Fatal("after adopting disk new RT: should not be dead")
	}
	if got := a.RefreshTokenValue(); got != "rt-disk" {
		t.Fatalf("dead record hit should adopt disk token, got %q", got)
	}
}

// TestRefreshAfter401StaleSnapshotKeepsNewRTDeadRecord 入口快照 rtBefore 过期时，不得按 key
// 删掉已属于新 RT 的 dead 记录（CodeRabbit 四轮 Minor）。
func TestRefreshAfter401StaleSnapshotKeepsNewRTDeadRecord(t *testing.T) {
	origCooldown := refreshAfter401Cooldown
	refreshAfter401Cooldown = 0
	t.Cleanup(func() { refreshAfter401Cooldown = origCooldown })

	f := newUpFake(t)
	f.on(http.MethodPost, "/v2/plugin/auth/token/refresh", 500, `{"code":500,"msg":"boom"}`)
	a := &auth.Auth{UID: "u-stale-snap", AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	c := upClient(f)
	c.refreshMu.Lock()
	c.refresh401Fail = map[string]refresh401FailEntry{
		"u-stale-snap": {rt: "rt-new", dead: true, err: &Error{Kind: ErrSessionDead, Status: 401, Msg: "12153"}},
	}
	c.refreshMu.Unlock()

	_, _ = c.RefreshAfter401(a, "at-old")

	c.refreshMu.Lock()
	got, ok := c.refresh401Fail["u-stale-snap"]
	c.refreshMu.Unlock()
	if !ok || got.rt != "rt-new" || !got.dead {
		t.Fatalf("stale snapshot must not delete new RT dead record: ok=%v entry=%+v", ok, got)
	}
}
