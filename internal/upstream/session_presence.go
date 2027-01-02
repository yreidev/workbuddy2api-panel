// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// session_presence.go 桌面端 5.13.x / 5.14.1 会话生命周期接口：
//   - POST /v2/plugin/auth/sessions/report    登录后上报当前设备会话（空体，携带 device-report 四头）
//   - POST /v2/plugin/auth/sessions/heartbeat 定期会话心跳（空体，不携带 device-report 头，读取 next_heartbeat_seconds）
//   - GET  /v2/plugin/auth/sessions/status    刷新被拒后只读探测服务端吊销状态（reason: "session_revoked"、title/content/revokedAt）
//
// 依据：官方桌面端 5.13.2 / 5.14.1 静态解包（docs/official-client.md）与社区 5.13.2 样本观测。
// 三个接口均不自动触发 RefreshAfter401，避免把会话保活/状态探测演变成意外轮换一次性 refreshToken。
// 外部 X-Device-Token 仅在用户已配置实时或静态来源时按需附带，未配置时优雅省略、绝不伪造。
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/session"
)

const (
	sessionReportPath    = "/v2/plugin/auth/sessions/report"
	sessionHeartbeatPath = "/v2/plugin/auth/sessions/heartbeat"
	sessionStatusPath    = "/v2/plugin/auth/sessions/status"

	sessionHeartbeatMinSeconds = 10
	sessionHeartbeatMaxSeconds = 3600

	sessionRevokedTitleMaxRunes   = 120
	sessionRevokedContentMaxRunes = 400
)

// sessionPresenceTimeout 与 sessionStatusTimeout 独立包级变量便于单测缩短。
var (
	sessionPresenceTimeout = 15 * time.Second
	sessionStatusTimeout   = 8 * time.Second
)

// SessionHeartbeatResult 一次 sessions/heartbeat 的解析结果。
type SessionHeartbeatResult struct {
	// NextHeartbeatSeconds 上游返回的建议间隔（秒）；0 表示上游未返回该字段。
	NextHeartbeatSeconds int
	// NextInterval 夹逼至官方区间 [10s, 3600s] 后的下次心跳间隔；0 表示上游未提供，由调度器沿用配置间隔。
	NextInterval time.Duration
}

// SessionStatusResult 一次 GET /v2/plugin/auth/sessions/status 的只读探测结果（脱敏，不含令牌）。
type SessionStatusResult struct {
	Revoked    bool      `json:"revoked"`
	Reason     string    `json:"reason,omitempty"`
	Title      string    `json:"title,omitempty"`
	Content    string    `json:"content,omitempty"`
	RevokedAt  time.Time `json:"revoked_at,omitempty"`
	HTTPStatus int       `json:"http_status,omitempty"`
}

// sessionPresenceHeaders 对齐官方 SessionPresenceService / DeviceSyncService / SessionRevokedGate 的出站头：
//   - 基础头：Accept、Accept-Encoding、X-Request-ID（32 hex）、User-Agent（axios/1.16.1，除非 user_agent 覆盖或 SaaS 旧行为）、
//     Authorization、X-Domain、X-Client-* 与（配置非空时的）X-Device-Token；
//   - withDeviceReport=true（仅 /sessions/report）：另附 X-Device-Id、X-Channel-Device-Id、X-Device-Name、X-Client-Platform-Version。
//   - /sessions/heartbeat 与 /sessions/status 绝不附带 device-report 四头，对齐官方正则路由。
func (c *Client) sessionPresenceHeaders(req *http.Request, a *auth.Auth, withDeviceReport bool) {
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Encoding", acceptEncodingAxios)
	req.Header.Set("X-Request-ID", session.NewMessageID())
	switch {
	case c != nil && c.UserAgent != "":
		req.Header.Set("User-Agent", c.UserAgent)
	case c.attributionClientName() != "SaaS":
		req.Header.Set("User-Agent", axiosUserAgent)
	}
	if at := a.AccessTokenValue(); at != "" {
		req.Header.Set("Authorization", "Bearer "+at)
	}
	if d := chatDomain(a); d != "" {
		req.Header.Set("X-Domain", d)
	}
	id := c.resolveAccountDeviceIdentity(a)
	c.injectClientIdentityForPlatform(req, a, id.Profile.Platform)
	if id.Token != "" {
		req.Header.Set("X-Device-Token", id.Token)
	}
	if withDeviceReport && c.attributionClientName() != "SaaS" {
		if id.DeviceID != "" {
			req.Header.Set("X-Device-Id", id.DeviceID)
		}
		if id.ChannelDeviceID != "" {
			req.Header.Set("X-Channel-Device-Id", id.ChannelDeviceID)
		}
		if name := encodeDeviceNameHeader(id.Profile.DeviceName); name != "" {
			req.Header.Set("X-Device-Name", name)
		}
		if pv := id.Profile.platformVersion(); pv != "" {
			req.Header.Set("X-Client-Platform-Version", pv)
		}
	}
}

func (c *Client) sessionHTTPClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// withBoundedTimeout 在调用方未设更紧截止时叠加默认超时。
func withBoundedTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		return ctx, func() {}
	}
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= timeout {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

func (c *Client) doSessionRequest(ctx context.Context, a *auth.Auth, method, path string, withDeviceReport bool, timeout time.Duration) (status int, raw []byte, err error) {
	if a == nil {
		return 0, nil, fmt.Errorf("nil auth")
	}
	if strings.TrimSpace(a.AccessTokenValue()) == "" {
		return 0, nil, fmt.Errorf("empty access token")
	}
	reqCtx, cancel := withBoundedTimeout(ctx, timeout)
	defer cancel()

	req, err := newAccountRequest(withWorkBuddyWire(reqCtx, c.desktopWireKind(wbWireAxiosDirect)), a, method, c.chatBase(a)+path, nil)
	if err != nil {
		return 0, nil, err
	}
	c.sessionPresenceHeaders(req, a, withDeviceReport)

	resp, err := doDecoded(c.sessionHTTPClient(), req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read body: %w", err)
	}
	return resp.StatusCode, raw, nil
}

func classifySessionHTTPError(status int, raw []byte) *Error {
	kind := Classify(status, string(raw))
	if kind == ErrNone && status >= 400 {
		if status >= 500 {
			kind = ErrServer
		} else {
			kind = ErrClient
		}
	}
	ue := &Error{Kind: kind, Status: status, Msg: truncate(string(raw), 200)}
	var body struct {
		Code json.Number `json:"code"`
		Msg  string      `json:"msg"`
	}
	if json.Unmarshal(raw, &body) == nil {
		if code, err := strconv.Atoi(body.Code.String()); err == nil {
			ue.Code = code
		}
		ue.businessMsg = body.Msg
	}
	return ue
}

// checkOptionalEnvelope 检查 2xx 响应是否包含非零业务错误码；空体或不含 code 的纯 JSON 对象均放行。
func checkOptionalEnvelope(status int, raw []byte) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var env struct {
		Code *int            `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		// 2xx 返回非 JSON 文本时容忍为空数据（不误判失败）。
		return nil, nil
	}
	if env.Code != nil && *env.Code != 0 {
		kind := Classify(status, env.Msg)
		if kind == ErrNone {
			kind = ErrClient
		}
		return nil, &Error{
			Kind:        kind,
			Status:      status,
			Code:        *env.Code,
			businessMsg: env.Msg,
			Msg:         fmt.Sprintf("code=%d msg=%s", *env.Code, truncate(env.Msg, 160)),
		}
	}
	if len(bytes.TrimSpace(env.Data)) > 0 && !bytes.Equal(bytes.TrimSpace(env.Data), []byte("null")) {
		return env.Data, nil
	}
	return trimmed, nil
}

// ReportSession 发送 POST /v2/plugin/auth/sessions/report（空体 + device-report 四头）。
// 仅上报当前设备在线会话，不刷新令牌、不修改凭证。
func (c *Client) ReportSession(ctx context.Context, a *auth.Auth) error {
	status, raw, err := c.doSessionRequest(ctx, a, http.MethodPost, sessionReportPath, true, sessionPresenceTimeout)
	if err != nil {
		return err
	}
	if status >= 300 {
		return classifySessionHTTPError(status, raw)
	}
	_, err = checkOptionalEnvelope(status, raw)
	return err
}

// HeartbeatSession 发送 POST /v2/plugin/auth/sessions/heartbeat（空体，不带 device-report 四头），
// 解析服务端返回的 next_heartbeat_seconds 并按官方区间 [10s, 3600s] 夹逼。
func (c *Client) HeartbeatSession(ctx context.Context, a *auth.Auth) (SessionHeartbeatResult, error) {
	status, raw, err := c.doSessionRequest(ctx, a, http.MethodPost, sessionHeartbeatPath, false, sessionPresenceTimeout)
	if err != nil {
		return SessionHeartbeatResult{}, err
	}
	if status >= 300 {
		return SessionHeartbeatResult{}, classifySessionHTTPError(status, raw)
	}
	payload, err := checkOptionalEnvelope(status, raw)
	if err != nil {
		return SessionHeartbeatResult{}, err
	}
	return parseSessionHeartbeat(payload), nil
}

func parseSessionHeartbeat(payload []byte) SessionHeartbeatResult {
	if len(bytes.TrimSpace(payload)) == 0 {
		return SessionHeartbeatResult{}
	}
	var body struct {
		NextSnake *float64 `json:"next_heartbeat_seconds"`
		NextCamel *float64 `json:"nextHeartbeatSeconds"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return SessionHeartbeatResult{}
	}
	var secs int
	switch {
	case body.NextSnake != nil:
		secs = int(*body.NextSnake)
	case body.NextCamel != nil:
		secs = int(*body.NextCamel)
	default:
		return SessionHeartbeatResult{}
	}
	if secs <= 0 {
		return SessionHeartbeatResult{}
	}
	clamped := secs
	if clamped < sessionHeartbeatMinSeconds {
		clamped = sessionHeartbeatMinSeconds
	}
	if clamped > sessionHeartbeatMaxSeconds {
		clamped = sessionHeartbeatMaxSeconds
	}
	return SessionHeartbeatResult{
		NextHeartbeatSeconds: secs,
		NextInterval:         time.Duration(clamped) * time.Second,
	}
}

// CheckSessionStatus 调用只读端点 GET /v2/plugin/auth/sessions/status 探测服务端会话吊销状态。
// 兼容 HTTP 200 与 401/403 下返回的扁平或 {code,data} 信封 JSON：若明确包含 session_revoked
// 信息，即使状态码为 401/403 也直接返回 (res, nil) 供调用方展示具体吊销原因与时间；
// 若状态码 >= 300 且响应不含结构化吊销信息（如 APISIX HTML 401 或 404），返回带 HTTPStatus 的 *Error。
func (c *Client) CheckSessionStatus(ctx context.Context, a *auth.Auth) (SessionStatusResult, error) {
	status, raw, err := c.doSessionRequest(ctx, a, http.MethodGet, sessionStatusPath, false, sessionStatusTimeout)
	if err != nil {
		return SessionStatusResult{}, err
	}
	if parsed, ok := parseSessionStatusPayload(raw); ok {
		parsed.HTTPStatus = status
		if parsed.Revoked || status < 300 {
			return parsed, nil
		}
	}
	if status >= 300 {
		return SessionStatusResult{HTTPStatus: status}, classifySessionHTTPError(status, raw)
	}
	if _, err := checkOptionalEnvelope(status, raw); err != nil {
		return SessionStatusResult{HTTPStatus: status}, err
	}
	return SessionStatusResult{HTTPStatus: status}, nil
}

func parseSessionStatusPayload(raw []byte) (SessionStatusResult, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return SessionStatusResult{}, false
	}
	var outer struct {
		Data json.RawMessage `json:"data"`
	}
	payload := trimmed
	if json.Unmarshal(trimmed, &outer) == nil && len(bytes.TrimSpace(outer.Data)) > 0 && outer.Data[0] == '{' {
		payload = outer.Data
	}
	var obj struct {
		Revoked       *bool           `json:"revoked"`
		Status        string          `json:"status"`
		Reason        string          `json:"reason"`
		Title         string          `json:"title"`
		Content       string          `json:"content"`
		Message       string          `json:"message"`
		RevokedAt     json.RawMessage `json:"revokedAt"`
		RevokedAtSnak json.RawMessage `json:"revoked_at"`
	}
	if err := json.Unmarshal(payload, &obj); err != nil {
		return SessionStatusResult{}, false
	}
	reason := cleanSessionText(obj.Reason, 80)
	statusText := cleanSessionText(obj.Status, 40)
	title := cleanSessionText(obj.Title, sessionRevokedTitleMaxRunes)
	content := cleanSessionText(obj.Content, sessionRevokedContentMaxRunes)
	if content == "" && obj.Message != "" {
		content = cleanSessionText(obj.Message, sessionRevokedContentMaxRunes)
	}
	revokedAt := parseFlexibleTime(obj.RevokedAt)
	if revokedAt.IsZero() {
		revokedAt = parseFlexibleTime(obj.RevokedAtSnak)
	}
	revoked := obj.Revoked != nil && *obj.Revoked
	if strings.EqualFold(reason, "session_revoked") || strings.EqualFold(statusText, "revoked") || strings.EqualFold(statusText, "session_revoked") {
		revoked = true
		if reason == "" {
			reason = "session_revoked"
		}
	}
	recognized := revoked || obj.Revoked != nil || reason != "" || statusText != "" || title != "" || content != "" || !revokedAt.IsZero()
	if !recognized {
		return SessionStatusResult{}, false
	}
	return SessionStatusResult{
		Revoked:   revoked,
		Reason:    reason,
		Title:     title,
		Content:   content,
		RevokedAt: revokedAt,
	}, true
}

func cleanSessionText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if unicode.IsControl(r) {
			if r == '\n' || r == '\r' || r == '\t' {
				r = ' '
			} else {
				continue
			}
		}
		if maxRunes > 0 && count >= maxRunes {
			b.WriteRune('…')
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

// parseFlexibleTime 兼容 RFC3339 字符串、秒级与毫秒级 Unix 时间戳。
func parseFlexibleTime(raw json.RawMessage) time.Time {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return time.Time{}
	}
	var str string
	if json.Unmarshal(trimmed, &str) == nil {
		str = strings.TrimSpace(str)
		if str == "" {
			return time.Time{}
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
			if t, err := time.Parse(layout, str); err == nil {
				return t.UTC()
			}
		}
		if n, err := strconv.ParseInt(str, 10, 64); err == nil && n > 0 {
			return unixTimestampToUTC(n)
		}
		return time.Time{}
	}
	var num float64
	if json.Unmarshal(trimmed, &num) == nil && num > 0 {
		return unixTimestampToUTC(int64(num))
	}
	return time.Time{}
}

func unixTimestampToUTC(v int64) time.Time {
	if v > 1e11 {
		return time.UnixMilli(v).UTC()
	}
	return time.Unix(v, 0).UTC()
}
