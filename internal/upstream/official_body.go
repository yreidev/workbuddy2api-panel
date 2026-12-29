// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// official_body.go 出站 chat body 补官方 CLI 会补的字段（WorkBuddy 桌面端 5.13.2 / 5.13.4 内置的
// @tencent-ai/codebuddy-code 2.185.0，dist/codebuddy-lite-wb.mjs 的 axiosToFetchAdapter、
// resolveCacheRetention、injectReasoningSummaryIfNeeded、buildHarnessMetadata 与
// MessageInitiatorRequestProcessor）。
package upstream

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/session"
)

// defaultCacheRetention 官方 CLI 的默认缓存保留档位（resolveCacheRetention：
// 未设 CODEBUDDY_DISABLE_PROMPT_CACHING_1H 时固定返回 "long" 并在会话内锁定）。
const defaultCacheRetention = "long"

// contextWindowStartMs 进程启动毫秒时间戳：用于生成确定性 UUIDv7 形态的 contextWindowId。
var contextWindowStartMs = time.Now().UnixMilli()

// OfficialBodyOpts 控制出站请求体按官方 CLI 2.185.0 补齐的字段参数。
type OfficialBodyOpts struct {
	// CliVersion 内置 CLI 版本（写入 extra_vars.harnessMetadata.harnessVersion）；空则取国内版默认。
	CliVersion string
	// CacheRetention 未显式带 cache_retention 时补的值；空则按官方默认 "long"。
	CacheRetention string
	// HarnessStep 当前对话轮内的步骤位置（stepIndex 与上一步 X-Conversation-Message-ID）；
	// nil 时按首步（stepIndex=0，无 previous）处理。
	HarnessStep *session.HarnessStep
	// AccountUID 本次出站选定的账号 UID，用于派生按账号隔离的 contextWindowId。
	AccountUID string
	// ConversationID 本次出站选定的会话 ID（已按账号隔离），用于稳定派生同会话的 contextWindowId。
	ConversationID string
	// ConversationRequestID 本次出站的轮次 ID，ConversationID 为空时作为 contextWindowId 兜底种子。
	ConversationRequestID string
	// ContextWindowID 显式指定 extra_vars.harnessMetadata.contextWindowId；空时由上列字段稳定派生 UUIDv7。
	ContextWindowID string
	// PromptCacheKey 当客户端原始请求体已携带 prompt_cache_key 且换号需要隔离时，替换为此值；
	// 客户端原本未携带 prompt_cache_key 时绝不自动新增。
	PromptCacheKey string
	// EnsureConsoleSystem 为 true 时在 prepareChatBody 同一趟里补 global 域兜底 system
	// （等价于出站后再调用 ensureConsoleSystem）：首条消息非 system 时前置一条
	// "You are a helpful assistant."。原先 prepare 之后另起一次整包 解码→编码，
	// 长上下文白白多花一遍 JSON；合并后零额外全量 JSON。
	EnsureConsoleSystem bool
}

type harnessPrevious struct {
	ConversationMessageID string `json:"conversationMessageId"`
}

type harnessAgent struct {
	Depth int `json:"depth"`
}

type harnessMetadataPayload struct {
	SchemaVersion   int              `json:"schemaVersion"`
	HarnessVersion  string           `json:"harnessVersion"`
	StepIndex       int              `json:"stepIndex"`
	Previous        *harnessPrevious `json:"previous,omitempty"`
	ContextWindowID string           `json:"contextWindowId"`
	Agent           harnessAgent     `json:"agent"`
}

// InjectOfficialBodyFields 用默认选项（国内版 CLI 默认版本、cache_retention="long"、首步 stepIndex=0）
// 补齐官方 CLI 请求体字段，客户端自己带了的字段均原样保留；body 不可解析时原样返回。
func InjectOfficialBodyFields(body []byte) []byte {
	return InjectOfficialBodyFieldsWithOpts(body, OfficialBodyOpts{})
}

// InjectOfficialBodyFieldsWithOpts 按官方内置 CLI 2.185.0 的 axiosToFetchAdapter 与
// MessageInitiatorRequestProcessor 补齐出站 chat/completions 请求体字段，客户端自己带了的原样保留：
//   - cache_retention：官方非自定义模型缺席时默认补 "long"（会话内一致）；
//   - reasoning_summary：带了思考档位（reasoning_effort / reasoningEffort / reasoning.effort 为字符串，
//     或 thinking.type="enabled"）时补 "auto"；
//   - extra_vars.harnessMetadata：带 messages 数组时合并补 JSON 字符串，含 schemaVersion(1)、
//     harnessVersion(CLI 版本)、stepIndex、stepIndex>0 且有上一步消息 id 时的 previous、
//     contextWindowId（按账号+会话稳定派生的 UUIDv7）、agent.depth(0)，保留客户端原有的其他 extra_vars 键；
//   - extra_vars.initiator：带 messages 数组且末尾消息为 role=="user" 时补 "user"，
//     末尾为 tool / assistant 等非 user 角色时补 "agent"；
//   - extra_vars.interactionType：带 messages 数组时补 "prompt"；
//   - prompt_cache_key：仅在原请求体已显式携带且 opts.PromptCacheKey 非空时替换为按账号隔离的值。
//
// body 为空或不是 JSON 对象时原样返回。
func InjectOfficialBodyFieldsWithOpts(body []byte, opts OfficialBodyOpts) []byte {
	if len(body) == 0 {
		return body
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return body
	}
	if !injectOfficialBodyObject(obj, opts) {
		return body
	}
	out, err := marshalJSONNoEscape(obj)
	if err != nil {
		return body
	}
	return out
}

// injectOfficialBodyObject 在原位补齐官方 CLI 字段（cache_retention / reasoning_summary /
// extra_vars.harnessMetadata / extra_vars.initiator / extra_vars.interactionType），并在换号时
// 按账号隔离客户端显式携带的 prompt_cache_key，返回是否发生改动。
// InjectOfficialBodyFieldsWithOpts 与单趟合并管线 prepareChatBody 共用。
func injectOfficialBodyObject(obj map[string]any, opts OfficialBodyOpts) bool {
	changed := false

	if _, exists := obj["cache_retention"]; !exists {
		retention := opts.CacheRetention
		if retention == "" {
			retention = defaultCacheRetention
		}
		obj["cache_retention"] = retention
		changed = true
	}

	if _, exists := obj["reasoning_summary"]; !exists && hasReasoningEffort(obj) {
		obj["reasoning_summary"] = "auto"
		changed = true
	}

	if opts.PromptCacheKey != "" {
		if cur, ok := obj["prompt_cache_key"].(string); ok && cur != "" && cur != opts.PromptCacheKey {
			obj["prompt_cache_key"] = opts.PromptCacheKey
			changed = true
		}
	}

	if msgs, ok := obj["messages"].([]any); ok {
		extra, _ := obj["extra_vars"].(map[string]any)
		extraChanged := false

		if extra == nil || !hasKey(extra, "harnessMetadata") {
			cliVer := opts.CliVersion
			if cliVer == "" {
				cliVer = defaultCliVersionCN
			}
			var step session.HarnessStep
			if opts.HarnessStep != nil {
				step = *opts.HarnessStep
			}
			ctxWinID := opts.ContextWindowID
			if ctxWinID == "" {
				ctxWinID = contextWindowIDFor(opts.AccountUID, opts.ConversationID, opts.ConversationRequestID)
			}
			meta := harnessMetadataPayload{
				SchemaVersion:   1,
				HarnessVersion:  cliVer,
				StepIndex:       step.Index,
				ContextWindowID: ctxWinID,
				Agent:           harnessAgent{Depth: 0},
			}
			if step.Index > 0 && step.PreviousMessageID != "" {
				meta.Previous = &harnessPrevious{ConversationMessageID: step.PreviousMessageID}
			}
			if rawMeta, err := json.Marshal(meta); err == nil {
				if extra == nil {
					extra = map[string]any{}
				}
				extra["harnessMetadata"] = string(rawMeta)
				extraChanged = true
			}
		}

		if extra == nil || !hasKey(extra, "initiator") {
			if initVal := trailingMessageInitiator(msgs); initVal != "" {
				if extra == nil {
					extra = map[string]any{}
				}
				extra["initiator"] = initVal
				extraChanged = true
			}
		}

		if extra == nil || !hasKey(extra, "interactionType") {
			if extra == nil {
				extra = map[string]any{}
			}
			extra["interactionType"] = "prompt"
			extraChanged = true
		}

		if extraChanged {
			obj["extra_vars"] = extra
			changed = true
		}
	}

	return changed
}

// contextWindowIDFor 派生上下文窗口 ID（带连字符 UUIDv7，36 字符）。
// 同账号同一会话多轮请求稳定返回同一值，换号时因 uid 与 convID 均不同而自动隔离；
// 48 位毫秒时间取进程启动时刻、版本位 7 与 RFC 4122 variant 与官方一致，保证同进程确定性。
func contextWindowIDFor(uid, convID, convReqID string) string {
	seed := convID
	if seed == "" {
		seed = convReqID
	}
	if seed == "" {
		seed = "\x00no-conversation"
	}
	if uid != "" {
		seed = uid + "\x00" + seed
	}
	sum := sha256.Sum256([]byte("wb2a:ctxwin:" + seed))
	var b [16]byte
	ms := uint64(contextWindowStartMs)
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	copy(b[6:], sum[:10])
	b[6] = (b[6] & 0x0f) | 0x70 // version 7
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// prepareChatBody 单趟完成出站 chat body 预处理：prepareBodyObject（原
// PrepareBodyOptWithEffortsAndDefault）+ injectOfficialBodyObject（原 InjectOfficialBodyFieldsWithOpts）。
// 长上下文请求 body 几 MB，原先要「解码→改写→编码→再解码→再改写→再编码」两轮全量 JSON；
// 现在只解码、编码各一次。输出与分两步语义等价（同一份 JSON，解码后逐字段一致）；编码
// 一律走不转义 HTML 的 marshalJSONNoEscape（对齐官方 JSON.stringify）：以前只有官方字段
// 有补写时走不转义，其余走 json.Marshal 会把文本里的 < > & 转成 \u003c 等六字节转义，
// 3MB 的纯文本长上下文实测被撑到 4.02MB（+31%），上行多传近 1MB。body 为空或不是
// JSON 对象时原样返回。
func prepareChatBody(body []byte, sanitize bool, efforts map[string][]string, defaultEfforts map[string]string, opts OfficialBodyOpts) []byte {
	if len(body) == 0 {
		return body
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return body
	}
	prepareBodyObject(obj, sanitize, efforts, defaultEfforts)
	injectOfficialBodyObject(obj, opts)
	if opts.EnsureConsoleSystem {
		ensureConsoleSystemObject(obj)
	}
	out, err := marshalJSONNoEscape(obj)
	if err != nil {
		return body
	}
	return out
}

func hasKey(m map[string]any, k string) bool {
	_, ok := m[k]
	return ok
}

// trailingMessageInitiator 判定 messages 末尾消息的发起方（对齐 5.13.x MessageInitiatorRequestProcessor）：
// 末尾为 role=="user" 返回 "user"，其余非空消息（tool / assistant / system 等续步）返回 "agent"；
// messages 为空时返回空串不写。
func trailingMessageInitiator(msgs []any) string {
	if len(msgs) == 0 {
		return ""
	}
	last, ok := msgs[len(msgs)-1].(map[string]any)
	if !ok {
		return ""
	}
	role, _ := last["role"].(string)
	if strings.EqualFold(strings.TrimSpace(role), "user") {
		return "user"
	}
	return "agent"
}

// marshalJSONNoEscape 同 JS JSON.stringify，不把 <、>、& 转义为 \u003c 等形式。
func marshalJSONNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// hasReasoningEffort 报告 body 是否带了思考档位（对齐 5.13.x injectReasoningSummaryIfNeeded）：
// reasoning_effort / reasoningEffort / reasoning.effort 任一为字符串，或 thinking.type="enabled"。
// thinking.type="disabled" 不触发。
func hasReasoningEffort(obj map[string]any) bool {
	for _, k := range []string{"reasoning_effort", "reasoningEffort"} {
		if _, ok := obj[k].(string); ok {
			return true
		}
	}
	if r, ok := obj["reasoning"].(map[string]any); ok {
		if _, ok := r["effort"].(string); ok {
			return true
		}
	}
	if th, ok := obj["thinking"].(map[string]any); ok {
		if typ, _ := th["type"].(string); strings.EqualFold(strings.TrimSpace(typ), "enabled") {
			return true
		}
	}
	return false
}
