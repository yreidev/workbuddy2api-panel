// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

func TestMacDeviceProfileCatalogInvariants(t *testing.T) {
	darwinRe := regexp.MustCompile(`^24\.\d+\.0$`)
	macVerRe := regexp.MustCompile(`^15\.\d+(?:\.\d+)?$`)
	for i, hw := range macHardwareSpecs {
		if hw.deviceName == "" || encodeDeviceNameHeader(hw.deviceName) == "" {
			t.Fatalf("macHardwareSpecs[%d] 设备名为空", i)
		}
		if len([]rune(hw.deviceName)) > maxLoginDeviceNameLn {
			t.Fatalf("macHardwareSpecs[%d] 设备名超长: %q", i, hw.deviceName)
		}
		if !strings.HasPrefix(hw.cpuModel, "Apple M") {
			t.Fatalf("macHardwareSpecs[%d] 非 Apple Silicon CPU: %q", i, hw.cpuModel)
		}
		if hw.cpuCores < 8 || hw.memoryGB < 8 {
			t.Fatalf("macHardwareSpecs[%d] 核心或内存异常: %+v", i, hw)
		}
	}
	for i, rel := range macOSReleases {
		if !macVerRe.MatchString(rel.productVersion) || !darwinRe.MatchString(rel.darwinRelease) {
			t.Fatalf("macOSReleases[%d] 版本格式异常: %+v", i, rel)
		}
		// macOS 15.x 的 minor 与 Darwin 24.x 的 minor 一一对应。
		macMinor := strings.Split(rel.productVersion, ".")[1]
		darwinMinor := strings.Split(rel.darwinRelease, ".")[1]
		if macMinor != darwinMinor {
			t.Fatalf("macOSReleases[%d] macOS %s 与 Darwin %s 次版本不匹配", i, rel.productVersion, rel.darwinRelease)
		}
	}
	if got := deviceProfileForSeed(""); got != defaultMacDeviceProfile {
		t.Fatalf("空种子应回落默认画像: got %+v want %+v", got, defaultMacDeviceProfile)
	}
	if got := accountDeviceProfile(nil); got != defaultMacDeviceProfile {
		t.Fatalf("nil 账号应回落默认画像: got %+v want %+v", got, defaultMacDeviceProfile)
	}
}

func TestMacDeviceProfileDeterminismAndDiversity(t *testing.T) {
	names := map[string]bool{}
	cpus := map[string]bool{}
	cores := map[int]bool{}
	mems := map[int]bool{}
	osVers := map[string]bool{}

	for i := 0; i < 60; i++ {
		a := &auth.Auth{UID: fmt.Sprintf("acct-diverse-%03d", i)}
		p1 := accountDeviceProfile(a)
		p2 := accountDeviceProfile(&auth.Auth{UID: a.UID})
		if p1 != p2 {
			t.Fatalf("同账号多次派生画像不一致: %+v vs %+v", p1, p2)
		}
		names[p1.DeviceName] = true
		cpus[p1.CPUModel] = true
		cores[p1.CPUCores] = true
		mems[p1.MemoryGB] = true
		osVers[p1.OSProductVersion+"|"+p1.DarwinRelease] = true
	}
	if len(names) < 3 || len(cpus) < 5 || len(cores) < 3 || len(mems) < 3 || len(osVers) < 4 {
		t.Fatalf("多账号画像分散度不足: names=%d cpus=%d cores=%d mems=%d os=%d",
			len(names), len(cpus), len(cores), len(mems), len(osVers))
	}
}

// TestMacDeviceProfileLifecycleCoherence 验证一个账号从初次登录(/auth/state) → 落盘 device_id →
// 会话上报(/sessions/report) → 桌面上报(/v2/report) → 原账号重新登录(/auth/state) 全链路的设备标识、
// 名称、macOS/Darwin 版本与硬件配置完全同源一致。
func TestMacDeviceProfileLifecycleCoherence(t *testing.T) {
	f := newUpFake(t)
	f.on(http.MethodPost, loginTestStatePathCN, 200, loginTestStateBody)
	f.on(http.MethodPost, sessionReportPath, 200, `{"code":0}`)
	c := loginTestClient(f)
	c.ChatBaseCN = "https://www.workbuddy.cn"

	st, err := c.LoginAuthState("cn", "")
	if err != nil {
		t.Fatalf("LoginAuthState: %v", err)
	}
	devID := LoginDeviceID(st.Trace)
	wantProf := deviceProfileForSeed(devID)

	loginReq := f.seen()[0]
	loginWantHeader(t, loginReq.header, "X-Device-Id", devID)
	loginWantHeader(t, loginReq.header, "X-Channel-Device-Id", devID)
	loginWantHeader(t, loginReq.header, "X-Device-Name", encodeDeviceNameHeader(wantProf.DeviceName))
	loginWantHeader(t, loginReq.header, "X-Client-Platform-Version", wantProf.platformVersion())

	// 登录后将 devID 持久化到 auth.Auth.DeviceID，再调用 ReportSession、desktopFingerprint 与重新登录。
	a := &auth.Auth{
		UID:         "uid-coherence-1",
		AccessToken: "at-coherence",
		Domain:      "www.workbuddy.cn",
		DeviceID:    devID,
	}
	if err := c.ReportSession(context.Background(), a); err != nil {
		t.Fatalf("ReportSession: %v", err)
	}
	reportReq := f.seen()[1]
	loginWantHeader(t, reportReq.header, "X-Device-Id", devID)
	loginWantHeader(t, reportReq.header, "X-Channel-Device-Id", devID)
	loginWantHeader(t, reportReq.header, "X-Device-Name", encodeDeviceNameHeader(wantProf.DeviceName))
	loginWantHeader(t, reportReq.header, "X-Client-Platform-Version", wantProf.platformVersion())

	fp := c.desktopFingerprint(a)
	if fp["machineId"] != strings.ToUpper(devID) {
		t.Fatalf("machineId = %v, want %s (uppercase IOPlatformUUID)", fp["machineId"], strings.ToUpper(devID))
	}
	if fp["os"] != "darwin" || fp["arch"] != "arm64" || fp["osVersion"] != wantProf.DarwinRelease {
		t.Fatalf("OS/Darwin 不一致: os=%v arch=%v osVersion=%v want Darwin=%s", fp["os"], fp["arch"], fp["osVersion"], wantProf.DarwinRelease)
	}
	if fp["cpuModel"] != wantProf.CPUModel || fp["cpuCores"] != wantProf.CPUCores || fp["memorySize"] != wantProf.MemoryGB {
		t.Fatalf("硬件画像不一致: cpu=%v cores=%v mem=%v want %+v", fp["cpuModel"], fp["cpuCores"], fp["memorySize"], wantProf)
	}

	// 原账号重新登录沿用 AccountDeviceID(a)，所有设备头保持原样。
	stRelogin, err := c.LoginAuthStateWithDevice("cn", "", AccountDeviceID(a))
	if err != nil {
		t.Fatalf("LoginAuthStateWithDevice: %v", err)
	}
	if LoginDeviceID(stRelogin.Trace) != devID {
		t.Fatalf("重登未沿用设备 ID: got %q want %q", LoginDeviceID(stRelogin.Trace), devID)
	}
	reloginReq := f.seen()[2]
	loginWantHeader(t, reloginReq.header, "X-Device-Name", encodeDeviceNameHeader(wantProf.DeviceName))
	loginWantHeader(t, reloginReq.header, "X-Client-Platform-Version", wantProf.platformVersion())
}

// TestWindowsDeviceProfileAndTokenPlatformAutoMatch 验证 Windows x64 设备画像全链路一致性，
// 以及当外部按号推送或 JSON 文件显式声明 platform 时，按号自动切换对应 OS 画像且绝不污染国际版账号。
func TestWindowsDeviceProfileAndTokenPlatformAutoMatch(t *testing.T) {
	save := resetDeviceTokenFileCache()
	defer save()

	// 1. 平台规整校验。
	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{"", "", true},
		{"macos", DevicePlatformMacOS, true},
		{"Darwin", DevicePlatformMacOS, true},
		{"windows", DevicePlatformWindows, true},
		{"WIN32", DevicePlatformWindows, true},
		{"linux", "", false},
	} {
		got, ok := NormalizeDevicePlatform(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("NormalizeDevicePlatform(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}

	// 2. Windows 硬件/版本清单不变量。
	winHostRe := regexp.MustCompile(`^(DESKTOP|LAPTOP)-[0-9A-Z]{7}$`)
	winRelRe := regexp.MustCompile(`^10\.0\.\d{5}$`)
	for i := 0; i < 30; i++ {
		p := deviceProfileForSeedPlatform(fmt.Sprintf("win-seed-%02d", i), DevicePlatformWindows)
		if p.Platform != DevicePlatformWindows || p.nodeOS() != "win32" || p.nodeArch() != "x64" {
			t.Fatalf("Windows 画像基础字段异常: %+v", p)
		}
		if !winHostRe.MatchString(p.DeviceName) {
			t.Fatalf("Windows 设备名格式异常: %q", p.DeviceName)
		}
		if !winRelRe.MatchString(p.DarwinRelease) {
			t.Fatalf("Windows osVersion 格式异常: %q", p.DarwinRelease)
		}
		if pv := p.platformVersion(); pv != "windows/11" && pv != "windows/10" {
			t.Fatalf("Windows X-Client-Platform-Version 异常: %q", pv)
		}
	}

	// 3. 全局切到 Windows 画像：登录 / 会话上报 / 对话 / 桌面上报 / 官网网页全部同源为 Windows x64。
	f := newUpFake(t)
	f.on(http.MethodPost, loginTestStatePathCN, 200, loginTestStateBody)
	f.on(http.MethodPost, sessionReportPath, 200, `{"code":0}`)
	c := loginTestClient(f)
	c.ChatBaseCN = "https://www.workbuddy.cn"
	c.SetDevicePlatform(DevicePlatformWindows)

	st, err := c.LoginAuthState("cn", "")
	if err != nil {
		t.Fatalf("LoginAuthState(windows): %v", err)
	}
	devID := LoginDeviceID(st.Trace)
	wantWin := deviceProfileForSeedPlatform(devID, DevicePlatformWindows)
	loginReq := f.seen()[0]
	loginWantHeader(t, loginReq.header, "X-Client-Platform", "windows")
	loginWantHeader(t, loginReq.header, "X-Device-Name", encodeDeviceNameHeader(wantWin.DeviceName))
	loginWantHeader(t, loginReq.header, "X-Client-Platform-Version", wantWin.platformVersion())

	aWin := &auth.Auth{UID: "uid-win-1", AccessToken: "at-w", Domain: "www.workbuddy.cn", DeviceID: devID}
	if err := c.ReportSession(context.Background(), aWin); err != nil {
		t.Fatalf("ReportSession(windows): %v", err)
	}
	repReq := f.seen()[1]
	loginWantHeader(t, repReq.header, "X-Client-Platform", "windows")
	loginWantHeader(t, repReq.header, "X-Device-Name", encodeDeviceNameHeader(wantWin.DeviceName))
	loginWantHeader(t, repReq.header, "X-Client-Platform-Version", wantWin.platformVersion())

	chatReq, _ := http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/chat/completions", nil)
	c.ChatHeaders(chatReq, aWin, "", ChatMeta{})
	loginWantHeader(t, chatReq.Header, "X-Client-Platform", "windows")
	loginWantHeader(t, chatReq.Header, "X-Stainless-OS", "Windows")
	loginWantHeader(t, chatReq.Header, "X-Stainless-Arch", "x64")

	fp := c.desktopFingerprint(aWin)
	if fp["os"] != "win32" || fp["arch"] != "x64" || fp["releaseDate"] != desktopReleaseDateCNWin || fp["machineId"] != strings.ToLower(devID) {
		t.Fatalf("Windows desktopFingerprint 异常: %+v", fp)
	}
	webReq, _ := http.NewRequest(http.MethodGet, "https://www.workbuddy.cn/v2/activity/growth/tasks", nil)
	c.webHeaders(webReq, aWin, webPageGrowthCenter)
	loginWantHeader(t, webReq.Header, "User-Agent", browserUAWindows)
	loginWantHeader(t, webReq.Header, "Sec-CH-UA-Platform", `"Windows"`)

	// 4. 全局保持 macos，按号推送与 JSON 文件声明 platform="windows" 时自动按号切换，未声明号保持 macos。
	cAuto := &Client{ChatBaseCN: "https://www.workbuddy.cn", DevicePlatform: DevicePlatformMacOS}
	if _, err := cAuto.SetPushedDeviceTokenWithPlatform("acct-win-push", "v3:win-push-token-123456", "windows", 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	acctWinPush := &auth.Auth{UID: "acct-win-push", AccessToken: "at1", Domain: "www.workbuddy.cn"}
	acctMacPlain := &auth.Auth{UID: "acct-mac-plain", AccessToken: "at2", Domain: "www.workbuddy.cn"}

	r1, _ := http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/chat/completions", nil)
	cAuto.ChatHeaders(r1, acctWinPush, "", ChatMeta{})
	loginWantHeader(t, r1.Header, "X-Client-Platform", "windows")
	loginWantHeader(t, r1.Header, "X-Stainless-OS", "Windows")
	loginWantHeader(t, r1.Header, "X-Stainless-Arch", "x64")

	r2, _ := http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/chat/completions", nil)
	cAuto.ChatHeaders(r2, acctMacPlain, "", ChatMeta{})
	loginWantHeader(t, r2.Header, "X-Client-Platform", "macos")
	loginWantHeader(t, r2.Header, "X-Stainless-OS", "MacOS")
	loginWantHeader(t, r2.Header, "X-Stainless-Arch", "arm64")

	if stWin := cAuto.AccountDeviceTokenStatus(acctWinPush); stWin.Platform != DevicePlatformWindows || stWin.EffectivePlatform != DevicePlatformWindows {
		t.Fatalf("按号推送状态平台异常: %+v", stWin)
	}

	// 5. JSON 文件格式（单文件与按号目录）自动切换平台，且国际版不从国内单文件继承 platform。
	dir := t.TempDir()
	singleJSON := filepath.Join(dir, "token.json")
	if err := os.WriteFile(singleJSON, []byte(`{"token":"v3:from-json-single","platform":"windows"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cFile := &Client{DeviceTokenFile: singleJSON, DevicePlatform: DevicePlatformMacOS}
	gAcct := loginRealmAuth("global")
	gAcct.UID = "g-keep-mac"
	if got := cFile.effectiveDevicePlatform(acctMacPlain); got != DevicePlatformWindows {
		t.Fatalf("CN 应自动跟随 JSON 单文件 platform=windows，got %q", got)
	}
	if got := cFile.effectiveDevicePlatform(gAcct); got != DevicePlatformMacOS {
		t.Fatalf("国际版不应从国内单文件继承 platform=windows，got %q", got)
	}

	perDir := filepath.Join(dir, "per-dir")
	if err := os.MkdirAll(perDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(perDir, "acct-dir-json.json"), []byte(`{"token":"v3:dir-json-tok","platform":"windows"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cFile.SetDeviceTokenFile(perDir)
	acctDir := &auth.Auth{UID: "acct-dir-json", Domain: "www.workbuddy.cn"}
	if tok := cFile.resolveDeviceToken(acctDir); tok != "v3:dir-json-tok" {
		t.Fatalf("目录 .json 令牌解析失败: %q", tok)
	}
	if got := cFile.effectiveDevicePlatform(acctDir); got != DevicePlatformWindows {
		t.Fatalf("目录 .json 应自动切换为 windows，got %q", got)
	}
}
