// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// device_profile.go 按账号的稳定设备标识（device_id / IOPlatformUUID）确定性派生一致的
// Apple Silicon macOS 硬件与系统版本画像，避免多账号池全部上报同一台 "Apple M2 / 8 核 /
// 16 GB / macOS 15.6 / MacBook Pro"。
//
// 一致性保证：
//   - 全矩阵均为真实在售 Apple Silicon Mac（darwin / arm64）配对真实 macOS 15.x ↔ Darwin 24.x
//     内核版本，与出站 TLS（Electron 37 / Node 22）、X-Client-Platform=macos、x-stainless-os=MacOS、
//     x-stainless-arch=arm64 以及官网网页 Mac Chrome UA 保持同源不自相矛盾；
//   - 登录 /v2/plugin/auth/state（按 tr.DeviceID）、会话上报 /v2/plugin/auth/sessions/report
//     与行为上报 /v2/report（按 AccountDeviceID，优先复用登录落盘的 device_id）共用同一派生种子，
//     同一账号全生命周期的 X-Device-Id、machineId、X-Device-Name、X-Client-Platform-Version 与
//     osVersion / cpuModel / cpuCores / memorySize 严格一致。
package upstream

import (
	"crypto/sha256"
	"encoding/binary"
	"strings"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

// macDeviceProfile 单台虚拟 Apple Silicon Mac 的连贯软硬件画像。
type macDeviceProfile struct {
	DeviceName       string // X-Device-Name 原文（如 MacBook Pro、MacBook Air、Mac mini）
	CPUModel         string // /v2/report cpuModel（Node os.cpus()[0].model）
	CPUCores         int    // /v2/report cpuCores（Node os.cpus().length）
	MemoryGB         int    // /v2/report memorySize（GB，os.totalmem() 四舍五入）
	OSProductVersion string // X-Client-Platform-Version 的版本段（如 15.6 → macos/15.6）
	DarwinRelease    string // /v2/report osVersion（Node os.release()，如 24.6.0）
}

// platformVersion 返回官方 5.14.x device-report 的 X-Client-Platform-Version（如 macos/15.6）。
func (p macDeviceProfile) platformVersion() string {
	plat := clientPlatform(deviceOS)
	if plat == "" || p.OSProductVersion == "" {
		return ""
	}
	return plat + "/" + p.OSProductVersion
}

type macHardwareSpec struct {
	deviceName string
	cpuModel   string
	cpuCores   int
	memoryGB   int
}

type macOSReleasePair struct {
	productVersion string // SystemVersion.plist ProductVersion（macos/<ver>）
	darwinRelease  string // uname -r / os.release()（/v2/report osVersion）
}

// defaultMacDeviceProfile 空种子（无 UID 且无 device_id）时的兜底画像，与历史默认配置一致。
var defaultMacDeviceProfile = macDeviceProfile{
	DeviceName:       loginDeviceName,
	CPUModel:         deviceCPUModel,
	CPUCores:         deviceCPUCores,
	MemoryGB:         deviceMemoryGB,
	OSProductVersion: deviceOSProductVersion,
	DarwinRelease:    deviceOSRelease,
}

// macHardwareSpecs 常见真实 Apple Silicon Mac 出货配置（均支持 macOS 15.x 与 Electron 37 arm64）。
var macHardwareSpecs = []macHardwareSpec{
	{"MacBook Air", "Apple M1", 8, 8},
	{"MacBook Air", "Apple M1", 8, 16},
	{"MacBook Pro", "Apple M1 Pro", 10, 16},
	{"MacBook Pro", "Apple M1 Pro", 10, 32},
	{"MacBook Air", "Apple M2", 8, 16},
	{"MacBook Air", "Apple M2", 8, 24},
	{"MacBook Pro", "Apple M2", 8, 16},
	{"MacBook Pro", "Apple M2 Pro", 10, 16},
	{"MacBook Pro", "Apple M2 Pro", 12, 32},
	{"Mac mini", "Apple M2", 8, 16},
	{"Mac Studio", "Apple M2 Max", 12, 32},
	{"MacBook Air", "Apple M3", 8, 16},
	{"MacBook Air", "Apple M3", 8, 24},
	{"MacBook Pro", "Apple M3", 8, 16},
	{"MacBook Pro", "Apple M3 Pro", 11, 18},
	{"MacBook Pro", "Apple M3 Pro", 12, 36},
	{"MacBook Pro", "Apple M3 Max", 14, 36},
	{"iMac", "Apple M3", 8, 16},
	{"MacBook Air", "Apple M4", 10, 16},
	{"MacBook Air", "Apple M4", 10, 24},
	{"MacBook Pro", "Apple M4", 10, 16},
	{"MacBook Pro", "Apple M4", 10, 24},
	{"MacBook Pro", "Apple M4 Pro", 12, 24},
	{"MacBook Pro", "Apple M4 Pro", 14, 48},
	{"MacBook Pro", "Apple M4 Max", 14, 36},
	{"Mac mini", "Apple M4", 10, 16},
	{"Mac mini", "Apple M4 Pro", 12, 24},
}

// macOSReleases 真实 macOS 15（Sequoia）发行版与对应 Darwin 24 内核版本号。
var macOSReleases = []macOSReleasePair{
	{"15.2", "24.2.0"},
	{"15.3.1", "24.3.0"},
	{"15.3.2", "24.3.0"},
	{"15.4.1", "24.4.0"},
	{"15.5", "24.5.0"},
	{"15.6", "24.6.0"},
	{"15.6.1", "24.6.0"},
}

// deviceProfileForSeed 按稳定设备标识确定性派生一台 Apple Silicon Mac 画像。
// 相同 seed 恒得相同结果；空 seed 返回默认画像 defaultMacDeviceProfile。
func deviceProfileForSeed(seed string) macDeviceProfile {
	seed = strings.ToLower(strings.TrimSpace(seed))
	if seed == "" {
		return defaultMacDeviceProfile
	}
	sum := sha256.Sum256([]byte("wb-mac-profile:v1:" + seed))
	hw := macHardwareSpecs[int(binary.BigEndian.Uint32(sum[0:4])%uint32(len(macHardwareSpecs)))]
	rel := macOSReleases[int(binary.BigEndian.Uint32(sum[4:8])%uint32(len(macOSReleases)))]
	return macDeviceProfile{
		DeviceName:       hw.deviceName,
		CPUModel:         hw.cpuModel,
		CPUCores:         hw.cpuCores,
		MemoryGB:         hw.memoryGB,
		OSProductVersion: rel.productVersion,
		DarwinRelease:    rel.darwinRelease,
	}
}

// accountDeviceProfile 返回账号 a 的确定性 macOS 硬件画像（与登录 / 会话上报共用 AccountDeviceID 种子）。
func accountDeviceProfile(a *auth.Auth) macDeviceProfile {
	return deviceProfileForSeed(AccountDeviceID(a))
}
