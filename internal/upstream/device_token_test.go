// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// device_token_test.go X-Device-Token 注入、文件/按号目录热读与内存推送单测。
package upstream

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

// TestDeviceTokenInjected_WhenSet auth.Auth.DeviceToken 非空时，第一方桌面端全链路
// 均注入 X-Device-Token；官网网页与小程序不带。
func TestDeviceTokenInjected_WhenSet(t *testing.T) {
	a := &auth.Auth{AccessToken: "at", RefreshToken: "rt", UID: "u1", DeviceToken: "tok-from-auth"}
	for _, tc := range []struct {
		name     string
		apply    func(c *Client, req *http.Request)
		wantPath string
		want     string
	}{
		{"chat", func(c *Client, req *http.Request) { c.ChatHeaders(req, a, "", ChatMeta{}) }, "/v2/chat/completions", "tok-from-auth"},
		{"search", func(c *Client, req *http.Request) { c.searchHeaders(req, a, ChatMeta{}) }, "/agenttool/v1/search", "tok-from-auth"},
		{"billing", func(c *Client, req *http.Request) { c.BillingHeaders(req, a) }, "/v2/report", "tok-from-auth"},
		{"auth_service", func(c *Client, req *http.Request) { c.authServiceHeaders(req, a) }, "/billing/meter/get-user-resource-summary", "tok-from-auth"},
		{"refresh", func(c *Client, req *http.Request) { c.RefreshHeaders(req, a) }, "/v2/plugin/auth/token/refresh", "tok-from-auth"},
		{"web", func(c *Client, req *http.Request) { c.webHeaders(req, a, webPageGrowthCenter) }, "/v2/activity/growth/tasks", ""},
		{"miniprogram", func(c *Client, req *http.Request) { c.webMPHeaders(req, a) }, "/v2/growth", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Get("X-Device-Token")
				w.WriteHeader(200)
				_, _ = w.Write([]byte(`{"code":0}`))
			}))
			defer srv.Close()
			c := &Client{
				HTTP:          srv.Client(),
				ChatHTTP:      srv.Client(),
				ChatBaseCN:    srv.URL,
				BillingBaseCN: srv.URL,
			}
			req, _ := http.NewRequest(http.MethodPost, srv.URL+tc.wantPath, nil)
			tc.apply(c, req)
			resp, err := c.HTTP.Do(req)
			if err != nil {
				t.Fatalf("do: %v", err)
			}
			resp.Body.Close()
			if got != tc.want {
				t.Errorf("X-Device-Token = %q want %q", got, tc.want)
			}
		})
	}
}

// TestDeviceTokenNotInjected_WhenEmpty 所有来源皆空时不注入该头。
func TestDeviceTokenNotInjected_WhenEmpty(t *testing.T) {
	a := &auth.Auth{AccessToken: "at", UID: "u1"}
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Device-Token")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer srv.Close()
	c := &Client{
		HTTP:          srv.Client(),
		ChatHTTP:      srv.Client(),
		ChatBaseCN:    srv.URL,
		BillingBaseCN: srv.URL,
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v2/billing/meter/checkin", nil)
	c.authServiceHeaders(req, a)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	resp.Body.Close()
	if got != "" {
		t.Errorf("X-Device-Token = %q want empty (not injected)", got)
	}
}

// TestDeviceTokenFromConfigOrFile_Overrides 实时源优先：外部文件 > 账号静态 > 全局静态。
func TestDeviceTokenFromConfigOrFile_Overrides(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "device_token")
	if err := os.WriteFile(fp, []byte("tok-from-file\n"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	cases := []struct {
		name string
		auth string
		cfg  string
		file string
		want string
	}{
		{"file_over_auth_and_config", "tok-auth", "tok-config", fp, "tok-from-file"},
		{"auth_over_config_when_no_file", "tok-auth", "tok-config", "", "tok-auth"},
		{"config_when_auth_and_file_empty", "", "tok-config", "", "tok-config"},
		{"file_when_auth_and_config_empty", "", "", fp, "tok-from-file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			save := resetDeviceTokenFileCache()
			defer save()
			a := &auth.Auth{AccessToken: "at", UID: "u1", DeviceToken: tc.auth}
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Get("X-Device-Token")
				w.WriteHeader(200)
				_, _ = w.Write([]byte(`{"code":0}`))
			}))
			defer srv.Close()
			c := &Client{
				HTTP:            srv.Client(),
				ChatHTTP:        srv.Client(),
				ChatBaseCN:      srv.URL,
				BillingBaseCN:   srv.URL,
				DeviceToken:     tc.cfg,
				DeviceTokenFile: tc.file,
			}
			req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v2/billing/meter/checkin", nil)
			c.authServiceHeaders(req, a)
			resp, err := c.HTTP.Do(req)
			if err != nil {
				t.Fatalf("do: %v", err)
			}
			resp.Body.Close()
			if got != tc.want {
				t.Errorf("X-Device-Token = %q want %q", got, tc.want)
			}
		})
	}
}

// TestDeviceTokenDirStrictIsolation 目录模式下严格按 <dir>/<uid>.txt 隔离、绝不跨号回退，并拒绝非法路径 UID。
func TestDeviceTokenDirStrictIsolation(t *testing.T) {
	save := resetDeviceTokenFileCache()
	defer save()

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "u1.txt"), []byte("v3:token-for-account-u1\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "u2"), []byte("v3:token-for-account-u2"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "default.txt"), []byte("v3:default-probe-token"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("not-a-token"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, ".hidden.txt"), []byte("hidden"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "u3.txt.tmp"), []byte("temp"), 0o600)

	c := &Client{
		DeviceTokenFile: dir,
		DeviceToken:     "v3:static-global-should-not-leak",
	}
	if _, err := c.SetPushedDeviceToken("", "v3:global-push-should-not-leak-in-dir-mode", 0); err != nil {
		t.Fatal(err)
	}

	if got := c.resolveDeviceToken(&auth.Auth{UID: "u1", DeviceToken: "old-static"}); got != "v3:token-for-account-u1" {
		t.Fatalf("u1 = %q", got)
	}
	if got := c.resolveDeviceToken(&auth.Auth{UID: "u2"}); got != "v3:token-for-account-u2" {
		t.Fatalf("u2 = %q", got)
	}
	// 缺失账号文件的 u3 在目录模式下必须返回空，绝不回落 default.txt / 全局推送 / 静态配置。
	if got := c.resolveDeviceToken(&auth.Auth{UID: "u3", DeviceToken: "old-u3"}); got != "" {
		t.Fatalf("目录模式下缺号应返回空，实际 %q", got)
	}
	// 路径穿越 UID 必须返回空。
	if got := c.resolveDeviceToken(&auth.Auth{UID: "../default"}); got != "" {
		t.Fatalf("路径穿越 UID 应返回空，实际 %q", got)
	}
	// 无 UID 时读取显式 default.txt。
	if got := c.resolveDeviceToken(nil); got != "v3:default-probe-token" {
		t.Fatalf("nil auth = %q", got)
	}

	st := c.DeviceTokenStatus()
	if st.Mode != "dir" || st.Source != "file" || !st.Ready || st.ActiveAccounts != 2 {
		t.Fatalf("目录状态异常: %+v", st)
	}
	if strings.Contains(st.TokenPrefix, "account-u1") || strings.Contains(st.TokenPrefix, "account-u2") {
		t.Fatalf("TokenPrefix 不得泄露完整正文: %q", st.TokenPrefix)
	}
}

// TestDeviceTokenPushedAPI 验证按号推送、全局推送、优先级、TTL 过期、校验与脱敏状态。
func TestDeviceTokenPushedAPI(t *testing.T) {
	save := resetDeviceTokenFileCache()
	defer save()

	c := &Client{DeviceToken: "v3:static-global-fallback"}

	// 非法输入均拒绝。
	if _, err := c.SetPushedDeviceToken("", "   ", 0); !errors.Is(err, ErrDeviceTokenInvalid) {
		t.Fatalf("空令牌应拒绝，got %v", err)
	}
	if _, err := c.SetPushedDeviceToken("", "v3:bad\r\nX-Injected: 1", 0); !errors.Is(err, ErrDeviceTokenInvalid) {
		t.Fatalf("含控制字符应拒绝，got %v", err)
	}
	if _, err := c.SetPushedDeviceToken("", strings.Repeat("a", deviceTokenFileMaxLen+1), 0); !errors.Is(err, ErrDeviceTokenInvalid) {
		t.Fatalf("超长令牌应拒绝，got %v", err)
	}
	if _, err := c.SetPushedDeviceToken("../escape", "v3:valid-token-1234567890", 0); !errors.Is(err, ErrDeviceTokenUIDInvalid) {
		t.Fatalf("非法 UID 应拒绝，got %v", err)
	}
	if _, err := c.SetPushedDeviceToken("", "v3:valid-token-1234567890", 25*time.Hour); !errors.Is(err, ErrDeviceTokenTTLInvalid) {
		t.Fatalf("超上限 TTL 应拒绝，got %v", err)
	}

	// 精确 64 KiB 令牌应通过推送校验并被 resolveDeviceToken 原样返回。
	tok64k := "v3:" + strings.Repeat("k", deviceTokenFileMaxLen-3)
	if st64, err := c.SetPushedDeviceToken("", tok64k, 10*time.Minute); err != nil || !st64.Ready || st64.TokenLen != deviceTokenFileMaxLen {
		t.Fatalf("64 KiB 推送应放行: st=%+v err=%v", st64, err)
	}

	// 全局推送生效并覆盖静态兜底。
	st, err := c.SetPushedDeviceToken("", "v3:global-pushed-secret-value-12345", 10*time.Minute)
	if err != nil {
		t.Fatalf("全局推送失败: %v", err)
	}
	if st.Mode != "push_global" || st.Source != "push" || !st.Ready || st.ExpiresAt.IsZero() {
		t.Fatalf("全局推送状态异常: %+v", st)
	}
	if strings.Contains(st.TokenPrefix, "secret-value") {
		t.Fatalf("TokenPrefix 泄露敏感正文: %q", st.TokenPrefix)
	}
	if got := c.resolveDeviceToken(&auth.Auth{UID: "u1"}); got != "v3:global-pushed-secret-value-12345" {
		t.Fatalf("u1 应命中全局推送，got %q", got)
	}

	// 按号推送优先于全局推送与文件。
	st, err = c.SetPushedDeviceToken("u1", "v3:acct-u1-pushed-secret-999999", 5*time.Minute)
	if err != nil {
		t.Fatalf("按号推送失败: %v", err)
	}
	if st.Mode != "push_per_account" || st.ActiveAccounts != 1 {
		t.Fatalf("按号推送状态异常: %+v", st)
	}
	if got := c.resolveDeviceToken(&auth.Auth{UID: "u1"}); got != "v3:acct-u1-pushed-secret-999999" {
		t.Fatalf("u1 应命中按号推送，got %q", got)
	}
	// 清空全局推送后，未推送的 u2 在按号推送模式下不得回落全局静态 config。
	c.ClearPushedDeviceToken("")
	if got := c.resolveDeviceToken(&auth.Auth{UID: "u2"}); got != "" {
		t.Fatalf("按号推送模式下缺号 u2 不得回落全局静态配置，got %q", got)
	}

	// TTL 过期后自动失效。
	c.dtPushMu.Lock()
	ent := c.dtPushByUID["u1"]
	ent.ExpiresAt = time.Now().Add(-time.Second)
	c.dtPushByUID["u1"] = ent
	c.dtPushMu.Unlock()
	if got := c.resolveDeviceToken(&auth.Auth{UID: "u1"}); got != "v3:static-global-fallback" {
		t.Fatalf("过期后应回退静态兜底，got %q", got)
	}
	st = c.RefreshDeviceToken()
	if st.Mode != "config" || st.Source != "config" {
		t.Fatalf("刷新清除过期项后应回到 config，got %+v", st)
	}

	// ClearAll 清空全部推送项。
	_, _ = c.SetPushedDeviceToken("u1", "v3:acct-u1-pushed-secret-999999", 0)
	_, _ = c.SetPushedDeviceToken("", "v3:global-pushed-secret-value-12345", 0)
	st = c.ClearAllPushedDeviceTokens()
	if st.Mode != "config" {
		t.Fatalf("清空后状态异常: %+v", st)
	}
}

// TestDeviceTokenFileTooLarge 验证 38 KiB / 64 KiB 长令牌正常放行，文件超过 64 KiB 或含换行控制字符时忽略不注入。
func TestDeviceTokenFileTooLarge(t *testing.T) {
	dir := t.TempDir()
	save := resetDeviceTokenFileCache()
	defer save()
	a := &auth.Auth{AccessToken: "at", UID: "u1"}

	// 38 KiB（模拟含完整特征块的长 v3 令牌）与精确 64 KiB 上限均应正常读取并放行。
	tok38k := "v3:" + strings.Repeat("a", (38<<10)-3)
	fp38k := filepath.Join(dir, "device_token_38k")
	if err := os.WriteFile(fp38k, []byte(tok38k+"\n"), 0o600); err != nil {
		t.Fatalf("write 38k file: %v", err)
	}
	c := &Client{DeviceTokenFile: fp38k}
	if got := c.resolveDeviceToken(a); got != tok38k {
		t.Fatalf("38 KiB 令牌应放行，got len=%d want %d", len(got), len(tok38k))
	}

	tok64k := "v3:" + strings.Repeat("b", deviceTokenFileMaxLen-3)
	fp64k := filepath.Join(dir, "device_token_64k")
	if err := os.WriteFile(fp64k, []byte(tok64k), 0o600); err != nil {
		t.Fatalf("write 64k file: %v", err)
	}
	c.SetDeviceTokenFile(fp64k)
	if got := c.resolveDeviceToken(a); got != tok64k {
		t.Fatalf("精确 64 KiB 令牌应放行，got len=%d want %d", len(got), len(tok64k))
	}

	fp := filepath.Join(dir, "device_token")
	if err := os.WriteFile(fp, []byte(strings.Repeat("x", deviceTokenFileMaxLen+1)), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	c.SetDeviceTokenFile(fp)
	if tok := c.resolveDeviceToken(a); tok != "" {
		t.Errorf("resolveDeviceToken() = %q want empty (file too large)", tok)
	}

	bad := filepath.Join(dir, "bad_token")
	if err := os.WriteFile(bad, []byte("line1\nline2"), 0o600); err != nil {
		t.Fatalf("write bad file: %v", err)
	}
	c.DeviceTokenFile = bad
	if tok := c.resolveDeviceToken(a); tok != "" {
		t.Errorf("含内部换行的文件应拒绝注入，got %q", tok)
	}
}

// TestLoginDeviceTokenPriorityAndHeaders 验证登录链路的 X-Device-Token 解析优先级（支持真实长令牌
// 至 64 KiB）、拒绝非法值，并在 auth/state、auth/token、account 三步全链路一致注入。
func TestLoginDeviceTokenPriorityAndHeaders(t *testing.T) {
	save := resetDeviceTokenFileCache()
	defer save()

	dir := t.TempDir()
	longTok := "v3:" + strings.Repeat("A", (38<<10)-3) // 38 KiB，验证不误拒含完整特征块的真实长 v3 令牌
	envFile := filepath.Join(dir, "env_dt.txt")
	cfgFile := filepath.Join(dir, "cfg_dt.txt")
	if err := os.WriteFile(envFile, []byte(longTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgFile, []byte("v3:from-cfg-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	c := &Client{DeviceTokenFile: cfgFile, DeviceToken: "v3:from-static"}

	// 1. 无登录环境变量 → 自动复用 upstream.device_token_file。
	t.Setenv("CODEBUDDY_LOGIN_DEVICE_TOKEN", "")
	t.Setenv("CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE", "")
	if got := c.LoginDeviceToken(""); got != "v3:from-cfg-file" {
		t.Fatalf("未设环境变量应复用 device_token_file，got %q", got)
	}

	// 2. 设置 CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE（38 KiB）→ 优先于 upstream.device_token_file。
	t.Setenv("CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE", envFile)
	if got := c.LoginDeviceToken(""); got != longTok {
		t.Fatalf("CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE 应优先且支持 38 KiB 令牌，len=%d", len(got))
	}

	// 3. 设置 CODEBUDDY_LOGIN_DEVICE_TOKEN → 最高优先级；并在登录全三步注入一致的 X-Device-Token。
	t.Setenv("CODEBUDDY_LOGIN_DEVICE_TOKEN", "v3:from-direct-env")
	if got := c.LoginDeviceToken(""); got != "v3:from-direct-env" {
		t.Fatalf("CODEBUDDY_LOGIN_DEVICE_TOKEN 应最高优先，got %q", got)
	}

	f := newUpFake(t)
	f.on(http.MethodPost, loginTestStatePathCN, 200, loginTestStateBody)
	f.on(http.MethodGet, loginTestTokenPath, 200, loginTestTokenBody)
	f.on(http.MethodGet, loginTestAccountCN, 200, loginTestAcctBody)
	lc := &Client{HTTP: f.client(), DeviceTokenFile: cfgFile}

	st, err := lc.LoginAuthState("cn", "")
	if err != nil {
		t.Fatalf("LoginAuthState: %v", err)
	}
	tok, pending, err := lc.LoginPollToken("cn", st.State, st.Trace)
	if err != nil || pending {
		t.Fatalf("LoginPollToken: pending=%v err=%v", pending, err)
	}
	if _, err := lc.LoginFetchAccount("cn", st.State, tok, st.Trace); err != nil {
		t.Fatalf("LoginFetchAccount: %v", err)
	}
	reqs := f.seen()
	if len(reqs) != 3 {
		t.Fatalf("应发出 3 次登录请求，实际 %d", len(reqs))
	}
	for _, r := range reqs {
		if got := r.header.Get("X-Device-Token"); got != "v3:from-direct-env" {
			t.Errorf("%s %s X-Device-Token = %q, want v3:from-direct-env", r.method, r.path, got)
		}
	}

	// 4. 含控制字符的非法直传值绝不被环境变量读取器接受。
	t.Setenv("CODEBUDDY_LOGIN_DEVICE_TOKEN", "v3:bad\r\nX-Injected: 1")
	t.Setenv("CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE", "")
	if got := (&Client{}).LoginDeviceToken(""); got != "" {
		t.Fatalf("非法环境变量值应返回空，got %q", got)
	}
}

// TestAccountDeviceTokenStatusAndHotReload 验证单账号脱敏状态严格对齐 resolveDeviceToken 优先级，
// 且 SetDeviceTokenFile 热改路径后立即清空文件缓存并生效。
func TestAccountDeviceTokenStatusAndHotReload(t *testing.T) {
	save := resetDeviceTokenFileCache()
	defer save()

	dir := t.TempDir()
	singleFile := filepath.Join(dir, "single.txt")
	if err := os.WriteFile(singleFile, []byte("v3:single-file-secret-value-111111\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	perDir := filepath.Join(dir, "per-acct")
	if err := os.MkdirAll(perDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(perDir, "u1.txt"), []byte("v3:dir-u1-secret-value-222222\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	u1 := &auth.Auth{UID: "u1", DeviceToken: "v3:cached-u1-secret-333333"}
	u2 := &auth.Auth{UID: "u2"}
	c := &Client{DeviceToken: "v3:static-global-secret-444444"}

	// 1. 无动态源：u1 命中账号凭证缓存，u2 回落静态全局配置。
	st1 := c.AccountDeviceTokenStatus(u1)
	if !st1.Ready || st1.Mode != "account_file" || st1.Source != "account" || strings.Contains(st1.TokenPrefix, "333333") {
		t.Fatalf("u1 应命中账号缓存且脱敏: %+v", st1)
	}
	st2 := c.AccountDeviceTokenStatus(u2)
	if !st2.Ready || st2.Mode != "config" || st2.Source != "config" {
		t.Fatalf("u2 应回落静态配置: %+v", st2)
	}

	// 2. 热切到单文件模式：两号均命中单文件。
	c.SetDeviceTokenFile(singleFile)
	st2 = c.AccountDeviceTokenStatus(u2)
	if !st2.Ready || st2.Mode != "file" || st2.Source != "file" || st2.TokenPrefix != "v3:single-fi…" {
		t.Fatalf("热切单文件后 u2 状态异常: %+v", st2)
	}

	// 3. 热切到按号目录模式：u1 命中 dir，u2 严格隔离未命中（不回退静态配置）。
	c.SetDeviceTokenFile(perDir)
	st1 = c.AccountDeviceTokenStatus(u1)
	if !st1.Ready || st1.Mode != "dir" || st1.TokenPrefix != "v3:dir-u1-se…" {
		t.Fatalf("按号目录 u1 应命中: %+v", st1)
	}
	st2 = c.AccountDeviceTokenStatus(u2)
	if st2.Ready || st2.Mode != "dir" || st2.Source != "file" {
		t.Fatalf("按号目录 u2 应严格隔离返回未命中: %+v", st2)
	}

	// 4. 清空路径并启用按号推送：u1 命中按号推送，u2 不回退静态全局配置。
	c.SetDeviceTokenFile("")
	if _, err := c.SetPushedDeviceToken("u1", "v3:pushed-u1-secret-555555", 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	st1 = c.AccountDeviceTokenStatus(u1)
	if !st1.Ready || st1.Mode != "push_per_account" || st1.ExpiresAt.IsZero() {
		t.Fatalf("按号推送 u1 状态异常: %+v", st1)
	}
	st2 = c.AccountDeviceTokenStatus(u2)
	if st2.Ready || st2.Mode != "push_per_account" {
		t.Fatalf("启用按号推送时 u2 不应回退静态全局配置: %+v", st2)
	}
}

// TestGlobalDeviceTokenIsolation 验证国际版账号不继承国内全局设备令牌（单文件、目录 default.txt、
// 全局推送、静态全局配置），仅放行显式针对该国际版账号的按号推送、按号目录 <uid>.txt 或账号文件字段。
func TestGlobalDeviceTokenIsolation(t *testing.T) {
	save := resetDeviceTokenFileCache()
	defer save()
	t.Setenv("CODEBUDDY_LOGIN_DEVICE_TOKEN", "")
	t.Setenv("CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE", "")

	dir := t.TempDir()
	singleFile := filepath.Join(dir, "single.txt")
	if err := os.WriteFile(singleFile, []byte("v3:cn-single-file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	perDir := filepath.Join(dir, "per-acct")
	if err := os.MkdirAll(perDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(perDir, "default.txt"), []byte("v3:cn-default-dir-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(perDir, "g-explicit.txt"), []byte("v3:global-dir-explicit\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	gPlain := loginRealmAuth("global")
	gPlain.UID = "g-plain"
	gExplicit := loginRealmAuth("global")
	gExplicit.UID = "g-explicit"
	gAcctField := loginRealmAuth("global")
	gAcctField.UID = "g-acct"
	gAcctField.DeviceToken = "v3:global-account-field"
	cnAcct := loginRealmAuth("cn")
	cnAcct.UID = "cn-1"

	c := &Client{
		DeviceToken:     "v3:cn-static-global",
		DeviceTokenFile: singleFile,
	}
	if _, err := c.SetPushedDeviceToken("", "v3:cn-global-push", 10*time.Minute); err != nil {
		t.Fatal(err)
	}

	// 1. 单文件 + 全局推送 + 静态全局：国内版命中单文件，国际版普通号全隔离返回空，账号级字段仍放行。
	if got := c.resolveDeviceToken(cnAcct); got != "v3:cn-single-file-token" {
		t.Fatalf("CN 应命中单文件，got %q", got)
	}
	if got := c.resolveDeviceToken(gPlain); got != "" {
		t.Fatalf("国际版不应继承全局单文件/全局推送/静态配置，got %q", got)
	}
	if st := c.AccountDeviceTokenStatus(gPlain); st.Ready || st.Mode != "none" {
		t.Fatalf("国际版状态应为未附带，got %+v", st)
	}
	if got := c.resolveDeviceToken(gAcctField); got != "v3:global-account-field" {
		t.Fatalf("国际版账号文件显式 device_token 应放行，got %q", got)
	}
	if got := c.LoginDeviceTokenForRealm("global", "g-plain"); got != "" {
		t.Fatalf("国际版登录不应继承国内全局设备令牌，got %q", got)
	}
	if got := c.LoginDeviceTokenForRealm("cn", "cn-1"); got != "v3:cn-single-file-token" {
		t.Fatalf("国内版登录应继续命中单文件，got %q", got)
	}

	// 2. 按号目录模式：国际版不读 default.txt，仅命中有显式 <uid>.txt 的账号。
	c.SetDeviceTokenFile(perDir)
	if got := c.resolveDeviceToken(gPlain); got != "" {
		t.Fatalf("国际版目录缺号应返回空，got %q", got)
	}
	if st := c.AccountDeviceTokenStatus(gPlain); st.Ready || st.Mode != "none" {
		t.Fatalf("国际版目录缺号状态应为 none/未就绪，got %+v", st)
	}
	if got := c.resolveDeviceToken(gExplicit); got != "v3:global-dir-explicit" {
		t.Fatalf("国际版显式按号目录应命中，got %q", got)
	}
	if got := c.LoginDeviceTokenForRealm("global", "g-explicit"); got != "v3:global-dir-explicit" {
		t.Fatalf("国际版登录显式按号目录应命中，got %q", got)
	}
	if got := c.LoginDeviceTokenForRealm("global", ""); got != "" {
		t.Fatalf("国际版无 uid 登录不应读目录 default.txt，got %q", got)
	}

	// 3. 显式按号推送给国际版账号应放行。
	if _, err := c.SetPushedDeviceToken("g-plain", "v3:global-per-push", 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if got := c.resolveDeviceToken(gPlain); got != "v3:global-per-push" {
		t.Fatalf("国际版显式按号推送应命中，got %q", got)
	}
	if st := c.AccountDeviceTokenStatus(gPlain); !st.Ready || st.Mode != "push_per_account" {
		t.Fatalf("国际版按号推送状态异常，got %+v", st)
	}
}

// makeSyntheticV3OnlineToken 构造含合法外层明文头（0x00 + 8 字节大端毫秒时间戳）的合成 v3: 令牌，仅用于离线单测。
func makeSyntheticV3OnlineToken(ts time.Time, unpadded bool) string {
	raw := make([]byte, 1+8+24)
	raw[0] = 0x00
	binary.BigEndian.PutUint64(raw[1:9], uint64(ts.UnixMilli()))
	for i := 9; i < len(raw); i++ {
		raw[i] = byte(i)
	}
	if unpadded {
		return "v3:" + base64.RawStdEncoding.EncodeToString(raw)
	}
	return "v3:" + base64.StdEncoding.EncodeToString(raw)
}

// makeSyntheticV3DowngradedToken 构造含离线降级标记（0x01 + >=273 字节）的合成 v3: 令牌，仅用于离线单测。
func makeSyntheticV3DowngradedToken(totalRaw int) string {
	raw := make([]byte, totalRaw)
	raw[0] = 0x01
	for i := 1; i < len(raw); i++ {
		raw[i] = byte(i % 251)
	}
	return "v3:" + base64.StdEncoding.EncodeToString(raw)
}

// TestParseDeviceTokenHeaderAndEnvelopeStatus 验证零解密读取 v3: 外层明文前 9 字节：
//   - 在线态（0x00）准确解析签发时刻并在签发超 5 分钟时标记 Stale（即便文件刚写入/刚推送）；
//   - 离线降级态（0x01 且 >= 273 字节）标记 Downgraded；
//   - 越界时间戳、短载荷与非 v3 字符串安全忽略、绝不误报。
func TestParseDeviceTokenHeaderAndEnvelopeStatus(t *testing.T) {
	save := resetDeviceTokenFileCache()
	defer save()

	now := time.Now().UTC().Truncate(time.Second)
	freshTS := now.Add(-1 * time.Minute)
	staleTS := now.Add(-10 * time.Minute)

	freshTok := makeSyntheticV3OnlineToken(freshTS, false)
	freshSegmented := freshTok + "#0#" + base64.StdEncoding.EncodeToString(make([]byte, 32))
	freshUnpadded := makeSyntheticV3OnlineToken(freshTS, true)
	staleTok := makeSyntheticV3OnlineToken(staleTS, false)
	downgradedTok := makeSyntheticV3DowngradedToken(v3DowngradedMinRawBytes + 8)
	downgradedSegmented := downgradedTok + "#0#" + base64.StdEncoding.EncodeToString(make([]byte, 32))
	tooShortDowngraded := makeSyntheticV3DowngradedToken(32)

	if got, dg := parseDeviceTokenHeader(freshTok); !got.Equal(freshTS) || dg {
		t.Fatalf("标准在线态解析失败: issued=%v want=%v downgraded=%v", got, freshTS, dg)
	}
	if got, dg := parseDeviceTokenHeader(freshSegmented); !got.Equal(freshTS) || dg {
		t.Fatalf("带 #0# 分段后缀的在线态解析失败: issued=%v want=%v downgraded=%v", got, freshTS, dg)
	}
	if got, dg := parseDeviceTokenHeader(freshUnpadded); !got.Equal(freshTS) || dg {
		t.Fatalf("无填充 base64 在线态解析失败: issued=%v want=%v downgraded=%v", got, freshTS, dg)
	}
	if got, dg := parseDeviceTokenHeader(downgradedTok); !got.IsZero() || !dg {
		t.Fatalf("离线降级态应标记 downgraded=true: issued=%v downgraded=%v", got, dg)
	}
	if got, dg := parseDeviceTokenHeader(downgradedSegmented); !got.IsZero() || !dg {
		t.Fatalf("带 #0# 分段后缀的离线降级态应标记 downgraded=true: issued=%v downgraded=%v", got, dg)
	}
	if got, dg := parseDeviceTokenHeader(tooShortDowngraded); !got.IsZero() || dg {
		t.Fatalf("过短 0x01 载荷不得误报 downgraded: issued=%v downgraded=%v", got, dg)
	}
	// 非法/越界样本均返回零值。
	outOfRangeZero := makeSyntheticV3OnlineToken(time.UnixMilli(0), false)
	outOfRangeFuture := makeSyntheticV3OnlineToken(time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC), false)
	for _, s := range []string{"", "v2:abcdef", "v3:not-base64-@@@", outOfRangeZero, outOfRangeFuture} {
		if got, dg := parseDeviceTokenHeader(s); !got.IsZero() || dg {
			t.Fatalf("样本 %q 不应解析出元数据: issued=%v downgraded=%v", s, got, dg)
		}
	}

	// 刚写入的新文件里放一张 10 分钟前签发的旧票：即便 mtime 为当前时刻，Stale 仍应为 true 且 IssuedAt 准确。
	dir := t.TempDir()
	fp := filepath.Join(dir, "stale.txt")
	if err := os.WriteFile(fp, []byte(staleTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Client{DeviceTokenFile: fp}
	st := c.DeviceTokenStatus()
	if !st.Ready || !st.Stale || st.Downgraded || !st.IssuedAt.Equal(staleTS) {
		t.Fatalf("重拷旧票应按签发时刻判陈旧: %+v", st)
	}
	acctSt := c.AccountDeviceTokenStatus(&auth.Auth{UID: "cn-u1", Domain: "www.workbuddy.cn"})
	if !acctSt.Ready || !acctSt.Stale || !acctSt.IssuedAt.Equal(staleTS) {
		t.Fatalf("单号状态也应反映真实签发陈旧: %+v", acctSt)
	}

	// 推送新鲜票：IssuedAt 准确、Stale=false、Downgraded=false。
	st, err := c.SetPushedDeviceToken("cn-u1", freshTok, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Ready || st.Stale || st.Downgraded || !st.IssuedAt.Equal(freshTS) {
		t.Fatalf("新鲜在线票状态异常: %+v", st)
	}

	// 推送离线降级票：Downgraded=true、IssuedAt 为零值，且仍允许正常解析发送（零阻断）。
	st, err = c.SetPushedDeviceToken("cn-u1", downgradedTok, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Ready || !st.Downgraded || !st.IssuedAt.IsZero() {
		t.Fatalf("离线降级票状态异常: %+v", st)
	}
	if got := c.resolveDeviceToken(&auth.Auth{UID: "cn-u1", Domain: "www.workbuddy.cn"}); got != downgradedTok {
		t.Fatalf("离线降级标记仅作状态提醒，不得阻断令牌发送")
	}
}

// TestDeviceTokenMaxAgeHardExpiry 验证 upstream.device_token_max_age 超期硬作废（宁缺毋滥）：
//   - 默认 0 关闭时，过期令牌照发且状态仅标 stale；
//   - 开启后（如 5m），v3: 签发超期或文件/推送更新时间超期均直接返回空且绝不回退更旧静态缓存，
//     同时全局与单号状态接口返回 Ready=false, Expired=true, Stale=true；
//   - 热改回 0 后立即恢复放行。
func TestDeviceTokenMaxAgeHardExpiry(t *testing.T) {
	save := resetDeviceTokenFileCache()
	defer save()

	now := time.Now().UTC().Truncate(time.Second)
	freshV3 := makeSyntheticV3OnlineToken(now.Add(-1*time.Minute), false)
	staleV3 := makeSyntheticV3OnlineToken(now.Add(-10*time.Minute), false)

	dir := t.TempDir()
	singleFile := filepath.Join(dir, "dt.txt")
	if err := os.WriteFile(singleFile, []byte(staleV3+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &auth.Auth{UID: "u-cn", Domain: "www.workbuddy.cn", DeviceToken: "v3:older-static-cache"}
	c := &Client{
		DeviceTokenFile: singleFile,
		DeviceToken:     "v3:older-global-static",
	}

	// 1. 默认 maxAge=0：仍发送旧票，仅标 stale 不标 expired。
	if got := c.resolveDeviceToken(a); got != staleV3 {
		t.Fatalf("maxAge=0 时应照常返回旧票，got=%q", got)
	}
	if st := c.DeviceTokenStatus(); !st.Ready || !st.Stale || st.Expired {
		t.Fatalf("maxAge=0 状态异常: %+v", st)
	}

	// 2. 开启 maxAge=5m：即便文件刚写入（mtime=now），因 v3 签发已超 10m 直接硬作废且绝不回落静态缓存。
	c.SetDeviceTokenMaxAge(5 * time.Minute)
	if got := c.resolveDeviceToken(a); got != "" {
		t.Fatalf("maxAge=5m 下超期 v3 文件令牌应硬作废返回空，不得回落静态缓存，got=%q", got)
	}
	if st := c.DeviceTokenStatus(); st.Ready || !st.Expired || !st.Stale || st.TokenPrefix == "" {
		t.Fatalf("全局状态应标 Ready=false Expired=true: %+v", st)
	}
	if ast := c.AccountDeviceTokenStatus(a); ast.Ready || !ast.Expired || !ast.Stale {
		t.Fatalf("单号状态应标 Ready=false Expired=true: %+v", ast)
	}

	// 3. 写入新鲜 v3 票并清缓存后立即恢复就绪与发送。
	if err := os.WriteFile(singleFile, []byte(freshV3+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	invalidateDeviceTokenFileCache()
	if got := c.resolveDeviceToken(a); got != freshV3 {
		t.Fatalf("新鲜 v3 票应放行，got=%q", got)
	}
	if st := c.DeviceTokenStatus(); !st.Ready || st.Expired || st.Stale {
		t.Fatalf("新鲜票状态应为就绪未过期: %+v", st)
	}

	// 4. 非 v3 文本文件 mtime 超过 5m：按 mtime 硬作废。
	plainFile := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(plainFile, []byte("plain-opaque-token-123456\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldMod := now.Add(-10 * time.Minute)
	if err := os.Chtimes(plainFile, oldMod, oldMod); err != nil {
		t.Fatal(err)
	}
	c.SetDeviceTokenFile(plainFile)
	if got := c.resolveDeviceToken(a); got != "" {
		t.Fatalf("非 v3 文件 mtime 超期应硬作废，got=%q", got)
	}
	if st := c.DeviceTokenStatus(); st.Ready || !st.Expired {
		t.Fatalf("非 v3 文件超期状态应为 Expired=true: %+v", st)
	}

	// 5. 账号静态缓存里存了超期 v3 票：移除外部文件后同样不发送。
	c.SetDeviceTokenFile("")
	aOldV3 := &auth.Auth{UID: "u-static", Domain: "www.workbuddy.cn", DeviceToken: staleV3}
	if got := c.resolveDeviceToken(aOldV3); got != "" {
		t.Fatalf("账号文件里超期 v3 票在 maxAge=5m 下应硬作废，got=%q", got)
	}
	if ast := c.AccountDeviceTokenStatus(aOldV3); ast.Ready || !ast.Expired {
		t.Fatalf("账号文件超期 v3 状态应为 Expired=true: %+v", ast)
	}

	// 6. 热关闭 maxAge=0 后立即恢复发送。
	c.SetDeviceTokenMaxAge(0)
	if got := c.resolveDeviceToken(aOldV3); got != staleV3 {
		t.Fatalf("热关闭 maxAge 后应恢复返回，got=%q", got)
	}
}

// TestLoginDeviceTokenStrictIsolationAndEnvExpiry 验证登录阶段解析在已知 UID 时严格遵守按号目录/按号推送
// 隔离与 device_token_max_age 超期停发（绝不回落 default.txt 或静态全局兜底）。
func TestLoginDeviceTokenStrictIsolationAndEnvExpiry(t *testing.T) {
	save := resetDeviceTokenFileCache()
	defer save()
	t.Setenv("CODEBUDDY_LOGIN_DEVICE_TOKEN", "")
	t.Setenv("CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE", "")

	now := time.Now().UTC().Truncate(time.Second)
	freshV3 := makeSyntheticV3OnlineToken(now.Add(-1*time.Minute), false)
	staleV3 := makeSyntheticV3OnlineToken(now.Add(-10*time.Minute), false)

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "default.txt"), []byte(freshV3+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "u-fresh.json"), []byte(`{"token":"`+freshV3+`","platform":"windows"}`), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "u-stale.txt"), []byte(staleV3+"\n"), 0o600)

	c := &Client{
		DeviceTokenFile:   dir,
		DeviceToken:       freshV3,
		DeviceTokenMaxAge: 5 * time.Minute,
	}

	// 1. 首次新号登录（uid=""）读取目录 default.txt。
	if got := c.LoginDeviceTokenForRealm("cn", ""); got != freshV3 {
		t.Fatalf("无 uid 登录应读取 default.txt，got %q", got)
	}
	// 2. 已知 UID 命中自身 JSON 文件并带出平台声明。
	if got, prof, perAcct := c.loginDeviceTokenWithProfile("cn", "u-fresh"); got != freshV3 || prof.Platform != DevicePlatformWindows || !perAcct {
		t.Fatalf("u-fresh 应命中目录 JSON 与 windows 平台，got (%q, %+v, perAcct=%v)", got, prof, perAcct)
	}
	// 3. 已知 UID 在按号目录中缺文件或文件超期：严格返回空，绝不回落 default.txt 或静态全局配置。
	if got := c.LoginDeviceTokenForRealm("cn", "u-missing"); got != "" {
		t.Fatalf("按号目录缺号 u-missing 不得回落 default.txt/静态配置，got %q", got)
	}
	if got := c.LoginDeviceTokenForRealm("cn", "u-stale"); got != "" {
		t.Fatalf("按号目录超期 u-stale 不得回落 default.txt/静态配置，got %q", got)
	}

	// 4. 启用按号推送时，超期或未推送的已知 UID 不得回落静态全局配置。
	c.SetDeviceTokenFile("")
	if _, err := c.SetPushedDeviceToken("u-pushed-stale", staleV3, 0); err != nil {
		t.Fatal(err)
	}
	if got := c.LoginDeviceTokenForRealm("cn", "u-pushed-stale"); got != "" {
		t.Fatalf("按号推送超期 u-pushed-stale 不得回落静态全局配置，got %q", got)
	}
	if got := c.LoginDeviceTokenForRealm("cn", "u-other"); got != "" {
		t.Fatalf("按号推送模式下未推送号 u-other 不得回落静态全局配置，got %q", got)
	}

	// 5. 登录专用环境变量显式传入超期令牌时，直接硬作废停发、绝不回落全局配置。
	t.Setenv("CODEBUDDY_LOGIN_DEVICE_TOKEN", staleV3)
	c2 := &Client{DeviceToken: freshV3, DeviceTokenMaxAge: 5 * time.Minute}
	if got := c2.LoginDeviceTokenForRealm("cn", ""); got != "" {
		t.Fatalf("显式 CODEBUDDY_LOGIN_DEVICE_TOKEN 超期应停发、不得回落静态配置，got %q", got)
	}
}

// resetDeviceTokenFileCache 替换全局 device token 文件缓存并返回恢复函数。
func resetDeviceTokenFileCache() (restore func()) {
	dtFileCache.mu.Lock()
	orig := dtFileCache.entries
	dtFileCache.entries = make(map[string]*dtFileEntry)
	dtFileCache.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			dtFileCache.mu.Lock()
			dtFileCache.entries = orig
			dtFileCache.mu.Unlock()
		})
	}
}
