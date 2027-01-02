// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"context"
	"encoding/base64"
	"encoding/binary"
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

// TestDeviceTokenProfileValidationAndMerge 验证实机画像覆盖字段的校验、规整、冲突拦截与平铺/嵌套合并规则。
func TestDeviceTokenProfileValidationAndMerge(t *testing.T) {
	// 1. 正常规整：大写 UUID 自动转小写、platform_version 自动反推 platform、arch 别名归一。
	p, err := NormalizeDeviceTokenProfile(DeviceTokenProfile{
		DeviceID:        "A1B2C3D4-E5F6-4789-ABCD-EF0123456789",
		ChannelDeviceID: "11223344-5566-4777-8888-99AABBCCDDEE",
		MachineID:       "A1B2C3D4-E5F6-4789-ABCD-EF0123456789",
		DeviceName:      "张三的 MacBook Pro",
		PlatformVersion: "Windows/11",
		Arch:            "x86_64",
		OSVersion:       "10.0.26100",
		CPUModel:        "13th Gen Intel(R) Core(TM) i7-13700K",
		CPUCores:        24,
		MemoryGB:        32,
	})
	if err != nil {
		t.Fatalf("合法画像应通过校验: %v", err)
	}
	if p.Platform != DevicePlatformWindows || p.PlatformVersion != "11" || p.Arch != "x64" {
		t.Fatalf("规整结果异常: %+v", p)
	}
	if p.DeviceID != "a1b2c3d4-e5f6-4789-abcd-ef0123456789" || p.ChannelDeviceID != "11223344-5566-4777-8888-99aabbccddee" {
		t.Fatalf("device_id / channel_device_id 应转小写: %+v", p)
	}
	if !p.HasOverride() || !p.HasStableDeviceID() {
		t.Fatalf("应识别存在实机覆盖与稳定设备 ID: %+v", p)
	}

	// 2. 合并规则：顶层非零字段优先于嵌套 device 字段。
	merged := MergeDeviceTokenProfile(
		DeviceTokenProfile{Platform: "windows", DeviceName: "NESTED-PC", CPUCores: 8, MemoryGB: 16},
		DeviceTokenProfile{DeviceName: "TOP-PC", CPUCores: 16},
	)
	if merged.Platform != "windows" || merged.DeviceName != "TOP-PC" || merged.CPUCores != 16 || merged.MemoryGB != 16 {
		t.Fatalf("合并结果异常: %+v", merged)
	}

	// 3. 异常输入全部拦截（平台冲突、控制字符注入、非法 ID/架构/硬件范围）。
	badCases := []struct {
		name string
		in   DeviceTokenProfile
	}{
		{"平台冲突", DeviceTokenProfile{Platform: "macos", PlatformVersion: "windows/11"}},
		{"非法平台前缀", DeviceTokenProfile{PlatformVersion: "linux/6.8"}},
		{"platform_version空版本", DeviceTokenProfile{PlatformVersion: "windows/"}},
		{"device_id太短", DeviceTokenProfile{DeviceID: "short"}},
		{"device_id非法字符", DeviceTokenProfile{DeviceID: "bad_id_with_underscore"}},
		{"channel_device_id非法", DeviceTokenProfile{ChannelDeviceID: "bad/id/1234"}},
		{"machine_id非法", DeviceTokenProfile{MachineID: "bad id 12345"}},
		{"device_name头注入", DeviceTokenProfile{DeviceName: "PC\r\nX-Evil: 1"}},
		{"device_name超长", DeviceTokenProfile{DeviceName: strings.Repeat("a", 65)}},
		{"arch非法", DeviceTokenProfile{Arch: "mips64"}},
		{"os_version含空格", DeviceTokenProfile{OSVersion: "10.0 26100"}},
		{"cpu_model控制字符", DeviceTokenProfile{CPUModel: "Intel\nInject"}},
		{"cpu_cores越界", DeviceTokenProfile{CPUCores: 512}},
		{"cpu_cores负数", DeviceTokenProfile{CPUCores: -1}},
		{"memory_gb越界", DeviceTokenProfile{MemoryGB: 4096}},
	}
	for _, tc := range badCases {
		if _, err := NormalizeDeviceTokenProfile(tc.in); err == nil {
			t.Errorf("用例 %s 应被拒绝", tc.name)
		}
	}
}

// TestDeviceTokenRealMachineProfileOverrideEndToEnd 验证外部供票附带实机设备画像时，
// 登录、会话上报、对话 SDK 头、桌面遥测全链路一致生效，且令牌清除/超期后平滑回退不残留。
func TestDeviceTokenRealMachineProfileOverrideEndToEnd(t *testing.T) {
	save := resetDeviceTokenFileCache()
	defer save()

	origDevID := "99999999-8888-4777-8666-555555555555"
	realDevID := "11111111-2222-4333-8444-555555555555"
	realChanID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	acct := &auth.Auth{UID: "u-real-win", AccessToken: "at", Domain: "www.workbuddy.cn", DeviceID: origDevID}

	f := newUpFake(t)
	f.on(http.MethodPost, loginTestStatePathCN, 200, loginTestStateBody)
	c := loginTestClient(f)
	c.ChatBaseCN = "https://www.workbuddy.cn"
	c.DevicePlatform = DevicePlatformMacOS

	// 1. 按号推送完整实机画像（Windows ARM64，含空格设备名）。
	st, err := c.SetPushedDeviceTokenWithProfile("u-real-win", "v3:real-machine-token-abcdef123456", DeviceTokenProfile{
		DeviceID:        strings.ToUpper(realDevID),
		ChannelDeviceID: realChanID,
		DeviceName:      "Work PC 01",
		PlatformVersion: "windows/11",
		Arch:            "aarch64",
		OSVersion:       "10.0.26100",
		CPUModel:        "Snapdragon(R) X Elite",
		CPUCores:        12,
		MemoryGB:        32,
	}, 5*time.Minute)
	if err != nil {
		t.Fatalf("SetPushedDeviceTokenWithProfile: %v", err)
	}
	if !st.DeviceProfileOverridden || st.DeviceIDPrefix != "11111111…" || st.DeviceName != "Work PC 01" ||
		st.PlatformVersion != "windows/11" || st.Arch != "arm64" || st.EffectivePlatform != DevicePlatformWindows {
		t.Fatalf("脱敏状态摘要异常: %+v", st)
	}

	// 1a. 对话头：X-Client-Platform / X-Stainless-OS / X-Stainless-Arch / X-Device-Token 同源生效。
	chatReq, _ := http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/chat/completions", nil)
	c.ChatHeaders(chatReq, acct, "", ChatMeta{})
	loginWantHeader(t, chatReq.Header, "X-Device-Token", "v3:real-machine-token-abcdef123456")
	loginWantHeader(t, chatReq.Header, "X-Client-Platform", "windows")
	loginWantHeader(t, chatReq.Header, "X-Stainless-OS", "Windows")
	loginWantHeader(t, chatReq.Header, "X-Stainless-Arch", "arm64")

	// 1b. sessions/report：X-Device-Id / X-Channel-Device-Id / X-Device-Name / X-Client-Platform-Version。
	sessReq, _ := http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/plugin/auth/sessions/report", nil)
	c.sessionPresenceHeaders(sessReq, acct, true)
	loginWantHeader(t, sessReq.Header, "X-Device-Id", realDevID)
	loginWantHeader(t, sessReq.Header, "X-Channel-Device-Id", realChanID)
	loginWantHeader(t, sessReq.Header, "X-Device-Name", "Work%20PC%2001")
	loginWantHeader(t, sessReq.Header, "X-Client-Platform-Version", "windows/11")
	loginWantHeader(t, sessReq.Header, "X-Client-Platform", "windows")

	// 1c. /v2/report：machineId 自动按 Windows 小写派生，硬件字段全部覆盖。
	fp := c.desktopFingerprint(acct)
	if fp["machineId"] != realDevID || fp["os"] != "win32" || fp["arch"] != "arm64" ||
		fp["osVersion"] != "10.0.26100" || fp["cpuModel"] != "Snapdragon(R) X Elite" ||
		fp["cpuCores"] != 12 || fp["memorySize"] != 32 {
		t.Fatalf("/v2/report 实机画像字段异常: %+v", fp)
	}

	// 1d. 原账号重登 auth/state：同样命中按号实机画像，且 trace 记录按号 device_id（非全局覆盖）。
	loginSt, err := c.LoginAuthStateForAccount("cn", "", origDevID, "u-real-win")
	if err != nil {
		t.Fatalf("LoginAuthStateForAccount: %v", err)
	}
	gotStateHdr := f.seen()[0].header
	loginWantHeader(t, gotStateHdr, "X-Device-Id", realDevID)
	loginWantHeader(t, gotStateHdr, "X-Channel-Device-Id", realChanID)
	loginWantHeader(t, gotStateHdr, "X-Device-Name", "Work%20PC%2001")
	loginWantHeader(t, gotStateHdr, "X-Client-Platform-Version", "windows/11")
	if got := LoginDeviceIDForSave(loginSt.Trace, true, origDevID); got != realDevID {
		t.Fatalf("按号供票重登落盘应更新为 %q，got %q", realDevID, got)
	}

	// 2. 清除按号推送后，所有出站字段立即平滑回退至账号原持久化 device_id 与默认 macOS 画像。
	c.ClearPushedDeviceToken("u-real-win")
	sessReq2, _ := http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/plugin/auth/sessions/report", nil)
	c.sessionPresenceHeaders(sessReq2, acct, true)
	loginWantHeader(t, sessReq2.Header, "X-Device-Id", origDevID)
	loginWantHeader(t, sessReq2.Header, "X-Client-Platform", "macos")
	fp2 := c.desktopFingerprint(acct)
	if fp2["machineId"] != strings.ToUpper(origDevID) || fp2["os"] != "darwin" || fp2["arch"] != "arm64" {
		t.Fatalf("清除推送后应回退原 macOS 画像: %+v", fp2)
	}

	// 3. 部分覆盖 + JSON 嵌套 device 文件：仅填 platform_version 与 device_name，其余硬件自动按 Windows 派生（不混 macOS），
	// 且国际版账号不继承国内单文件实机覆盖。
	dir := t.TempDir()
	fpJSON := filepath.Join(dir, "real.json")
	payload := `{"token":"v3:file-nested-token-123456","device":{"platform_version":"windows/11","device_name":"LAB-HOST","device_id":"22222222-3333-4444-8555-666666666666"}}`
	if err := os.WriteFile(fpJSON, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	c.SetDeviceTokenFile(fpJSON)
	fpPartial := c.desktopFingerprint(acct)
	if fpPartial["os"] != "win32" || fpPartial["arch"] != "x64" || fpPartial["machineId"] != "22222222-3333-4444-8555-666666666666" {
		t.Fatalf("部分覆盖应自动保持 Windows 硬件一致: %+v", fpPartial)
	}
	if cpu, _ := fpPartial["cpuModel"].(string); strings.Contains(cpu, "Apple") {
		t.Fatalf("Windows 部分覆盖不得混入 Apple CPU: %q", cpu)
	}
	// 全局单文件带固定 device_id 时状态应给出多号设备隔离提示。
	if gst := c.DeviceTokenStatus(); !gst.DeviceProfileOverridden || !strings.Contains(gst.Hint, "设备隔离") {
		t.Fatalf("全局单文件携带 device_id 应提示多号隔离风险: %+v", gst)
	}
	// 国际版账号不继承国内单文件覆盖。
	gAcct := loginRealmAuth("global")
	gAcct.UID = "g-iso-1"
	if gfp := c.desktopFingerprint(gAcct); gfp["os"] != "darwin" || gfp["machineId"] == "22222222-3333-4444-8555-666666666666" {
		t.Fatalf("国际版不应继承国内单文件实机覆盖: %+v", gfp)
	}

	// 4. 命中 device_token_max_age 硬作废时，实机画像覆盖立即失效并回退原持久化 device_id 与默认画像。
	c.SetDeviceTokenFile("")
	c.SetDeviceTokenMaxAge(5 * time.Minute)
	expiredRaw := make([]byte, 1+8+16)
	expiredRaw[0] = 0x00
	binary.BigEndian.PutUint64(expiredRaw[1:9], uint64(time.Now().UTC().Add(-10*time.Minute).UnixMilli()))
	expiredTok := "v3:" + base64.StdEncoding.EncodeToString(expiredRaw)
	if _, err := c.SetPushedDeviceTokenWithProfile("u-real-win", expiredTok, DeviceTokenProfile{
		Platform:        "windows",
		DeviceID:        realDevID,
		DeviceName:      "EXPIRED-WIN-PC",
		PlatformVersion: "windows/11",
	}, 0); err != nil {
		t.Fatal(err)
	}
	sessReqExpired, _ := http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/plugin/auth/sessions/report", nil)
	c.sessionPresenceHeaders(sessReqExpired, acct, true)
	if got := sessReqExpired.Header.Get("X-Device-Token"); got != "" {
		t.Fatalf("超期令牌不应注入 X-Device-Token，got %q", got)
	}
	loginWantHeader(t, sessReqExpired.Header, "X-Device-Id", origDevID)
	loginWantHeader(t, sessReqExpired.Header, "X-Client-Platform", "macos")
	if fpExp := c.desktopFingerprint(acct); fpExp["machineId"] != strings.ToUpper(origDevID) || fpExp["os"] != "darwin" {
		t.Fatalf("超期停发后 /v2/report 应回退原 macOS 画像: %+v", fpExp)
	}
}
