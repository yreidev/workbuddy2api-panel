// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

// ErrMobileRewardUnsupported 在非商汤小浣熊账号上手动领取移动端奖励时返回。
var ErrMobileRewardUnsupported = errors.New("仅商汤小浣熊账号支持领取移动端登录奖励")

// Raccoon 实现商汤小浣熊桌面端 1.3.2（Electron 41 + 内置 box-agent-acp 1.0.8）的完整协议与指纹适配。
type Raccoon struct {
	HTTP *http.Client
	Base string
}

func (r *Raccoon) base() string {
	if strings.TrimSpace(r.Base) != "" {
		return strings.TrimRight(strings.TrimSpace(r.Base), "/")
	}
	return raccoonDefaultBase
}

// SupportsRaccoon 判断目标集合是否包含商汤小浣熊通道。
func SupportsRaccoon(targets []string) bool {
	return slices.Contains(targets, "raccoon:cn")
}

// user 通过 GET /api/web/auth/v1/user_info 核验稳定账号身份（对齐官方 accountProfile.js）。
func (r *Raccoon) user(ctx context.Context, c Credential) (Credential, error) {
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileRaccoonDesktop)
	root, err := jsonRequest(ctx, r.HTTP, "GET", r.base()+"/api/web/auth/v1/user_info", nil, raccoonDesktopHeaders(c.AccessToken, "", false))
	if err != nil {
		return c, fmt.Errorf("小浣熊用户信息: %w", err)
	}
	data := object(root["data"])
	uid := strings.TrimSpace(text(data["id"]))
	if uid == "" {
		if n := number(data["id"]); n > 0 {
			uid = fmt.Sprint(n)
		}
	}
	if uid == "" {
		return c, errors.New("小浣熊用户信息缺少稳定账号 id")
	}
	c.UID = uid
	if name := strings.TrimSpace(text(data["name"])); name != "" {
		c.Name = name
	}
	if org := strings.TrimSpace(text(data["office_identity"])); org == "personal" {
		c.OrgCode = ""
	} else if org != "" {
		c.OrgCode = org
	}
	if td := object(data["trusted_device"]); td != nil {
		if devID := strings.TrimSpace(text(td["device_id"])); devID != "" {
			c.TrustedDeviceID = devID
		}
	}
	return c, nil
}

// exchangeAuthCode 用一次性浏览器授权回调码兑换双令牌。
func (r *Raccoon) exchangeAuthCode(ctx context.Context, code string, c Credential) (Credential, error) {
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileRaccoonDesktop)
	root, err := jsonRequest(ctx, r.HTTP, "POST", r.base()+"/api/web/auth/v1/login_with_authorization_code", map[string]any{"authorization_code": code}, raccoonDesktopHeaders("", "", true))
	if err != nil {
		var uerr *Error
		if errors.As(err, &uerr) && uerr.Code == "200035" {
			return c, errors.New("小浣熊授权码已失效或已被使用，请重新发起登录")
		}
		return c, fmt.Errorf("小浣熊兑换授权码: %w", err)
	}
	return decodeRaccoonAuthData(c, object(root["data"]))
}

// pollQRCode 轮询微信扫码登录状态，返回 (status, credential, err)。
func (r *Raccoon) pollQRCode(ctx context.Context, qrcode string, c Credential) (string, Credential, error) {
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileRaccoonDesktop)
	root, err := jsonRequest(ctx, r.HTTP, "POST", r.base()+"/api/web/auth/v1/login_with_qrcode_code", map[string]any{"qrcode_code": qrcode}, raccoonDesktopHeaders("", "", true))
	if err != nil {
		return "", c, fmt.Errorf("小浣熊轮询扫码状态: %w", err)
	}
	data := object(root["data"])
	status := strings.TrimSpace(text(data["status"]))
	if status != "success" {
		return status, c, nil
	}
	next, err := decodeRaccoonAuthData(c, data)
	return status, next, err
}

func decodeRaccoonAuthData(c Credential, data map[string]any) (Credential, error) {
	at := strings.TrimSpace(text(data["access_token"]))
	if at == "" {
		return c, errors.New("小浣熊认证响应缺少 access_token")
	}
	c.AccessToken = at
	if isRaccoonIAMToken(at) {
		c.TokenKind = "iam"
		c.RefreshToken = ""
	} else {
		if rt := strings.TrimSpace(text(data["refresh_token"])); rt != "" {
			c.RefreshToken = rt
		}
		c.TokenKind = "jwt"
	}
	if exp := raccoonJWTExpiry(at); exp > 0 {
		c.ExpiresAt = exp
	} else {
		c.ExpiresAt = time.Now().Add(time.Hour).Unix()
	}
	if org := strings.TrimSpace(text(data["office_identity"])); org == "personal" {
		c.OrgCode = ""
	} else if org != "" {
		c.OrgCode = org
	}
	return ensureRaccoonDeviceProfile(c), nil
}

// Refresh 使用 refresh_token 刷新访问令牌并核验账号身份。
func (r *Raccoon) Refresh(ctx context.Context, _ string, c Credential) (Credential, error) {
	c = ensureRaccoonDeviceProfile(c)
	if c.TokenKind == "iam" || isRaccoonIAMToken(c.AccessToken) {
		return c, errors.New("小浣熊企业 IAM 令牌不支持自动刷新，请重新登录")
	}
	if strings.TrimSpace(c.RefreshToken) == "" {
		return c, errors.New("小浣熊凭证缺少 refresh_token，请重新登录")
	}
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileRaccoonDesktop)
	root, err := jsonRequest(ctx, r.HTTP, "POST", r.base()+"/api/web/auth/v1/refresh", map[string]any{"refresh_token": c.RefreshToken}, raccoonDesktopHeaders(c.AccessToken, "", true))
	if err != nil {
		return c, fmt.Errorf("小浣熊刷新令牌: %w", err)
	}
	fresh, err := decodeRaccoonAuthData(c, object(root["data"]))
	if err != nil {
		return c, err
	}
	verified, err := r.user(ctx, fresh)
	return verified, routeErrorAfterDispatch(err)
}

// Models 从 GET /api/web/llm/v2/model_catalog 动态读取当前账号全部可用 chat 模型（含默认内部模型）。
func (r *Raccoon) Models(ctx context.Context, _ string, c Credential) ([]Model, error) {
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileRaccoonDesktop)
	root, err := jsonRequest(ctx, r.HTTP, "GET", r.base()+"/api/web/llm/v2/model_catalog", nil, raccoonDesktopHeaders(c.AccessToken, c.OrgCode, false))
	if err != nil {
		return nil, fmt.Errorf("小浣熊模型目录: %w", err)
	}
	data := object(root["data"])
	categories, _ := data["categories"].([]any)
	var models []Model
	seen := map[string]bool{}
	for _, rawCat := range categories {
		cat := object(rawCat)
		if text(cat["type"]) != "chat" {
			continue
		}
		list, _ := cat["models"].([]any)
		for _, rawModel := range list {
			item := object(rawModel)
			id := strings.TrimSpace(text(item["model_name"]))
			if id == "" {
				id = strings.TrimSpace(text(item["name"]))
			}
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			display := strings.TrimSpace(text(item["description"]))
			if display == "" {
				display = id
			}
			params := object(item["params"])
			ctxWindow := number(params["context_window"])
			maxOut := firstPositive(number(params["max_output_tokens"]), number(params["max_tokens"]))
			supportsReasoning, canDisable, efforts, defaultEffort := parseRaccoonThinkingMeta(item, params)
			supportsImages := parseRaccoonImageSupport(item, params, id)
			models = append(models, Model{
				ID:                 id,
				Name:               display,
				Tools:              true,
				Context:            ctxWindow,
				MaxOutput:          maxOut,
				SupportsImages:     supportsImages,
				SupportsReasoning:  supportsReasoning,
				CanDisableThinking: canDisable,
				Efforts:            efforts,
				DefaultEffort:      defaultEffort,
				Native:             item,
			})
		}
	}
	return models, nil
}

// Quota 从 GET /api/web/points/v1/balance 读取官方积分余额与分项快照。
func (r *Raccoon) Quota(ctx context.Context, _ string, c Credential) (QuotaSnapshot, error) {
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileRaccoonDesktop)
	root, err := jsonRequest(ctx, r.HTTP, "GET", r.base()+"/api/web/points/v1/balance", nil, raccoonDesktopHeaders(c.AccessToken, c.OrgCode, false))
	if err != nil {
		return QuotaSnapshot{}, fmt.Errorf("小浣熊账号积分: %w", err)
	}
	return parseRaccoonQuota(object(root["data"]))
}

func parseRaccoonQuota(data map[string]any) (QuotaSnapshot, error) {
	if data == nil {
		return QuotaSnapshot{}, errors.New("小浣熊积分接口缺少 data 字段")
	}
	avail, err := quotaNumber(data, "available_points")
	if err != nil {
		return QuotaSnapshot{}, err
	}
	if avail == nil {
		return QuotaSnapshot{}, errors.New("小浣熊积分接口缺少 available_points")
	}
	out := QuotaSnapshot{
		Unit:    "points",
		Balance: avail,
	}
	for _, bucket := range []struct {
		key  string
		name string
	}{
		{"daily_points", "每日积分"},
		{"monthly_points", "月度积分"},
		{"reward_points", "奖励积分"},
		{"topup_points", "充值积分"},
		{"enterprise_topup_points", "企业充值积分"},
	} {
		val, err := quotaNumber(data, bucket.key)
		if err != nil {
			return QuotaSnapshot{}, err
		}
		if val != nil && *val > 0 {
			v := *val
			out.Packages = append(out.Packages, QuotaPackage{
				Name:  bucket.name,
				Unit:  "points",
				Total: &v,
			})
		}
	}
	return out, nil
}

var raccoonThinkingOrder = []string{"off", "level_1", "level_2", "level_3", "level_4", "level_5"}

func raccoonThinkingRank(level string) int {
	return slices.Index(raccoonThinkingOrder, level)
}

func raccoonLevelToEffort(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "level_1":
		return "minimal"
	case "level_2":
		return "low"
	case "level_3":
		return "medium"
	case "level_4":
		return "high"
	case "level_5":
		return "xhigh"
	default:
		return ""
	}
}

// raccoonVisionModelPatterns 对齐官方开源 Raccoon-Office/Box-Agent（box_agent/llm/capabilities.py）
// 维护的已知视觉模型子串白名单：仅在模型目录未下发 tags 或显式能力声明时作为兜底。
// 不做宽泛厂商前缀匹配，纯文本旗舰（如 deepseek-v4-pro、glm-5.3、minimax-m2.x）明确排除。
var raccoonVisionModelPatterns = []string{
	"gpt-6.1-sol", "gpt-6-astra", "gpt-6-sol", "gpt-6-luna",
	"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-5.5", "gpt-5.4",
	"claude-fable-5-1", "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5",
	"gemini-4-argon", "gemini-3.8-flash", "gemini-3.1-pro-preview",
	"qwen3.8-max", "qwen3.8-flash", "qwen3.8-omni-flash",
	"qwen3.7-plus", "qwen3.6-plus", "qwen3.5-plus", "qwen3-vl-plus",
	"kimi-k3", "kimi-k2.7-code", "kimi-k2.6", "kimi-k2.5",
	"glm-5.3-flash", "glm-4.6v",
	"doubao-seed-evolving", "doubao-seed-2-1-pro", "doubao-seed-2-1-lite",
	"doubao-seed-2-1-turbo", "doubao-seed-2-0-pro", "doubao-seed-1-8", "doubao-seed-1-6-vision",
	"deepseek-flash", "deepseek-v4.1-flash", "deepseek-v4-1-flash", "deepseek-v4-flash-vision-exp",
	"minimax-m3",
	"grok-4.7", "grok-4.3",
}

// parseRaccoonImageSupport 按官方 Box-Agent（box_agent/llm/capabilities.py）的优先级解析小浣熊模型视觉能力：
//  1. 显式布尔声明（capabilities.image_input / params.image_input / params.vision / supports_images / multimodal）；
//  2. 目录 tags 数组（含 "vision" 则支持；明确给出数组但不含 "vision"——包括空数组——视为不支持，覆盖白名单）；
//  3. 目录缺失 tags 时回落官方维护的视觉模型子串白名单；
//  4. 其余返回 nil（未知，不影响实际带图请求透传）。
func parseRaccoonImageSupport(item, params map[string]any, modelID string) *bool {
	for _, holder := range []map[string]any{
		object(item["capabilities"]),
		object(params["capabilities"]),
		params,
		item,
	} {
		if holder == nil {
			continue
		}
		for _, key := range []string{"image_input", "supports_images", "vision", "multimodal"} {
			if v, ok := holder[key].(bool); ok {
				return &v
			}
		}
	}
	for _, rawTags := range []any{item["tags"], params["tags"]} {
		arr, ok := rawTags.([]any)
		if !ok {
			continue
		}
		hasVision := false
		for _, entry := range arr {
			if strings.EqualFold(strings.TrimSpace(text(entry)), "vision") {
				hasVision = true
				break
			}
		}
		return &hasVision
	}
	lowerID := strings.ToLower(strings.TrimSpace(modelID))
	for _, pattern := range raccoonVisionModelPatterns {
		if strings.Contains(lowerID, pattern) {
			t := true
			return &t
		}
	}
	return nil
}

// parseRaccoonThinkingMeta 将小浣熊上游 params.raccoon_thinking 解析为网关标准思考能力元数据。
// 与 resolveRaccoonThinkingLevel 保持严格互逆：level_1..level_5 分别对应 minimal/low/medium/high/xhigh。
func parseRaccoonThinkingMeta(item, params map[string]any) (supportsReasoning *bool, canDisable bool, efforts []string, defaultEffort string) {
	rt := object(params["raccoon_thinking"])
	if rt == nil {
		if v, ok := item["thinking"].(bool); ok {
			return &v, false, nil, ""
		}
		return nil, false, nil, ""
	}
	managed, _ := rt["managed"].(bool)
	supported, hasSupported := rt["supported"].(bool)
	if !managed || !supported {
		if hasSupported && !supported {
			f := false
			return &f, false, nil, ""
		}
		return nil, false, nil, ""
	}
	t := true
	canDisable, _ = rt["can_disable"].(bool)
	rawLevels, _ := rt["display_levels"].([]any)
	var levels []string
	for _, item := range rawLevels {
		if v := strings.ToLower(strings.TrimSpace(text(object(item)["value"]))); v != "" && raccoonThinkingRank(v) > 0 && !slices.Contains(levels, v) {
			levels = append(levels, v)
		}
	}
	slices.SortFunc(levels, func(a, b string) int {
		return raccoonThinkingRank(a) - raccoonThinkingRank(b)
	})
	for _, lv := range levels {
		if eff := raccoonLevelToEffort(lv); eff != "" && !slices.Contains(efforts, eff) {
			efforts = append(efforts, eff)
		}
	}
	if def := raccoonLevelToEffort(text(rt["default_level"])); def != "" && slices.Contains(efforts, def) {
		defaultEffort = def
	}
	return &t, canDisable, efforts, defaultEffort
}

// resolveRaccoonThinkingLevel 按官方 shared/client/raccoon-thinking.js 规则将
// raccoon_thinking_level 或标准 reasoning_effort 规范化为当前模型支持的合法档位。
func resolveRaccoonThinkingLevel(src map[string]any, model Model) (string, bool) {
	rt := object(object(model.Native["params"])["raccoon_thinking"])
	if rt == nil {
		if explicit := strings.ToLower(strings.TrimSpace(text(src["raccoon_thinking_level"]))); explicit != "" && raccoonThinkingRank(explicit) >= 0 {
			return explicit, true
		}
		return "", false
	}
	managed, _ := rt["managed"].(bool)
	supported, _ := rt["supported"].(bool)
	if !managed || !supported {
		return "", false
	}
	canDisable, _ := rt["can_disable"].(bool)
	rawLevels, _ := rt["display_levels"].([]any)
	var levels []string
	for _, item := range rawLevels {
		if v := strings.ToLower(strings.TrimSpace(text(object(item)["value"]))); v != "" && raccoonThinkingRank(v) > 0 && !slices.Contains(levels, v) {
			levels = append(levels, v)
		}
	}
	slices.SortFunc(levels, func(a, b string) int {
		return raccoonThinkingRank(a) - raccoonThinkingRank(b)
	})
	intended := strings.ToLower(strings.TrimSpace(text(src["raccoon_thinking_level"])))
	if intended == "" {
		switch strings.ToLower(strings.TrimSpace(text(src["reasoning_effort"]))) {
		case "none", "off":
			intended = "off"
		case "minimal":
			intended = "level_1"
		case "low":
			intended = "level_2"
		case "medium":
			intended = "level_3"
		case "high":
			intended = "level_4"
		case "xhigh", "max":
			intended = "level_5"
		}
	}
	if intended == "" {
		return "", false
	}
	if raccoonThinkingRank(intended) < 0 {
		return "", false
	}
	if intended == "off" {
		if canDisable {
			return "off", true
		}
		if len(levels) > 0 {
			return levels[0], true
		}
		return "level_1", true
	}
	if len(levels) == 0 {
		return intended, true
	}
	targetRank := raccoonThinkingRank(intended)
	for _, candidate := range levels {
		if raccoonThinkingRank(candidate) >= targetRank {
			return candidate, true
		}
	}
	return levels[len(levels)-1], true
}

const (
	raccoonToolImagePlaceholder = "[Tool returned image content; the images follow in the next user message.]"
	raccoonToolImageRelayNotice = "Images returned by the preceding tool call(s):"
)

// normalizeRaccoonMessages 对齐官方 Raccoon-Office/Box-Agent（box_agent/llm/openai_client.py）：
//  1. developer 角色映射为 system；
//  2. role="tool" 仅发送纯字符串 content；若工具结果数组含 image_url（如 Codex Responses 翻译或 OpenAI 直传），
//     将其保留文本/占位语后，在该批连续 tool 消息结束后中继到紧随其后的 user 消息中，不破坏 tool_calls 与 tool 的相邻关系。
func normalizeRaccoonMessages(messages []any) []any {
	normalized := make([]any, 0, len(messages))
	var pendingToolImages []any

	flushToolImages := func(nextUser map[string]any) {
		if len(pendingToolImages) == 0 {
			return
		}
		relay := make([]any, 0, len(pendingToolImages)+1)
		relay = append(relay, map[string]any{"type": "text", "text": raccoonToolImageRelayNotice})
		relay = append(relay, pendingToolImages...)
		pendingToolImages = nil

		if nextUser != nil {
			switch existing := nextUser["content"].(type) {
			case string:
				if strings.TrimSpace(existing) != "" {
					relay = append(relay, map[string]any{"type": "text", "text": existing})
				}
				nextUser["content"] = relay
			case []any:
				merged := make([]any, 0, len(relay)+len(existing))
				merged = append(merged, relay...)
				merged = append(merged, existing...)
				nextUser["content"] = merged
			default:
				nextUser["content"] = relay
			}
			return
		}
		normalized = append(normalized, map[string]any{
			"role":    "user",
			"content": relay,
		})
	}

	for _, v := range messages {
		msg := object(v)
		if msg == nil {
			continue
		}
		copied := make(map[string]any, len(msg))
		for mk, mv := range msg {
			copied[mk] = mv
		}
		role := text(copied["role"])
		if role == "developer" {
			role = "system"
			copied["role"] = role
		}
		if role == "tool" {
			if parts, ok := copied["content"].([]any); ok {
				var texts []string
				var imgs []any
				for _, part := range parts {
					pm := object(part)
					if pm == nil {
						continue
					}
					switch text(pm["type"]) {
					case "text":
						if s := text(pm["text"]); s != "" {
							texts = append(texts, s)
						}
					case "image_url":
						imgs = append(imgs, pm)
					}
				}
				if len(texts) > 0 {
					copied["content"] = strings.Join(texts, "\n\n")
				} else if len(imgs) > 0 {
					copied["content"] = raccoonToolImagePlaceholder
				} else {
					copied["content"] = ""
				}
				pendingToolImages = append(pendingToolImages, imgs...)
			}
			normalized = append(normalized, copied)
			continue
		}
		if len(pendingToolImages) > 0 {
			if role == "user" {
				flushToolImages(copied)
			} else {
				flushToolImages(nil)
			}
		}
		normalized = append(normalized, copied)
	}
	if len(pendingToolImages) > 0 {
		flushToolImages(nil)
	}
	return normalized
}

// Chat 通过官方 box-agent-acp 1.0.8 指纹向 /api/web/llm/v2/chat/completions 发起流式推理。
func (r *Raccoon) Chat(ctx context.Context, _ string, c Credential, model Model, raw []byte, session string, emit func(map[string]any) error) error {
	var src map[string]any
	if err := json.Unmarshal(raw, &src); err != nil {
		return err
	}
	out := make(map[string]any, len(src)+4)
	for k, v := range src {
		out[k] = v
	}
	out["model"] = model.ID
	out["stream"] = true
	out["stream_options"] = map[string]any{"include_usage": true}

	if messages, ok := out["messages"].([]any); ok {
		out["messages"] = normalizeRaccoonMessages(messages)
	}
	if level, ok := resolveRaccoonThinkingLevel(out, model); ok {
		out["raccoon_thinking_level"] = level
	} else {
		delete(out, "raccoon_thinking_level")
	}
	delete(out, "reasoning_effort")

	body, err := json.Marshal(out)
	if err != nil {
		return err
	}
	sessionID := formatRaccoonSessionID(session)
	turnID := "turn-" + uuid.NewString()
	headers := raccoonAgentHeaders(c, sessionID, turnID)
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileRaccoonAgent)

	resp, err := request(ctx, r.HTTP, "POST", r.base()+"/api/web/llm/v2/chat/completions", body, headers)
	if err != nil {
		var uerr *Error
		if errors.As(err, &uerr) && (uerr.Status == http.StatusTooManyRequests || uerr.Code == "200109") {
			return &Error{Status: http.StatusTooManyRequests, Code: uerr.Code, Retry: true, Message: uerr.Message}
		}
		return err
	}
	defer resp.Body.Close()

	// 若上游返回 HTTP 200 + application/json 业务错误包（如 200109 限流或无权访问），直接按业务错误解析而非误报 SSE 提前结束。
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		rawResp, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if readErr != nil {
			return fmt.Errorf("读取小浣熊 JSON 响应: %w", readErr)
		}
		var payload map[string]any
		if json.Unmarshal(rawResp, &payload) != nil {
			return &Error{Status: http.StatusBadGateway, Code: "invalid_json", Message: "小浣熊返回了非法的 JSON 响应"}
		}
		return raccoonJSONPayloadError(payload)
	}

	sawContent, sawTools, sawFinish := false, false, false
	return scanSSE(ctx, resp.Body, func(event string, data map[string]any) error {
		if event == "done" {
			if sawFinish {
				return nil
			}
			// 仅在前面已有内容或工具输出但上游漏发 finish_reason 时兜底；纯空流仍交给上层校验失败。
			if sawTools {
				sawFinish = true
				return emit(chunk(model.ID, map[string]any{}, "tool_calls", nil))
			}
			if sawContent {
				sawFinish = true
				return emit(chunk(model.ID, map[string]any{}, "stop", nil))
			}
			return nil
		}
		if event == "error" || data["error"] != nil {
			return raccoonJSONPayloadError(data)
		}
		if codeVal, ok := data["code"]; ok && codeVal != nil {
			if sc := strings.TrimSpace(fmt.Sprint(codeVal)); sc != "" && sc != "0" {
				return raccoonJSONPayloadError(data)
			}
		}

		frame := map[string]any{
			"object": "chat.completion.chunk",
			"model":  model.ID,
		}
		if id := text(data["id"]); id != "" {
			frame["id"] = id
		}
		if created := data["created"]; created != nil {
			frame["created"] = created
		}

		hasUsefulChoice := false
		if choices, ok := data["choices"].([]any); ok && len(choices) > 0 {
			cleanChoices := make([]any, 0, len(choices))
			for _, rawChoice := range choices {
				ch := object(rawChoice)
				if ch == nil {
					continue
				}
				rawDelta := object(ch["delta"])
				cleanDelta := map[string]any{}
				if role := text(rawDelta["role"]); role != "" {
					cleanDelta["role"] = role
				}
				if s, ok := rawDelta["content"].(string); ok && s != "" {
					cleanDelta["content"] = s
					sawContent = true
				}
				if s, ok := rawDelta["reasoning_content"].(string); ok && s != "" {
					cleanDelta["reasoning_content"] = s
					sawContent = true
				}
				if calls, ok := rawDelta["tool_calls"].([]any); ok && len(calls) > 0 {
					cleanDelta["tool_calls"] = calls
					sawTools = true
				}
				var finish any
				if fr, ok := ch["finish_reason"].(string); ok && strings.TrimSpace(fr) != "" {
					finish = fr
					sawFinish = true
				}
				// 跳过仅含 provider_specific_fields 等内部扩展、既无真实输出也无 finish_reason 的元数据帧。
				if len(cleanDelta) == 0 && finish == nil {
					continue
				}
				if len(cleanDelta) == 1 && cleanDelta["role"] != nil && finish == nil {
					continue
				}
				idx := ch["index"]
				if idx == nil {
					idx = 0
				}
				cleanChoices = append(cleanChoices, map[string]any{
					"index":         idx,
					"delta":         cleanDelta,
					"finish_reason": finish,
				})
				hasUsefulChoice = true
			}
			frame["choices"] = cleanChoices
		} else {
			frame["choices"] = []any{}
		}

		hasUsage := false
		if u := object(data["usage"]); u != nil {
			frame["usage"] = u
			hasUsage = true
		}
		if !hasUsefulChoice && !hasUsage {
			return nil
		}
		return emit(frame)
	})
}

// raccoonJSONPayloadError 将 HTTP 200 JSON 错码或 SSE 错误帧映射为统一上游错误。
func raccoonJSONPayloadError(data map[string]any) error {
	errObj := object(data["error"])
	code := safeCode(data["code"])
	if code == "" && errObj != nil {
		code = safeCode(errObj["code"])
	}
	if code == "" {
		code = "upstream_error"
	}
	if reason, forbidden := detectProviderModelForbidden(data, code); forbidden {
		return &Error{Status: http.StatusBadRequest, Code: "model_unavailable", ModelForbidden: true, Message: "当前账号套餐无权使用该模型", InternalReason: reason}
	}
	retry := code == "200109"
	status := http.StatusBadGateway
	if retry {
		status = http.StatusTooManyRequests
	}
	return &Error{Status: status, Code: code, Retry: retry}
}

// ClaimRaccoonMobileReward 显式手动领取指定商汤小浣熊账号的移动端首次登录 3000 积分奖励。
// 按账号单飞互斥，遵循账号显式代理、凭证刷新与在途保护，不修改桌面端可信设备绑定；
// 新领到积分后通过 m.Quota 单飞路径原子刷新官方额度快照。
func (m *Manager) ClaimRaccoonMobileReward(ctx context.Context, id string) (RaccoonRewardStatus, error) {
	m.mu.Lock()
	rt := m.running[id]
	if rt == nil {
		m.mu.Unlock()
		return RaccoonRewardStatus{}, os.ErrNotExist
	}
	var account Account
	for _, a := range m.data.Accounts {
		if a.ID == id {
			account = a
			break
		}
	}
	if !SupportsRaccoon(account.Targets) {
		m.mu.Unlock()
		return RaccoonRewardStatus{}, ErrMobileRewardUnsupported
	}
	if rt.importing {
		m.mu.Unlock()
		return RaccoonRewardStatus{}, errors.New("账号正在导入凭证，请稍后再试")
	}
	if flight := rt.mobileRewardFlight; flight != nil {
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return RaccoonRewardStatus{}, ctx.Err()
		case <-flight.done:
			return flight.status, flight.err
		}
	}
	flight := &mobileRewardFlight{done: make(chan struct{})}
	rt.mobileRewardFlight = flight
	rt.inFlight++
	m.mu.Unlock()

	func() {
		defer func() {
			m.mu.Lock()
			if rt.mobileRewardFlight == flight {
				rt.mobileRewardFlight = nil
			}
			rt.inFlight--
			m.wakeLocked()
			m.mu.Unlock()
			close(flight.done)
		}()

		rctx, err := m.route(ctx, account.ProxyID)
		if err != nil {
			flight.err = err
			return
		}
		cred, err := m.credential(rctx, id, "raccoon:cn")
		if err != nil {
			flight.err = err
			return
		}
		adapter := m.adapters["raccoon"].(*Raccoon)
		status, err := adapter.grantMobileLoginPoints(rctx, cred)
		if err != nil {
			flight.status, flight.err = status, err
			return
		}

		m.mu.Lock()
		for i := range m.data.Accounts {
			if m.data.Accounts[i].ID == id {
				prev := m.data.Accounts[i].MobileReward
				copied := status
				m.data.Accounts[i].MobileReward = &copied
				if saveErr := m.saveLocked(); saveErr != nil {
					m.data.Accounts[i].MobileReward = prev
					m.mu.Unlock()
					flight.status, flight.err = status, fmt.Errorf("保存移动端奖励状态: %w", saveErr)
					return
				}
				break
			}
		}
		m.mu.Unlock()

		if status.Status == "granted" {
			if _, qerr := m.Quota(ctx, id, true); qerr != nil {
				log.Printf("[providers] 小浣熊领奖后刷新额度快照失败 id=%s: %v", id, qerr)
			}
		}
		flight.status = status
	}()
	return flight.status, flight.err
}

// RunRaccoonKeepalive 在每晚保活排程中对商汤小浣熊账号执行低频按需续期与可信设备心跳。
func (m *Manager) RunRaccoonKeepalive(ctx context.Context, includeDisabled bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	var ids []string
	for _, a := range m.data.Accounts {
		if !SupportsRaccoon(a.Targets) {
			continue
		}
		if a.Disabled && !includeDisabled {
			continue
		}
		if rt := m.running[a.ID]; rt != nil && rt.blocked {
			continue
		}
		ids = append(ids, a.ID)
	}
	pacer := m.checkinPace
	m.mu.Unlock()

	if len(ids) == 0 {
		return
	}
	adapter := m.adapters["raccoon"].(*Raccoon)
	needDelay := false
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		// 先检查是否需要跳过，再按节流等待，避免空等或等待期间占用 inFlight 槽位。
		m.mu.Lock()
		rt := m.running[id]
		var account Account
		found := false
		for _, a := range m.data.Accounts {
			if a.ID == id {
				account = a
				found = true
				break
			}
		}
		if !found || rt == nil || rt.importing || rt.blocked || (account.Disabled && !includeDisabled) {
			m.mu.Unlock()
			continue
		}
		unrefreshable := account.Credential.TokenKind == "iam" || isRaccoonIAMToken(account.Credential.AccessToken) || strings.TrimSpace(account.Credential.RefreshToken) == ""
		if unrefreshable && account.Credential.ExpiresAt > 0 && account.Credential.ExpiresAt <= time.Now().Add(5*time.Minute).Unix() {
			m.mu.Unlock()
			log.Printf("[providers] 小浣熊保活跳过 id=%s（不可刷新凭证已过期，请重新登录）", id)
			continue
		}
		m.mu.Unlock()

		if needDelay {
			if pacer != nil {
				if !pacer(ctx, ProviderCheckinDelay) {
					return
				}
			} else {
				select {
				case <-ctx.Done():
					return
				case <-time.After(ProviderCheckinDelay):
				}
			}
		}
		if ctx.Err() != nil {
			return
		}

		m.mu.Lock()
		rt = m.running[id]
		found = false
		for _, a := range m.data.Accounts {
			if a.ID == id {
				account = a
				found = true
				break
			}
		}
		if !found || rt == nil || rt.importing || rt.blocked || (account.Disabled && !includeDisabled) {
			m.mu.Unlock()
			continue
		}
		rt.inFlight++
		m.mu.Unlock()
		needDelay = true

		func() {
			defer func() {
				m.mu.Lock()
				rt.inFlight--
				m.wakeLocked()
				m.mu.Unlock()
			}()
			callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			rctx, err := m.route(callCtx, account.ProxyID)
			if err != nil {
				log.Printf("[providers] 小浣熊保活跳过 id=%s（代理不可用）: %v", id, err)
				return
			}
			cred, err := m.credential(rctx, id, "raccoon:cn")
			if err != nil {
				log.Printf("[providers] 小浣熊保活刷新凭证失败 id=%s: %v", id, err)
				return
			}
			// 若尚未绑定过可信设备先绑定，否则发送一次低频心跳。
			if cred.TrustedDeviceID == "" {
				if devID, bindErr := adapter.bindCurrentDevice(rctx, cred); bindErr != nil {
					log.Printf("[providers] 小浣熊保活绑定设备失败 id=%s: %v", id, bindErr)
				} else if devID != "" {
					m.mu.Lock()
					for idx := range m.data.Accounts {
						if m.data.Accounts[idx].ID == id {
							prev := m.data.Accounts[idx].Credential.TrustedDeviceID
							m.data.Accounts[idx].Credential.TrustedDeviceID = devID
							if saveErr := m.saveLocked(); saveErr != nil {
								m.data.Accounts[idx].Credential.TrustedDeviceID = prev
								log.Printf("[providers] 小浣熊保活保存可信设备 ID 失败 id=%s: %v", id, saveErr)
							}
							break
						}
					}
					m.mu.Unlock()
				}
			}
			if hbErr := adapter.deviceHeartbeat(rctx, cred); hbErr != nil {
				log.Printf("[providers] 小浣熊设备心跳失败 id=%s: %v", id, hbErr)
			}
		}()
	}
}
