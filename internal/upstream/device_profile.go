// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// device_profile.go 按账号稳定设备标识（AccountDeviceID / tr.DeviceID）确定性派生真实连贯的
// 客户端软硬件画像，支持 macOS（Apple Silicon，默认）与 Windows x64 两套官方实核画像：
//   - 同一账号每次启动、重登、会话上报与行为上报均派生完全相同的机型、CPU、核心数、内存与系统版本；
//   - 不同账号均匀分散到真实在售硬件配置，避免账号池所有账号呈完全一致的硬件镜像；
//   - macOS 画像（darwin / arm64）：与 X-Client-Platform=macos、x-stainless-os=MacOS、
//     x-stainless-arch=arm64 以及 Mac Chrome UA 保持同源；
//   - Windows 画像（win32 / x64，实核官方 Windows 5.13.2.46730741 安装包）：与
//     X-Client-Platform=windows、x-stainless-os=Windows、x-stainless-arch=x64、
//     X-Client-Platform-Version=windows/11|10、DESKTOP-/LAPTOP- 主机名与 Windows Chrome UA 同源，
//     供使用 Windows / Linux Wine 外部 X-Device-Token 供票的场景消除 OS 画像矛盾；
//   - 若外部按号/全局供票显式声明了 platform（"windows" 或 "macos"），该账号自动跟随令牌平台。
package upstream

import (
	"crypto/sha256"
	"encoding/binary"
	"strings"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

const (
	// DevicePlatformMacOS 默认设备画像：macOS Apple Silicon（darwin / arm64）。
	DevicePlatformMacOS = "macos"
	// DevicePlatformWindows Windows x64 设备画像（win32 / x64），适配 Windows / Linux Wine 外部供票。
	DevicePlatformWindows = "windows"
)

// NormalizeDevicePlatform 校验并规整设备平台取值：
// 空串返回 ("", true) 表示沿用默认/未声明；支持 macos/mac/darwin 与 windows/win/win32；其余非法返回 false。
func NormalizeDevicePlatform(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "macos", "mac", "darwin":
		return DevicePlatformMacOS, true
	case "windows", "win", "win32":
		return DevicePlatformWindows, true
	default:
		return "", false
	}
}

// macDeviceProfile 单台虚拟桌面设备的连贯软硬件画像（兼容历史类型名，同时覆盖 macOS 与 Windows x64）。
type macDeviceProfile struct {
	Platform         string // "macos" 或 "windows"（X-Client-Platform）
	NodeOS           string // "darwin" 或 "win32"（/v2/report os、X-Stainless-OS 映射源）
	NodeArch         string // "arm64" 或 "x64"（/v2/report arch、X-Stainless-Arch 映射源）
	DeviceName       string // X-Device-Name 原文（macOS: MacBook Pro 等；Windows: DESKTOP-XXXXXXX 等）
	CPUModel         string // /v2/report cpuModel（Node os.cpus()[0].model）
	CPUCores         int    // /v2/report cpuCores（Node os.cpus().length，逻辑线程数）
	MemoryGB         int    // /v2/report memorySize（GB，os.totalmem() 四舍五入）
	OSProductVersion string // X-Client-Platform-Version 版本段（macOS: 15.6；Windows: 11 / 10）
	DarwinRelease    string // /v2/report osVersion（Node os.release()：macOS 为 Darwin 24.x，Windows 为 10.0.xxxxx）
}

// platformVersion 返回官方 device-report 的 X-Client-Platform-Version（如 macos/15.6 或 windows/11）。
func (p macDeviceProfile) platformVersion() string {
	plat := p.Platform
	if plat == "" {
		plat = clientPlatform(deviceOS)
	}
	if plat == "" || p.OSProductVersion == "" {
		return ""
	}
	return plat + "/" + p.OSProductVersion
}

func (p macDeviceProfile) nodeOS() string {
	if p.NodeOS != "" {
		return p.NodeOS
	}
	return deviceOS
}

func (p macDeviceProfile) nodeArch() string {
	if p.NodeArch != "" {
		return p.NodeArch
	}
	return deviceArch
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

type winHardwareSpec struct {
	hostPrefix string // "DESKTOP-" 或 "LAPTOP-"（Windows 默认主机名前缀）
	cpuModel   string
	cpuCores   int
	memoryGB   int
}

type winOSReleasePair struct {
	productVersion string // X-Client-Platform-Version 版本段（"11" 或 "10"）
	osRelease      string // Node os.release()（如 10.0.26100）
}

// defaultMacDeviceProfile 空种子（无 UID 且无 device_id）时的 macOS 兜底画像，与历史默认配置一致。
var defaultMacDeviceProfile = macDeviceProfile{
	Platform:         DevicePlatformMacOS,
	NodeOS:           deviceOS,
	NodeArch:         deviceArch,
	DeviceName:       loginDeviceName,
	CPUModel:         deviceCPUModel,
	CPUCores:         deviceCPUCores,
	MemoryGB:         deviceMemoryGB,
	OSProductVersion: deviceOSProductVersion,
	DarwinRelease:    deviceOSRelease,
}

// defaultWindowsDeviceProfile 空种子时的 Windows x64 兜底画像。
var defaultWindowsDeviceProfile = macDeviceProfile{
	Platform:         DevicePlatformWindows,
	NodeOS:           "win32",
	NodeArch:         "x64",
	DeviceName:       "DESKTOP-WB5132X",
	CPUModel:         "13th Gen Intel(R) Core(TM) i7-13700K",
	CPUCores:         24,
	MemoryGB:         32,
	OSProductVersion: "11",
	DarwinRelease:    "10.0.26100",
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

// winHardwareSpecs 常见真实 Windows x64 台式机 / 笔记本配置（Node os.cpus()[0].model 真实格式）。
var winHardwareSpecs = []winHardwareSpec{
	{"DESKTOP-", "12th Gen Intel(R) Core(TM) i5-12400", 12, 16},
	{"DESKTOP-", "12th Gen Intel(R) Core(TM) i7-12700K", 20, 32},
	{"LAPTOP-", "12th Gen Intel(R) Core(TM) i7-12700H", 20, 16},
	{"DESKTOP-", "13th Gen Intel(R) Core(TM) i5-13400", 16, 16},
	{"LAPTOP-", "13th Gen Intel(R) Core(TM) i5-13500H", 16, 16},
	{"DESKTOP-", "13th Gen Intel(R) Core(TM) i7-13700K", 24, 32},
	{"LAPTOP-", "13th Gen Intel(R) Core(TM) i7-13700H", 20, 32},
	{"DESKTOP-", "14th Gen Intel(R) Core(TM) i5-14600K", 20, 32},
	{"DESKTOP-", "14th Gen Intel(R) Core(TM) i7-14700K", 28, 32},
	{"LAPTOP-", "Intel(R) Core(TM) Ultra 5 125H", 18, 16},
	{"LAPTOP-", "Intel(R) Core(TM) Ultra 7 155H", 22, 32},
	{"DESKTOP-", "AMD Ryzen 5 5600X 6-Core Processor", 12, 16},
	{"DESKTOP-", "AMD Ryzen 7 5800X 8-Core Processor", 16, 32},
	{"LAPTOP-", "AMD Ryzen 7 7840HS w/ Radeon 780M Graphics", 16, 16},
	{"LAPTOP-", "AMD Ryzen 7 8845HS w/ Radeon 780M Graphics", 16, 32},
	{"DESKTOP-", "AMD Ryzen 7 7700X 8-Core Processor", 16, 32},
}

// winOSReleases 真实 Windows 10/11 发行版与对应 Node os.release() 内部版本号。
var winOSReleases = []winOSReleasePair{
	{"11", "10.0.22631"},
	{"11", "10.0.26100"},
	{"11", "10.0.26200"},
	{"10", "10.0.19045"},
}

const winHostAlphabet = "0123456789ABCDEFGHJKLMNPQRSTUVWXYZ"

// windowsHostName 生成符合 Windows 默认随机主机名形态的稳定设备名（DESKTOP-XXXXXXX / LAPTOP-XXXXXXX）。
func windowsHostName(prefix string, sum [32]byte) string {
	var b [7]byte
	for i := range b {
		b[i] = winHostAlphabet[int(sum[8+i])%len(winHostAlphabet)]
	}
	return prefix + string(b[:])
}

// deviceProfileForSeed 按稳定设备标识确定性派生一台 Apple Silicon Mac 画像。
// 相同 seed 恒得相同结果；空 seed 返回默认画像 defaultMacDeviceProfile。
func deviceProfileForSeed(seed string) macDeviceProfile {
	return deviceProfileForSeedPlatform(seed, DevicePlatformMacOS)
}

// deviceProfileForSeedPlatform 按稳定设备标识与目标平台（macos / windows）确定性派生桌面设备画像。
func deviceProfileForSeedPlatform(seed, platform string) macDeviceProfile {
	plat, ok := NormalizeDevicePlatform(platform)
	if !ok || plat == "" {
		plat = DevicePlatformMacOS
	}
	seed = strings.ToLower(strings.TrimSpace(seed))
	if plat == DevicePlatformWindows {
		if seed == "" {
			return defaultWindowsDeviceProfile
		}
		sum := sha256.Sum256([]byte("wb-win-profile:v1:" + seed))
		hw := winHardwareSpecs[int(binary.BigEndian.Uint32(sum[0:4])%uint32(len(winHardwareSpecs)))]
		rel := winOSReleases[int(binary.BigEndian.Uint32(sum[4:8])%uint32(len(winOSReleases)))]
		return macDeviceProfile{
			Platform:         DevicePlatformWindows,
			NodeOS:           "win32",
			NodeArch:         "x64",
			DeviceName:       windowsHostName(hw.hostPrefix, sum),
			CPUModel:         hw.cpuModel,
			CPUCores:         hw.cpuCores,
			MemoryGB:         hw.memoryGB,
			OSProductVersion: rel.productVersion,
			DarwinRelease:    rel.osRelease,
		}
	}
	if seed == "" {
		return defaultMacDeviceProfile
	}
	sum := sha256.Sum256([]byte("wb-mac-profile:v1:" + seed))
	hw := macHardwareSpecs[int(binary.BigEndian.Uint32(sum[0:4])%uint32(len(macHardwareSpecs)))]
	rel := macOSReleases[int(binary.BigEndian.Uint32(sum[4:8])%uint32(len(macOSReleases)))]
	return macDeviceProfile{
		Platform:         DevicePlatformMacOS,
		NodeOS:           deviceOS,
		NodeArch:         deviceArch,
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

// SetDevicePlatform 热更新全局默认出站设备画像平台（"macos" 或 "windows"；空值回落 "macos"）。
func (c *Client) SetDevicePlatform(platform string) {
	if c == nil {
		return
	}
	norm, ok := NormalizeDevicePlatform(platform)
	if !ok || norm == "" {
		norm = DevicePlatformMacOS
	}
	c.dtPushMu.Lock()
	c.DevicePlatform = norm
	c.dtPushMu.Unlock()
}

// devicePlatformValue 并发安全地读取全局默认设备平台（未设时回落 macos）。
func (c *Client) devicePlatformValue() string {
	if c == nil {
		return DevicePlatformMacOS
	}
	c.dtPushMu.Lock()
	raw := c.DevicePlatform
	c.dtPushMu.Unlock()
	if norm, ok := NormalizeDevicePlatform(raw); ok && norm != "" {
		return norm
	}
	return DevicePlatformMacOS
}

// effectiveDevicePlatform 解析账号 a 当前生效的设备画像平台：
// 若该账号命中的外部 X-Device-Token 显式声明了 platform（推送字段或 JSON 文件），自动跟随该平台；
// 否则回落全局配置 upstream.device_platform（默认 macos）。
func (c *Client) effectiveDevicePlatform(a *auth.Auth) string {
	if c != nil {
		if tok, plat := c.resolveDeviceTokenWithMeta(a); tok != "" && plat != "" {
			return plat
		}
	}
	return c.devicePlatformValue()
}

// loginDevicePlatform 解析指定域登录链路生效的设备画像平台：
// 若登录阶段命中的外部 X-Device-Token 显式声明了 platform，自动跟随；否则回落全局默认平台。
func (c *Client) loginDevicePlatform(realm string) string {
	if c != nil {
		if tok, plat := c.loginDeviceTokenWithMeta(realm, ""); tok != "" && plat != "" {
			return plat
		}
	}
	return c.devicePlatformValue()
}

// accountDeviceProfile 返回账号 a 在当前客户端配置与供票平台下生效的确定性硬件画像。
func (c *Client) accountDeviceProfile(a *auth.Auth) macDeviceProfile {
	return deviceProfileForSeedPlatform(AccountDeviceID(a), c.effectiveDevicePlatform(a))
}
