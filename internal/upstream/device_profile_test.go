// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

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
