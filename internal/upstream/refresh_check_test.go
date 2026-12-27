// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

// refresh_check_test.go 刷新令牌的官方形状：请求体 {}、根 span 链路头，以及刷新后用新令牌
// 取账号（国内版 /v2/plugin/account，国际版 /v2/plugin/accounts 的列表）并合并进本地账号。
// 假上游用 blackcat_test.go 的 newUpFake，不连外网。

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

const (
	refreshTestPath = "/v2/plugin/auth/token/refresh"
	refreshTestNew  = `{"code":0,"data":{"accessToken":"at-new","refreshToken":"rt-new","expiresIn":2592000}}`
)

// refreshTestAuth 待刷新的账号（global 为真时是国际版）。
func refreshTestAuth(global bool) *auth.Auth {
	a := &auth.Auth{UID: "u-1", AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: 1, Domain: "dom.example"}
	if global {
		a.Domain = "www.workbuddy.ai"
	}
	return a
}

func refreshTestClient(f *upFake) *Client {
	c := upClient(f)
	c.ChatBaseGlobal = upBase
	return c
}

// TestRefreshOfficialShape 请求体是 {}；刷新和刷新后取账号带同一条根 span 的链路头；取账号用新令牌，
// 国内版 X-Domain 用令牌的 domain，国际版固定 www.workbuddy.ai。
func TestRefreshOfficialShape(t *testing.T) {
	for _, tc := range []struct {
		name, acctPath, acctBody, domain string
		global                           bool
	}{
		{"国内版", "/v2/plugin/account", `{"code":0,"data":{"uid":"u-1"}}`, "dom.example", false},
		{"国际版", "/v2/plugin/accounts", `{"code":0,"data":{"accounts":[{"uid":"u-x"},{"uid":"u-1"}]}}`, "www.workbuddy.ai", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFake(t)
			f.on(http.MethodPost, refreshTestPath, 200, refreshTestNew)
			f.on(http.MethodGet, tc.acctPath, 200, tc.acctBody)
			a := refreshTestAuth(tc.global)
			if err := refreshTestClient(f).RefreshToken(a); err != nil {
				t.Fatalf("刷新: %v", err)
			}
			if a.AccessToken != "at-new" || a.RefreshToken != "rt-new" {
				t.Fatalf("令牌没写回: %s / %s", a.AccessToken, a.RefreshToken)
			}
			reqs := f.seen()
			if len(reqs) != 2 || reqs[0].path != refreshTestPath || reqs[1].path != tc.acctPath {
				t.Fatalf("请求顺序不对: %d 个", len(reqs))
			}
			if string(reqs[0].body) != "{}" {
				t.Errorf("刷新请求体 = %q，官方是 {}", reqs[0].body)
			}
			r, acct := reqs[0].header, reqs[1].header
			trace := r.Get("X-Trace-ID")
			if !isHex(trace, 32) || !isHex(r.Get("X-B3-SpanId"), 16) {
				t.Fatalf("刷新的链路头不对: X-Trace-ID=%q X-B3-SpanId=%q", trace, r.Get("X-B3-SpanId"))
			}
			if r.Get("b3") != trace+"-"+r.Get("X-B3-SpanId")+"-1-" || r.Get("X-B3-TraceId") != trace || r.Get("X-B3-Sampled") != "1" {
				t.Errorf("b3 / X-B3-* 不对: %v", r)
			}
			if v := r.Values("X-B3-ParentSpanId"); len(v) != 1 || v[0] != "" {
				t.Errorf("X-B3-ParentSpanId 应发空值: %q", v)
			}
			for _, k := range []string{"X-Trace-ID", "b3", "X-B3-SpanId"} {
				if acct.Get(k) != r.Get(k) {
					t.Errorf("取账号的 %s = %q，应和刷新同一条 span %q", k, acct.Get(k), r.Get(k))
				}
			}
			if acct.Get("Authorization") != "Bearer at-new" || acct.Get("X-Domain") != tc.domain {
				t.Errorf("取账号应用新令牌、X-Domain=%s: %q %q", tc.domain, acct.Get("Authorization"), acct.Get("X-Domain"))
			}
		})
	}
}

// TestRefreshAccountCheckFailures 刷新第一步已拿到新令牌时，即使第二步拉取账号失败（空数据、500、12153、
// 解析错），也必须保留并落盘新 accessToken/refreshToken，绝不丢弃已轮换的 RT；瞬时 500 仅重试只读 GET /account，
// 绝不重发 POST /token/refresh。
func TestRefreshAccountCheckFailures(t *testing.T) {
	for _, tc := range []struct {
		name, acctPath, acctBody string
		status                   int
		global                   bool
		wantAcctCalls            int
	}{
		{"国内版 data 为空", "/v2/plugin/account", `{"code":0,"data":null}`, 200, false, 1},
		{"国际版列表为空", "/v2/plugin/accounts", `{"code":0,"data":{"accounts":[]}}`, 200, true, 1},
		{"取账号 HTTP 失败（只重试 GET 一次）", "/v2/plugin/account", `{"code":500,"msg":"boom"}`, 500, false, 2},
		{"取账号业务码非 0", "/v2/plugin/account", `{"code":12153,"msg":"session dead"}`, 200, false, 1},
		{"取账号响应不是对象", "/v2/plugin/account", `{"code":0,"data":[1]}`, 200, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFake(t)
			f.on(http.MethodPost, refreshTestPath, 200, refreshTestNew)
			f.on(http.MethodGet, tc.acctPath, tc.status, tc.acctBody)
			a := refreshTestAuth(tc.global)
			fp := filepath.Join(t.TempDir(), "workbuddy-u-1.json")
			a.FilePath = fp
			if err := a.SaveAtomic(); err != nil {
				t.Fatal(err)
			}
			if err := refreshTestClient(f).RefreshToken(a); err != nil {
				t.Fatalf("第一步刷新成功时第二步失败不应把刷新判错: %v", err)
			}
			if a.AccessToken != "at-new" || a.RefreshToken != "rt-new" || a.ExpiresAt <= 1 {
				t.Fatalf("新令牌必须保留: at=%s rt=%s exp=%d", a.AccessToken, a.RefreshToken, a.ExpiresAt)
			}
			raw, err := os.ReadFile(fp)
			if err != nil {
				t.Fatal(err)
			}
			disk, err := auth.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			if disk.AccessToken != "at-new" || disk.RefreshToken != "rt-new" {
				t.Fatalf("新令牌必须已原子落盘: at=%s rt=%s", disk.AccessToken, disk.RefreshToken)
			}
			if got := f.count(http.MethodPost, refreshTestPath); got != 1 {
				t.Errorf("POST /token/refresh 次数 = %d，绝不能重放", got)
			}
			if got := f.count(http.MethodGet, tc.acctPath); got != tc.wantAcctCalls {
				t.Errorf("GET %s 次数 = %d，期望 %d", tc.acctPath, got, tc.wantAcctCalls)
			}
		})
	}
}

// TestRefreshSameTokenFails 刷新回来的 accessToken 和旧的一样：仍返回错误且不去取账号；
// 若响应里带了轮换后的新 refreshToken，必须落盘保存新 RT 防止下次重放旧 RT 被吊销。
func TestRefreshSameTokenFails(t *testing.T) {
	t.Run("RT 未轮换不写回", func(t *testing.T) {
		f := newUpFake(t)
		f.on(http.MethodPost, refreshTestPath, 200, `{"code":0,"data":{"accessToken":"at-old","refreshToken":"rt-old"}}`)
		a := refreshTestAuth(false)
		err := refreshTestClient(f).RefreshToken(a)
		if err == nil || !strings.Contains(err.Error(), "did not produce a new access token") {
			t.Fatalf("err = %v", err)
		}
		if n := len(f.seen()); n != 1 {
			t.Errorf("令牌没换就不该取账号，实际 %d 个请求", n)
		}
		if a.RefreshToken != "rt-old" {
			t.Errorf("不应写回: %s", a.RefreshToken)
		}
	})
	t.Run("RT 已轮换必须保留并落盘新 RT", func(t *testing.T) {
		f := newUpFake(t)
		f.on(http.MethodPost, refreshTestPath, 200, `{"code":0,"data":{"accessToken":"at-old","refreshToken":"rt-new"}}`)
		a := refreshTestAuth(false)
		fp := filepath.Join(t.TempDir(), "workbuddy-u-1.json")
		a.FilePath = fp
		if err := a.SaveAtomic(); err != nil {
			t.Fatal(err)
		}
		err := refreshTestClient(f).RefreshToken(a)
		if err == nil || !strings.Contains(err.Error(), "did not produce a new access token") {
			t.Fatalf("err = %v", err)
		}
		if n := len(f.seen()); n != 1 {
			t.Errorf("令牌没换就不该取账号，实际 %d 个请求", n)
		}
		if a.AccessToken != "at-old" || a.RefreshToken != "rt-new" {
			t.Errorf("应保留已轮换的新 RT: at=%s rt=%s", a.AccessToken, a.RefreshToken)
		}
		raw, rerr := os.ReadFile(fp)
		if rerr != nil {
			t.Fatal(rerr)
		}
		disk, perr := auth.Parse(raw)
		if perr != nil || disk.RefreshToken != "rt-new" {
			t.Errorf("磁盘应落盘新 RT: %+v %v", disk, perr)
		}
	})
}

// TestRefreshAccountCheckNoUID 本地没有 uid（老的认证文件）时只要取得到账号就算通过；国内版没有
// domain 时 X-Domain 用产品入口域。
func TestRefreshAccountCheckNoUID(t *testing.T) {
	f := newUpFake(t)
	f.on(http.MethodPost, refreshTestPath, 200, refreshTestNew)
	f.on(http.MethodGet, "/v2/plugin/account", 200, `{"code":0,"data":{"uid":"u-anything"}}`)
	a := &auth.Auth{AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: 1}
	if err := refreshTestClient(f).RefreshToken(a); err != nil {
		t.Fatalf("刷新: %v", err)
	}
	if a.AccessToken != "at-new" {
		t.Fatalf("应写回: %s", a.AccessToken)
	}
	if got := f.seen()[1].header.Get("X-Domain"); got != "www.workbuddy.cn" {
		t.Errorf("没有 domain 时 X-Domain = %q，应为 www.workbuddy.cn", got)
	}
}

// TestLoginGlobalSnapshotFailureIgnored 国际版登录后取账号列表失败只记日志，登录照常完成。
func TestLoginGlobalSnapshotFailureIgnored(t *testing.T) {
	f := newUpFake(t)
	f.on(http.MethodGet, loginTestAccountGlobal, 200, loginTestAcctBody)
	f.on(http.MethodGet, "/v2/plugin/accounts", 500, `{"code":500,"msg":"boom"}`)
	acct, err := loginTestClient(f).LoginFetchAccount("global", "st-1", LoginToken{AccessToken: "at-1"}, LoginTrace{})
	if err != nil || acct.UID != "u-1" {
		t.Fatalf("取账号列表失败不应影响登录: %+v %v", acct, err)
	}
	if n := f.count(http.MethodGet, "/v2/plugin/accounts"); n != 1 {
		t.Errorf("应取账号列表 1 次，实际 %d", n)
	}
}

// TestRefreshRetiredDoesNotAdoptDiskToken 验证已退役旧凭证遇 12153 时不会从磁盘采纳并发重登
// 刚落盘的新令牌并二次刷新消耗它；未退役对象原有的跨进程磁盘采纳恢复能力保持不变。
func TestRefreshRetiredDoesNotAdoptDiskToken(t *testing.T) {
	t.Run("退役对象不采纳新登录令牌", func(t *testing.T) {
		fp := filepath.Join(t.TempDir(), "workbuddy-u-retire.json")
		oldAuth := &auth.Auth{
			UID:          "u-retire",
			AccessToken:  "at-old",
			RefreshToken: "rt-old",
			ExpiresAt:    time.Now().Add(time.Minute).Unix(),
			Domain:       "dom.example",
			FilePath:     fp,
		}
		if err := oldAuth.SaveAtomic(); err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		c := &Client{
			HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == refreshTestPath {
					if calls.Add(1) == 1 {
						nextAuth := &auth.Auth{
							UID:          "u-retire",
							AccessToken:  "at-relogin",
							RefreshToken: "rt-relogin",
							ExpiresAt:    time.Now().Add(2 * time.Hour).Unix(),
							Domain:       "dom.example",
							FilePath:     fp,
						}
						if err := auth.ReplaceAtomic(oldAuth, nextAuth); err != nil {
							t.Errorf("ReplaceAtomic 失败: %v", err)
						}
						return jsonResp(http.StatusUnauthorized, `{"code":12153,"msg":"session dead"}`), nil
					}
					return jsonResp(http.StatusOK, `{"code":0,"data":{"accessToken":"at-stolen","refreshToken":"rt-stolen","expiresIn":3600}}`), nil
				}
				return jsonResp(http.StatusNotFound, `{}`), nil
			})},
			ChatBaseCN:    "https://chat.example",
			BillingBaseCN: "https://bill.example",
		}
		if err := c.RefreshToken(oldAuth); err == nil {
			t.Fatal("旧凭证 12153 应返回错误而非二次刷新")
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("已退役对象不得采纳磁盘新令牌再次刷新，实际请求 %d 次", got)
		}
		if oldAuth.RefreshTokenValue() != "rt-old" {
			t.Fatalf("已退役对象不得采纳新 RT，got %q", oldAuth.RefreshTokenValue())
		}
		raw, err := os.ReadFile(fp)
		if err != nil {
			t.Fatal(err)
		}
		disk, err := auth.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if disk.RefreshToken != "rt-relogin" {
			t.Fatalf("磁盘应保持重登新 RT，got %q", disk.RefreshToken)
		}
	})

	t.Run("未退役对象保留跨进程磁盘采纳能力", func(t *testing.T) {
		fp := filepath.Join(t.TempDir(), "workbuddy-u-cross.json")
		a := &auth.Auth{
			UID:          "u-cross",
			AccessToken:  "at-old",
			RefreshToken: "rt-old",
			ExpiresAt:    time.Now().Add(time.Minute).Unix(),
			Domain:       "dom.example",
			FilePath:     fp,
		}
		if err := a.SaveAtomic(); err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		c := &Client{
			HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case refreshTestPath:
					if calls.Add(1) == 1 {
						// 模拟另一进程更新了同一凭证文件（当前对象未退役）。
						peer := &auth.Auth{
							UID:          "u-cross",
							AccessToken:  "at-peer",
							RefreshToken: "rt-peer",
							ExpiresAt:    time.Now().Add(2 * time.Hour).Unix(),
							Domain:       "dom.example",
							FilePath:     fp,
						}
						if err := peer.SaveAtomic(); err != nil {
							t.Errorf("peer SaveAtomic 失败: %v", err)
						}
						return jsonResp(http.StatusUnauthorized, `{"code":12153,"msg":"session dead"}`), nil
					}
					return jsonResp(http.StatusOK, `{"code":0,"data":{"accessToken":"at-recovered","refreshToken":"rt-recovered","expiresIn":3600}}`), nil
				case "/v2/plugin/account":
					return jsonResp(http.StatusOK, `{"code":0,"data":{"uid":"u-cross"}}`), nil
				default:
					return jsonResp(http.StatusNotFound, `{}`), nil
				}
			})},
			ChatBaseCN:    "https://chat.example",
			BillingBaseCN: "https://bill.example",
		}
		if err := c.RefreshToken(a); err != nil {
			t.Fatalf("未退役对象应采纳磁盘新令牌重试成功: %v", err)
		}
		if got := calls.Load(); got != 2 || a.RefreshTokenValue() != "rt-recovered" {
			t.Fatalf("跨进程采纳重试异常: calls=%d rt=%q", got, a.RefreshTokenValue())
		}
	})
}
