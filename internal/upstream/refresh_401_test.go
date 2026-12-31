// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

const apisix401HTML = `<html><head><title>401 Authorization Required</title></head><body><center><h1>401 Authorization Required</h1></center><hr><center>openresty</center><p><em>Powered by <a href="https://apisix.apache.org/">APISIX</a>.</em></p></body></html>`

// TestRefreshAfter401BillingModelsAndDesktop 验证计费（三路并发）、模型目录（v3 + 企业）与桌面端上报
// 遇到 APISIX 401 HTML 时单飞刷新一次、原子落盘并用新 accessToken 原位重发成功。
func TestRefreshAfter401BillingModelsAndDesktop(t *testing.T) {
	var refreshCalls atomic.Int32
	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(r *upReq) (*http.Response, error) {
		refreshCalls.Add(1)
		if got := r.header.Get("X-Refresh-Token"); got != "rt-1" {
			t.Errorf("X-Refresh-Token = %q, want rt-1", got)
		}
		return jsonResp(200, `{"code":0,"data":{"accessToken":"new-at","refreshToken":"rt-2","expiresIn":3600}}`), nil
	})
	f.on(http.MethodGet, "/v2/plugin/account", 200, `{"code":0,"data":{"uid":"u-401","nickname":"n"}}`)

	requireNewBearer := func(okBody string) func(*upReq) (*http.Response, error) {
		return func(r *upReq) (*http.Response, error) {
			if r.header.Get("Authorization") != "Bearer new-at" {
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"Content-Type": []string{"text/html"}},
					Body:       http.NoBody,
				}, nil
			}
			return jsonResp(200, okBody), nil
		}
	}
	requireNewBearerHTML := func(okBody string) func(*upReq) (*http.Response, error) {
		return func(r *upReq) (*http.Response, error) {
			if r.header.Get("Authorization") != "Bearer new-at" {
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"Content-Type": []string{"text/html"}},
					Body:       newStringReadCloser(apisix401HTML),
				}, nil
			}
			return jsonResp(200, okBody), nil
		}
	}

	f.onFunc(http.MethodPost, "/billing/meter/get-user-resource-summary",
		requireNewBearerHTML(`{"code":0,"data":{"Packages":[{"PackageCode":"TCACA_code_007","CycleTotalCapacity":"100","CycleRemainCapacity":"80"}]}}`))
	f.onFunc(http.MethodPost, "/billing/meter/get-user-resource-paid-packages",
		requireNewBearerHTML(`{"code":0,"data":{"Accounts":[]}}`))
	f.onFunc(http.MethodPost, "/billing/meter/get-user-resource-free-packages",
		requireNewBearerHTML(`{"code":0,"data":{"Accounts":[]}}`))
	f.onFunc(http.MethodGet, "/v3/config",
		requireNewBearerHTML(v3ModelsJSON(`{"id":"m-v3","maxInputTokens":1000}`)))
	f.onFunc(http.MethodGet, "/console/enterprises/ent-1/config/models",
		requireNewBearer(`{"code":0,"data":[{"id":"m-ent","tags":["chat"],"maxInputTokens":2000}]}`))
	f.onFunc(http.MethodPost, "/v2/report",
		requireNewBearerHTML(`{"code":0,"data":{}}`))

	dir := t.TempDir()
	fp := filepath.Join(dir, "workbuddy-u-401.json")
	a := &auth.Auth{
		UID:          "u-401",
		AccessToken:  "old-at",
		RefreshToken: "rt-1",
		ExpiresAt:    time.Now().Add(24 * time.Hour).Unix(),
		FilePath:     fp,
	}
	if err := a.SaveAtomic(); err != nil {
		t.Fatal(err)
	}

	c := upClient(f)

	// 1) UserResource（个人号三路并发）：撞 401 后单飞只刷 1 次并成功恢复，且落盘新 token。
	rem, tot, err := c.UserResource(a)
	if err != nil {
		t.Fatalf("UserResource should recover after 401 refresh: %v", err)
	}
	if rem != 80 || tot != 100 {
		t.Fatalf("credits = %v/%v, want 80/100", rem, tot)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("refreshCalls = %d, want 1", got)
	}
	raw, err := os.ReadFile(fp)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := auth.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if disk.AccessToken != "new-at" || disk.RefreshToken != "rt-2" {
		t.Fatalf("disk tokens not persisted: %+v", disk)
	}

	// 2) 重置为旧 accessToken（模拟另一路径撞 401）：测试企业模型目录（v3 + 企业双路并发）与桌面端上报恢复。
	a.EnterpriseID = "ent-1"
	a.AccessToken = "old-at"
	a.RefreshToken = "rt-1"
	infos, err := c.FetchModels(a)
	if err != nil || len(infos) < 2 {
		t.Fatalf("FetchModels after 401: infos=%v err=%v", infos, err)
	}
	a.AccessToken = "old-at"
	a.RefreshToken = "rt-1"
	if err := c.ReportDesktopEvent(a, DesktopEvent{"eventCode": "ping"}); err != nil {
		t.Fatalf("ReportDesktopEvent after 401: %v", err)
	}
}

// TestRefreshAfter401SessionDeadAndCooldown 验证刷新返回 12153（refresh token revoked）时：
// 计费调用直接透出 ErrSessionDead，且负缓存窗口内不再重复请求 /token/refresh；更换 RT 后立即放行。
func TestRefreshAfter401SessionDeadAndCooldown(t *testing.T) {
	origCooldown := refreshAfter401Cooldown
	refreshAfter401Cooldown = 10 * time.Second
	t.Cleanup(func() { refreshAfter401Cooldown = origCooldown })

	var refreshCalls atomic.Int32
	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(r *upReq) (*http.Response, error) {
		refreshCalls.Add(1)
		if r.header.Get("X-Refresh-Token") == "rt-fresh" {
			return jsonResp(200, `{"code":0,"data":{"accessToken":"fresh-at","refreshToken":"rt-fresh-2","expiresIn":3600}}`), nil
		}
		return jsonResp(401, `{"code":12153,"msg":"12153:refresh token failed:idsvc token: invalid_grant: refresh token revoked (http 401)"}`), nil
	})
	f.on(http.MethodGet, "/v2/plugin/account", 200, `{"code":0,"data":{"uid":"u-revoked"}}`)
	for _, p := range []string{
		"/billing/meter/get-user-resource-summary",
		"/billing/meter/get-user-resource-paid-packages",
		"/billing/meter/get-user-resource-free-packages",
	} {
		f.onFunc(http.MethodPost, p, func(r *upReq) (*http.Response, error) {
			if r.header.Get("Authorization") == "Bearer fresh-at" {
				if strings.HasSuffix(r.path, "summary") {
					return jsonResp(200, `{"code":0,"data":{"Packages":[{"PackageCode":"TCACA_code_007","CycleTotalCapacity":"50","CycleRemainCapacity":"50"}]}}`), nil
				}
				return jsonResp(200, `{"code":0,"data":{"Accounts":[]}}`), nil
			}
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     http.Header{"Content-Type": []string{"text/html"}},
				Body:       newStringReadCloser(apisix401HTML),
			}, nil
		})
	}

	a := &auth.Auth{
		UID:          "u-revoked",
		AccessToken:  "dead-at",
		RefreshToken: "rt-revoked",
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
	}
	c := upClient(f)

	_, _, err := c.UserResource(a)
	var ue *Error
	if !errors.As(err, &ue) || ue.Kind != ErrSessionDead || !strings.Contains(ue.Msg, "refresh token revoked") {
		t.Fatalf("want ErrSessionDead with refresh token revoked, got %v", err)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("first UserResource refreshCalls = %d, want 1", got)
	}

	// 负缓存窗口内再次触发 401：不重复打 /token/refresh，仍返回 ErrSessionDead。
	_, _, err2 := c.UserResource(a)
	if !errors.As(err2, &ue) || ue.Kind != ErrSessionDead {
		t.Fatalf("second UserResource want ErrSessionDead, got %v", err2)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("cooldown should suppress extra refresh call, got %d", got)
	}

	// 重新登录换上新 RT 后，立即绕过负缓存恢复成功。
	a.RefreshToken = "rt-fresh"
	rem, _, err3 := c.UserResource(a)
	if err3 != nil || rem != 50 {
		t.Fatalf("re-login RT should bypass negative cache: rem=%v err=%v", rem, err3)
	}
	if got := refreshCalls.Load(); got != 2 {
		t.Fatalf("refreshCalls after new RT = %d, want 2", got)
	}
}

func newStringReadCloser(s string) *stringRC { return &stringRC{Reader: strings.NewReader(s)} }

type stringRC struct{ *strings.Reader }

func (*stringRC) Close() error { return nil }

type syncLogBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestRefreshAfter401LogsAndRejectDebounce 验证：
//  1. 401 触发按需刷新成功时单飞 leader 只记一条 INFO 日志（含过期剩余、不泄露 token）；
//  2. 刷新后原位重发仍返回 401 时只记一条 WARN 并进入防抖窗口，后续请求不重复打 /token/refresh；
//  3. 主动 RefreshToken 成功或重新登录换入新令牌后立即解除防抖。
func TestRefreshAfter401LogsAndRejectDebounce(t *testing.T) {
	origReject := refreshAfter401RejectCooldown
	refreshAfter401RejectCooldown = 10 * time.Second
	t.Cleanup(func() { refreshAfter401RejectCooldown = origReject })

	var logs syncLogBuf
	oldLog := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(oldLog) })

	var refreshCalls atomic.Int32
	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(r *upReq) (*http.Response, error) {
		n := refreshCalls.Add(1)
		return jsonResp(200, fmt.Sprintf(`{"code":0,"data":{"accessToken":"new-at-%d","refreshToken":"rt-next-%d","expiresIn":3600}}`, n, n)), nil
	})
	f.on(http.MethodGet, "/v2/plugin/account", 200, `{"code":0,"data":{"uid":"u-still401","nickname":"甲"}}`)
	for _, p := range []string{
		"/billing/meter/get-user-resource-summary",
		"/billing/meter/get-user-resource-paid-packages",
		"/billing/meter/get-user-resource-free-packages",
	} {
		f.onFunc(http.MethodPost, p, func(r *upReq) (*http.Response, error) {
			if r.header.Get("Authorization") == "Bearer relogin-at" {
				if strings.HasSuffix(r.path, "summary") {
					return jsonResp(200, `{"code":0,"data":{"Packages":[{"PackageCode":"TCACA_code_007","CycleTotalCapacity":"60","CycleRemainCapacity":"60"}]}}`), nil
				}
				return jsonResp(200, `{"code":0,"data":{"Accounts":[]}}`), nil
			}
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     http.Header{"Content-Type": []string{"text/html"}},
				Body:       newStringReadCloser(apisix401HTML),
			}, nil
		})
	}

	a := &auth.Auth{
		UID:          "u-still401",
		Nickname:     "甲",
		AccessToken:  "old-at-secret",
		RefreshToken: "old-rt-secret",
		ExpiresAt:    time.Now().Add(24 * time.Hour).Unix(),
	}
	c := upClient(f)

	// 第 1 次三路并发计费：触发 1 次刷新，重发仍 401，记 1 条 INFO + 1 条 WARN 并进入防抖。
	if _, _, err := c.UserResource(a); err == nil {
		t.Fatal("first UserResource should still fail with 401")
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("first UserResource refreshCalls = %d, want 1", got)
	}
	out := logs.String()
	if got := strings.Count(out, "INFO: [upstream] refresh_after_401"); got != 1 {
		t.Fatalf("INFO refresh_after_401 count = %d, want 1\nlogs:\n%s", got, out)
	}
	if got := strings.Count(out, "WARN: [upstream] refresh_after_401"); got != 1 {
		t.Fatalf("WARN refresh_after_401 count = %d, want 1\nlogs:\n%s", got, out)
	}
	for _, secret := range []string{"old-at-secret", "old-rt-secret", "new-at-1", "rt-next-1"} {
		if strings.Contains(out, secret) {
			t.Fatalf("logs leaked token %q:\n%s", secret, out)
		}
	}

	// 第 2 次仍在防抖窗口内：不得再次打 /token/refresh，也不得轮换 RT。
	if _, _, err := c.UserResource(a); err == nil {
		t.Fatal("second UserResource should fail with 401")
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("debounced UserResource refreshCalls = %d, want 1", got)
	}
	if a.AccessTokenValue() != "new-at-1" || a.RefreshTokenValue() != "rt-next-1" {
		t.Fatalf("tokens should stay at new-at-1/rt-next-1, got %q/%q", a.AccessTokenValue(), a.RefreshTokenValue())
	}

	// 旧 token 调用 NoteRefresh401Rejected 不得误伤当前 token。
	c.NoteRefresh401Rejected(a, "old-at-secret", "chat")

	// 主动 RefreshToken 成功后自动清除防抖；下一次 401 允许重新按需刷新一次。
	if err := c.RefreshToken(a); err != nil {
		t.Fatalf("explicit RefreshToken failed: %v", err)
	}
	if got := refreshCalls.Load(); got != 2 {
		t.Fatalf("refreshCalls after explicit RefreshToken = %d, want 2", got)
	}
	if _, _, err := c.UserResource(a); err == nil {
		t.Fatal("third UserResource should fail with 401")
	}
	if got := refreshCalls.Load(); got != 3 {
		t.Fatalf("refreshCalls after debounce cleared = %d, want 3", got)
	}

	// 重新登录换入新令牌后立即绕过防抖并恢复成功。
	a.Lock()
	a.AccessToken = "relogin-at"
	a.RefreshToken = "relogin-rt"
	a.Unlock()
	rem, _, err := c.UserResource(a)
	if err != nil || rem != 60 {
		t.Fatalf("UserResource after relogin: rem=%v err=%v", rem, err)
	}
}

// TestRefreshAfter401RejectCooldownExpires 验证防抖窗口到期后自动恢复按需刷新能力。
func TestRefreshAfter401RejectCooldownExpires(t *testing.T) {
	origReject := refreshAfter401RejectCooldown
	refreshAfter401RejectCooldown = 30 * time.Millisecond
	t.Cleanup(func() { refreshAfter401RejectCooldown = origReject })

	var refreshCalls atomic.Int32
	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(r *upReq) (*http.Response, error) {
		n := refreshCalls.Add(1)
		return jsonResp(200, fmt.Sprintf(`{"code":0,"data":{"accessToken":"at-%d","refreshToken":"rt-%d","expiresIn":3600}}`, n, n)), nil
	})
	f.on(http.MethodGet, "/v2/plugin/account", 200, `{"code":0,"data":{"uid":"u-exp"}}`)
	f.onFunc(http.MethodPost, "/v2/report", func(r *upReq) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusUnauthorized,
			Header:     http.Header{"Content-Type": []string{"text/html"}},
			Body:       newStringReadCloser(apisix401HTML),
		}, nil
	})

	a := &auth.Auth{UID: "u-exp", AccessToken: "at-0", RefreshToken: "rt-0", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	c := upClient(f)

	_ = c.ReportDesktopEvent(a, DesktopEvent{"eventCode": "ping"})
	_ = c.ReportDesktopEvent(a, DesktopEvent{"eventCode": "ping"})
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("within reject cooldown refreshCalls = %d, want 1", got)
	}
	time.Sleep(45 * time.Millisecond)
	_ = c.ReportDesktopEvent(a, DesktopEvent{"eventCode": "ping"})
	if got := refreshCalls.Load(); got != 2 {
		t.Fatalf("after reject cooldown expired refreshCalls = %d, want 2", got)
	}
}

// TestRefreshAfter401FailureLogsOnce 验证并发刷新失败与负缓存期内复打只在 leader 记一次失败日志。
func TestRefreshAfter401FailureLogsOnce(t *testing.T) {
	origCooldown := refreshAfter401Cooldown
	refreshAfter401Cooldown = 10 * time.Second
	t.Cleanup(func() { refreshAfter401Cooldown = origCooldown })

	var logs syncLogBuf
	oldLog := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(oldLog) })

	f := newUpFake(t)
	f.on(http.MethodPost, "/v2/plugin/auth/token/refresh", 401, `{"code":12153,"msg":"12153:refresh token revoked"}`)
	for _, p := range []string{
		"/billing/meter/get-user-resource-summary",
		"/billing/meter/get-user-resource-paid-packages",
		"/billing/meter/get-user-resource-free-packages",
	} {
		f.onFunc(http.MethodPost, p, func(r *upReq) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     http.Header{"Content-Type": []string{"text/html"}},
				Body:       newStringReadCloser(apisix401HTML),
			}, nil
		})
	}

	a := &auth.Auth{UID: "u-fail-log", AccessToken: "dead-at", RefreshToken: "dead-rt", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	c := upClient(f)

	_, _, _ = c.UserResource(a)
	_, _, _ = c.UserResource(a)
	out := logs.String()
	if got := strings.Count(out, "WARN: [upstream] refresh_after_401"); got != 1 {
		t.Fatalf("WARN refresh_after_401 count = %d, want 1\nlogs:\n%s", got, out)
	}
}

// TestRefreshAfter401FreshTokenConcurrent401DoesNotReRotate 复现并回归并发空窗：
// 请求 1 刚完成 RefreshAfter401 签发新令牌（尚未完成原位重发并调用 NoteRefresh401Rejected）时，
// 请求 2 带着该新令牌立即撞上 401 并调用 RefreshAfter401，绝不得再次打 /token/refresh 连续轮换 RT；
// 而仍拿着旧令牌的并发请求（used != curAT）仍允许不刷新原位重发一次。
func TestRefreshAfter401FreshTokenConcurrent401DoesNotReRotate(t *testing.T) {
	origReject := refreshAfter401RejectCooldown
	refreshAfter401RejectCooldown = 10 * time.Second
	t.Cleanup(func() { refreshAfter401RejectCooldown = origReject })

	var logs syncLogBuf
	oldLog := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(oldLog) })

	var refreshCalls atomic.Int32
	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(r *upReq) (*http.Response, error) {
		n := refreshCalls.Add(1)
		return jsonResp(200, fmt.Sprintf(`{"code":0,"data":{"accessToken":"at-%d","refreshToken":"rt-%d","expiresIn":3600}}`, n, n)), nil
	})
	f.on(http.MethodGet, "/v2/plugin/account", 200, `{"code":0,"data":{"uid":"u-race"}}`)

	a := &auth.Auth{UID: "u-race", AccessToken: "at-0", RefreshToken: "rt-0", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	c := upClient(f)

	// 1) 请求 1 刷新 at-0 → at-1（尚未调用 NoteRefresh401Rejected）。
	ok, err := c.RefreshAfter401(a, "at-0")
	if !ok || err != nil {
		t.Fatalf("first RefreshAfter401: ok=%v err=%v", ok, err)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("refreshCalls = %d, want 1", got)
	}

	// 2) 仍拿着旧令牌 at-0 的在途请求：尚未确认新令牌被拒，允许直接复用新令牌重发（不打刷新接口）。
	okOld, err := c.RefreshAfter401(a, "at-0")
	if !okOld || err != nil {
		t.Fatalf("late old-token RefreshAfter401 should allow retry without refresh: ok=%v err=%v", okOld, err)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("late old-token call must not refresh again, got %d", got)
	}

	// 3) 拿着刚签发的 at-1 撞上 401：立刻被防抖拦截且升级为 rejected，不触发二次刷新。
	okFresh, err := c.RefreshAfter401(a, "at-1")
	if okFresh || err != nil {
		t.Fatalf("fresh-token 401 should be debounced: ok=%v err=%v", okFresh, err)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("fresh-token 401 must not re-rotate RT, got refreshCalls=%d", got)
	}
	if got := a.RefreshTokenValue(); got != "rt-1" {
		t.Fatalf("RT changed unexpectedly: %q", got)
	}

	// 4) 之后请求 1 重试回包再调用 NoteRefresh401Rejected，不重复刷 WARN，且旧令牌请求也被阻断。
	c.NoteRefresh401Rejected(a, "at-1", "chat")
	if got := strings.Count(logs.String(), "WARN: [upstream] refresh_after_401"); got != 1 {
		t.Fatalf("WARN count = %d, want 1\nlogs:\n%s", got, logs.String())
	}
	okLateAfterReject, err := c.RefreshAfter401(a, "at-0")
	if okLateAfterReject || err != nil {
		t.Fatalf("after rejected confirmed, old-token should also skip retry: ok=%v err=%v", okLateAfterReject, err)
	}
}

// TestRefreshAfter401RevokedPermanentAcrossCooldownAndCatalogs 验证 Issue #53 核心上游修复：
//  1. /v3/config、企业模型目录与国际版目录遇到 401 -> 刷新返回 12153 时直接透出 ErrSessionDead；
//  2. 对明确 12153 吊销的同一个 RefreshToken，即使超过 refreshAfter401Cooldown 仍永久阻断自动按需刷新，
//     直到换发新 RT；
//  3. 国际版单号 12153 不污染 global 域 5min 负缓存，换健康账号立即可拉到目录。
func TestRefreshAfter401RevokedPermanentAcrossCooldownAndCatalogs(t *testing.T) {
	origCooldown := refreshAfter401Cooldown
	refreshAfter401Cooldown = 10 * time.Millisecond
	t.Cleanup(func() { refreshAfter401Cooldown = origCooldown })

	var refreshDeadCalls, refreshEntDeadCalls, refreshGlobalDeadCalls atomic.Int32
	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(r *upReq) (*http.Response, error) {
		switch r.header.Get("X-Refresh-Token") {
		case "rt-cn-dead":
			refreshDeadCalls.Add(1)
			return jsonResp(401, `{"code":12153,"msg":"invalid_grant: refresh token revoked"}`), nil
		case "rt-ent-dead":
			refreshEntDeadCalls.Add(1)
			return jsonResp(401, `{"code":12153,"msg":"invalid_grant: refresh token revoked"}`), nil
		case "rt-gl-dead":
			refreshGlobalDeadCalls.Add(1)
			return jsonResp(401, `{"code":12153,"msg":"invalid_grant: refresh token revoked"}`), nil
		case "rt-cn-relogin":
			return jsonResp(200, `{"code":0,"data":{"accessToken":"at-cn-new","refreshToken":"rt-cn-new","expiresIn":3600}}`), nil
		default:
			return jsonResp(401, `{"code":12153,"msg":"invalid_grant: refresh token revoked"}`), nil
		}
	})
	f.on(http.MethodGet, "/v2/plugin/account", 200, `{"code":0,"data":{"uid":"u-cn-dead"}}`)
	f.onFunc(http.MethodGet, "/v3/config", func(r *upReq) (*http.Response, error) {
		switch r.header.Get("Authorization") {
		case "Bearer at-cn-new", "Bearer at-gl-ok":
			return jsonResp(200, `{"code":0,"data":{"models":[{"id":"glm-5.2"}],"agents":[{"name":"cli","models":["glm-5.2"]}]}}`), nil
		default:
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     http.Header{"Content-Type": []string{"text/html"}},
				Body:       newStringReadCloser(apisix401HTML),
			}, nil
		}
	})
	f.onFunc(http.MethodGet, "/console/enterprises/ent-dead/config/models", func(r *upReq) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusUnauthorized,
			Header:     http.Header{"Content-Type": []string{"text/html"}},
			Body:       newStringReadCloser(apisix401HTML),
		}, nil
	})

	c := upClient(f)
	c.GlobalEnabled = true
	c.ChatBaseGlobal = c.ChatBaseCN
	c.BillingBaseGlobal = c.BillingBaseCN

	// 1) CN 个人号 FetchModels 遇 12153：透出 ErrSessionDead，且超过 10ms 冷却后仍不再复打 /token/refresh。
	cnDead := &auth.Auth{UID: "u-cn-dead", AccessToken: "at-cn-dead", RefreshToken: "rt-cn-dead", Domain: "www.workbuddy.cn", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	if _, err := c.FetchModels(cnDead); !IsSessionDead(err) {
		t.Fatalf("FetchModels want ErrSessionDead, got %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if _, err := c.FetchModels(cnDead); !IsSessionDead(err) {
		t.Fatalf("second FetchModels after cooldown want ErrSessionDead, got %v", err)
	}
	if got := refreshDeadCalls.Load(); got != 1 {
		t.Fatalf("revoked RT must not re-hit /token/refresh after cooldown expired, got %d", got)
	}

	// 重新登录换发新 RT 后立即解除阻断并恢复成功。
	cnDead.Lock()
	cnDead.RefreshToken = "rt-cn-relogin"
	cnDead.Unlock()
	if infos, err := c.FetchModels(cnDead); err != nil || len(infos) != 1 || infos[0].ID != "glm-5.2" {
		t.Fatalf("FetchModels after relogin RT: infos=%v err=%v", infos, err)
	}

	// 2) 企业号 FetchAccountCatalog 遇 12153：透出 ErrSessionDead，且超过冷却后不再复打刷新。
	entDead := &auth.Auth{UID: "u-ent-dead", EnterpriseID: "ent-dead", AccessToken: "at-ent-dead", RefreshToken: "rt-ent-dead", Domain: "www.workbuddy.cn", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	if _, err := c.FetchAccountCatalog(entDead); !IsSessionDead(err) {
		t.Fatalf("FetchAccountCatalog want ErrSessionDead, got %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if _, err := c.FetchAccountCatalog(entDead); !IsSessionDead(err) {
		t.Fatalf("second FetchAccountCatalog want ErrSessionDead, got %v", err)
	}
	if got := refreshEntDeadCalls.Load(); got != 1 {
		t.Fatalf("enterprise revoked RT must not re-hit /token/refresh, got %d", got)
	}

	// 3) Global 单号 12153：透出 ErrSessionDead 且不写 global 域负缓存，立刻换健康号成功。
	glDead := &auth.Auth{UID: "u-gl-dead", AccessToken: "at-gl-dead", RefreshToken: "rt-gl-dead", Domain: "www.workbuddy.ai", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	glOK := &auth.Auth{UID: "u-gl-ok", AccessToken: "at-gl-ok", RefreshToken: "rt-gl-ok", Domain: "www.workbuddy.ai", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	if _, err := c.FetchGlobalModelInfosWithErr(glDead); !IsSessionDead(err) {
		t.Fatalf("FetchGlobalModelInfosWithErr(dead) want ErrSessionDead, got %v", err)
	}
	if infos, err := c.FetchGlobalModelInfosWithErr(glOK); err != nil || len(infos) != 1 || infos[0].ID != "glm-5.2" {
		t.Fatalf("FetchGlobalModelInfosWithErr(ok) should not be blocked by dead account's 12153: infos=%v err=%v", infos, err)
	}
	if got := refreshGlobalDeadCalls.Load(); got != 1 {
		t.Fatalf("global dead refresh calls = %d, want 1", got)
	}
}

// TestRefreshAfter401CtxWaiterCancel 等并发刷新时 ctx 取消要及时返回（不等到 f.done）。
func TestRefreshAfter401CtxWaiterCancel(t *testing.T) {
	c := &Client{}
	a := &auth.Auth{UID: "u-ctx-wait", AccessToken: "at-0", RefreshToken: "rt-0"}
	key := refreshKey(a)
	f := &refreshFlight{done: make(chan struct{})}
	c.refreshMu.Lock()
	c.refreshInFlight = map[string]*refreshFlight{key: f}
	c.refreshMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	ok, err := c.RefreshAfter401Ctx(ctx, a, "at-0")
	if ok || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got ok=%v err=%v, want DeadlineExceeded", ok, err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("returned after %v, want prompt return", d)
	}
	close(f.done)
}

// TestRefreshAfter401CtxLeaderCancelKeepsRefresh 调用方 ctx 到期后及时返回；已启动的
// refreshToken 轮换仍在后台跑完并写回新令牌（不因调用方取消而中断）。
func TestRefreshAfter401CtxLeaderCancelKeepsRefresh(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(r *upReq) (*http.Response, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return jsonResp(200, `{"code":0,"data":{"accessToken":"new-at","refreshToken":"rt-2","expiresIn":3600}}`), nil
	})
	f.on(http.MethodGet, "/v2/plugin/account", 200, `{"code":0,"data":{"uid":"u-ctx-lead","nickname":"n"}}`)
	c := upClient(f)
	a := &auth.Auth{UID: "u-ctx-lead", AccessToken: "at-0", RefreshToken: "rt-0", ExpiresAt: time.Now().Add(24 * time.Hour).Unix()}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := c.RefreshAfter401Ctx(ctx, a, "at-0")
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh request never started")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err=%v want DeadlineExceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RefreshAfter401Ctx did not return after ctx deadline")
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for a.AccessTokenValue() != "new-at" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if a.AccessTokenValue() != "new-at" {
		t.Fatalf("refresh did not finish in background: at=%q", a.AccessTokenValue())
	}
}

// TestRefreshAfter401DeadConcurrentDeleteAndDiskAdopt 验证从 PR #57 吸收的并发与跨进程边界：
//  1. 慢请求携带旧 RT 快照进入 RefreshAfter401 时，绝不误删新 RT 已写入的 12153 永久阻断记录；
//  2. 外部进程把新 RT 写入磁盘后，IsRefreshTokenDead 与 RefreshAfter401 自动采纳并恢复刷新。
func TestRefreshAfter401DeadConcurrentDeleteAndDiskAdopt(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "workbuddy-u-disk.json")
	writeAuthFile := func(at, rt string) {
		t.Helper()
		raw := fmt.Sprintf(`{"uid":"u-disk","accessToken":%q,"refreshToken":%q,"expiresAt":%d,"domain":"www.workbuddy.cn"}`,
			at, rt, time.Now().Add(time.Hour).Unix())
		if err := os.WriteFile(fp, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeAuthFile("at-old", "rt-old")

	var refreshCalls atomic.Int32
	f := newUpFake(t)
	f.onFunc(http.MethodPost, "/v2/plugin/auth/token/refresh", func(r *upReq) (*http.Response, error) {
		refreshCalls.Add(1)
		if r.header.Get("X-Refresh-Token") == "rt-disk-new" {
			return jsonResp(200, `{"code":0,"data":{"accessToken":"at-disk-fresh","refreshToken":"rt-disk-next","expiresIn":3600}}`), nil
		}
		return jsonResp(401, `{"code":12153,"msg":"invalid_grant: refresh token revoked"}`), nil
	})
	f.on(http.MethodGet, "/v2/plugin/account", 200, `{"code":0,"data":{"uid":"u-disk"}}`)

	c := upClient(f)
	a := &auth.Auth{UID: "u-disk", AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: time.Now().Add(time.Hour).Unix(), FilePath: fp}

	// 1) rt-old 撞 12153 写入永久阻断记录。
	if ok, err := c.RefreshAfter401(a, "at-old"); ok || !IsSessionDead(err) {
		t.Fatalf("first RefreshAfter401: ok=%v err=%v want ErrSessionDead", ok, err)
	}
	if !c.IsRefreshTokenDead(a) {
		t.Fatal("IsRefreshTokenDead 应报告 rt-old 已判死")
	}

	// 2) 模拟缓存中已是更新后的新 RT（rt-newer）的永久记录，而一条慢请求仍以旧快照 rt-old 进入：
	// 不得按 key 盲删新 RT 的永久记录。
	c.refreshMu.Lock()
	c.refresh401Fail[refreshKey(a)] = refresh401FailEntry{
		rt:        "rt-newer",
		permanent: true,
		err:       &Error{Kind: ErrSessionDead, Status: 401, Msg: "12153 newer"},
	}
	c.refreshMu.Unlock()
	// 换一个仅用于触发旧快照比较的调用（此时磁盘仍是 rt-old，内存 a.RefreshToken 也是 rt-old，不会命中 rt-newer，
	// 但刷新失败后只会覆写为 rt-old，先用已换好的不同 AT 让它在 curBefore!=used 之前不删、或者直接测 else 分支）：
	// 通过一个已过期非永久旧快照验证：这里把 a 改成 rt-other 并让 RefreshAfter401 在锁内命中 else（fail.rt="rt-newer" != rtBefore="rt-other"）
	// 且提前用已取消 ctx 停在单飞前，确认 fail["u-disk"] 仍保留 rt-newer！
	aOther := &auth.Auth{UID: "u-disk", AccessToken: "at-other", RefreshToken: "rt-other", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = c.RefreshAfter401Ctx(canceledCtx, aOther, "at-other")
	c.refreshMu.Lock()
	kept, ok := c.refresh401Fail[refreshKey(a)]
	c.refreshMu.Unlock()
	if !ok || kept.rt != "rt-newer" || !kept.permanent {
		t.Fatalf("旧快照进入 else 分支绝不得误删新 RT 永久记录: ok=%v kept=%+v", ok, kept)
	}

	// 3) 恢复 rt-old 永久记录，随后模拟外部进程把 rt-disk-new 写盘：
	// IsRefreshTokenDead 与 RefreshAfter401 均自动采纳磁盘新 RT 并恢复成功。
	c.refreshMu.Lock()
	c.refresh401Fail[refreshKey(a)] = refresh401FailEntry{
		rt:        "rt-old",
		permanent: true,
		err:       &Error{Kind: ErrSessionDead, Status: 401, Msg: "12153 old"},
	}
	c.refreshMu.Unlock()
	writeAuthFile("at-disk-init", "rt-disk-new")
	if c.IsRefreshTokenDead(a) {
		t.Fatal("磁盘已有新 RT 时 IsRefreshTokenDead 应采纳新凭证并返回 false")
	}
	// 再写回旧内存模拟直接进 RefreshAfter401 命中 dead 短路时采纳磁盘新凭证：
	// 1) 磁盘已有更新的 AT（at-disk-init != used "at-old"），无需额外打刷新接口即可直接复用新 AT 重试；
	// 2) 若新 AT 再次 401（used="at-disk-init"），则用磁盘采纳的新 RT（rt-disk-new）正常刷新出 at-disk-fresh。
	a.Lock()
	a.AccessToken = "at-old"
	a.RefreshToken = "rt-old"
	a.Unlock()
	ok2, err2 := c.RefreshAfter401(a, "at-old")
	if !ok2 || err2 != nil {
		t.Fatalf("RefreshAfter401 采纳磁盘新凭证后应放行重试: ok=%v err=%v", ok2, err2)
	}
	if got := a.AccessTokenValue(); got != "at-disk-init" {
		t.Fatalf("AccessToken = %q, want at-disk-init", got)
	}
	ok3, err3 := c.RefreshAfter401(a, "at-disk-init")
	if !ok3 || err3 != nil {
		t.Fatalf("用磁盘新 RT 刷新应成功: ok=%v err=%v", ok3, err3)
	}
	if got := a.AccessTokenValue(); got != "at-disk-fresh" {
		t.Fatalf("AccessToken = %q, want at-disk-fresh", got)
	}
}
