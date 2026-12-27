// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// device_token_test.go X-Device-Token 注入、文件/按号目录热读与内存推送单测。
package upstream

import (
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
