// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// free_quota.go 国内版限免模型免费额度进度查询与积分续用授权接口：
//   - POST /v2/chat/rate-limit/progress   只读查询模型免费额度进度（normal / pending_auth / exhausted / authorized）
//   - POST /v2/chat/rate-limit/authorize  授权本限频周期内改用账户积分继续调用指定模型（至 reset_at 自动切回免费）
//
// 依据：
//   - 2027-01-01 只读静态解包官方国内版 5.14.1.47406142（renderer/assets/slot-WGB0rHVe.js、
//     main/runtime-http2.js、main/outbound-headers.js）；
//   - 2027-01-01 真实国内版个人号只读实测 POST /v2/chat/rate-limit/progress 返回 HTTP 200
//     （X-Client-Version: 5.13.2 与 5.14.1 响应一致，status="pending_auth" 与 6004 重置时间精确吻合）；
//   - POST /v2/chat/rate-limit/authorize 真实账号扣费续用尚未在线实测（未确认）。
//
// 两接口仅作用于国内版账号（官方 getFreeQuotaGateStatus 显式排除国际版），走 Node 内置 fetch（undici），
// 且绝不自动触发 RefreshAfter401，避免辅助额度查询引发一次性 refreshToken 意外轮换。
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

const (
	freeQuotaProgressPath  = "/v2/chat/rate-limit/progress"
	freeQuotaAuthorizePath = "/v2/chat/rate-limit/authorize"
	freeQuotaProgressBatch = 20

	// FreeQuotaStatus* 官方 /v2/chat/rate-limit/* 服务端状态枚举。
	FreeQuotaStatusNormal      = "normal"
	FreeQuotaStatusExhausted   = "exhausted"
	FreeQuotaStatusPendingAuth = "pending_auth"
	FreeQuotaStatusAuthorized  = "authorized"
)

// freeQuotaTimeout 独立包级变量（对齐官方 5s 超时），便于单测缩短。
var freeQuotaTimeout = 5 * time.Second

// FreeQuotaSnapshot 单个模型在当前账号下的免费额度快照。
type FreeQuotaSnapshot struct {
	Model        string    `json:"model"`
	Status       string    `json:"status"`                  // normal / exhausted / pending_auth / authorized
	Percent      int       `json:"percent"`                 // 0..100 已用百分比
	ResetAt      time.Time `json:"reset_at,omitempty"`      // 限频重置时刻（零值表示未进入窗口或未知）
	SharedModels []string  `json:"shared_models,omitempty"` // 共享同一免费额度池的其他模型 ID
}

// Granted 报告该快照状态是否已允许继续调用（已授权扣积分或免费额度已恢复正常）。
func (s FreeQuotaSnapshot) Granted() bool {
	return s.Status == FreeQuotaStatusAuthorized || s.Status == FreeQuotaStatusNormal
}

// FreeQuotaLimitSignal 从 6004 / 6023 对话错误体中提取的限免积分授权信号（对齐官方 extractLimitAuthorizeErrorInfo）。
type FreeQuotaLimitSignal struct {
	CanAuthorize   bool               // 错误体明确指示可授权消耗积分继续使用
	ExplicitDenied bool               // 错误体明确指示不可授权（如 quota.status=="exhausted" 或 actions 不含 authorizeContinue）
	ResetAt        time.Time          // 结构化 reset_at / resetAt / quota.reset_at 解析出的重置时刻
	Quota          *FreeQuotaSnapshot // 错误体内嵌的 quota 对象（缺失时为 nil）
}

type freeQuotaAuthCall struct {
	done chan struct{}
	snap FreeQuotaSnapshot
	err  error
}

// ParseFreeQuotaLimitSignal 解析 6004 / 6023 错误 JSON 中的 LIMIT_AUTHORIZE / actions / quota / reset_at 信号。
// 覆盖顶层、data、error、error.data 四层候选，非 JSON 或无字段时返回零值。
func ParseFreeQuotaLimitSignal(body string) FreeQuotaLimitSignal {
	body = strings.TrimSpace(body)
	if body == "" || body[0] != '{' {
		return FreeQuotaLimitSignal{}
	}
	var root map[string]any
	if json.Unmarshal([]byte(body), &root) != nil || root == nil {
		return FreeQuotaLimitSignal{}
	}
	cands := limitErrorCandidates(root)

	var sig FreeQuotaLimitSignal
	displayType := strings.TrimSpace(pickStringField(cands, "displayType", "display_type"))

	var quotaMap map[string]any
	for _, c := range cands {
		if q, ok := c["quota"].(map[string]any); ok && q != nil {
			quotaMap = q
			break
		}
	}
	if quotaMap != nil {
		if snap, ok := parseFreeQuotaObject(quotaMap, ""); ok {
			sig.Quota = &snap
			if !snap.ResetAt.IsZero() {
				sig.ResetAt = snap.ResetAt
			}
		}
	}
	if sig.ResetAt.IsZero() {
		if ts, ok := pickUnixResetField(cands, "resetAt", "reset_at"); ok {
			sig.ResetAt = ts
		} else if quotaMap != nil {
			if ts, ok := parseUnixTimestamp(quotaMap["reset_at"]); ok {
				sig.ResetAt = ts
			} else if ts, ok := parseUnixTimestamp(quotaMap["resetAt"]); ok {
				sig.ResetAt = ts
			}
		}
	}

	actions, hasActions := pickActionNames(cands)
	hasAuthorizeAction := false
	for _, act := range actions {
		if act == "authorizeContinue" || act == "authorize_continue" {
			hasAuthorizeAction = true
			break
		}
	}

	switch {
	case sig.Quota != nil && sig.Quota.Status == FreeQuotaStatusExhausted:
		sig.ExplicitDenied = true
	case sig.Quota != nil && sig.Quota.Status == FreeQuotaStatusPendingAuth:
		if hasActions && !hasAuthorizeAction {
			sig.ExplicitDenied = true
		} else {
			sig.CanAuthorize = true
		}
	case displayType == "LIMIT_AUTHORIZE":
		if hasActions && !hasAuthorizeAction {
			sig.ExplicitDenied = true
		} else {
			sig.CanAuthorize = true
		}
	case hasAuthorizeAction:
		sig.CanAuthorize = true
	}
	return sig
}

// parseStructuredRateReset 从错误 JSON 的 reset_at / resetAt / quota.reset_at 解析重置墙钟时刻。
func parseStructuredRateReset(body string) (time.Time, bool) {
	if !strings.Contains(body, "reset") {
		return time.Time{}, false
	}
	sig := ParseFreeQuotaLimitSignal(body)
	if sig.ResetAt.IsZero() {
		return time.Time{}, false
	}
	return sig.ResetAt, true
}

func limitErrorCandidates(root map[string]any) []map[string]any {
	var out []map[string]any
	add := func(v any) {
		if m, ok := v.(map[string]any); ok && m != nil {
			out = append(out, m)
		}
	}
	// 对齐官方 extractLimitAuthorizeErrorInfo 的候选次序：data -> error.data -> error -> 顶层。
	add(root["data"])
	if em, ok := root["error"].(map[string]any); ok && em != nil {
		add(em["data"])
		add(em)
	}
	add(root)
	return out
}

func pickStringField(cands []map[string]any, keys ...string) string {
	for _, c := range cands {
		for _, k := range keys {
			if s, ok := c[k].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	return ""
}

func pickUnixResetField(cands []map[string]any, keys ...string) (time.Time, bool) {
	for _, c := range cands {
		for _, k := range keys {
			if v, exists := c[k]; exists && v != nil {
				if ts, ok := parseUnixTimestamp(v); ok {
					return ts, true
				}
			}
		}
	}
	return time.Time{}, false
}

func pickActionNames(cands []map[string]any) ([]string, bool) {
	for _, c := range cands {
		raw, ok := c["actions"].([]any)
		if !ok {
			continue
		}
		var names []string
		for _, item := range raw {
			switch v := item.(type) {
			case string:
				if s := strings.TrimSpace(v); s != "" {
					names = append(names, s)
				}
			case map[string]any:
				for _, k := range [...]string{"type", "action", "id", "key", "name"} {
					if s, ok := v[k].(string); ok && strings.TrimSpace(s) != "" {
						names = append(names, strings.TrimSpace(s))
						break
					}
				}
			}
		}
		return names, len(names) > 0
	}
	return nil, false
}

// parseUnixTimestamp 将正整数秒或毫秒（数字或纯数字串）转为 UTC+8 时刻；<=0 或非法返回 false。
func parseUnixTimestamp(v any) (time.Time, bool) {
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case json.Number:
		n, err := x.Float64()
		if err != nil {
			return time.Time{}, false
		}
		f = n
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return time.Time{}, false
		}
		n, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return time.Time{}, false
		}
		f = n
	default:
		return time.Time{}, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return time.Time{}, false
	}
	// 与官方 parseUnixSecondsToMs 同口径：>= 1e12 视为毫秒，其余视为秒。
	if f >= 1e12 {
		return time.UnixMilli(int64(f)).In(softRateResetLoc), true
	}
	return time.Unix(int64(f), 0).In(softRateResetLoc), true
}

func normalizeFreeQuotaStatus(raw string) string {
	switch strings.TrimSpace(raw) {
	case FreeQuotaStatusNormal, FreeQuotaStatusExhausted, FreeQuotaStatusPendingAuth, FreeQuotaStatusAuthorized:
		return strings.TrimSpace(raw)
	case "":
		return ""
	default:
		return FreeQuotaStatusNormal
	}
}

func parseFreeQuotaObject(m map[string]any, fallbackModel string) (FreeQuotaSnapshot, bool) {
	if m == nil {
		return FreeQuotaSnapshot{}, false
	}
	model, _ := m["model"].(string)
	model = strings.TrimSpace(model)
	if model == "" {
		model = strings.TrimSpace(fallbackModel)
	}
	status := normalizeFreeQuotaStatus(asString(m["status"]))
	if model == "" && status == "" {
		return FreeQuotaSnapshot{}, false
	}
	pct := 0
	hasPct := false
	if v, ok := asFiniteFloat(m["percent"]); ok {
		hasPct = true
		p := int(math.Floor(v))
		if p < 0 {
			p = 0
		} else if p > 100 {
			p = 100
		}
		pct = p
	} else if status == FreeQuotaStatusAuthorized {
		pct = 100
		hasPct = true
	}
	if !hasPct && status == "" {
		return FreeQuotaSnapshot{}, false
	}
	resetAt, _ := parseUnixTimestamp(m["reset_at"])
	if resetAt.IsZero() {
		resetAt, _ = parseUnixTimestamp(m["resetAt"])
	}
	var shared []string
	if arr, ok := m["shared_models"].([]any); ok {
		for _, item := range arr {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				shared = append(shared, strings.TrimSpace(s))
			}
		}
	}
	return FreeQuotaSnapshot{
		Model:        model,
		Status:       status,
		Percent:      pct,
		ResetAt:      resetAt,
		SharedModels: shared,
	}, true
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asFiniteFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		return x, true
	case json.Number:
		f, err := x.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

// runtimeHTTPHeaders 对齐官方桌面端 main/runtime-http2.js + main/outbound-headers.js 的出站头：
// 走 Node 内置 fetch（undici），携带 Content-Type/Accept/Authorization/X-User-Id/(企业头)/X-Domain，
// 并按全局 undici dispatcher 注入 X-Client-* 与（配置非空时的）X-Device-Token。
func (c *Client) runtimeHTTPHeaders(req *http.Request, a *auth.Auth) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "*")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Accept-Encoding", acceptEncodingNodeFetch)
	switch {
	case c != nil && c.UserAgent != "":
		req.Header.Set("User-Agent", c.UserAgent)
	case c.attributionClientName() != "SaaS":
		req.Header.Set("User-Agent", "node")
	}
	if at := a.AccessTokenValue(); at != "" {
		req.Header.Set("Authorization", "Bearer "+at)
	}
	if a != nil && a.UID != "" {
		req.Header.Set("X-User-Id", a.UID)
	}
	if a != nil && a.IsEnterprise() {
		req.Header.Set("X-Enterprise-Id", a.EnterpriseID)
		req.Header.Set("X-Tenant-Id", a.EnterpriseID)
	}
	if d := chatDomain(a); d != "" {
		req.Header.Set("X-Domain", d)
	}
	c.injectClientIdentity(req, a)
	c.injectDeviceToken(req, a)
}

func (c *Client) doFreeQuotaPost(ctx context.Context, a *auth.Auth, path string, payload any) (int, []byte, error) {
	if a == nil {
		return 0, nil, fmt.Errorf("nil auth")
	}
	if a.IsGlobal() && c != nil && c.GlobalEnabled {
		return 0, nil, &Error{Kind: ErrClient, Status: http.StatusBadRequest, Msg: "free quota rate-limit API is CN-only"}
	}
	if strings.TrimSpace(a.AccessTokenValue()) == "" {
		return 0, nil, fmt.Errorf("empty access token")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	reqCtx, cancel := withBoundedTimeout(ctx, freeQuotaTimeout)
	defer cancel()

	req, err := newAccountRequest(withWorkBuddyWire(reqCtx, c.desktopWireKind(wbWireUndiciFetch)), a, http.MethodPost, c.chatBase(a)+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	c.runtimeHTTPHeaders(req, a)

	resp, err := doDecoded(c.sessionHTTPClient(), req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read body: %w", err)
	}
	return resp.StatusCode, raw, nil
}

func classifyFreeQuotaBizError(status int, raw []byte) *Error {
	ue := classifySessionHTTPError(status, raw)
	if ue.Kind == ErrNone {
		ue.Kind = ErrClient
	}
	return ue
}

// FreeQuotaProgress 只读查询国内版账号在指定模型列表上的限免额度进度（POST /v2/chat/rate-limit/progress）。
// 每批最多 20 个模型；上游仅返回受限免额度管控的模型，普通付费模型会被服务端省略。
func (c *Client) FreeQuotaProgress(ctx context.Context, a *auth.Auth, models []string) ([]FreeQuotaSnapshot, error) {
	seen := make(map[string]struct{}, len(models))
	clean := make([]string, 0, len(models))
	for _, m := range models {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if _, dup := seen[m]; dup {
			continue
		}
		seen[m] = struct{}{}
		clean = append(clean, m)
	}
	if len(clean) == 0 {
		return nil, nil
	}

	var out []FreeQuotaSnapshot
	for start := 0; start < len(clean); start += freeQuotaProgressBatch {
		end := min(start+freeQuotaProgressBatch, len(clean))
		batch := clean[start:end]
		status, raw, err := c.doFreeQuotaPost(ctx, a, freeQuotaProgressPath, map[string]any{"models": batch})
		if err != nil {
			return nil, err
		}
		if status < 200 || status >= 300 {
			return nil, classifySessionHTTPError(status, raw)
		}
		var env struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
			Data *struct {
				Models []map[string]any `json:"models"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, fmt.Errorf("free quota progress parse: %w", err)
		}
		if env.Code != 0 {
			return nil, classifyFreeQuotaBizError(status, raw)
		}
		if env.Data == nil {
			continue
		}
		want := make(map[string]struct{}, len(batch))
		for _, m := range batch {
			want[m] = struct{}{}
		}
		for _, item := range env.Data.Models {
			snap, ok := parseFreeQuotaObject(item, "")
			if !ok {
				continue
			}
			if _, listed := want[snap.Model]; listed {
				out = append(out, snap)
			}
		}
	}
	return out, nil
}

// AuthorizeFreeQuotaCredit 授权国内版账号在当前限频周期内消耗积分继续调用指定限免模型
// （POST /v2/chat/rate-limit/authorize）。同账号同模型并发请求经单飞合并，避免重复触发。
// 授权成功后，后续直接原样调用该模型的 /v2/chat/completions 即可扣积分续用，至 reset_at 自动恢复免费。
func (c *Client) AuthorizeFreeQuotaCredit(ctx context.Context, a *auth.Auth, model string) (FreeQuotaSnapshot, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return FreeQuotaSnapshot{}, &Error{Kind: ErrClient, Status: http.StatusBadRequest, Msg: "empty model"}
	}
	if a == nil {
		return FreeQuotaSnapshot{}, fmt.Errorf("nil auth")
	}
	if a.IsGlobal() && c != nil && c.GlobalEnabled {
		return FreeQuotaSnapshot{}, &Error{Kind: ErrClient, Status: http.StatusBadRequest, Msg: "free quota rate-limit API is CN-only"}
	}

	key := a.UID + "\x00" + model
	c.freeQuotaAuthMu.Lock()
	if c.freeQuotaAuthFlight == nil {
		c.freeQuotaAuthFlight = make(map[string]*freeQuotaAuthCall)
	}
	if existing, ok := c.freeQuotaAuthFlight[key]; ok {
		c.freeQuotaAuthMu.Unlock()
		if ctx == nil {
			<-existing.done
			return existing.snap, existing.err
		}
		select {
		case <-existing.done:
			return existing.snap, existing.err
		case <-ctx.Done():
			return FreeQuotaSnapshot{}, ctx.Err()
		}
	}
	call := &freeQuotaAuthCall{done: make(chan struct{})}
	c.freeQuotaAuthFlight[key] = call
	c.freeQuotaAuthMu.Unlock()

	go func() {
		defer func() {
			c.freeQuotaAuthMu.Lock()
			delete(c.freeQuotaAuthFlight, key)
			c.freeQuotaAuthMu.Unlock()
			close(call.done)
		}()
		// 领跑请求剥离单个调用方取消信号并受 freeQuotaTimeout 约束，避免一端断连拖死共享单飞。
		baseCtx := context.Background()
		if ctx != nil {
			baseCtx = context.WithoutCancel(ctx)
		}
		call.snap, call.err = c.authorizeFreeQuotaCreditOnce(baseCtx, a, model)
	}()

	if ctx == nil {
		<-call.done
		return call.snap, call.err
	}
	select {
	case <-call.done:
		return call.snap, call.err
	case <-ctx.Done():
		return FreeQuotaSnapshot{}, ctx.Err()
	}
}

func (c *Client) authorizeFreeQuotaCreditOnce(ctx context.Context, a *auth.Auth, model string) (FreeQuotaSnapshot, error) {
	status, raw, err := c.doFreeQuotaPost(ctx, a, freeQuotaAuthorizePath, map[string]any{"model": model})
	if err != nil {
		return FreeQuotaSnapshot{}, err
	}
	if status < 200 || status >= 300 {
		return FreeQuotaSnapshot{}, classifySessionHTTPError(status, raw)
	}
	var env struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data *struct {
			Quota map[string]any `json:"quota"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return FreeQuotaSnapshot{}, fmt.Errorf("free quota authorize parse: %w", err)
	}
	if env.Code != 0 {
		return FreeQuotaSnapshot{}, classifyFreeQuotaBizError(status, raw)
	}
	if env.Data == nil || env.Data.Quota == nil {
		return FreeQuotaSnapshot{}, &Error{Kind: ErrClient, Status: status, Msg: "invalid free quota authorize response: missing data.quota"}
	}
	snap, ok := parseFreeQuotaObject(env.Data.Quota, model)
	if !ok {
		return FreeQuotaSnapshot{}, &Error{Kind: ErrClient, Status: status, Msg: "invalid free quota authorize snapshot"}
	}
	return snap, nil
}
