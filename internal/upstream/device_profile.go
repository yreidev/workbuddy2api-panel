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
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

const (
	// DevicePlatformMacOS 默认设备画像：macOS Apple Silicon（darwin / arm64）。
	DevicePlatformMacOS = "macos"
	// DevicePlatformWindows Windows x64 设备画像（win32 / x64），适配 Windows / Linux Wine 外部供票。
	DevicePlatformWindows = "windows"

	maxDeviceProfileVersionLen  = 24
	maxDeviceProfileOSVerLen    = 32
	maxDeviceProfileCPUModelLen = 128
	maxDeviceProfileCPUCores    = 256
	maxDeviceProfileMemoryGB    = 2048
)

// ErrDeviceTokenProfileInvalid 表示外部设备令牌附带的实机设备画像字段非法（格式、范围或平台冲突）。
var ErrDeviceTokenProfileInvalid = errors.New("device token profile invalid")

// DeviceTokenProfile 外部 X-Device-Token 可选附带的实机设备画像覆盖项（全部字段均可选）。
// 仅在对应外部令牌有效时生效；未填字段继续按生效平台确定性派生，绝不跨平台混拼。
type DeviceTokenProfile struct {
	Platform        string `json:"platform,omitempty"`          // "macos" 或 "windows"（X-Client-Platform）
	DeviceID        string `json:"device_id,omitempty"`         // X-Device-Id（8..64 位小写 [a-z0-9-]，输入自动转小写）
	ChannelDeviceID string `json:"channel_device_id,omitempty"` // 可选覆盖 X-Channel-Device-Id（留空跟随 device_id）
	MachineID       string `json:"machine_id,omitempty"`        // 可选覆盖 /v2/report machineId（留空按 device_id + 平台派生）
	DeviceName      string `json:"device_name,omitempty"`       // X-Device-Name 原文（出站经 encodeDeviceNameHeader 编码）
	PlatformVersion string `json:"platform_version,omitempty"`  // X-Client-Platform-Version（支持 "15.6"/"11" 或 "macos/15.6"/"windows/11"）
	Arch            string `json:"arch,omitempty"`              // "arm64" 或 "x64"（兼容 aarch64 / x86_64 / amd64）
	OSVersion       string `json:"os_version,omitempty"`        // /v2/report osVersion（如 macOS "24.6.0"、Windows "10.0.26100"）
	CPUModel        string `json:"cpu_model,omitempty"`         // /v2/report cpuModel
	CPUCores        int    `json:"cpu_cores,omitempty"`         // /v2/report cpuCores（1..256）
	MemoryGB        int    `json:"memory_gb,omitempty"`         // /v2/report memorySize（GB，1..2048）
}

// HasOverride 报告是否包含除 platform 之外的任意实机设备画像覆盖字段。
func (p DeviceTokenProfile) HasOverride() bool {
	return p.DeviceID != "" ||
		p.ChannelDeviceID != "" ||
		p.MachineID != "" ||
		p.DeviceName != "" ||
		p.PlatformVersion != "" ||
		p.Arch != "" ||
		p.OSVersion != "" ||
		p.CPUModel != "" ||
		p.CPUCores > 0 ||
		p.MemoryGB > 0
}

// HasStableDeviceID 报告是否显式覆盖了设备唯一标识（用于提示全局多号风险）。
func (p DeviceTokenProfile) HasStableDeviceID() bool {
	return p.DeviceID != "" || p.ChannelDeviceID != "" || p.MachineID != ""
}

// MergeDeviceTokenProfile 合并嵌套 device 对象与顶层平铺字段，顶层非零字段优先生效。
func MergeDeviceTokenProfile(nested, top DeviceTokenProfile) DeviceTokenProfile {
	out := nested
	if strings.TrimSpace(top.Platform) != "" {
		out.Platform = top.Platform
	}
	if strings.TrimSpace(top.DeviceID) != "" {
		out.DeviceID = top.DeviceID
	}
	if strings.TrimSpace(top.ChannelDeviceID) != "" {
		out.ChannelDeviceID = top.ChannelDeviceID
	}
	if strings.TrimSpace(top.MachineID) != "" {
		out.MachineID = top.MachineID
	}
	if strings.TrimSpace(top.DeviceName) != "" {
		out.DeviceName = top.DeviceName
	}
	if strings.TrimSpace(top.PlatformVersion) != "" {
		out.PlatformVersion = top.PlatformVersion
	}
	if strings.TrimSpace(top.Arch) != "" {
		out.Arch = top.Arch
	}
	if strings.TrimSpace(top.OSVersion) != "" {
		out.OSVersion = top.OSVersion
	}
	if strings.TrimSpace(top.CPUModel) != "" {
		out.CPUModel = top.CPUModel
	}
	if top.CPUCores != 0 {
		out.CPUCores = top.CPUCores
	}
	if top.MemoryGB != 0 {
		out.MemoryGB = top.MemoryGB
	}
	return out
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func isValidVersionToken(s string, maxLen int) bool {
	if s == "" || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-'
		if !ok {
			return false
		}
	}
	return true
}

func isValidMachineID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') || ch == '-'
		if !ok {
			return false
		}
	}
	return true
}

// NormalizeDeviceArch 校验并规整 CPU 架构（空串返回 ("", true)；支持 arm64/aarch64 与 x64/x86_64/amd64）。
func NormalizeDeviceArch(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "arm64", "aarch64":
		return "arm64", true
	case "x64", "x86_64", "amd64":
		return "x64", true
	default:
		return "", false
	}
}

// NormalizeDeviceTokenProfile 严格校验并规整外部供票附带的实机设备画像覆盖字段，防止请求头注入与跨平台冲突。
func NormalizeDeviceTokenProfile(in DeviceTokenProfile) (DeviceTokenProfile, error) {
	var out DeviceTokenProfile

	plat, ok := NormalizeDevicePlatform(in.Platform)
	if !ok {
		return DeviceTokenProfile{}, fmt.Errorf("%w: platform 仅允许 macos 或 windows", ErrDeviceTokenPlatformInvalid)
	}
	out.Platform = plat

	if rawPV := strings.TrimSpace(in.PlatformVersion); rawPV != "" {
		if hasControlChar(rawPV) {
			return DeviceTokenProfile{}, fmt.Errorf("%w: platform_version 不能包含控制字符", ErrDeviceTokenProfileInvalid)
		}
		if prefix, ver, hasSlash := strings.Cut(rawPV, "/"); hasSlash {
			pvPlat, pOK := NormalizeDevicePlatform(prefix)
			if !pOK || pvPlat == "" {
				return DeviceTokenProfile{}, fmt.Errorf("%w: platform_version 平台前缀仅允许 macos 或 windows", ErrDeviceTokenProfileInvalid)
			}
			if out.Platform != "" && out.Platform != pvPlat {
				return DeviceTokenProfile{}, fmt.Errorf("%w: platform_version 平台前缀 %q 与 platform %q 不一致", ErrDeviceTokenProfileInvalid, pvPlat, out.Platform)
			}
			if out.Platform == "" {
				out.Platform = pvPlat
			}
			if !isValidVersionToken(ver, maxDeviceProfileVersionLen) {
				return DeviceTokenProfile{}, fmt.Errorf("%w: platform_version 版本段格式非法", ErrDeviceTokenProfileInvalid)
			}
			out.PlatformVersion = ver
		} else {
			if !isValidVersionToken(rawPV, maxDeviceProfileVersionLen) {
				return DeviceTokenProfile{}, fmt.Errorf("%w: platform_version 格式非法（仅允许字母、数字、点、连字符与下划线）", ErrDeviceTokenProfileInvalid)
			}
			out.PlatformVersion = rawPV
		}
	}

	if rawID := strings.TrimSpace(in.DeviceID); rawID != "" {
		id := strings.ToLower(rawID)
		if !isValidDeviceID(id) {
			return DeviceTokenProfile{}, fmt.Errorf("%w: device_id 须为 8～64 位字母、数字或连字符", ErrDeviceTokenProfileInvalid)
		}
		out.DeviceID = id
	}

	if rawChanID := strings.TrimSpace(in.ChannelDeviceID); rawChanID != "" {
		id := strings.ToLower(rawChanID)
		if !isValidDeviceID(id) {
			return DeviceTokenProfile{}, fmt.Errorf("%w: channel_device_id 须为 8～64 位字母、数字或连字符", ErrDeviceTokenProfileInvalid)
		}
		out.ChannelDeviceID = id
	}

	if rawMID := strings.TrimSpace(in.MachineID); rawMID != "" {
		if !isValidMachineID(rawMID) {
			return DeviceTokenProfile{}, fmt.Errorf("%w: machine_id 须为 8～64 位字母、数字或连字符", ErrDeviceTokenProfileInvalid)
		}
		out.MachineID = rawMID
	}

	if rawName := strings.TrimSpace(in.DeviceName); rawName != "" {
		if hasControlChar(rawName) {
			return DeviceTokenProfile{}, fmt.Errorf("%w: device_name 不能包含换行或控制字符", ErrDeviceTokenProfileInvalid)
		}
		if utf8.RuneCountInString(rawName) > maxLoginDeviceNameLn {
			return DeviceTokenProfile{}, fmt.Errorf("%w: device_name 不能超过 %d 个字符", ErrDeviceTokenProfileInvalid, maxLoginDeviceNameLn)
		}
		out.DeviceName = rawName
	}

	arch, aOK := NormalizeDeviceArch(in.Arch)
	if !aOK {
		return DeviceTokenProfile{}, fmt.Errorf("%w: arch 仅允许 arm64 或 x64", ErrDeviceTokenProfileInvalid)
	}
	out.Arch = arch

	if rawOSVer := strings.TrimSpace(in.OSVersion); rawOSVer != "" {
		if !isValidVersionToken(rawOSVer, maxDeviceProfileOSVerLen) {
			return DeviceTokenProfile{}, fmt.Errorf("%w: os_version 格式非法", ErrDeviceTokenProfileInvalid)
		}
		out.OSVersion = rawOSVer
	}

	if rawCPU := strings.TrimSpace(in.CPUModel); rawCPU != "" {
		if hasControlChar(rawCPU) {
			return DeviceTokenProfile{}, fmt.Errorf("%w: cpu_model 不能包含换行或控制字符", ErrDeviceTokenProfileInvalid)
		}
		if utf8.RuneCountInString(rawCPU) > maxDeviceProfileCPUModelLen {
			return DeviceTokenProfile{}, fmt.Errorf("%w: cpu_model 不能超过 %d 个字符", ErrDeviceTokenProfileInvalid, maxDeviceProfileCPUModelLen)
		}
		out.CPUModel = rawCPU
	}

	if in.CPUCores < 0 || in.CPUCores > maxDeviceProfileCPUCores {
		return DeviceTokenProfile{}, fmt.Errorf("%w: cpu_cores 必须在 1 到 %d 之间", ErrDeviceTokenProfileInvalid, maxDeviceProfileCPUCores)
	}
	out.CPUCores = in.CPUCores

	if in.MemoryGB < 0 || in.MemoryGB > maxDeviceProfileMemoryGB {
		return DeviceTokenProfile{}, fmt.Errorf("%w: memory_gb 必须在 1 到 %d 之间", ErrDeviceTokenProfileInvalid, maxDeviceProfileMemoryGB)
	}
	out.MemoryGB = in.MemoryGB

	return out, nil
}

// maskDeviceIDPrefix 返回脱敏后的设备标识前缀，确保不暴露完整实机 ID。
func maskDeviceIDPrefix(id string) string {
	if id == "" {
		return ""
	}
	if len(id) > 12 {
		return id[:8] + "…"
	}
	if len(id) > 4 {
		return id[:4] + "…"
	}
	return "***"
}

// applyProfileOverride 将外部供票附带的实机画像非空字段叠加到基础派生画像之上。
func applyProfileOverride(base macDeviceProfile, ov DeviceTokenProfile) macDeviceProfile {
	if ov.DeviceName != "" {
		base.DeviceName = ov.DeviceName
	}
	if ov.PlatformVersion != "" {
		base.OSProductVersion = ov.PlatformVersion
	}
	if ov.Arch != "" {
		base.NodeArch = ov.Arch
	}
	if ov.OSVersion != "" {
		base.DarwinRelease = ov.OSVersion
	}
	if ov.CPUModel != "" {
		base.CPUModel = ov.CPUModel
	}
	if ov.CPUCores > 0 {
		base.CPUCores = ov.CPUCores
	}
	if ov.MemoryGB > 0 {
		base.MemoryGB = ov.MemoryGB
	}
	return base
}

func machineIDFromDeviceIDForPlatform(devID, platform string) string {
	id := strings.ToLower(strings.TrimSpace(devID))
	if id == "" {
		return ""
	}
	if platform == DevicePlatformWindows {
		return id
	}
	if uuid36Re.MatchString(id) {
		return strings.ToUpper(id)
	}
	return id
}

// resolvedDeviceIdentity 单次原子解析出的账号生效设备标识与软硬件画像。
// 同时返回生效的 X-Device-Token 与各项派生/覆盖后的设备字段，保证同一请求内的头与遥测严格同源。
type resolvedDeviceIdentity struct {
	Token           string
	DeviceID        string // X-Device-Id（小写）
	ChannelDeviceID string // X-Channel-Device-Id（小写，默认等于 DeviceID）
	MachineID       string // /v2/report machineId（macOS 默认大写 UUID，Windows 默认小写 UUID）
	Profile         macDeviceProfile
}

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
// 若该账号命中的外部 X-Device-Token 显式声明了 platform（或由 platform_version 推断），自动跟随该平台；
// 否则回落全局配置 upstream.device_platform（默认 macos）。
func (c *Client) effectiveDevicePlatform(a *auth.Auth) string {
	if c != nil {
		if tok, ov, _ := c.resolveDeviceTokenWithProfile(a); tok != "" && ov.Platform != "" {
			return ov.Platform
		}
	}
	return c.devicePlatformValue()
}

// resolveAccountDeviceIdentity 原子解析账号 a 当前生效的外部令牌、设备标识与软硬件画像：
// 外部令牌有效时按其附带的 DeviceTokenProfile 叠加实机覆盖项；令牌过期、清除或未配置时自动回退至账号既有持久化/派生画像。
func (c *Client) resolveAccountDeviceIdentity(a *auth.Auth) resolvedDeviceIdentity {
	var tok string
	var ov DeviceTokenProfile
	if c != nil {
		tok, ov, _ = c.resolveDeviceTokenWithProfile(a)
	}
	plat := c.devicePlatformValue()
	if tok != "" && ov.Platform != "" {
		plat = ov.Platform
	}
	devID := AccountDeviceID(a)
	if tok != "" && ov.DeviceID != "" {
		devID = ov.DeviceID
	}
	chanDevID := devID
	if tok != "" && ov.ChannelDeviceID != "" {
		chanDevID = ov.ChannelDeviceID
	}
	var machineID string
	switch {
	case tok != "" && ov.MachineID != "":
		machineID = ov.MachineID
	case tok != "" && ov.DeviceID != "":
		machineID = machineIDFromDeviceIDForPlatform(ov.DeviceID, plat)
	default:
		machineID = desktopMachineIDForPlatform(a, plat)
	}
	prof := deviceProfileForSeedPlatform(devID, plat)
	if tok != "" {
		prof = applyProfileOverride(prof, ov)
	}
	return resolvedDeviceIdentity{
		Token:           tok,
		DeviceID:        devID,
		ChannelDeviceID: chanDevID,
		MachineID:       machineID,
		Profile:         prof,
	}
}
