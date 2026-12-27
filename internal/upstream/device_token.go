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
)

// DeviceTokenStatus 设备令牌（X-Device-Token）的脱敏状态快照，供面板展示，绝不暴露完整正文。
type DeviceTokenStatus struct {
	Mode           string    `json:"mode,omitempty"`            // push_per_account / push_global / dir / file / config / none
	Source         string    `json:"source"`                    // push / file / config / none
	Ready          bool      `json:"ready"`                     // 当前是否已有可用令牌
	Stale          bool      `json:"stale,omitempty"`           // 动态来源是否已超过 5 分钟未更新
	TokenPrefix    string    `json:"token_prefix,omitempty"`    // 脱敏前缀，绝不返回完整原文
	TokenLen       int       `json:"token_len,omitempty"`       // 令牌字节长度
	UpdatedAt      time.Time `json:"updated_at,omitempty"`      // 最近更新时间（文件 mtime 或推送时刻）
	ExpiresAt      time.Time `json:"expires_at,omitempty"`      // 推送模式设置了 TTL 时的到期时间
	ActiveAccounts int       `json:"active_accounts,omitempty"` // 按号目录或按号推送下的有效账号数
	Hint           string    `json:"hint,omitempty"`            // 简短接入或状态提示
}

type pushedDeviceToken struct {
	Token     string
	UpdatedAt time.Time
	ExpiresAt time.Time // 零值表示不设硬过期，仅在面板按 5 分钟阈值提示陈旧
}

func (e pushedDeviceToken) expired(now time.Time) bool {
	return !e.ExpiresAt.IsZero() && !now.Before(e.ExpiresAt)
}

type dtFileEntry struct {
	token   string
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

// readDeviceTokenSource 按 path 是文件还是目录解析设备令牌：
//   - 目录：非空 uid 优先读 <dir>/<uid>.txt，其次 <dir>/<uid>，对应文件缺失即返回空串、绝不跨号兜底；
//     仅当 uid 为空（如未绑定账号的只读探测或登录发起）时读取显式 default.txt；
//   - 普通文件：直接热读该文件。
func readDeviceTokenSource(path, uid string) (string, time.Time) {
	if path == "" {
		return "", time.Time{}
	}
	if !isDeviceTokenDir(path) {
		return readDeviceTokenFileWithInfo(path)
	}
	if strings.TrimSpace(uid) != "" {
		safe := SanitizeDeviceTokenUID(uid)
		if safe == "" {
			return "", time.Time{}
		}
		for _, name := range []string{safe + ".txt", safe} {
			if tok, mt := readDeviceTokenFileWithInfo(filepath.Join(path, name)); tok != "" {
				return tok, mt
			}
		}
		return "", time.Time{}
	}
	return readDeviceTokenFileWithInfo(filepath.Join(path, "default.txt"))
}

// isAccountTokenFilename 判断目录模式下文件名是否为合法账号令牌文件（过滤临时文件、README 与 default.txt）。
func isAccountTokenFilename(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".tmp") {
		return false
	}
	lower := strings.ToLower(name)
	if lower == "default.txt" || strings.HasPrefix(lower, "readme") {
		return false
	}
	base := name
	if strings.HasSuffix(lower, ".txt") {
		base = name[:len(name)-4]
	} else if strings.Contains(name, ".") {
		return false
	}
	return SanitizeDeviceTokenUID(base) != ""
}

// inspectDeviceTokenDir 统计按号外部供票目录中有效账号令牌文件的数量与最新修改时间（脱敏展示用）。
func inspectDeviceTokenDir(dir string) (count int, latestTok string, latestMod time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, "", time.Time{}
	}
	for _, e := range entries {
		if e.IsDir() || !isAccountTokenFilename(e.Name()) {
			continue
		}
		tok, mt := readDeviceTokenFileWithInfo(filepath.Join(dir, e.Name()))
		if tok == "" {
			continue
		}
		count++
		if mt.After(latestMod) || latestTok == "" {
			latestMod = mt
			latestTok = tok
		}
	}
	return count, latestTok, latestMod
}

func readDeviceTokenFileWithInfo(path string) (string, time.Time) {
	if path == "" {
		return "", time.Time{}
	}
	dtFileCache.mu.Lock()
	defer dtFileCache.mu.Unlock()
	now := time.Now()
	if ent, ok := dtFileCache.entries[path]; ok && !ent.readAt.IsZero() && now.Sub(ent.readAt) < deviceTokenFileTTL {
		return ent.token, ent.modTime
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
	tok, modTime, err := readTrimmedFileWithModTime(path, deviceTokenFileMaxLen)
	ent := &dtFileEntry{readAt: now}
	if err != nil {
		ent.lastErr = err
		dtFileCache.entries[path] = ent
		return "", time.Time{}
	}
	ent.token = tok
	ent.modTime = modTime
	dtFileCache.entries[path] = ent
	return tok, modTime
}

// readTrimmedFile 读文件并 trim 首尾空白，超过 maxLen 或含控制字符返回错误。
func readTrimmedFile(path string, maxLen int) (string, error) {
	tok, _, err := readTrimmedFileWithModTime(path, maxLen)
	return tok, err
}

func readTrimmedFileWithModTime(path string, maxLen int) (string, time.Time, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", time.Time{}, err
	}
	if info.IsDir() {
		return "", time.Time{}, os.ErrInvalid
	}
	if info.Size() > int64(maxLen) {
		return "", time.Time{}, errDeviceTokenTooLarge
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", time.Time{}, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "", info.ModTime(), nil
	}
	tok, err := ValidateDeviceToken(trimmed)
	if err != nil {
		return "", time.Time{}, err
	}
	return tok, info.ModTime(), nil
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
	if c == nil {
		return DeviceTokenStatus{Source: "none"}, errors.New("upstream client unavailable")
	}
	cleanTok, err := ValidateDeviceToken(token)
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

// resolvePushedDeviceToken 解析内存推送令牌，同时返回当前是否处于按号推送模式（便于阻止回落到全局静态配置）。
func (c *Client) resolvePushedDeviceToken(uid string) (perAccountTok, globalTok string, hasPerAccount bool) {
	if c == nil {
		return "", "", false
	}
	now := time.Now()
	c.dtPushMu.Lock()
	defer c.dtPushMu.Unlock()
	c.purgeExpiredPushedLocked(now)
	hasPerAccount = len(c.dtPushByUID) > 0
	if safe := SanitizeDeviceTokenUID(uid); safe != "" {
		if ent, ok := c.dtPushByUID[safe]; ok {
			perAccountTok = ent.Token
		}
	}
	if c.dtPushGlobal != nil {
		globalTok = c.dtPushGlobal.Token
	}
	return perAccountTok, globalTok, hasPerAccount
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

	if pushCount > 0 {
		return DeviceTokenStatus{
			Mode:           "push_per_account",
			Source:         "push",
			Ready:          true,
			Stale:          !latestPush.UpdatedAt.IsZero() && now.Sub(latestPush.UpdatedAt) > deviceTokenStaleAfter,
			TokenPrefix:    maskDeviceTokenPrefix(latestPush.Token),
			TokenLen:       len(latestPush.Token),
			UpdatedAt:      latestPush.UpdatedAt,
			ExpiresAt:      latestPush.ExpiresAt,
			ActiveAccounts: pushCount,
		}
	}

	// 2. 外部目录或单文件。
	if dtFile != "" {
		if isDeviceTokenDir(dtFile) {
			count, latestTok, latestMod := inspectDeviceTokenDir(dtFile)
			if count > 0 {
				return DeviceTokenStatus{
					Mode:           "dir",
					Source:         "file",
					Ready:          true,
					Stale:          !latestMod.IsZero() && now.Sub(latestMod) > deviceTokenStaleAfter,
					TokenPrefix:    maskDeviceTokenPrefix(latestTok),
					TokenLen:       len(latestTok),
					UpdatedAt:      latestMod,
					ActiveAccounts: count,
				}
			}
			if defTok, defMod := readDeviceTokenFileWithInfo(filepath.Join(dtFile, "default.txt")); defTok != "" {
				return DeviceTokenStatus{
					Mode:        "dir",
					Source:      "file",
					Ready:       true,
					Stale:       !defMod.IsZero() && now.Sub(defMod) > deviceTokenStaleAfter,
					TokenPrefix: maskDeviceTokenPrefix(defTok),
					TokenLen:    len(defTok),
					UpdatedAt:   defMod,
					Hint:        "当前仅检测到 default.txt，建议按 <uid>.txt 为每个账号独立提供令牌",
				}
			}
			return DeviceTokenStatus{
				Mode:   "dir",
				Source: "file",
				Ready:  false,
				Hint:   "按号目录已配置，但尚未检测到有效的 <uid>.txt 令牌文件",
			}
		}
		if tok, mod := readDeviceTokenFileWithInfo(dtFile); tok != "" {
			return DeviceTokenStatus{
				Mode:        "file",
				Source:      "file",
				Ready:       true,
				Stale:       !mod.IsZero() && now.Sub(mod) > deviceTokenStaleAfter,
				TokenPrefix: maskDeviceTokenPrefix(tok),
				TokenLen:    len(tok),
				UpdatedAt:   mod,
			}
		}
	}

	// 3. 全局 HTTP 推送。
	if hasGlobalPush {
		return DeviceTokenStatus{
			Mode:        "push_global",
			Source:      "push",
			Ready:       true,
			Stale:       !globalPush.UpdatedAt.IsZero() && now.Sub(globalPush.UpdatedAt) > deviceTokenStaleAfter,
			TokenPrefix: maskDeviceTokenPrefix(globalPush.Token),
			TokenLen:    len(globalPush.Token),
			UpdatedAt:   globalPush.UpdatedAt,
			ExpiresAt:   globalPush.ExpiresAt,
		}
	}

	// 4. 静态配置兜底。
	if tok := strings.TrimSpace(c.DeviceToken); tok != "" {
		return DeviceTokenStatus{
			Mode:        "config",
			Source:      "config",
			Ready:       true,
			TokenPrefix: maskDeviceTokenPrefix(tok),
			TokenLen:    len(tok),
		}
	}

	hint := "可选：通过 upstream.device_token_file（单文件或按号目录）或面板推送 API 注入外部设备令牌"
	if dtFile != "" {
		hint = "已配置 upstream.device_token_file，但当前文件不存在、为空或格式异常"
	}
	return DeviceTokenStatus{
		Mode:   "none",
		Source: "none",
		Ready:  false,
		Hint:   hint,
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
	if a != nil {
		uid = a.UID
		acctTok = strings.TrimSpace(a.DeviceToken)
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

	// 1. 按号 HTTP 推送。
	if hasPerForUID && perPush.Token != "" {
		return DeviceTokenStatus{
			Mode:        "push_per_account",
			Source:      "push",
			Ready:       true,
			Stale:       !perPush.UpdatedAt.IsZero() && now.Sub(perPush.UpdatedAt) > deviceTokenStaleAfter,
			TokenPrefix: maskDeviceTokenPrefix(perPush.Token),
			TokenLen:    len(perPush.Token),
			UpdatedAt:   perPush.UpdatedAt,
			ExpiresAt:   perPush.ExpiresAt,
		}
	}

	// 2. 外部按号目录或单文件。
	if dtFile != "" {
		if isDeviceTokenDir(dtFile) {
			if tok, mod := readDeviceTokenSource(dtFile, uid); tok != "" {
				return DeviceTokenStatus{
					Mode:        "dir",
					Source:      "file",
					Ready:       true,
					Stale:       !mod.IsZero() && now.Sub(mod) > deviceTokenStaleAfter,
					TokenPrefix: maskDeviceTokenPrefix(tok),
					TokenLen:    len(tok),
					UpdatedAt:   mod,
				}
			}
			return DeviceTokenStatus{
				Mode:   "dir",
				Source: "file",
				Ready:  false,
				Hint:   "按号目录模式未检测到该账号的 <uid>.txt（严格隔离，不会回退到其他来源）",
			}
		}
		if tok, mod := readDeviceTokenSource(dtFile, uid); tok != "" {
			return DeviceTokenStatus{
				Mode:        "file",
				Source:      "file",
				Ready:       true,
				Stale:       !mod.IsZero() && now.Sub(mod) > deviceTokenStaleAfter,
				TokenPrefix: maskDeviceTokenPrefix(tok),
				TokenLen:    len(tok),
				UpdatedAt:   mod,
			}
		}
	}

	// 3. 全局 HTTP 推送。
	if hasGlobalPush && globalPush.Token != "" {
		return DeviceTokenStatus{
			Mode:        "push_global",
			Source:      "push",
			Ready:       true,
			Stale:       !globalPush.UpdatedAt.IsZero() && now.Sub(globalPush.UpdatedAt) > deviceTokenStaleAfter,
			TokenPrefix: maskDeviceTokenPrefix(globalPush.Token),
			TokenLen:    len(globalPush.Token),
			UpdatedAt:   globalPush.UpdatedAt,
			ExpiresAt:   globalPush.ExpiresAt,
		}
	}

	// 4. 账号凭证文件缓存的 device_token。
	if acctTok != "" {
		return DeviceTokenStatus{
			Mode:        "account_file",
			Source:      "account",
			Ready:       true,
			TokenPrefix: maskDeviceTokenPrefix(acctTok),
			TokenLen:    len(acctTok),
			Hint:        "来自账号凭证文件缓存（登录时落盘或手写）；配置外部实时文件或推送 API 后会优先使用实时令牌",
		}
	}

	// 5. 静态全局配置兜底（启用按号推送时，已知 uid 不回退静态全局配置）。
	if tok := strings.TrimSpace(c.DeviceToken); tok != "" && (!hasPerPush || uid == "") {
		return DeviceTokenStatus{
			Mode:        "config",
			Source:      "config",
			Ready:       true,
			TokenPrefix: maskDeviceTokenPrefix(tok),
			TokenLen:    len(tok),
		}
	}

	if hasPerPush && uid != "" {
		return DeviceTokenStatus{
			Mode:   "push_per_account",
			Source: "push",
			Ready:  false,
			Hint:   "已启用按号推送，但尚未向该账号推送令牌（不会回退到静态全局配置）",
		}
	}
	if dtFile != "" {
		return DeviceTokenStatus{
			Mode:   "file",
			Source: "file",
			Ready:  false,
			Hint:   "已配置 upstream.device_token_file，但当前文件不存在、为空或格式异常",
		}
	}
	return DeviceTokenStatus{
		Mode:   "none",
		Source: "none",
		Ready:  false,
		Hint:   "当前未附带外部设备令牌（国内版调用稳定或国际版账号通常无需配置）",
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

// loginEnvDeviceToken 读取登录专用环境变量 CODEBUDDY_LOGIN_DEVICE_TOKEN（直传）或
// CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE（文件路径，64 KiB 上限、拒绝控制字符）。
// 两者均未设置或格式非法时返回空串，绝不伪造。
func loginEnvDeviceToken() string {
	if raw := os.Getenv("CODEBUDDY_LOGIN_DEVICE_TOKEN"); strings.TrimSpace(raw) != "" {
		if tok, err := ValidateDeviceToken(raw); err == nil {
			return tok
		}
		return ""
	}
	if fp := strings.TrimSpace(os.Getenv("CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE")); fp != "" {
		tok, _, err := readTrimmedFileWithModTime(fp, deviceTokenFileMaxLen)
		if err == nil {
			return tok
		}
	}
	return ""
}

// LoginDeviceToken 解析 OAuth 登录链路与落盘用的 X-Device-Token（全链路统一 64 KiB 校验上限）：
//  1. 环境变量 CODEBUDDY_LOGIN_DEVICE_TOKEN / CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE；
//  2. 若 uid 非空，按账号解析实时源（按号推送 > 按号目录/单文件 > 全局推送 > 全局静态配置）；
//  3. 回落无账号解析（单文件 / 按号目录 default.txt / 全局推送 / 全局静态配置）。
//
// 全部为空或非法时返回空串（调用方不发 X-Device-Token，也不写入空键）。
func (c *Client) LoginDeviceToken(uid string) string {
	if tok := loginEnvDeviceToken(); tok != "" {
		return tok
	}
	if c == nil {
		return ""
	}
	if uid != "" {
		if tok := c.resolveDeviceToken(&auth.Auth{UID: uid}); tok != "" {
			return tok
		}
	}
	return c.resolveDeviceToken(nil)
}
