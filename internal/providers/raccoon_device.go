// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
	"golang.org/x/net/http/httpguts"
)

const (
	raccoonDefaultBase   = "https://xiaohuanxiong.com"
	raccoonClientVersion = "1.3.2"
	raccoonClientName    = "@raccoon/office-desktop"
	raccoonClientChannel = "official"
	raccoonAgentUA       = "AsyncOpenAI/Python 2.8.0"
	raccoonAgentSDKVer   = "2.8.0"
	raccoonAgentPyVer    = "3.12.16"
	raccoonDefaultTitle  = "Box-Agent"
	raccoonMobileVersion = "1.1.4"
	raccoonMobileAppID   = "com.xiaohuanxiong.office"
	raccoonMobileUA      = "Mozilla/5.0 (Linux; Android 15; Pixel 9 Build/AP3A.241005.015; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/131.0.6778.200 Mobile Safari/537.36"
)

// RaccoonRewardStatus 记录商汤小浣熊一次性登录奖励（移动端/桌面端）的领取状态。
type RaccoonRewardStatus struct {
	Status    string    `json:"status"`              // granted / already_granted / failed
	Points    int       `json:"points,omitempty"`    // 本次新发放积分数
	Source    string    `json:"source,omitempty"`    // mobile_login / desktop_login
	ExpireAt  string    `json:"expire_at,omitempty"` // 官方返回的过期时间字符串
	CheckedAt time.Time `json:"checked_at"`          // 最近尝试时间
	Message   string    `json:"message,omitempty"`   // 面向面板展示的简短说明
}

// ensureRaccoonDeviceProfile 为小浣熊账号补齐稳定的一号一设备画像。
// 已有持久化 DeviceID / OS / OSVersion / Hostname / Arch 均保持原值，绝不覆盖。
func ensureRaccoonDeviceProfile(c Credential) Credential {
	if _, err := uuid.Parse(strings.TrimSpace(c.DeviceID)); err != nil {
		c.DeviceID = uuid.NewString()
	} else {
		c.DeviceID = strings.TrimSpace(c.DeviceID)
	}
	osName := strings.ToLower(strings.TrimSpace(c.MachineOS))
	switch osName {
	case "linux", "windows", "macos":
	case "darwin":
		osName = "macos"
	case "win32":
		osName = "windows"
	default:
		osName = "linux"
	}
	c.MachineOS = osName

	arch := strings.ToLower(strings.TrimSpace(c.MachineType))
	if arch != "arm64" && arch != "x64" {
		arch = "x64"
	}
	c.MachineType = arch

	if strings.TrimSpace(c.OSVersion) == "" {
		switch osName {
		case "windows":
			c.OSVersion = "10.0.22631"
		case "macos":
			c.OSVersion = "14.5.0"
		default:
			c.OSVersion = "6.12.0"
		}
	}
	if strings.TrimSpace(c.MachineHostname) == "" {
		short := strings.ReplaceAll(c.DeviceID, "-", "")
		if len(short) > 8 {
			short = short[:8]
		}
		c.MachineHostname = "raccoon-" + short
	}
	if strings.TrimSpace(c.OrgCode) == "personal" {
		c.OrgCode = ""
	}
	return c
}

// preserveRaccoonDeviceProfile 在重导入或重授权已有小浣熊账号时保留原有持久化设备画像。
// 当 keepOrg 为 false（例如刚经 user_info 核验最新 office_identity）时不把旧 OrgCode 写回个人号。
func preserveRaccoonDeviceProfile(inCred, existing, current Credential, keepOrg bool) Credential {
	if strings.TrimSpace(inCred.DeviceID) == "" && strings.TrimSpace(existing.DeviceID) != "" {
		current.DeviceID = existing.DeviceID
	}
	if strings.TrimSpace(inCred.MachineOS) == "" && strings.TrimSpace(existing.MachineOS) != "" {
		current.MachineOS = existing.MachineOS
	}
	if strings.TrimSpace(inCred.MachineType) == "" && strings.TrimSpace(existing.MachineType) != "" {
		current.MachineType = existing.MachineType
	}
	if strings.TrimSpace(inCred.OSVersion) == "" && strings.TrimSpace(existing.OSVersion) != "" {
		current.OSVersion = existing.OSVersion
	}
	if strings.TrimSpace(inCred.MachineHostname) == "" && strings.TrimSpace(existing.MachineHostname) != "" {
		current.MachineHostname = existing.MachineHostname
	}
	if keepOrg && strings.TrimSpace(inCred.OrgCode) == "" && strings.TrimSpace(current.OrgCode) == "" {
		current.OrgCode = existing.OrgCode
	}
	if strings.TrimSpace(inCred.TrustedDeviceID) == "" && strings.TrimSpace(current.TrustedDeviceID) == "" && current.DeviceID == existing.DeviceID {
		current.TrustedDeviceID = existing.TrustedDeviceID
	}
	return ensureRaccoonDeviceProfile(current)
}

// raccoonDesktopPlatform 返回 Electron 管理接口与可信设备绑定使用的平台名（不带架构后缀）。
func raccoonDesktopPlatform(c Credential) string {
	c = ensureRaccoonDeviceProfile(c)
	return "desktop-" + c.MachineOS
}

// raccoonAgentPlatform 返回内置 box-agent-acp 推理请求使用的平台名（带架构后缀）。
func raccoonAgentPlatform(c Credential) string {
	c = ensureRaccoonDeviceProfile(c)
	return "desktop-" + c.MachineOS + "-" + c.MachineType
}

// raccoonStainlessOS 将账号设备 OS 映射为 Python openai SDK 的 X-Stainless-OS 取值。
func raccoonStainlessOS(c Credential) string {
	switch ensureRaccoonDeviceProfile(c).MachineOS {
	case "windows":
		return "Windows"
	case "macos":
		return "MacOS"
	default:
		return "Linux"
	}
}

// raccoonJWTExpiry 解析 JWT payload 中的 exp 字段（Unix 秒）；非法或缺失返回 0。
func raccoonJWTExpiry(tok string) int64 {
	parts := strings.Split(strings.TrimSpace(tok), ".")
	if len(parts) < 2 {
		return 0
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil || claims.Exp <= 0 {
		return 0
	}
	return claims.Exp
}

// isRaccoonIAMToken 按官方 iamToken.js 规则判断是否为企业 IAM 不可刷新令牌。
// 同时防卫性识别显式 iam_ 前缀令牌。
func isRaccoonIAMToken(tok string) bool {
	trimmed := strings.TrimSpace(tok)
	if strings.HasPrefix(trimmed, "iam_") {
		return true
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) < 2 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims struct {
		Iss string `json:"iss"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		return false
	}
	return strings.HasSuffix(strings.TrimRight(claims.Iss, "/"), "/iam")
}

// formatRaccoonSessionID 将会话标识格式化为官方 box-agent 的 acp-v1-<base64(uuid)> 形态。
func formatRaccoonSessionID(session string) string {
	s := strings.TrimSpace(session)
	if strings.HasPrefix(s, "acp-v1-") && len(s) > 12 && httpguts.ValidHeaderFieldValue(s) {
		return s
	}
	var id uuid.UUID
	if s == "" {
		id = uuid.New()
	} else {
		sum := sha256.Sum256([]byte("raccoon-session:" + s))
		copy(id[:], sum[:16])
		id[6] = (id[6] & 0x0f) | 0x40
		id[8] = (id[8] & 0x3f) | 0x80
	}
	return "acp-v1-" + base64.StdEncoding.EncodeToString([]byte(id.String()))
}

func raccoonOrgCode(c Credential) string {
	org := strings.TrimSpace(c.OrgCode)
	if org == "" || org == "personal" {
		return ""
	}
	return org
}

// raccoonDesktopHeaders 构造官方 Electron 41 主进程（Node 24 undici）业务请求头。
func raccoonDesktopHeaders(token, orgCode string, withJSON bool) http.Header {
	h := http.Header{}
	if withJSON {
		h.Set("Content-Type", "application/json")
	}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	if org := strings.TrimSpace(orgCode); org != "" && org != "personal" {
		h.Set("X-Org-Code", org)
	}
	return h
}

// raccoonTrustedDeviceHeaders 构造可信设备绑定与心跳请求头（严格对齐 desktopTrustedDeviceApi.js）。
func raccoonTrustedDeviceHeaders(c Credential) http.Header {
	c = ensureRaccoonDeviceProfile(c)
	h := http.Header{}
	h.Set("Authorization", "Bearer "+c.AccessToken)
	h.Set("Content-Type", "application/json")
	h.Set("X-Client-Platform", raccoonDesktopPlatform(c))
	h.Set("X-Client-Device-ID", c.DeviceID)
	h.Set("X-Client-Version", raccoonClientVersion)
	h.Set("X-Request-Id", uuid.NewString())
	return h
}

// raccoonDesktopGrantHeaders 构造桌面端首次登录积分发放请求头（显式带 v 前缀版本号）。
func raccoonDesktopGrantHeaders(c Credential) http.Header {
	c = ensureRaccoonDeviceProfile(c)
	h := http.Header{}
	h.Set("Authorization", "Bearer "+c.AccessToken)
	h.Set("X-Client-Platform", raccoonDesktopPlatform(c))
	h.Set("X-Client-Version", "v"+raccoonClientVersion)
	if org := raccoonOrgCode(c); org != "" {
		h.Set("X-Org-Code", org)
	}
	return h
}

// raccoonMobileGrantHeaders 构造官方 Android 1.1.4 Capacitor WebView 移动端登录积分发放请求头。
func raccoonMobileGrantHeaders(c Credential, installUUID string) http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+c.AccessToken)
	h.Set("Content-Type", "application/json")
	h.Set("X-Client-Platform", "app-android")
	h.Set("X-Client-Version", "v"+raccoonMobileVersion)
	h.Set("X-Client-Device-ID", installUUID)
	h.Set("X-Raccoon-Language", "zh")
	if org := raccoonOrgCode(c); org != "" {
		h.Set("X-Org-Code", org)
	}
	h.Set("User-Agent", raccoonMobileUA)
	h.Set("Accept", "*/*")
	h.Set("Origin", "https://localhost")
	h.Set("X-Requested-With", raccoonMobileAppID)
	h.Set("Sec-Fetch-Site", "cross-site")
	h.Set("Sec-Fetch-Mode", "cors")
	h.Set("Sec-Fetch-Dest", "empty")
	h.Set("Referer", "https://localhost/")
	h.Set("Accept-Encoding", "gzip, deflate, br")
	h.Set("Accept-Language", "zh-CN,zh;q=0.9,en-US;q=0.8,en;q=0.7")
	return h
}

// raccoonAgentHeaders 构造官方 box-agent-acp v1.0.8 推理请求头（由 ProfileRaccoonAgent 保持线序与原始大小写）。
func raccoonAgentHeaders(c Credential, sessionID, turnID string) http.Header {
	c = ensureRaccoonDeviceProfile(c)
	h := http.Header{}
	h.Set("Accept-Encoding", "gzip, deflate")
	h.Set("Connection", "keep-alive")
	h.Set("Accept", "application/json")
	h.Set("Content-Type", "application/json")
	h.Set("User-Agent", raccoonAgentUA)
	h.Set("X-Stainless-Lang", "python")
	h.Set("X-Stainless-Package-Version", raccoonAgentSDKVer)
	h.Set("X-Stainless-OS", raccoonStainlessOS(c))
	h.Set("X-Stainless-Arch", c.MachineType)
	h.Set("X-Stainless-Runtime", "CPython")
	h.Set("X-Stainless-Runtime-Version", raccoonAgentPyVer)
	h.Set("Authorization", "Bearer "+c.AccessToken)
	h.Set("X-Stainless-Async", "async:asyncio")
	h.Set("X-RACCOON-Session-ID", sessionID)
	h.Set("X-RACCOON-Turn-ID", turnID)
	h.Set("X-RACCOON-Title", raccoonDefaultTitle)
	if org := raccoonOrgCode(c); org != "" {
		h.Set("X-Org-Code", org)
	}
	h.Set("x-client-name", raccoonClientName)
	h.Set("x-client-platform", raccoonAgentPlatform(c))
	h.Set("x-client-version", "v"+raccoonClientVersion)
	h.Set("x-client-os-version", c.OSVersion)
	h.Set("x-client-channel", raccoonClientChannel)
	h.Set("X-Stainless-Raw-Response", "true")
	h.Set("x-stainless-retry-count", "0")
	h.Set("x-stainless-read-timeout", "1200.0")
	return h
}

func (r *Raccoon) bindCurrentDevice(ctx context.Context, c Credential) (string, error) {
	c = ensureRaccoonDeviceProfile(c)
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileRaccoonDesktop)
	body := map[string]any{
		"client_device_id_source": "unknown",
		"client_device_id":        c.DeviceID,
		"client_platform":         raccoonDesktopPlatform(c),
		"client_version":          raccoonClientVersion,
		"device_name":             c.MachineHostname,
		"os":                      c.MachineOS,
		"os_version":              c.OSVersion,
		"application":             "desktop",
		"push_permission":         "unknown",
	}
	root, err := jsonRequest(ctx, r.HTTP, "POST", r.base()+"/api/web/auth/v1/devices_current_bind", body, raccoonTrustedDeviceHeaders(c))
	if err != nil {
		return "", fmt.Errorf("小浣熊绑定可信设备: %w", err)
	}
	deviceID := strings.TrimSpace(text(object(root["data"])["device_id"]))
	if deviceID == "" {
		return "", errors.New("小浣熊绑定可信设备响应缺少 device_id")
	}
	return deviceID, nil
}

func (r *Raccoon) deviceHeartbeat(ctx context.Context, c Credential) error {
	c = ensureRaccoonDeviceProfile(c)
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileRaccoonDesktop)
	_, err := jsonRequest(ctx, r.HTTP, "POST", r.base()+"/api/web/auth/v1/devices_current_heartbeat", nil, raccoonTrustedDeviceHeaders(c))
	if err != nil {
		return fmt.Errorf("小浣熊可信设备心跳: %w", err)
	}
	return nil
}

func (r *Raccoon) grantDesktopLoginPoints(ctx context.Context, c Credential) (RaccoonRewardStatus, error) {
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileRaccoonDesktop)
	now := time.Now()
	root, err := jsonRequest(ctx, r.HTTP, "POST", r.base()+"/api/web/desktop/v1/login/points/grant", nil, raccoonDesktopGrantHeaders(c))
	if err != nil {
		return RaccoonRewardStatus{Status: "failed", Source: "desktop_login", CheckedAt: now, Message: err.Error()}, err
	}
	return parseRaccoonPointsGrant(root, "desktop_login", now), nil
}

func (r *Raccoon) grantMobileLoginPoints(ctx context.Context, c Credential) (RaccoonRewardStatus, error) {
	// 使用独立 install-uuid，绝不修改该账号已绑定的桌面端 DeviceID 与可信设备会话。
	installUUID := uuid.NewString()
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileRaccoonDesktop)
	now := time.Now()
	root, err := jsonRequest(ctx, r.HTTP, "POST", r.base()+"/api/web/mobile/v1/login/points/grant", nil, raccoonMobileGrantHeaders(c, installUUID))
	if err != nil {
		return RaccoonRewardStatus{Status: "failed", Source: "mobile_login", CheckedAt: now, Message: err.Error()}, err
	}
	return parseRaccoonPointsGrant(root, "mobile_login", now), nil
}

func parseRaccoonPointsGrant(root map[string]any, fallbackSource string, now time.Time) RaccoonRewardStatus {
	data := object(root["data"])
	granted, _ := data["granted"].(bool)
	popup := object(data["popup"])
	source := strings.TrimSpace(text(popup["source"]))
	if source == "" {
		source = fallbackSource
	}
	points := int(number(popup["points"]))
	expireAt := strings.TrimSpace(text(popup["expire_at"]))
	if granted {
		msg := "已发放奖励积分"
		if points > 0 {
			msg = fmt.Sprintf("已领取 +%d 积分", points)
		}
		return RaccoonRewardStatus{
			Status:    "granted",
			Points:    points,
			Source:    source,
			ExpireAt:  expireAt,
			CheckedAt: now,
			Message:   msg,
		}
	}
	return RaccoonRewardStatus{
		Status:    "already_granted",
		Source:    source,
		CheckedAt: now,
		Message:   "奖励已领取或当前账号不符合发放条件",
	}
}
