// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// device_token.go X-Device-Token 外部实时来源读取与内存推送管理。
//
// 支持三种外部动态来源（按实时源优先解析，不依赖任何闭源组件）：
//  1. 面板鉴权推送（PUT /panel/api/accounts/{uid}/device_token 或 PUT /panel/api/device_token）：
//     仅存进程内存，支持按号严格隔离与可选 TTL 到期自动失效；
//  2. 按号目录（upstream.device_token_file 指向目录）：
//     按 <dir>/<uid>.txt（兼容无后缀 <dir>/<uid>）5 秒热读，缺号直接返回空、绝不跨号回退；
//  3. 单文件（upstream.device_token_file 指向普通文件）：
//     5 秒热读缓存，上限 64 KiB，适合外部定时原子更新。
package upstream

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

var (
	errDeviceTokenTooLarge = errors.New("device token file too large")
	// ErrDeviceTokenInvalid 表示传入的设备令牌格式非法（为空、超长或含控制字符）。
	ErrDeviceTokenInvalid = errors.New("device token invalid")
	// ErrDeviceTokenUIDInvalid 表示按号推送时传入的账号 UID 非法。
	ErrDeviceTokenUIDInvalid = errors.New("device token uid invalid")
	// ErrDeviceTokenTTLInvalid 表示推送 TTL 超出允许范围。
	ErrDeviceTokenTTLInvalid = errors.New("device token ttl invalid")
	// ErrDeviceTokenPlatformInvalid 表示外部设备令牌声明的平台画像非法（仅允许 macos / windows 或留空）。
	ErrDeviceTokenPlatformInvalid = errors.New("device token platform invalid")
)

// deviceTokenFileTTL 外部文件读取缓存 TTL：5 秒内复用内存值，到期自动重读。
var deviceTokenFileTTL = 5 * time.Second

const (
	// deviceTokenFileMaxLen 单个设备令牌最大字节数（64 KiB），兼容含完整特征块的长令牌，超过视为异常内容拒绝注入。
	deviceTokenFileMaxLen = 64 << 10
	// deviceTokenStaleAfter 动态来源超过此时长未更新时，状态接口标记 stale=true 提示外部刷新。
	deviceTokenStaleAfter = 5 * time.Minute
	// deviceTokenMaxPushTTL 推送令牌允许设置的最大硬过期时长（24 小时）。
	deviceTokenMaxPushTTL = 24 * time.Hour
	// deviceTokenMaxPushedUIDs 内存中最多保留的按号推送条目数上限，防止无限增长。
	deviceTokenMaxPushedUIDs = 2048
	// v3MinValidTimestampMs / v3MaxValidTimestampMs 限制 v3: 明文外层时间戳的合理区间（2020-01-01 ~ 2100-01-01），
	// 避免把占位或测试字符串误判为真实签发时刻。
	v3MinValidTimestampMs = 1577836800000
	v3MaxValidTimestampMs = 4102444800000
	// v3DowngradedMinRawBytes 离线降级态（首字节 0x01）后紧跟 256 字节 RSA 密文块及载荷，
	// 要求解码长度至少 273 字节，避免短字符串误报。
	v3DowngradedMinRawBytes = 1 + 256 + 16
)

// DeviceTokenStatus 设备令牌（X-Device-Token）的脱敏状态快照，供面板展示，绝不暴露完整正文。
type DeviceTokenStatus struct {
	Mode                    string    `json:"mode,omitempty"`                      // push_per_account / push_global / dir / file / config / none
	Source                  string    `json:"source"`                              // push / file / config / none
	Ready                   bool      `json:"ready"`                               // 当前是否已有可用令牌
	Stale                   bool      `json:"stale,omitempty"`                     // 动态来源已超 5 分钟未更新，或 v3: 明文签发时刻已超 5 分钟
	Expired                 bool      `json:"expired,omitempty"`                   // 命中 upstream.device_token_max_age 超期硬作废（已自动停发，宁缺毋滥）
	Downgraded              bool      `json:"downgraded,omitempty"`                // v3: 外层明文首字节为 0x01，表示外部 SDK 处于离线降级态（零解密）
	TokenPrefix             string    `json:"token_prefix,omitempty"`              // 脱敏前缀，绝不返回完整原文
	TokenLen                int       `json:"token_len,omitempty"`                 // 令牌字节长度
	Platform                string    `json:"platform,omitempty"`                  // 外部供票显式声明的平台（macos / windows），未声明时为空
	EffectivePlatform       string    `json:"effective_platform,omitempty"`        // 实际生效的出站设备画像平台（macos / windows）
	DeviceProfileOverridden bool      `json:"device_profile_overridden,omitempty"` // 外部供票是否附带除 platform 之外的实机设备画像覆盖
	DeviceIDPrefix          string    `json:"device_id_prefix,omitempty"`          // 外部覆盖的脱敏 device_id 前缀（仅前段掩码，绝不暴露完整实机 ID）
	DeviceName              string    `json:"device_name,omitempty"`               // 外部覆盖的设备名原文
	PlatformVersion         string    `json:"platform_version,omitempty"`          // 外部覆盖的平台版本（如 windows/11、macos/15.6）
	Arch                    string    `json:"arch,omitempty"`                      // 外部覆盖的架构（arm64 / x64）
	IssuedAt                time.Time `json:"issued_at,omitempty"`                 // 从 v3: 外层明文前 9 字节解析的真实签发时刻（零解密；仅在线态 0x00 可用）
	UpdatedAt               time.Time `json:"updated_at,omitempty"`                // 最近更新时间（文件 mtime 或推送时刻）
	ExpiresAt               time.Time `json:"expires_at,omitempty"`                // 推送模式设置了 TTL 时的到期时间
	ActiveAccounts          int       `json:"active_accounts,omitempty"`           // 按号目录或按号推送下的有效账号数
	Hint                    string    `json:"hint,omitempty"`                      // 简短接入或状态提示
}

type pushedDeviceToken struct {
	Token     string
	Profile   DeviceTokenProfile // 可选：外部供票附带的平台与实机设备画像覆盖
	UpdatedAt time.Time
	ExpiresAt time.Time // 零值表示不设硬过期，仅在面板按 5 分钟阈值提示陈旧
}

func (e pushedDeviceToken) expired(now time.Time) bool {
	return !e.ExpiresAt.IsZero() && !now.Before(e.ExpiresAt)
}

type dtFileEntry struct {
	token   string
	profile DeviceTokenProfile
	modTime time.Time
	readAt  time.Time
	lastErr error
}

// deviceTokenFileCache 按文件路径缓存读取结果（兼容单文件与按号目录多文件）。
type deviceTokenFileCache struct {
	mu      sync.Mutex
	entries map[string]*dtFileEntry
}

var dtFileCache = &deviceTokenFileCache{entries: make(map[string]*dtFileEntry)}

// invalidateDeviceTokenFileCache 立即失效全部文件读取缓存（供手动刷新与单测调用）。
func invalidateDeviceTokenFileCache() {
	dtFileCache.mu.Lock()
	clear(dtFileCache.entries)
	dtFileCache.mu.Unlock()
}

// SanitizeDeviceTokenUID 校验并规整账号 UID（仅允许 1..128 位 ASCII 字母、数字、下划线与连字符），
// 防止按号目录拼接时发生路径穿越或引入非法键名。
func SanitizeDeviceTokenUID(uid string) string {
	uid = strings.TrimSpace(uid)
	if uid == "" || len(uid) > 128 {
		return ""
	}
	for i := 0; i < len(uid); i++ {
		ch := uid[i]
		ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') || ch == '_' || ch == '-'
		if !ok {
			return ""
		}
	}
	return uid
}

// ValidateDeviceToken 校验外部输入的设备令牌：去首尾空白，非空、不超过 64 KiB 且不含任何 ASCII 控制字符。
func ValidateDeviceToken(tok string) (string, error) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return "", fmt.Errorf("%w: 令牌不能为空", ErrDeviceTokenInvalid)
	}
	if len(tok) > deviceTokenFileMaxLen {
		return "", fmt.Errorf("%w: 令牌长度超过 %d 字节上限", ErrDeviceTokenInvalid, deviceTokenFileMaxLen)
	}
	for i := 0; i < len(tok); i++ {
		if tok[i] < 0x20 || tok[i] == 0x7f {
			return "", fmt.Errorf("%w: 令牌不能包含换行或控制字符", ErrDeviceTokenInvalid)
		}
	}
	return tok, nil
}

// maskDeviceTokenPrefix 返回设备令牌的脱敏前缀，确保无论长度长短都不暴露完整原文。
func maskDeviceTokenPrefix(tok string) string {
	if tok == "" {
		return ""
	}
	if len(tok) > 16 {
		return tok[:12] + "…"
	}
	if len(tok) > 6 {
		return tok[:4] + "…"
	}
	return "***"
}

// parseDeviceTokenHeader 仅解析 v3:<base64>[#0#<sig_base64>] 首段外层未加密前 9 字节（不涉及任何密钥或解密）：
//   - 真实图灵 v3 令牌常以 # 分隔首段 DeviceTokenV3 与后续签名块（如 v3:<b64>#0#<b64>），解析前先截断首个 # 之前；
//   - 首字节 0x00（正常在线态）：第 1..8 字节为大端 64 位 Unix 毫秒签发时间戳；
//   - 首字节 0x01（离线降级态）：解码长度 >= 273 字节时标记 downgraded=true。
//
// 非 v3: 或不符合结构时返回零值，绝不阻断令牌使用。
func parseDeviceTokenHeader(tok string) (issuedAt time.Time, downgraded bool) {
	if !strings.HasPrefix(tok, "v3:") {
		return time.Time{}, false
	}
	payload, _, _ := strings.Cut(tok[3:], "#")
	if len(payload) < 12 {
		return time.Time{}, false
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(payload)
		if err != nil {
			return time.Time{}, false
		}
	}
	if len(raw) < 10 {
		return time.Time{}, false
	}
	switch raw[0] {
	case 0x00:
		ms := int64(binary.BigEndian.Uint64(raw[1:9]))
		if ms >= v3MinValidTimestampMs && ms <= v3MaxValidTimestampMs {
			return time.UnixMilli(ms).UTC(), false
		}
	case 0x01:
		if len(raw) >= v3DowngradedMinRawBytes {
			return time.Time{}, true
		}
	}
	return time.Time{}, false
}

// inspectDeviceTokenAge 结合 v3: 明文签发时刻与动态来源更新时间（文件 mtime / 推送时刻）判定陈旧与硬过期：
// maxAge <= 0 时永不硬过期；maxAge > 0 时任一有效时间超过 maxAge 即返回 agedOut=true（宁缺毋滥停发）。
func inspectDeviceTokenAge(tok string, updatedAt, now time.Time, maxAge time.Duration) (issuedAt time.Time, downgraded, agedOut bool) {
	if tok == "" {
		return time.Time{}, false, false
	}
	issuedAt, downgraded = parseDeviceTokenHeader(tok)
	if maxAge <= 0 {
		return issuedAt, downgraded, false
	}
	if !issuedAt.IsZero() && now.Sub(issuedAt) > maxAge {
		return issuedAt, downgraded, true
	}
	if !updatedAt.IsZero() && now.Sub(updatedAt) > maxAge {
		return issuedAt, downgraded, true
	}
	return issuedAt, downgraded, false
}

// applyDeviceTokenEnvelopeMeta 将 v3: 外层明文头解析出的真实签发时刻、离线降级态与超期硬作废状态补入脱敏状态。
// 当真实签发时刻已超过 5 分钟时同步置 Stale=true；若命中 upstream.device_token_max_age 超期，则置
// Ready=false、Expired=true 并给出可操作提示。
func applyDeviceTokenEnvelopeMeta(st *DeviceTokenStatus, tok string, updatedAt, now time.Time, maxAge time.Duration) {
	if st == nil || tok == "" {
		return
	}
	issuedAt, downgraded, agedOut := inspectDeviceTokenAge(tok, updatedAt, now, maxAge)
	if !issuedAt.IsZero() {
		st.IssuedAt = issuedAt
		if now.Sub(issuedAt) > deviceTokenStaleAfter {
			st.Stale = true
		}
	}
	if downgraded {
		st.Downgraded = true
	}
	if agedOut {
		st.Ready = false
		st.Stale = true
		st.Expired = true
		st.Hint = fmt.Sprintf("令牌已超过最大有效期 %s（upstream.device_token_max_age），已自动停发（宁缺毋滥）；请检查供票端是否正常刷新", maxAge)
	}
}

// applyDeviceTokenProfileStatus 将外部供票附带的实机设备画像覆盖摘要（脱敏）写入状态快照。
// 当全局共享供票携带固定 device_id / machine_id 时，在无其他提示的情况下提醒多号场景改用按号隔离。
func applyDeviceTokenProfileStatus(st *DeviceTokenStatus, prof DeviceTokenProfile, globalShared bool) {
	if st == nil {
		return
	}
	if prof.HasOverride() {
		st.DeviceProfileOverridden = true
		idForMask := prof.DeviceID
		if idForMask == "" {
			idForMask = prof.MachineID
		}
		st.DeviceIDPrefix = maskDeviceIDPrefix(idForMask)
		st.DeviceName = prof.DeviceName
		if prof.PlatformVersion != "" {
			if st.EffectivePlatform != "" {
				st.PlatformVersion = st.EffectivePlatform + "/" + prof.PlatformVersion
			} else {
				st.PlatformVersion = prof.PlatformVersion
			}
		}
		st.Arch = prof.Arch
	}
	if globalShared && prof.HasStableDeviceID() && st.Hint == "" {
		st.Hint = "当前全局供票携带固定 device_id / machine_id，多账号共用会失去按号设备隔离；多号场景建议改用按号推送或按号目录"
	}
}

// isDeviceTokenDir 报告 path 是否是一个已存在的目录（启用按号外部供票目录模式）。
func isDeviceTokenDir(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// readDeviceTokenFile 读取并缓存单个 device token 文件；5 秒内复用上次结果，到期自动重读。
func readDeviceTokenFile(path string) string {
	tok, _ := readDeviceTokenFileWithInfo(path)
	return tok
}

// readDeviceTokenSourceWithProfile 按 path 是文件还是目录解析设备令牌及文件内可选 JSON 声明的实机画像：
//   - 目录：非空 uid 优先读 <dir>/<uid>.txt，其次 <dir>/<uid>.json 与 <dir>/<uid>，对应文件缺失即返回空串、绝不跨号兜底；
//     仅当 uid 为空（如未绑定账号的只读探测或登录发起）时读取显式 default.txt / default.json；
//   - 普通文件：直接热读该文件。
func readDeviceTokenSourceWithProfile(path, uid string) (string, DeviceTokenProfile, time.Time) {
	if path == "" {
		return "", DeviceTokenProfile{}, time.Time{}
	}
	if !isDeviceTokenDir(path) {
		return readDeviceTokenFileWithProfile(path)
	}
	if strings.TrimSpace(uid) != "" {
		safe := SanitizeDeviceTokenUID(uid)
		if safe == "" {
			return "", DeviceTokenProfile{}, time.Time{}
		}
		for _, name := range []string{safe + ".txt", safe + ".json", safe} {
			if tok, prof, mt := readDeviceTokenFileWithProfile(filepath.Join(path, name)); tok != "" {
				return tok, prof, mt
			}
		}
		return "", DeviceTokenProfile{}, time.Time{}
	}
	for _, name := range []string{"default.txt", "default.json"} {
		if tok, prof, mt := readDeviceTokenFileWithProfile(filepath.Join(path, name)); tok != "" {
			return tok, prof, mt
		}
	}
	return "", DeviceTokenProfile{}, time.Time{}
}

// isAccountTokenFilename 判断目录模式下文件名是否为合法账号令牌文件（过滤临时文件、README 与 default.*）。
func isAccountTokenFilename(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".tmp") {
		return false
	}
	lower := strings.ToLower(name)
	if lower == "default.txt" || lower == "default.json" || strings.HasPrefix(lower, "readme") {
		return false
	}
	base := name
	switch {
	case strings.HasSuffix(lower, ".txt"):
		base = name[:len(name)-4]
	case strings.HasSuffix(lower, ".json"):
		base = name[:len(name)-5]
	case strings.Contains(name, "."):
		return false
	}
	return SanitizeDeviceTokenUID(base) != ""
}

// inspectDeviceTokenDir 统计按号外部供票目录中有效账号令牌文件的数量与最新修改时间（脱敏展示用）。
func inspectDeviceTokenDir(dir string) (count int, latestTok string, latestProf DeviceTokenProfile, latestMod time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, "", DeviceTokenProfile{}, time.Time{}
	}
	for _, e := range entries {
		if e.IsDir() || !isAccountTokenFilename(e.Name()) {
			continue
		}
		tok, prof, mt := readDeviceTokenFileWithProfile(filepath.Join(dir, e.Name()))
		if tok == "" {
			continue
		}
		count++
		if mt.After(latestMod) || latestTok == "" {
			latestMod = mt
			latestTok = tok
			latestProf = prof
		}
	}
	return count, latestTok, latestProf, latestMod
}

func readDeviceTokenFileWithInfo(path string) (string, time.Time) {
	tok, _, mt := readDeviceTokenFileWithProfile(path)
	return tok, mt
}

func readDeviceTokenFileWithProfile(path string) (string, DeviceTokenProfile, time.Time) {
	if path == "" {
		return "", DeviceTokenProfile{}, time.Time{}
	}
	dtFileCache.mu.Lock()
	defer dtFileCache.mu.Unlock()
	now := time.Now()
	if ent, ok := dtFileCache.entries[path]; ok && !ent.readAt.IsZero() && now.Sub(ent.readAt) < deviceTokenFileTTL {
		return ent.token, ent.profile, ent.modTime
	}
	// 优先仅淘汰已过期条目，避免大号池按号目录模式突破 512 条时误清全表引发磁盘风暴。
	if len(dtFileCache.entries) > 512 {
		for k, e := range dtFileCache.entries {
			if now.Sub(e.readAt) >= deviceTokenFileTTL {
				delete(dtFileCache.entries, k)
			}
		}
		if len(dtFileCache.entries) > 2048 {
			clear(dtFileCache.entries)
		}
	}
	tok, prof, modTime, err := readDeviceTokenFileParsed(path, deviceTokenFileMaxLen)
	ent := &dtFileEntry{readAt: now}
	if err != nil {
		ent.lastErr = err
		dtFileCache.entries[path] = ent
		return "", DeviceTokenProfile{}, time.Time{}
	}
	ent.token = tok
	ent.profile = prof
	ent.modTime = modTime
	dtFileCache.entries[path] = ent
	return tok, prof, modTime
}

// deviceTokenJSONPayload 外部 JSON 令牌文件 / 环境变量的解析载体：兼容顶层平铺字段与可选嵌套 device 对象。
type deviceTokenJSONPayload struct {
	Token string `json:"token"`
	DeviceTokenProfile
	Device *DeviceTokenProfile `json:"device,omitempty"`
}

// parseDeviceTokenContentWithProfile 解析外部令牌正文：兼容纯单行文本与 JSON 对象
// （顶层平铺可选字段或嵌套 "device":{...}，均严格校验并规整）。
func parseDeviceTokenContentWithProfile(raw string) (string, DeviceTokenProfile, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", DeviceTokenProfile{}, nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj deviceTokenJSONPayload
		if jerr := json.Unmarshal([]byte(trimmed), &obj); jerr != nil {
			return "", DeviceTokenProfile{}, fmt.Errorf("%w: JSON 格式无效", ErrDeviceTokenInvalid)
		}
		tok, verr := ValidateDeviceToken(obj.Token)
		if verr != nil {
			return "", DeviceTokenProfile{}, verr
		}
		merged := obj.DeviceTokenProfile
		if obj.Device != nil {
			merged = MergeDeviceTokenProfile(*obj.Device, obj.DeviceTokenProfile)
		}
		prof, perr := NormalizeDeviceTokenProfile(merged)
		if perr != nil {
			return "", DeviceTokenProfile{}, perr
		}
		return tok, prof, nil
	}
	tok, verr := ValidateDeviceToken(trimmed)
	if verr != nil {
		return "", DeviceTokenProfile{}, verr
	}
	return tok, DeviceTokenProfile{}, nil
}

// readTrimmedFile 读文件并 trim 首尾空白，超过 maxLen 或含控制字符返回错误。
func readTrimmedFile(path string, maxLen int) (string, error) {
	tok, _, err := readTrimmedFileWithModTime(path, maxLen)
	return tok, err
}

func readTrimmedFileWithModTime(path string, maxLen int) (string, time.Time, error) {
	tok, _, mt, err := readDeviceTokenFileParsed(path, maxLen)
	return tok, mt, err
}

func readDeviceTokenFileParsed(path string, maxLen int) (string, DeviceTokenProfile, time.Time, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", DeviceTokenProfile{}, time.Time{}, err
	}
	if info.IsDir() {
		return "", DeviceTokenProfile{}, time.Time{}, os.ErrInvalid
	}
	if info.Size() > int64(maxLen) {
		return "", DeviceTokenProfile{}, time.Time{}, errDeviceTokenTooLarge
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", DeviceTokenProfile{}, time.Time{}, err
	}
	tok, prof, err := parseDeviceTokenContentWithProfile(string(raw))
	if err != nil {
		return "", DeviceTokenProfile{}, time.Time{}, err
	}
	if tok == "" {
		return "", DeviceTokenProfile{}, info.ModTime(), nil
	}
	return tok, prof, info.ModTime(), nil
}

// purgeExpiredPushedLocked 清理已过期的内存推送条目（调用方须持 dtPushMu 锁）。
func (c *Client) purgeExpiredPushedLocked(now time.Time) {
	if c.dtPushGlobal != nil && c.dtPushGlobal.expired(now) {
		c.dtPushGlobal = nil
	}
	for k, v := range c.dtPushByUID {
		if v.expired(now) {
			delete(c.dtPushByUID, k)
		}
	}
}

// SetPushedDeviceToken 写入一条通过面板 API 推送的外部设备令牌（仅存内存，不落盘）。
// uid 为空时写入全局推送令牌；非空时按账号 UID 单独存储。ttl<=0 表示不设硬过期（超过 5 分钟状态标 stale）。
func (c *Client) SetPushedDeviceToken(uid, token string, ttl time.Duration) (DeviceTokenStatus, error) {
	return c.SetPushedDeviceTokenWithPlatform(uid, token, "", ttl)
}

// SetPushedDeviceTokenWithPlatform 同 SetPushedDeviceToken，额外支持可选 platform（"macos" / "windows"），
// 用于让网关按该令牌来源平台自动切换出站设备画像；空串表示沿用全局 upstream.device_platform。
func (c *Client) SetPushedDeviceTokenWithPlatform(uid, token, platform string, ttl time.Duration) (DeviceTokenStatus, error) {
	return c.SetPushedDeviceTokenWithProfile(uid, token, DeviceTokenProfile{Platform: platform}, ttl)
}

// SetPushedDeviceTokenWithProfile 同 SetPushedDeviceToken，额外支持可选实机设备画像覆盖（全部字段可选），
// 用于让外部供票端同时同步真实 platform、device_id、device_name、platform_version 与硬件遥测信息。
func (c *Client) SetPushedDeviceTokenWithProfile(uid, token string, profile DeviceTokenProfile, ttl time.Duration) (DeviceTokenStatus, error) {
	if c == nil {
		return DeviceTokenStatus{Source: "none"}, errors.New("upstream client unavailable")
	}
	cleanTok, err := ValidateDeviceToken(token)
	if err != nil {
		return c.DeviceTokenStatus(), err
	}
	normProf, err := NormalizeDeviceTokenProfile(profile)
	if err != nil {
		return c.DeviceTokenStatus(), err
	}
	if ttl < 0 || ttl > deviceTokenMaxPushTTL {
		return c.DeviceTokenStatus(), fmt.Errorf("%w: ttl_seconds 必须在 0 到 %d 之间", ErrDeviceTokenTTLInvalid, int(deviceTokenMaxPushTTL.Seconds()))
	}
	safeUID := ""
	if strings.TrimSpace(uid) != "" {
		safeUID = SanitizeDeviceTokenUID(uid)
		if safeUID == "" {
			return c.DeviceTokenStatus(), fmt.Errorf("%w: 账号 UID 仅允许字母、数字、下划线与连字符", ErrDeviceTokenUIDInvalid)
		}
	}

	now := time.Now()
	entry := pushedDeviceToken{
		Token:     cleanTok,
		Profile:   normProf,
		UpdatedAt: now,
	}
	if ttl > 0 {
		entry.ExpiresAt = now.Add(ttl)
	}

	c.dtPushMu.Lock()
	c.purgeExpiredPushedLocked(now)
	if safeUID == "" {
		cp := entry
		c.dtPushGlobal = &cp
	} else {
		if c.dtPushByUID == nil {
			c.dtPushByUID = make(map[string]pushedDeviceToken)
		}
		if _, exists := c.dtPushByUID[safeUID]; !exists && len(c.dtPushByUID) >= deviceTokenMaxPushedUIDs {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range c.dtPushByUID {
				if oldestKey == "" || v.UpdatedAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.UpdatedAt
				}
			}
			if oldestKey != "" {
				delete(c.dtPushByUID, oldestKey)
			}
		}
		c.dtPushByUID[safeUID] = entry
	}
	c.dtPushMu.Unlock()
	return c.DeviceTokenStatus(), nil
}

// ClearPushedDeviceToken 清除指定账号（uid 非空）或全局（uid 为空）的内存推送令牌。
func (c *Client) ClearPushedDeviceToken(uid string) DeviceTokenStatus {
	if c == nil {
		return DeviceTokenStatus{Source: "none"}
	}
	c.dtPushMu.Lock()
	if strings.TrimSpace(uid) == "" {
		c.dtPushGlobal = nil
	} else if safe := SanitizeDeviceTokenUID(uid); safe != "" {
		delete(c.dtPushByUID, safe)
	}
	c.dtPushMu.Unlock()
	return c.DeviceTokenStatus()
}

// ClearAllPushedDeviceTokens 清空全部全局与按号内存推送令牌。
func (c *Client) ClearAllPushedDeviceTokens() DeviceTokenStatus {
	if c == nil {
		return DeviceTokenStatus{Source: "none"}
	}
	c.dtPushMu.Lock()
	c.dtPushGlobal = nil
	clear(c.dtPushByUID)
	c.dtPushMu.Unlock()
	return c.DeviceTokenStatus()
}

// resolvePushedDeviceTokenWithProfile 解析内存推送令牌、可选实机画像覆盖及最近推送时刻，同时返回是否处于按号推送模式。
func (c *Client) resolvePushedDeviceTokenWithProfile(uid string) (perTok string, perProf DeviceTokenProfile, perUpdated time.Time, globalTok string, globalProf DeviceTokenProfile, globalUpdated time.Time, hasPerAccount bool) {
	if c == nil {
		return "", DeviceTokenProfile{}, time.Time{}, "", DeviceTokenProfile{}, time.Time{}, false
	}
	now := time.Now()
	c.dtPushMu.Lock()
	defer c.dtPushMu.Unlock()
	c.purgeExpiredPushedLocked(now)
	hasPerAccount = len(c.dtPushByUID) > 0
	if safe := SanitizeDeviceTokenUID(uid); safe != "" {
		if ent, ok := c.dtPushByUID[safe]; ok {
			perTok = ent.Token
			perProf = ent.Profile
			perUpdated = ent.UpdatedAt
		}
	}
	if c.dtPushGlobal != nil {
		globalTok = c.dtPushGlobal.Token
		globalProf = c.dtPushGlobal.Profile
		globalUpdated = c.dtPushGlobal.UpdatedAt
	}
	return perTok, perProf, perUpdated, globalTok, globalProf, globalUpdated, hasPerAccount
}

// SetDeviceTokenFile 热更新外部设备令牌路径（单文件或按号目录），同步清空文件读取缓存。
func (c *Client) SetDeviceTokenFile(path string) {
	if c == nil {
		return
	}
	c.dtPushMu.Lock()
	c.DeviceTokenFile = strings.TrimSpace(path)
	c.dtPushMu.Unlock()
	invalidateDeviceTokenFileCache()
}

// SetDeviceTokenMaxAge 热更新外部设备令牌最大有效期（<=0 表示关闭硬作废，仅状态标 stale）。
func (c *Client) SetDeviceTokenMaxAge(d time.Duration) {
	if c == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	c.dtPushMu.Lock()
	c.DeviceTokenMaxAge = d
	c.dtPushMu.Unlock()
}

// deviceTokenMaxAgeValue 并发安全地读取当前配置的外部设备令牌最大有效期（<=0 表示关闭）。
func (c *Client) deviceTokenMaxAgeValue() time.Duration {
	if c == nil {
		return 0
	}
	c.dtPushMu.Lock()
	d := c.DeviceTokenMaxAge
	c.dtPushMu.Unlock()
	if d < 0 {
		return 0
	}
	return d
}

// deviceTokenFileValue 并发安全地读取当前配置的外部设备令牌路径。
func (c *Client) deviceTokenFileValue() string {
	if c == nil {
		return ""
	}
	c.dtPushMu.Lock()
	p := strings.TrimSpace(c.DeviceTokenFile)
	c.dtPushMu.Unlock()
	return p
}

// DeviceTokenStatus 返回当前外部设备令牌的脱敏健康状态（绝不返回完整令牌原文）。
func (c *Client) DeviceTokenStatus() DeviceTokenStatus {
	if c == nil {
		return DeviceTokenStatus{Source: "none"}
	}
	now := time.Now()

	// 1. 按号 HTTP 推送优先展示。
	c.dtPushMu.Lock()
	c.purgeExpiredPushedLocked(now)
	var latestPush pushedDeviceToken
	pushCount := len(c.dtPushByUID)
	for _, ent := range c.dtPushByUID {
		if ent.UpdatedAt.After(latestPush.UpdatedAt) || latestPush.Token == "" {
			latestPush = ent
		}
	}
	var globalPush pushedDeviceToken
	hasGlobalPush := c.dtPushGlobal != nil
	if hasGlobalPush {
		globalPush = *c.dtPushGlobal
	}
	dtFile := strings.TrimSpace(c.DeviceTokenFile)
	c.dtPushMu.Unlock()

	defaultPlat := c.devicePlatformValue()
	maxAge := c.deviceTokenMaxAgeValue()
	effPlat := func(declared string) string {
		if declared != "" {
			return declared
		}
		return defaultPlat
	}

	if pushCount > 0 {
		st := DeviceTokenStatus{
			Mode:              "push_per_account",
			Source:            "push",
			Ready:             true,
			Stale:             !latestPush.UpdatedAt.IsZero() && now.Sub(latestPush.UpdatedAt) > deviceTokenStaleAfter,
			TokenPrefix:       maskDeviceTokenPrefix(latestPush.Token),
			TokenLen:          len(latestPush.Token),
			Platform:          latestPush.Profile.Platform,
			EffectivePlatform: effPlat(latestPush.Profile.Platform),
			UpdatedAt:         latestPush.UpdatedAt,
			ExpiresAt:         latestPush.ExpiresAt,
			ActiveAccounts:    pushCount,
		}
		applyDeviceTokenProfileStatus(&st, latestPush.Profile, false)
		applyDeviceTokenEnvelopeMeta(&st, latestPush.Token, latestPush.UpdatedAt, now, maxAge)
		return st
	}

	// 2. 外部目录或单文件。
	if dtFile != "" {
		if isDeviceTokenDir(dtFile) {
			count, latestTok, latestProf, latestMod := inspectDeviceTokenDir(dtFile)
			if count > 0 {
				st := DeviceTokenStatus{
					Mode:              "dir",
					Source:            "file",
					Ready:             true,
					Stale:             !latestMod.IsZero() && now.Sub(latestMod) > deviceTokenStaleAfter,
					TokenPrefix:       maskDeviceTokenPrefix(latestTok),
					TokenLen:          len(latestTok),
					Platform:          latestProf.Platform,
					EffectivePlatform: effPlat(latestProf.Platform),
					UpdatedAt:         latestMod,
					ActiveAccounts:    count,
				}
				applyDeviceTokenProfileStatus(&st, latestProf, false)
				applyDeviceTokenEnvelopeMeta(&st, latestTok, latestMod, now, maxAge)
				return st
			}
			if defTok, defProf, defMod := readDeviceTokenSourceWithProfile(dtFile, ""); defTok != "" {
				st := DeviceTokenStatus{
					Mode:              "dir",
					Source:            "file",
					Ready:             true,
					Stale:             !defMod.IsZero() && now.Sub(defMod) > deviceTokenStaleAfter,
					TokenPrefix:       maskDeviceTokenPrefix(defTok),
					TokenLen:          len(defTok),
					Platform:          defProf.Platform,
					EffectivePlatform: effPlat(defProf.Platform),
					UpdatedAt:         defMod,
					Hint:              "当前仅检测到 default.txt，建议按 <uid>.txt 为每个账号独立提供令牌",
				}
				applyDeviceTokenProfileStatus(&st, defProf, true)
				applyDeviceTokenEnvelopeMeta(&st, defTok, defMod, now, maxAge)
				return st
			}
			return DeviceTokenStatus{
				Mode:              "dir",
				Source:            "file",
				Ready:             false,
				EffectivePlatform: defaultPlat,
				Hint:              "按号目录已配置，但尚未检测到有效的 <uid>.txt 令牌文件",
			}
		}
		if tok, prof, mod := readDeviceTokenFileWithProfile(dtFile); tok != "" {
			st := DeviceTokenStatus{
				Mode:              "file",
				Source:            "file",
				Ready:             true,
				Stale:             !mod.IsZero() && now.Sub(mod) > deviceTokenStaleAfter,
				TokenPrefix:       maskDeviceTokenPrefix(tok),
				TokenLen:          len(tok),
				Platform:          prof.Platform,
				EffectivePlatform: effPlat(prof.Platform),
				UpdatedAt:         mod,
			}
			applyDeviceTokenProfileStatus(&st, prof, true)
			applyDeviceTokenEnvelopeMeta(&st, tok, mod, now, maxAge)
			return st
		}
	}

	// 3. 全局 HTTP 推送。
	if hasGlobalPush {
		st := DeviceTokenStatus{
			Mode:              "push_global",
			Source:            "push",
			Ready:             true,
			Stale:             !globalPush.UpdatedAt.IsZero() && now.Sub(globalPush.UpdatedAt) > deviceTokenStaleAfter,
			TokenPrefix:       maskDeviceTokenPrefix(globalPush.Token),
			TokenLen:          len(globalPush.Token),
			Platform:          globalPush.Profile.Platform,
			EffectivePlatform: effPlat(globalPush.Profile.Platform),
			UpdatedAt:         globalPush.UpdatedAt,
			ExpiresAt:         globalPush.ExpiresAt,
		}
		applyDeviceTokenProfileStatus(&st, globalPush.Profile, true)
		applyDeviceTokenEnvelopeMeta(&st, globalPush.Token, globalPush.UpdatedAt, now, maxAge)
		return st
	}

	// 4. 静态配置兜底。
	if tok := strings.TrimSpace(c.DeviceToken); tok != "" {
		st := DeviceTokenStatus{
			Mode:              "config",
			Source:            "config",
			Ready:             true,
			TokenPrefix:       maskDeviceTokenPrefix(tok),
			TokenLen:          len(tok),
			EffectivePlatform: defaultPlat,
		}
		applyDeviceTokenEnvelopeMeta(&st, tok, time.Time{}, now, maxAge)
		return st
	}

	hint := "可选：通过 upstream.device_token_file（单文件或按号目录）或面板推送 API 注入外部设备令牌"
	if dtFile != "" {
		hint = "已配置 upstream.device_token_file，但当前文件不存在、为空或格式异常"
	}
	return DeviceTokenStatus{
		Mode:              "none",
		Source:            "none",
		Ready:             false,
		EffectivePlatform: defaultPlat,
		Hint:              hint,
	}
}

// AccountDeviceTokenStatus 返回单个账号实际命中的 X-Device-Token 脱敏状态（严格对齐 resolveDeviceToken 优先级，
// 绝不暴露完整令牌原文），供面板账号详情核对某个账号是否已对接供票。
func (c *Client) AccountDeviceTokenStatus(a *auth.Auth) DeviceTokenStatus {
	if c == nil {
		return DeviceTokenStatus{Mode: "none", Source: "none"}
	}
	uid := ""
	acctTok := ""
	isGlobal := false
	if a != nil {
		uid = a.UID
		acctTok = strings.TrimSpace(a.DeviceToken)
		isGlobal = a.IsGlobal()
	}
	now := time.Now()
	c.dtPushMu.Lock()
	c.purgeExpiredPushedLocked(now)
	hasPerPush := len(c.dtPushByUID) > 0
	var perPush pushedDeviceToken
	hasPerForUID := false
	if safe := SanitizeDeviceTokenUID(uid); safe != "" {
		if ent, ok := c.dtPushByUID[safe]; ok {
			perPush = ent
			hasPerForUID = true
		}
	}
	var globalPush pushedDeviceToken
	hasGlobalPush := c.dtPushGlobal != nil
	if hasGlobalPush {
		globalPush = *c.dtPushGlobal
	}
	dtFile := strings.TrimSpace(c.DeviceTokenFile)
	c.dtPushMu.Unlock()

	defaultPlat := c.devicePlatformValue()
	maxAge := c.deviceTokenMaxAgeValue()
	effPlat := func(declared string) string {
		if declared != "" {
			return declared
		}
		return defaultPlat
	}

	// 1. 按号 HTTP 推送。
	if hasPerForUID && perPush.Token != "" {
		st := DeviceTokenStatus{
			Mode:              "push_per_account",
			Source:            "push",
			Ready:             true,
			Stale:             !perPush.UpdatedAt.IsZero() && now.Sub(perPush.UpdatedAt) > deviceTokenStaleAfter,
			TokenPrefix:       maskDeviceTokenPrefix(perPush.Token),
			TokenLen:          len(perPush.Token),
			Platform:          perPush.Profile.Platform,
			EffectivePlatform: effPlat(perPush.Profile.Platform),
			UpdatedAt:         perPush.UpdatedAt,
			ExpiresAt:         perPush.ExpiresAt,
		}
		applyDeviceTokenProfileStatus(&st, perPush.Profile, false)
		applyDeviceTokenEnvelopeMeta(&st, perPush.Token, perPush.UpdatedAt, now, maxAge)
		return st
	}

	// 2. 外部按号目录或单文件（国际版跳过全局单文件与 default.txt，仅放行显式按号 <uid>.txt）。
	if dtFile != "" {
		if isDeviceTokenDir(dtFile) {
			if !isGlobal || strings.TrimSpace(uid) != "" {
				if tok, prof, mod := readDeviceTokenSourceWithProfile(dtFile, uid); tok != "" {
					st := DeviceTokenStatus{
						Mode:              "dir",
						Source:            "file",
						Ready:             true,
						Stale:             !mod.IsZero() && now.Sub(mod) > deviceTokenStaleAfter,
						TokenPrefix:       maskDeviceTokenPrefix(tok),
						TokenLen:          len(tok),
						Platform:          prof.Platform,
						EffectivePlatform: effPlat(prof.Platform),
						UpdatedAt:         mod,
					}
					applyDeviceTokenProfileStatus(&st, prof, strings.TrimSpace(uid) == "")
					applyDeviceTokenEnvelopeMeta(&st, tok, mod, now, maxAge)
					return st
				}
			}
			if isGlobal {
				return DeviceTokenStatus{
					Mode:              "none",
					Source:            "none",
					Ready:             false,
					EffectivePlatform: defaultPlat,
					Hint:              "国际版账号默认不附带全局外部设备令牌（按号目录中未为该账号单独配置 <uid>.txt，国际版通常无需配置）",
				}
			}
			return DeviceTokenStatus{
				Mode:              "dir",
				Source:            "file",
				Ready:             false,
				EffectivePlatform: defaultPlat,
				Hint:              "按号目录模式未检测到该账号的 <uid>.txt（严格隔离，不会回退到其他来源）",
			}
		}
		if !isGlobal {
			if tok, prof, mod := readDeviceTokenSourceWithProfile(dtFile, uid); tok != "" {
				st := DeviceTokenStatus{
					Mode:              "file",
					Source:            "file",
					Ready:             true,
					Stale:             !mod.IsZero() && now.Sub(mod) > deviceTokenStaleAfter,
					TokenPrefix:       maskDeviceTokenPrefix(tok),
					TokenLen:          len(tok),
					Platform:          prof.Platform,
					EffectivePlatform: effPlat(prof.Platform),
					UpdatedAt:         mod,
				}
				applyDeviceTokenProfileStatus(&st, prof, true)
				applyDeviceTokenEnvelopeMeta(&st, tok, mod, now, maxAge)
				return st
			}
		}
	}

	// 3. 全局 HTTP 推送（国际版不继承全局推送，避免混用国内版令牌）。
	if !isGlobal && hasGlobalPush && globalPush.Token != "" {
		st := DeviceTokenStatus{
			Mode:              "push_global",
			Source:            "push",
			Ready:             true,
			Stale:             !globalPush.UpdatedAt.IsZero() && now.Sub(globalPush.UpdatedAt) > deviceTokenStaleAfter,
			TokenPrefix:       maskDeviceTokenPrefix(globalPush.Token),
			TokenLen:          len(globalPush.Token),
			Platform:          globalPush.Profile.Platform,
			EffectivePlatform: effPlat(globalPush.Profile.Platform),
			UpdatedAt:         globalPush.UpdatedAt,
			ExpiresAt:         globalPush.ExpiresAt,
		}
		applyDeviceTokenProfileStatus(&st, globalPush.Profile, true)
		applyDeviceTokenEnvelopeMeta(&st, globalPush.Token, globalPush.UpdatedAt, now, maxAge)
		return st
	}

	// 4. 账号凭证文件缓存的 device_token。
	if acctTok != "" {
		st := DeviceTokenStatus{
			Mode:              "account_file",
			Source:            "account",
			Ready:             true,
			TokenPrefix:       maskDeviceTokenPrefix(acctTok),
			TokenLen:          len(acctTok),
			EffectivePlatform: defaultPlat,
			Hint:              "来自账号凭证文件缓存（登录时落盘或手写）；配置外部实时文件或推送 API 后会优先使用实时令牌",
		}
		applyDeviceTokenEnvelopeMeta(&st, acctTok, time.Time{}, now, maxAge)
		return st
	}

	// 5. 静态全局配置兜底（启用按号推送时，已知 uid 不回退静态全局配置；国际版不继承全局兜底）。
	if !isGlobal {
		if tok := strings.TrimSpace(c.DeviceToken); tok != "" && (!hasPerPush || uid == "") {
			st := DeviceTokenStatus{
				Mode:              "config",
				Source:            "config",
				Ready:             true,
				TokenPrefix:       maskDeviceTokenPrefix(tok),
				TokenLen:          len(tok),
				EffectivePlatform: defaultPlat,
			}
			applyDeviceTokenEnvelopeMeta(&st, tok, time.Time{}, now, maxAge)
			return st
		}
	}

	if isGlobal {
		return DeviceTokenStatus{
			Mode:              "none",
			Source:            "none",
			Ready:             false,
			EffectivePlatform: defaultPlat,
			Hint:              "国际版账号默认不附带全局外部设备令牌（避免混用国内版令牌；如需单独指定，可使用按号推送、按号目录或账号文件 device_token）",
		}
	}

	if hasPerPush && uid != "" {
		return DeviceTokenStatus{
			Mode:              "push_per_account",
			Source:            "push",
			Ready:             false,
			EffectivePlatform: defaultPlat,
			Hint:              "已启用按号推送，但尚未向该账号推送令牌（不会回退到静态全局配置）",
		}
	}
	if dtFile != "" {
		return DeviceTokenStatus{
			Mode:              "file",
			Source:            "file",
			Ready:             false,
			EffectivePlatform: defaultPlat,
			Hint:              "已配置 upstream.device_token_file，但当前文件不存在、为空或格式异常",
		}
	}
	return DeviceTokenStatus{
		Mode:              "none",
		Source:            "none",
		Ready:             false,
		EffectivePlatform: defaultPlat,
		Hint:              "当前未附带外部设备令牌（国内版调用稳定或国际版账号通常无需配置）",
	}
}

// RefreshDeviceToken 立即清除文件读取缓存并淘汰过期推送条目，返回最新脱敏状态。
func (c *Client) RefreshDeviceToken() DeviceTokenStatus {
	invalidateDeviceTokenFileCache()
	if c != nil {
		c.dtPushMu.Lock()
		c.purgeExpiredPushedLocked(time.Now())
		c.dtPushMu.Unlock()
	}
	return c.DeviceTokenStatus()
}

// loginEnvDeviceTokenWithProfile 读取登录专用环境变量 CODEBUDDY_LOGIN_DEVICE_TOKEN（直传）或
// CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE（文件路径，支持纯文本与完整实机画像 JSON）。
// 当环境变量显式提供但已超过 maxAge 时返回 agedOut=true，由调用方宁缺毋滥直接停发、绝不回落旧缓存；
// 两者均未设置或格式非法时返回空串，绝不伪造。
func loginEnvDeviceTokenWithProfile(maxAge time.Duration) (tok string, prof DeviceTokenProfile, agedOut bool) {
	now := time.Now()
	if raw := os.Getenv("CODEBUDDY_LOGIN_DEVICE_TOKEN"); strings.TrimSpace(raw) != "" {
		if t, p, err := parseDeviceTokenContentWithProfile(raw); err == nil {
			if _, _, expired := inspectDeviceTokenAge(t, time.Time{}, now, maxAge); expired {
				return "", DeviceTokenProfile{}, true
			}
			return t, p, false
		}
		return "", DeviceTokenProfile{}, false
	}
	if fp := strings.TrimSpace(os.Getenv("CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE")); fp != "" {
		t, p, mod, err := readDeviceTokenFileParsed(fp, deviceTokenFileMaxLen)
		if err == nil {
			if _, _, expired := inspectDeviceTokenAge(t, mod, now, maxAge); expired {
				return "", DeviceTokenProfile{}, true
			}
			return t, p, false
		}
	}
	return "", DeviceTokenProfile{}, false
}

// LoginDeviceToken 解析国内版 OAuth 登录链路与落盘用的 X-Device-Token（全链路统一 64 KiB 校验上限）。
// 国际版请调用 LoginDeviceTokenForRealm("global", uid)，避免混入国内版全局设备令牌。
func (c *Client) LoginDeviceToken(uid string) string {
	return c.LoginDeviceTokenForRealm("cn", uid)
}

// LoginDeviceTokenForRealm 按账号域解析 OAuth 登录链路与落盘用的 X-Device-Token：
//  1. 显式登录专用环境变量 CODEBUDDY_LOGIN_DEVICE_TOKEN / CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE（两域均尊重显式传参，超期直接停发）；
//  2. 国际版（realm="global"）：仅在 uid 非空时按该账号解析显式按号推送 / 按号目录 <uid>.txt，绝不回落全局单文件、全局推送或全局静态配置；
//  3. 国内版（cn / 空）：uid 非空时严格按该账号走五层隔离解析（命中按号推送 / 按号目录 <uid>.txt / 单文件 / 全局推送 / 静态兜底，
//     目录模式缺号、按号推送缺号或超期硬作废时绝不回落到 default.txt 或静态全局配置）；uid 为空（首次新号授权）时走无账号解析（支持目录 default.txt）。
//
// 全部为空或非法时返回空串（调用方不发 X-Device-Token，也不写入空键）。
func (c *Client) LoginDeviceTokenForRealm(realm, uid string) string {
	tok, _, _ := c.loginDeviceTokenWithProfile(realm, uid)
	return tok
}

func (c *Client) loginDeviceTokenWithProfile(realm, uid string) (tok string, prof DeviceTokenProfile, perAccount bool) {
	if t, p, agedOut := loginEnvDeviceTokenWithProfile(c.deviceTokenMaxAgeValue()); agedOut {
		return "", DeviceTokenProfile{}, false
	} else if t != "" {
		return t, p, true
	}
	if c == nil {
		return "", DeviceTokenProfile{}, false
	}
	uid = strings.TrimSpace(uid)
	if strings.EqualFold(strings.TrimSpace(realm), "global") {
		if uid == "" {
			return "", DeviceTokenProfile{}, false
		}
		a := loginRealmAuth("global")
		a.UID = uid
		return c.resolveDeviceTokenWithProfile(a)
	}
	if uid != "" {
		return c.resolveDeviceTokenWithProfile(&auth.Auth{UID: uid})
	}
	return c.resolveDeviceTokenWithProfile(nil)
}
