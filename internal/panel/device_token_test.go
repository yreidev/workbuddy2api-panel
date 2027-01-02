// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package panel

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

func putJSON(t *testing.T, p *Panel, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	return rec
}

func deleteReq(t *testing.T, p *Panel, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	return rec
}

// TestDeviceTokenEndpoints 验证设备令牌查询、刷新、全局与按号推送、清除、鉴权脱敏与删号联动清理。
func TestDeviceTokenEndpoints(t *testing.T) {
	dir := t.TempDir()
	tokPath := filepath.Join(dir, "device_token.txt")
	if err := os.WriteFile(tokPath, []byte("v3:file-initial-secret-token-123456\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	pl := pool.New("")
	acct := &auth.Auth{UID: "u-acct1", AccessToken: "at", Domain: "www.workbuddy.cn"}
	pl.Add(acct)

	up := &upstream.Client{DeviceTokenFile: tokPath}
	p := New(Config{Pool: pl, Upstream: up})

	// 1. GET /panel/api/device_token 返回脱敏状态（不泄露完整原文）。
	rec := get(p, http.MethodGet, "/panel/api/device_token")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret-token-123456") {
		t.Fatal("device_token 状态接口不得暴露完整令牌原文")
	}
	var st upstream.DeviceTokenStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode != "file" || st.Source != "file" || !st.Ready {
		t.Fatalf("file 状态异常: %+v", st)
	}

	// 2. 更新文件后 POST /panel/api/device_token/refresh 立即穿透缓存刷新。
	if err := os.WriteFile(tokPath, []byte("v3:file-refreshed-secret-999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec = postJSON(t, p, "/panel/api/device_token/refresh", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret-999999") {
		t.Fatal("refresh 接口不得暴露完整令牌原文")
	}
	var refResp struct {
		OK     bool                       `json:"ok"`
		Status upstream.DeviceTokenStatus `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refResp); err != nil {
		t.Fatal(err)
	}
	if !refResp.OK || !refResp.Status.Ready || refResp.Status.TokenPrefix != "v3:file-refr…" {
		t.Fatalf("refresh 返回异常: %+v", refResp)
	}

	// 3. 按号推送 API（PUT /panel/api/accounts/{uid}/device_token）优先于外部文件，且不回显原文。
	rec = putJSON(t, p, "/panel/api/accounts/u-acct1/device_token", `{"token":"v3:pushed-u1-secret-value-abcdef","ttl_seconds":600}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("account push status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret-value-abcdef") {
		t.Fatal("push 接口不得回显完整令牌原文")
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refResp); err != nil {
		t.Fatal(err)
	}
	if !refResp.OK || refResp.Status.Mode != "push_per_account" || refResp.Status.ActiveAccounts != 1 {
		t.Fatalf("按号推送状态异常: %+v", refResp)
	}

	// 4. 大令牌（38 KiB）正常放行，且绝不回显原文。
	largeTok := "v3:large-" + strings.Repeat("z", (38<<10)-9)
	rec = putJSON(t, p, "/panel/api/device_token", `{"token":"`+largeTok+`","ttl_seconds":300}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("38 KiB token push status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), strings.Repeat("z", 32)) {
		t.Fatal("大令牌 push 响应不得回显正文")
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refResp); err != nil {
		t.Fatal(err)
	}
	if !refResp.OK || !refResp.Status.Ready {
		t.Fatalf("38 KiB token push 状态异常: %+v", refResp)
	}

	// 5. 非法输入校验（空 token、含换行、非法 TTL、非法 UID、超 64 KiB 令牌、超 128 KiB 请求体）。
	for _, tc := range []struct {
		name, path, body string
		want             int
	}{
		{"empty_token", "/panel/api/device_token", `{"token":""}`, http.StatusBadRequest},
		{"newline_token", "/panel/api/device_token", `{"token":"v3:abc\ndef"}`, http.StatusBadRequest},
		{"bad_ttl", "/panel/api/device_token", `{"token":"v3:valid-token-1234567","ttl_seconds":999999}`, http.StatusBadRequest},
		{"bad_platform", "/panel/api/device_token", `{"token":"v3:valid-token-1234567","platform":"freebsd"}`, http.StatusBadRequest},
		{"bad_json", "/panel/api/device_token", `{not-json`, http.StatusBadRequest},
		{"bad_uid", "/panel/api/accounts/bad.uid/device_token", `{"token":"v3:valid-token-1234567"}`, http.StatusBadRequest},
		{"oversize_token", "/panel/api/device_token", `{"token":"` + strings.Repeat("a", (64<<10)+1) + `"}`, http.StatusBadRequest},
		{"oversize_body", "/panel/api/device_token", `{"token":"` + strings.Repeat("a", maxDeviceTokenPushBodyBytes+100) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := putJSON(t, p, tc.path, tc.body)
			if r.Code != tc.want {
				t.Fatalf("%s: code=%d want %d body=%s", tc.name, r.Code, tc.want, r.Body.String())
			}
		})
	}

	// 6. 全局推送（含可选 platform 声明）与 DELETE 清理。
	rec = putJSON(t, p, "/panel/api/device_token", `{"token":"v3:global-push-secret-xyz123456","ttl_seconds":300,"platform":"windows"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("global push status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = putJSON(t, p, "/panel/api/accounts/u-acct1/device_token", `{"token":"v3:acct1-win-push-12345678","ttl_seconds":300,"platform":"windows"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("acct push with platform status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refResp); err != nil {
		t.Fatal(err)
	}
	if refResp.Status.Platform != upstream.DevicePlatformWindows || refResp.Status.EffectivePlatform != upstream.DevicePlatformWindows {
		t.Fatalf("推送 platform=windows 后状态应透出 windows: %+v", refResp.Status)
	}
	rec = deleteReq(t, p, "/panel/api/accounts/u-acct1/device_token")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete acct token status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refResp); err != nil {
		t.Fatal(err)
	}
	if refResp.Status.Mode != "file" {
		t.Fatalf("删掉按号推送后应回落 file，got %+v", refResp.Status)
	}

	// 清空全部推送（?all=1）与删除账号联动清理按号推送。
	rec = putJSON(t, p, "/panel/api/accounts/u-acct1/device_token", `{"token":"v3:pushed-u1-again-99999999"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-push status=%d", rec.Code)
	}
	_, _ = p.doAccountAction("remove", "u-acct1")
	rec = get(p, http.MethodGet, "/panel/api/device_token")
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode == "push_per_account" {
		t.Fatalf("删号后应同步清除该号内存推送令牌: %+v", st)
	}

	up.DeviceTokenFile = ""
	rec = deleteReq(t, p, "/panel/api/device_token?all=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete all status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refResp); err != nil {
		t.Fatal(err)
	}
	if refResp.Status.Source != "none" || refResp.Status.Ready {
		t.Fatalf("清空全部后应为 none: %+v", refResp.Status)
	}

	// 7. Upstream 未注入时：GET/POST 优雅降级，PUT/DELETE 回 503。
	pNil := New(Config{})
	if r := get(pNil, http.MethodGet, "/panel/api/device_token"); r.Code != http.StatusOK {
		t.Fatalf("nil upstream GET=%d", r.Code)
	}
	if r := putJSON(t, pNil, "/panel/api/device_token", `{"token":"v3:1234567890"}`); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil upstream PUT=%d want 503", r.Code)
	}
	if r := deleteReq(t, pNil, "/panel/api/device_token"); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil upstream DELETE=%d want 503", r.Code)
	}
}

// TestAccountDeviceTokenStatusEndpoint 验证 GET /panel/api/accounts/{uid}/device_token 返回单号命中状态且绝不回显原文。
func TestAccountDeviceTokenStatusEndpoint(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "u-hit.txt"), []byte("v3:dir-hit-secret-abcdefg\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	pl := pool.New("")
	pl.Add(&auth.Auth{UID: "u-hit", AccessToken: "at", Domain: "www.workbuddy.cn"})
	pl.Add(&auth.Auth{UID: "u-miss", AccessToken: "at", Domain: "www.workbuddy.cn", DeviceToken: "v3:acct-cache-secret-xyz"})

	up := &upstream.Client{DeviceTokenFile: dir}
	p := New(Config{Pool: pl, Upstream: up})

	// 不存在的账号回 404。
	if r := get(p, http.MethodGet, "/panel/api/accounts/not-exist/device_token"); r.Code != http.StatusNotFound {
		t.Fatalf("unknown uid status=%d want 404", r.Code)
	}

	// 按号目录命中的账号：ready=true 且绝不返回原文。
	rHit := get(p, http.MethodGet, "/panel/api/accounts/u-hit/device_token")
	if rHit.Code != http.StatusOK {
		t.Fatalf("hit status=%d body=%s", rHit.Code, rHit.Body.String())
	}
	if strings.Contains(rHit.Body.String(), "secret-abcdefg") {
		t.Fatal("单账号状态接口不得暴露完整令牌原文")
	}
	var st upstream.DeviceTokenStatus
	if err := json.Unmarshal(rHit.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Ready || st.Mode != "dir" || st.TokenPrefix != "v3:dir-hit-s…" {
		t.Fatalf("u-hit 状态异常: %+v", st)
	}

	// 按号目录缺号：严格隔离返回 ready=false（不回退账号文件缓存）。
	rMiss := get(p, http.MethodGet, "/panel/api/accounts/u-miss/device_token")
	if rMiss.Code != http.StatusOK {
		t.Fatalf("miss status=%d body=%s", rMiss.Code, rMiss.Body.String())
	}
	st = upstream.DeviceTokenStatus{}
	if err := json.Unmarshal(rMiss.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Ready || st.Mode != "dir" {
		t.Fatalf("u-miss 在目录模式下应返回未命中: %+v", st)
	}

	// 清掉外部目录后，u-miss 回落账号凭证缓存。
	up.SetDeviceTokenFile("")
	rCache := get(p, http.MethodGet, "/panel/api/accounts/u-miss/device_token")
	if rCache.Code != http.StatusOK {
		t.Fatalf("cache status=%d body=%s", rCache.Code, rCache.Body.String())
	}
	if strings.Contains(rCache.Body.String(), "secret-xyz") {
		t.Fatal("缓存回落状态接口不得暴露完整令牌原文")
	}
	st = upstream.DeviceTokenStatus{}
	if err := json.Unmarshal(rCache.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Ready || st.Mode != "account_file" || st.Source != "account" {
		t.Fatalf("u-miss 清空目录后应回落账号缓存: %+v", st)
	}
}

// TestDeviceTokenPushPlatformHeaderAndEnvelopeMeta 验证推送接口支持可选 X-Device-Platform 请求头
// （JSON platform 优先、非法头值拒 400）以及状态接口透出 v3: 明文签发时刻与离线降级态。
func TestDeviceTokenPushPlatformHeaderAndEnvelopeMeta(t *testing.T) {
	pl := pool.New("")
	pl.Add(&auth.Auth{UID: "u-win", AccessToken: "at", Domain: "www.workbuddy.cn"})
	up := &upstream.Client{}
	p := New(Config{Pool: pl, Upstream: up})

	issuedTS := time.Now().UTC().Add(-8 * time.Minute).Truncate(time.Second)
	raw := make([]byte, 1+8+16)
	raw[0] = 0x00
	binary.BigEndian.PutUint64(raw[1:9], uint64(issuedTS.UnixMilli()))
	staleV3 := "v3:" + base64.StdEncoding.EncodeToString(raw)

	// 1. 通过请求头 X-Device-Platform 声明 windows，并校验 stale + issued_at 透出且不泄露正文。
	req := httptest.NewRequest(http.MethodPut, "/panel/api/accounts/u-win/device_token", strings.NewReader(`{"token":"`+staleV3+`","ttl_seconds":600}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Device-Platform", "win32")
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("header platform push status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), staleV3) {
		t.Fatal("push 响应不得泄露完整 v3 令牌")
	}
	var resp struct {
		OK     bool                       `json:"ok"`
		Status upstream.DeviceTokenStatus `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status.Platform != upstream.DevicePlatformWindows || resp.Status.EffectivePlatform != upstream.DevicePlatformWindows {
		t.Fatalf("X-Device-Platform: win32 应生效为 windows: %+v", resp.Status)
	}
	if !resp.Status.Stale || !resp.Status.IssuedAt.Equal(issuedTS) || resp.Status.Downgraded {
		t.Fatalf("应解析出 8 分钟前签发时刻并标记 stale: %+v", resp.Status)
	}

	// 2. JSON body platform 优先于 X-Device-Platform 请求头。
	dgRaw := make([]byte, 280)
	dgRaw[0] = 0x01
	dgV3 := "v3:" + base64.StdEncoding.EncodeToString(dgRaw)
	req = httptest.NewRequest(http.MethodPut, "/panel/api/accounts/u-win/device_token", strings.NewReader(`{"token":"`+dgV3+`","platform":"macos"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Device-Platform", "windows")
	rec = httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("body override header status=%d body=%s", rec.Code, rec.Body.String())
	}
	resp = struct {
		OK     bool                       `json:"ok"`
		Status upstream.DeviceTokenStatus `json:"status"`
	}{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status.Platform != upstream.DevicePlatformMacOS || !resp.Status.Downgraded {
		t.Fatalf("JSON platform 应优先于请求头且标记 downgraded: %+v", resp.Status)
	}

	// 3. 非法 X-Device-Platform 头值回 400。
	req = httptest.NewRequest(http.MethodPut, "/panel/api/device_token", strings.NewReader(`{"token":"v3:valid-token-123456"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Device-Platform", "solaris")
	rec = httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法 X-Device-Platform 应返回 400，实际 %d body=%s", rec.Code, rec.Body.String())
	}
}

// TestDeviceTokenPushProfileOverrideAndRedaction 验证推送接口支持平铺与嵌套实机画像覆盖字段、
// 脱敏不回显完整 device_id、全局固定 device_id 提示多号隔离风险，以及非法画像字段回 400。
func TestDeviceTokenPushProfileOverrideAndRedaction(t *testing.T) {
	pl := pool.New("")
	pl.Add(&auth.Auth{UID: "u-real", AccessToken: "at", Domain: "www.workbuddy.cn"})
	up := &upstream.Client{}
	p := New(Config{Pool: pl, Upstream: up})

	fullDevID := "11223344-5566-4777-8888-99aabbccddee"
	// 1. 按号平铺 JSON 推送实机画像：响应脱敏，不回显完整 device_id 与 token 原文。
	rec := putJSON(t, p, "/panel/api/accounts/u-real/device_token", `{
		"token":"v3:real-secret-token-xyz987654",
		"ttl_seconds":600,
		"platform":"windows",
		"device_id":"`+strings.ToUpper(fullDevID)+`",
		"device_name":"MY-REAL-PC",
		"platform_version":"windows/11",
		"arch":"x86_64",
		"os_version":"10.0.26100",
		"cpu_model":"13th Gen Intel(R) Core(TM) i7-13700K",
		"cpu_cores":24,
		"memory_gb":32
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("real profile push status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(strings.ToLower(rec.Body.String()), fullDevID) || strings.Contains(rec.Body.String(), "xyz987654") {
		t.Fatalf("push 响应不得泄露完整 device_id 或 token 原文: %s", rec.Body.String())
	}
	var resp struct {
		OK     bool                       `json:"ok"`
		Status upstream.DeviceTokenStatus `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || !resp.Status.DeviceProfileOverridden || resp.Status.DeviceIDPrefix != "11223344…" ||
		resp.Status.DeviceName != "MY-REAL-PC" || resp.Status.PlatformVersion != "windows/11" || resp.Status.Arch != "x64" {
		t.Fatalf("按号实机画像状态异常: %+v", resp.Status)
	}

	// 2. 兼容嵌套 device 对象 + 顶层字段优先覆盖。
	rec = putJSON(t, p, "/panel/api/accounts/u-real/device_token", `{
		"token":"v3:nested-secret-token-abcdef",
		"device_name":"TOP-NAME",
		"device":{
			"platform":"macos",
			"device_name":"NESTED-NAME",
			"platform_version":"15.6",
			"arch":"arm64"
		}
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("nested push status=%d body=%s", rec.Code, rec.Body.String())
	}
	resp = struct {
		OK     bool                       `json:"ok"`
		Status upstream.DeviceTokenStatus `json:"status"`
	}{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status.Platform != upstream.DevicePlatformMacOS || resp.Status.DeviceName != "TOP-NAME" || resp.Status.PlatformVersion != "macos/15.6" {
		t.Fatalf("嵌套合并结果异常: %+v", resp.Status)
	}

	// 3. 全局推送携带固定 device_id：放行并在状态 hint 中提示多号设备隔离风险。
	_ = deleteReq(t, p, "/panel/api/device_token?all=1")
	rec = putJSON(t, p, "/panel/api/device_token", `{
		"token":"v3:global-real-token-123456",
		"platform":"windows",
		"device_id":"`+fullDevID+`"
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("global real push status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(strings.ToLower(rec.Body.String()), fullDevID) {
		t.Fatalf("全局状态不得暴露完整 device_id: %s", rec.Body.String())
	}
	resp = struct {
		OK     bool                       `json:"ok"`
		Status upstream.DeviceTokenStatus `json:"status"`
	}{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Status.DeviceProfileOverridden || !strings.Contains(resp.Status.Hint, "设备隔离") {
		t.Fatalf("全局推送带 device_id 应提示设备隔离风险: %+v", resp.Status)
	}

	// 4. 非法画像字段一律返回 400。
	for _, badBody := range []string{
		`{"token":"v3:valid-token-123456","device_id":"bad"}`,
		`{"token":"v3:valid-token-123456","platform":"macos","platform_version":"windows/11"}`,
		`{"token":"v3:valid-token-123456","device_name":"bad\r\nX-Inject: 1"}`,
		`{"token":"v3:valid-token-123456","cpu_cores":999}`,
	} {
		if r := putJSON(t, p, "/panel/api/device_token", badBody); r.Code != http.StatusBadRequest {
			t.Errorf("非法画像 %s 应返回 400，实际 %d body=%s", badBody, r.Code, r.Body.String())
		}
	}
}
