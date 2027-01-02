// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/yreidev/workbuddy2api-panel/internal/glob"
	"github.com/yreidev/workbuddy2api-panel/internal/targets"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
	"github.com/yreidev/workbuddy2api-panel/internal/usage"
)

type Binding struct {
	Epoch     string    `json:"epoch,omitempty"`
	AccountID string    `json:"account_id"`
	SessionID string    `json:"session_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Request struct {
	Target, Model, KeyID, Session string
	RequestID                     string
	SlotWait                      *time.Duration // 从配置取得本地排队预算。
	// TestAccountID 仅供管理员单号测活：固定账号、只试一次、不读写粘性绑定。
	TestAccountID string
	Body          []byte
	MaxRotate     int
	// Allow 每次选号和发出请求前重新读取密钥与分组权限。
	Allow func(target string, groups []string) bool
}

type Result struct {
	ProxyID                        string
	ProxyName                      string
	AccountID                      string
	AccountName                    string
	Attempts                       int
	PromptTokens, CompletionTokens int64
	TokensKnown                    bool
	Charge                         float64
	ChargeKnown                    bool
	Unit                           string
	Started                        bool
	Dispatched                     bool // 上游已创建会话或入队受理（可能已产生扣费，禁止跨候选重放）。
	LedgerPending                  bool // 上游完成，账本尚待补写。
}

// Catalog 只拉取调用方可见账号的目录，不把其他分组的模型暴露给客户端。
func (m *Manager) Catalog(ctx context.Context, allow func(string, []string) bool) []map[string]any {
	out, _ := m.CatalogDetails(ctx, allow, false)
	return out
}

// CatalogDetails 面板可强制刷新并显示局部失败；客户端目录沿用缓存和权限过滤。
func (m *Manager) CatalogDetails(ctx context.Context, allow func(string, []string) bool, force bool) ([]map[string]any, []string) {
	out := []map[string]any{}
	var failures []string
	if m == nil {
		return out, failures
	}
	type catalog struct {
		account, target, epoch string
		models                 []Model
		err                    error
	}
	var catalogs []catalog
	for _, a := range m.List() {
		for _, target := range a.Targets {
			current, ok := m.catalogAccount(a.ID, target, allow)
			if !ok {
				continue
			}
			models, err := m.Models(ctx, a.ID, target, force)
			if err != nil {
				log.Printf("[providers] 拉取模型 account=%s target=%s: %v", a.ID, target, err)
			}
			catalogs = append(catalogs, catalog{a.ID, target, current.BindingEpoch, models, err})
		}
	}
	// 全部上游查询结束后才按来源授权并去重，已移出分组的账号也不能影响同名模型。
	seen := map[string]bool{}
	for _, c := range catalogs {
		current, ok := m.catalogAccount(c.account, c.target, allow)
		if !ok || current.BindingEpoch != c.epoch {
			continue
		}
		if c.err != nil {
			failures = append(failures, fmt.Sprintf("%s (%s): %v", c.target, c.account, c.err))
			continue
		}
		for _, md := range c.models {
			id := targets.Public(c.target, md.ID)
			if seen[id] || !force && (accountBlocksModel(current, id, true) || m.modelBlocked != nil && m.modelBlocked(c.target, md.ID, current.Groups)) {
				continue
			}
			seen[id] = true
			entry := map[string]any{
				"id":                 id,
				"object":             "model",
				"owned_by":           strings.Split(c.target, ":")[0],
				"target":             c.target,
				"name":               md.Name,
				"supports_tool_call": md.Tools,
				"modalities":         map[string][]string{"input": {"text"}},
				"validated":          false,
			}
			if md.SupportsImages != nil && *md.SupportsImages {
				entry["supports_images"] = true
				entry["modalities"] = map[string][]string{"input": {"text", "image"}}
			}
			if md.Context > 0 {
				entry["context_length"] = md.Context
			}
			if md.MaxOutput > 0 {
				entry["max_output_tokens"] = md.MaxOutput
			}
			if md.SupportsReasoning != nil {
				entry["supports_reasoning"] = *md.SupportsReasoning
				if *md.SupportsReasoning {
					if md.CanDisableThinking {
						entry["can_disable_thinking"] = true
					}
					if len(md.Efforts) > 0 {
						entry["reasoning_supported_efforts"] = slices.Clone(md.Efforts)
						entry["supported_reasoning_levels"] = slices.Clone(md.Efforts)
					}
					if md.DefaultEffort != "" {
						entry["reasoning_default_effort"] = md.DefaultEffort
					}
				}
			}
			out = append(out, entry)
		}
	}
	return out, failures
}

func (m *Manager) catalogAccount(id, target string, allow func(string, []string) bool) (Account, bool) {
	m.mu.Lock()
	for _, a := range m.data.Accounts {
		if a.ID == id && slices.Contains(a.Targets, target) && !a.Disabled && !m.running[id].blocked {
			// 分组和限制在编辑时整体替换，回调不持有管理器锁。
			m.mu.Unlock()
			return a, allow == nil || allow(target, a.Groups)
		}
	}
	m.mu.Unlock()
	return Account{}, false
}

// Availability 表示指定平台目标与模型此刻在本地池中的只读就绪度（不发起网络请求、不阻塞）。
type Availability int

const (
	AvailabilityNone Availability = iota // 无可用账号（未配置、全部停用/冷却/无权限/屏蔽/线路不可用/新鲜目录无此模型）
	AvailabilityBusy                     // 存在健康可派发账号，但当前均在途占满
	AvailabilityIdle                     // 存在至少一个空闲健康的可派发账号
)

// ValidateChat 校验对话请求体是否符合该平台当前开放的协议与内容能力（例如纯文本限制、TraeWork 禁用客户端工具）。
func ValidateChat(target string, raw []byte) error {
	return validateChat(target, raw)
}

func validateChat(target string, raw []byte) error {
	var body struct {
		Messages []struct {
			Role      string `json:"role"`
			Content   any    `json:"content"`
			ToolCalls []any  `json:"tool_calls"`
		} `json:"messages"`
		Tools []any `json:"tools"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return fmt.Errorf("解析对话请求: %w", err)
	}
	if len(body.Messages) == 0 {
		return errors.New("messages 不能为空")
	}
	for _, msg := range body.Messages {
		if target == "traework:cn" && (msg.Role == "tool" || len(msg.ToolCalls) > 0 || len(body.Tools) > 0) {
			return errors.New("TraeWork 当前仅开放文本对话，请使用 Trae Code 或 Qoder 完成客户端工具调用")
		}
		switch content := msg.Content.(type) {
		case nil, string:
		case []any:
			for _, part := range content {
				p := object(part)
				kind := text(p["type"])
				switch kind {
				case "text":
					if _, ok := p["text"].(string); !ok {
						return errors.New("文本内容缺少 text 字符串")
					}
				case "image_url":
					switch target {
					case "raccoon:cn":
						if err := validateImageURLPart(p); err != nil {
							return err
						}
					case "traecode:cn":
						if !strings.EqualFold(strings.TrimSpace(msg.Role), "user") {
							return errors.New("Trae Code 通道仅支持在用户消息中传入图片，不支持工具结果或系统/助手消息中的图片")
						}
						if err := validateImageURLPart(p); err != nil {
							return err
						}
					default:
						return errors.New("该平台首期仅支持文本内容，不支持图片或其他多模态内容")
					}
				default:
					switch target {
					case "raccoon:cn":
						return errors.New("小浣熊通道当前仅支持文本与图片（image_url）内容，不支持其他多模态内容")
					case "traecode:cn":
						return errors.New("Trae Code 通道当前仅支持文本与图片（image_url）内容，不支持其他多模态内容")
					default:
						return errors.New("该平台首期仅支持文本内容，不支持图片或其他多模态内容")
					}
				}
			}
		default:
			return errors.New("message.content 必须是文本或内容段数组")
		}
	}
	if target == "traecode:cn" {
		// 前置校验当前轮实际要上传的图片（远程链接、张数、体积与 MIME），避免先选号/刷新或上传半途再报 400；
		// 更早历史轮的旧图在 V5 中仅作 [图片] 占位，不在此拦停当前轮纯文本请求。
		lastUser := -1
		for i, msg := range body.Messages {
			if strings.EqualFold(strings.TrimSpace(msg.Role), "user") {
				lastUser = i
			}
		}
		if lastUser >= 0 {
			start := lastUser
			for start > 0 && strings.EqualFold(strings.TrimSpace(body.Messages[start-1].Role), "user") {
				start--
			}
			var curURLs []string
			for i := start; i < len(body.Messages) && strings.EqualFold(strings.TrimSpace(body.Messages[i].Role), "user"); i++ {
				curURLs = append(curURLs, v5MessageImageURLs(body.Messages[i].Content)...)
			}
			if _, err := v5ParseCurrentTurnImages(curURLs); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateImageURLPart 校验 OpenAI 标准的 image_url 内容段：
// 对齐商汤小浣熊官方 Box-Agent（box_agent/llm/openai_client.py），仅放行合法的
// data:image/...;base64,... 内联图片或 http(s):// 图片地址，拒绝空数据或本地文件协议。
func validateImageURLPart(p map[string]any) error {
	img := object(p["image_url"])
	if img == nil {
		return errors.New("图片内容缺少 image_url 对象")
	}
	rawURL, ok := img["url"].(string)
	if !ok {
		return errors.New("图片内容缺少 image_url.url 字符串")
	}
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("图片内容的 image_url.url 不能为空")
	}
	if detail, exists := img["detail"]; exists && detail != nil {
		if _, ok := detail.(string); !ok {
			return errors.New("图片内容的 image_url.detail 必须是字符串")
		}
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "data:image/") {
		comma := strings.IndexByte(trimmed, ',')
		if comma < 0 || !strings.Contains(lower[:comma], ";base64") {
			return errors.New("内联图片仅支持 data:image/<type>;base64,<data> 格式")
		}
		if strings.TrimSpace(trimmed[comma+1:]) == "" {
			return errors.New("内联图片缺少 base64 数据")
		}
		return nil
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Host == "" {
			return errors.New("图片地址格式无效")
		}
		return nil
	}
	return errors.New("图片地址仅支持 data:image/...;base64,... 或 http(s):// URL")
}

func modelNotAvailable() error {
	return &Error{Status: 404, Code: "model_not_available_for_account", Message: "可选账号的目录不包含这个模型"}
}

func accountBlocksModel(a Account, publicID string, includeAuto bool) bool {
	if slices.ContainsFunc(a.BlockedModels, func(pattern string) bool { return glob.Match(pattern, publicID) }) {
		return true
	}
	if includeAuto {
		return slices.ContainsFunc(a.AutoBlockedModels, func(b AutoBlockedModel) bool { return strings.EqualFold(b.Model, publicID) })
	}
	return false
}

func (m *Manager) proxyUsable(proxyID string) bool {
	if m.proxies == nil {
		return proxyID == ""
	}
	if proxyID == "" {
		return !m.proxies.Settings().RequireBound
	}
	_, _, usable, _ := m.proxies.CheckProxy(proxyID)
	return usable
}

// CatalogHasKnownModel 只读检查该目标下已缓存且未过期的启用账号目录是否包含指定模型（不关心账号临时冷却或在途状态，不发起远程请求）。
// known=false 表示当前尚无任何新鲜有效的目录缓存可供判断。
func (m *Manager) CatalogHasKnownModel(target, model string) (has, known bool) {
	if m == nil || !targets.Valid(target) || targets.WorkBuddy(target) || strings.TrimSpace(model) == "" {
		return false, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for _, a := range m.data.Accounts {
		rt := m.running[a.ID]
		if a.Disabled || rt.blocked || !slices.Contains(a.Targets, target) {
			continue
		}
		catalog := rt.catalogs[target]
		if !catalog.fresh(now) || catalog.unavailable != nil {
			continue
		}
		known = true
		if slices.ContainsFunc(catalog.models, func(md Model) bool { return md.ID == model }) {
			return true, true
		}
	}
	return false, known
}

// Availability 只读探测当前目标与原生模型在池中的就绪态，供多候选路由在选前快筛与分层。
// 不发起远端目录刷新：目录尚未拉取或缓存已过期时按潜在可服务处理，由执行期按需拉取确认。
func (m *Manager) Availability(target, model string, allow func(string, []string) bool) Availability {
	if m == nil || !targets.Valid(target) || targets.WorkBuddy(target) || strings.TrimSpace(model) == "" {
		return AvailabilityNone
	}
	type snap struct {
		groups  []string
		proxyID string
	}
	m.mu.Lock()
	snapped := make(map[string]snap, len(m.data.Accounts))
	for _, a := range m.data.Accounts {
		rt := m.running[a.ID]
		if !a.Disabled && !a.Paused && !rt.blocked && slices.Contains(a.Targets, target) {
			snapped[a.ID] = snap{groups: slices.Clone(a.Groups), proxyID: a.ProxyID}
		}
	}
	m.mu.Unlock()
	if len(snapped) == 0 {
		return AvailabilityNone
	}
	allowed := make(map[string]bool, len(snapped))
	for id, s := range snapped {
		if !m.proxyUsable(s.proxyID) {
			continue
		}
		if allow != nil && !allow(target, s.groups) {
			continue
		}
		if m.modelBlocked != nil && m.modelBlocked(target, model, s.groups) {
			continue
		}
		allowed[id] = true
	}
	if len(allowed) == 0 {
		return AvailabilityNone
	}
	publicID := targets.Public(target, model)
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	hasBusy := false
	for _, a := range m.data.Accounts {
		if !allowed[a.ID] {
			continue
		}
		rt := m.running[a.ID]
		if a.Disabled || a.Paused || rt.blocked || !slices.Contains(a.Targets, target) {
			continue
		}
		if accountBlocksModel(a, publicID, true) || now.Before(rt.coolUntil) {
			continue
		}
		catalog := rt.catalogs[target]
		if catalog.fresh(now) && catalog.unavailable == nil && !slices.ContainsFunc(catalog.models, func(md Model) bool { return md.ID == model }) {
			continue
		}
		if rt.inFlight > 0 {
			hasBusy = true
			continue
		}
		return AvailabilityIdle
	}
	if hasBusy {
		return AvailabilityBusy
	}
	return AvailabilityNone
}

func (m *Manager) Execute(ctx context.Context, req Request, emit func(map[string]any) error) (Result, error) {
	var result Result

	if !targets.Valid(req.Target) || targets.WorkBuddy(req.Target) {
		return result, &Error{Status: 400, Code: "invalid_target"}
	}
	if strings.TrimSpace(req.Model) == "" {
		return result, &Error{Status: 400, Code: "invalid_model", Message: "平台模型名缺少原生模型 ID"}
	}
	if m == nil {
		return result, &Error{Status: 503, Code: "provider_not_configured"}
	}
	if err := validateChat(req.Target, req.Body); err != nil {
		var pe *Error
		if errors.As(err, &pe) && pe.Status != 0 && pe.Code != "" {
			return result, pe
		}
		return result, &Error{Status: 400, Code: "unsupported_content", Message: err.Error()}
	}
	if req.MaxRotate <= 0 {
		req.MaxRotate = 3
	}
	probing := req.TestAccountID != ""
	if probing {
		req.MaxRotate = 1
		req.Session = ""
	}
	waitBudget := 30 * time.Second
	if req.SlotWait != nil {
		waitBudget = *req.SlotWait
	}
	if req.RequestID == "" {
		req.RequestID = uuid.NewString()
	}
	hash := sha256.Sum256([]byte(req.KeyID + "\x00" + req.Target + "\x00" + req.Session))
	bindingKey := hex.EncodeToString(hash[:])
	tried := map[string]bool{}
	// 状态广播会反复唤醒请求。已入队的请求保留等待名额，直到取得槽位或退出。
	queued := false
	defer func() {
		if queued {
			m.mu.Lock()
			m.leaveQueueLocked(req.KeyID)
			m.mu.Unlock()
		}
	}()
	var held *runtime
	release := func() {
		if held != nil {
			m.mu.Lock()
			held.inFlight--
			m.wakeLocked()
			m.mu.Unlock()
			held = nil
		}
	}
	defer release()
	var lastErr error
	forbiddenSkips := 0
	maxAttempts := req.MaxRotate
	for result.Attempts < maxAttempts {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if err := m.FlushActivity(); err != nil {
			log.Printf("[providers] 重试平台账本 request=%s: %v", req.RequestID, err)
			return result, &Error{Status: 503, Code: "ledger_unavailable", Message: "平台账本暂时无法写入"}
		}
		// 先在锁外评估 req.Allow 与外部屏蔽规则（避免持 Manager.mu 回调 apikeys.Store / pool.Pool 锁），再持锁选号并校验分组未变。
		var allowed map[string]bool
		var extBlocked map[string]bool
		var snapped map[string][]string
		if req.Allow != nil || m.modelBlocked != nil {
			m.mu.Lock()
			snapped = make(map[string][]string, len(m.data.Accounts))
			for _, a := range m.data.Accounts {
				if (!probing || a.ID == req.TestAccountID) && !tried[a.ID] && slices.Contains(a.Targets, req.Target) {
					snapped[a.ID] = slices.Clone(a.Groups)
				}
			}
			m.mu.Unlock()
			if req.Allow != nil {
				allowed = make(map[string]bool, len(snapped))
			}
			if m.modelBlocked != nil {
				extBlocked = make(map[string]bool, len(snapped))
			}
			for id, groups := range snapped {
				if req.Allow != nil {
					allowed[id] = req.Allow(req.Target, groups)
				}
				if m.modelBlocked != nil {
					extBlocked[id] = m.modelBlocked(req.Target, req.Model, groups)
				}
			}
		}
		m.mu.Lock()
		now := time.Now()
		var chosen *Account
		var binding Binding
		if !probing {
			binding = m.data.Bindings[bindingKey]
		}
		if !now.Before(binding.ExpiresAt) {
			binding = Binding{}
		}
		waiting := false
		modelMissing := false
		modelBlockedOnly := false
		groupsChanged := false
		publicID := targets.Public(req.Target, req.Model)
		for _, a := range m.data.Accounts {
			rt := m.running[a.ID]
			if probing && a.ID != req.TestAccountID {
				continue
			}
			if (a.Disabled || a.Paused) && !probing || rt.blocked || tried[a.ID] || !slices.Contains(a.Targets, req.Target) {
				continue
			}
			if req.Allow != nil || m.modelBlocked != nil {
				snapGroups, existed := snapped[a.ID]
				if !existed || !slices.Equal(a.Groups, snapGroups) {
					groupsChanged = true
					continue
				}
				if req.Allow != nil && !allowed[a.ID] {
					continue
				}
			}
			if accountBlocksModel(a, publicID, !probing) || extBlocked[a.ID] {
				modelBlockedOnly = true
				continue
			}
			if !probing && now.Before(rt.coolUntil) {
				continue
			}
			catalog := rt.catalogs[req.Target]
			if (!probing || rt.inFlight == 0) && catalog.fresh(now) && catalog.unavailable == nil && !slices.ContainsFunc(catalog.models, func(md Model) bool { return md.ID == req.Model }) {
				modelMissing = true
				continue
			}
			if rt.inFlight > 0 {
				if probing {
					m.mu.Unlock()
					return result, &Error{Status: 409, Code: "account_busy", Message: "账号有在途请求，请稍后测活"}
				}
				waiting = true
				continue
			}
			candidate := a
			if chosen == nil || a.ID == binding.AccountID && now.Before(binding.ExpiresAt) || chosen.ID != binding.AccountID && (a.Priority < chosen.Priority || a.Priority == chosen.Priority && rt.lastUsed.Before(m.running[chosen.ID].lastUsed)) {
				chosen = &candidate
			}
		}
		if chosen == nil && groupsChanged {
			m.mu.Unlock()
			continue
		}
		if chosen == nil {
			if waiting {
				if waitBudget <= 0 {
					m.mu.Unlock()
					return result, slotWaitExpired()
				}
				if !queued {
					if err := m.joinQueueLocked(req.KeyID); err != nil {
						m.mu.Unlock()
						return result, err
					}
					queued = true
				}
				changed := m.changed
				m.mu.Unlock()
				before := time.Now()
				err := waitForSlot(ctx, changed, waitBudget)
				waitBudget -= time.Since(before)
				if err != nil {
					return result, err
				}
				if waitBudget <= 0 {
					return result, slotWaitExpired()
				}
				continue
			}
			m.mu.Unlock()
			if modelMissing && lastErr == nil {
				return result, modelNotAvailable()
			}
			if lastErr != nil {
				return result, lastErr
			}
			if modelBlockedOnly {
				return result, &Error{Status: 400, Code: "model_unavailable", Message: "可用账号均已屏蔽或无权使用该模型"}
			}
			return result, &Error{Status: 503, Code: "no_available_account"}
		}
		if queued {
			m.leaveQueueLocked(req.KeyID)
			queued = false
		}
		a := *chosen
		rt := m.running[a.ID]
		rt.inFlight++
		held = rt
		rt.lastUsed = now
		m.mu.Unlock()
		tried[a.ID] = true
		models, err := m.Models(ctx, a.ID, req.Target, false)
		var md Model
		if err == nil {
			index := slices.IndexFunc(models, func(v Model) bool { return v.ID == req.Model })
			if index < 0 {
				release()
				if lastErr == nil {
					lastErr = modelNotAvailable()
				}
				continue
			}
			md = models[index]
		}
		result.AccountID = a.ID
		result.AccountName = a.Name
		result.ProxyID = a.ProxyID
		result.ProxyName = m.proxyName(a.ProxyID)
		result.Attempts++
		var credential Credential
		routed := ctx
		if err == nil {
			routed, err = m.route(ctx, a.ProxyID)
		}
		if err == nil {
			credential, err = m.credential(routed, a.ID, req.Target)
		}
		checkDispatch := func() error {
			m.mu.Lock()
			var groups []string
			eligible := false
			for _, current := range m.data.Accounts {
				if current.ID == a.ID && ((!current.Disabled && !current.Paused) || probing) && !rt.blocked &&
					slices.Contains(current.Targets, req.Target) {
					eligible = true
					groups = slices.Clone(current.Groups)
					break
				}
			}
			m.mu.Unlock()
			if !eligible || (req.Allow != nil && !req.Allow(req.Target, groups)) {
				return &Error{Status: 403, Code: "target_not_allowed"}
			}
			return nil
		}
		if err == nil {
			err = checkDispatch()
			routed = context.WithValue(routed, dispatchCheckKey{}, checkDispatch)
			routed = context.WithValue(routed, credentialRefreshKey{}, func(rctx context.Context) (Credential, error) {
				return m.credential(rctx, a.ID, req.Target)
			})
		}
		upstreamSession := uuid.NewString()
		if req.Session != "" && binding.AccountID == a.ID && now.Before(binding.ExpiresAt) {
			upstreamSession = binding.SessionID
		}
		finished := false
		result.Started = false
		result.TokensKnown = false
		result.PromptTokens = 0
		result.CompletionTokens = 0
		result.Charge, result.ChargeKnown, result.Unit = 0, false, ""
		meter := requestMeter{target: req.Target}
		if err == nil {
			err = m.adapters[strings.Split(req.Target, ":")[0]].Chat(routed, req.Target, credential, md, req.Body, upstreamSession, func(frame map[string]any) error {
				u := object(frame["usage"])
				if u != nil {
					if err := meter.observe(u); err != nil {
						result.Charge, result.ChargeKnown, result.Unit = 0, false, ""
						return fmt.Errorf("读取平台计费 target=%s account=%s: %w", req.Target, a.ID, err)
					}
					result.Charge, result.ChargeKnown = meter.charge()
					if result.ChargeKnown {
						result.Unit = "credits"
					}
					if u["prompt_tokens"] != nil && u["completion_tokens"] != nil {
						for _, field := range []string{"prompt_tokens", "completion_tokens"} {
							value, ok := u[field].(float64)
							if !ok || value < 0 || value >= float64(math.MaxInt64) || math.Trunc(value) != value {
								return fmt.Errorf("平台 usage.%s 必须为非负整数", field)
							}
						}
						prompt, completion := number(u["prompt_tokens"]), number(u["completion_tokens"])
						if prompt > math.MaxInt64-completion {
							return errors.New("平台 usage token 总数溢出")
						}
						result.TokensKnown = true
						result.PromptTokens = prompt
						result.CompletionTokens = completion
					}
				}
				hasOutput := false
				if choices, ok := frame["choices"].([]any); ok {
					for _, v := range choices {
						choice := object(v)
						if delta := object(choice["delta"]); len(delta) > 0 {
							for _, dv := range delta {
								if dv != nil {
									hasOutput = true
									break
								}
							}
						}
						if value := choice["finish_reason"]; value != nil {
							reason, ok := value.(string)
							if !ok {
								return errors.New("平台 finish_reason 必须为字符串")
							}
							if strings.TrimSpace(reason) != "" {
								finished = true
								hasOutput = true
							}
						}
					}
				}
				hasTokens := u != nil && (u["prompt_tokens"] != nil || u["completion_tokens"] != nil || u["total_tokens"] != nil)
				// 纯内部计费帧（如 TraeWork defer 查询的单次扣费）只更新 meter，不置 Started 也不下发客户端，
				// 避免前置失败时把 HTTP 5xx 污染为 HTTP 200 空流。
				if !hasOutput && !hasTokens {
					return nil
				}
				frame["model"] = targets.Public(req.Target, req.Model)
				if hasOutput {
					result.Started = true
				}
				return emit(frame)
			})
			if err == nil && !finished {
				err = errors.New("平台对话提前结束，缺少 finish_reason")
			}
		}
		routeFailure := upstream.IsRouteError(err)
		var upstreamErr *Error
		var dispatched *dispatchedError
		isDispatched := errors.As(err, &dispatched)
		if isDispatched {
			result.Dispatched = true
		}
		modelForbidden := errors.As(err, &upstreamErr) && upstreamErr.ModelForbidden && !result.Started && !isDispatched
		retry := errors.As(err, &upstreamErr) && upstreamErr.Retry
		m.mu.Lock()
		if err != nil {
			rt.lastError = err.Error()
			if modelForbidden {
				m.recordAutoBlockedModelLocked(a.ID, publicID, upstreamErr.InternalReason)
			} else if retry && !routeFailure {
				rt.coolUntil = time.Now().Add(30 * time.Second)
			}
		} else {
			rt.lastError = ""
			if probing || !rt.coolUntil.After(now) {
				rt.coolUntil = time.Time{}
			}
			if probing {
				m.clearAutoBlockedModelLocked(a.ID, publicID)
			}
		}
		m.mu.Unlock()
		delta := Usage{AccountID: a.ID, Target: req.Target, Model: req.Model, KeyID: req.KeyID, Requests: 1}
		if err != nil {
			delta.Failed = 1
		}
		if result.TokensKnown {
			delta.TokensKnown, delta.PromptTokens, delta.CompletionTokens = 1, result.PromptTokens, result.CompletionTokens
		}
		if result.ChargeKnown {
			delta.ChargeKnown, delta.Charge, delta.Unit = 1, result.Charge, result.Unit
		}
		entry := attemptRecord{RequestID: req.RequestID, Attempt: result.Attempts, Delta: delta}
		if err == nil && req.Session != "" {
			entry.BindingKey = bindingKey
			entry.Binding = &Binding{Epoch: a.BindingEpoch, AccountID: a.ID, SessionID: upstreamSession, ExpiresAt: time.Now().Add(24 * time.Hour)}
		}
		saveErr := m.recordAttempt(entry)
		release()
		m.usage.Add(now, req.Target, a.ID, targets.Public(req.Target, req.Model), usage.Delta{
			Key: req.KeyID, PromptTokens: result.PromptTokens, CompletionTokens: result.CompletionTokens,
			HasPromptTokens: result.TokensKnown, HasCompletion: result.TokensKnown,
			TokensUnknown: !result.TokensKnown, HasLatency: true, LatencyMs: time.Since(now).Milliseconds(),
			Credit: result.Charge, HasCredit: result.ChargeKnown,
		}, err == nil)
		if saveErr != nil {
			log.Printf("[providers] 保存平台账本 request=%s attempt=%d account=%s upstream_completed=%t: %v", req.RequestID, result.Attempts, a.ID, err == nil, saveErr)
			result.LedgerPending = err == nil
			message := "平台账本写入失败"
			if result.LedgerPending {
				message = "上游已完成，平台账本待补写"
			}
			return result, &Error{Status: 502, Code: "ledger_write_failed", Message: message}
		}
		if err == nil {
			return result, nil
		}
		if routeFailure {
			// 代理地址、名称和底层错误仅供管理员排查。
			publicErr := upstreamErr
			if publicErr == nil {
				publicErr = &Error{Status: 503, Code: "proxy_not_available", Message: "账号代理线路不可用"}
			}
			if result.Started || ctx.Err() != nil || !canRetryRouteError(err) {
				return result, publicErr
			}
			lastErr = publicErr
			continue
		}
		if result.Started || ctx.Err() != nil || isDispatched {
			return result, err
		}
		if modelForbidden && !probing {
			if forbiddenSkips < 8 {
				forbiddenSkips++
				maxAttempts++
			}
			lastErr = err
			continue
		}
		// 目录为空只影响当前账号。继续选号，但沿用原目录错误，且不触发推理冷却。
		if !retry && !errors.Is(err, errQoderCatalogUnavailable) {
			return result, err
		}
		lastErr = err
	}
	return result, lastErr
}

func (m *Manager) recordAutoBlockedModelLocked(accountID, publicID, reason string) {
	idx := slices.IndexFunc(m.data.Accounts, func(acc Account) bool { return acc.ID == accountID })
	if idx < 0 {
		return
	}
	if slices.ContainsFunc(m.data.Accounts[idx].AutoBlockedModels, func(b AutoBlockedModel) bool { return strings.EqualFold(b.Model, publicID) }) {
		return
	}
	prev := m.data.Accounts[idx].AutoBlockedModels
	m.data.Accounts[idx].AutoBlockedModels = append(slices.Clone(prev), AutoBlockedModel{
		Model:  publicID,
		Reason: reason,
		At:     time.Now(),
	})
	if err := m.saveLocked(); err != nil {
		m.data.Accounts[idx].AutoBlockedModels = prev
		log.Printf("[providers] 保存自动屏蔽模型失败 account=%s model=%s: %v", accountID, publicID, err)
		return
	}
	log.Printf("[providers] 自动屏蔽无权限模型 account=%s model=%s reason=%s", accountID, publicID, reason)
}

func (m *Manager) clearAutoBlockedModelLocked(accountID, publicID string) {
	idx := slices.IndexFunc(m.data.Accounts, func(acc Account) bool { return acc.ID == accountID })
	if idx < 0 || len(m.data.Accounts[idx].AutoBlockedModels) == 0 {
		return
	}
	prev := m.data.Accounts[idx].AutoBlockedModels
	next := slices.DeleteFunc(slices.Clone(prev), func(b AutoBlockedModel) bool { return strings.EqualFold(b.Model, publicID) })
	if len(next) == len(prev) {
		return
	}
	if len(next) == 0 {
		next = nil
	}
	m.data.Accounts[idx].AutoBlockedModels = next
	if err := m.saveLocked(); err != nil {
		m.data.Accounts[idx].AutoBlockedModels = prev
		log.Printf("[providers] 保存解除自动屏蔽模型失败 account=%s model=%s: %v", accountID, publicID, err)
		return
	}
	log.Printf("[providers] 测活通过，解除自动屏蔽模型 account=%s model=%s", accountID, publicID)
}
