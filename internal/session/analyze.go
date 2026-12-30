// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// analyze.go 选号前会话分析的「一次解码」合并版。
//
// handler 在选号前要用到五样东西：会话粘性键（ExtractKey）、会话头族 conversationId
// （ResolveConversationID）、对话摘要（ParseConversation）、对话轮（ParseTurn）、带图
// 判定（原 server.hasImagePart）。改造前它们各自把整包 body 解一遍 JSON——长上下文
// body 几十 MB 时（实测 31MB 选号段 7.7s）这是选号前的主要 CPU 开销。
// AnalyzeRequest 只解一次（typed struct，content/tool_calls 留 RawMessage），把五项
// 一次算出来；畸形 payload（字段类型不符导致 typed 解码失败）回退到逐个老函数，
// 语义与改造前保持一致。
package session

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// jsonStringValue 尝试把 JSON 字符串 raw 直接解出文本，不经过 json.Unmarshal 的
// 全量转义扫描：当 raw 是「无反斜杠、无内嵌引号且为合法 UTF-8」的普通字符串时，
// 去掉两端引号即与 json.Unmarshal 完全等价。含转义或非法 UTF-8 字节（json.Unmarshal
// 会替换为 U+FFFD）时回退到 json.Unmarshal，保证字符串与多模态数组形态签名完全一致。
func jsonStringValue(raw json.RawMessage) (string, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) < 2 || b[0] != '"' || b[len(b)-1] != '"' {
		return "", false
	}
	inner := b[1 : len(b)-1]
	if bytes.IndexByte(inner, '\\') >= 0 || bytes.IndexByte(inner, '"') >= 0 || !utf8.Valid(inner) {
		return "", false
	}
	return string(inner), true
}

// RequestAnalysis 一次解码 body 得到的会话派生信息，各字段与对应老函数同口径。
type RequestAnalysis struct {
	Key            string       // 同 ExtractKey
	ConversationID string       // 同 ResolveConversationID
	PromptCacheKey string       // 客户端显式传入的顶层 prompt_cache_key（无则为空）
	Conv           Conversation // 同 ParseConversation
	Turn           Turn         // 同 ParseTurn
	HasImage       bool         // 同 HasImagePart
}

// AnalyzeRequest 一次解码 body，算出选号前需要的全部会话派生信息。
func AnalyzeRequest(body []byte) RequestAnalysis {
	if len(body) == 0 {
		return RequestAnalysis{}
	}
	var v struct {
		Metadata         map[string]any `json:"metadata"`
		ConversationID   any            `json:"conversation_id"`
		ConversationIDCa any            `json:"conversationId"`
		PromptCacheKey   any            `json:"prompt_cache_key"`
		UserID           any            `json:"user_id"`
		Messages         []turnMessage  `json:"messages"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		// 畸形形态（messages 非数组、role 非字符串等）：回退逐个老函数，语义不变。
		return RequestAnalysis{
			Key:            ExtractKey(body),
			ConversationID: ResolveConversationID(body),
			PromptCacheKey: extractPromptCacheKey(body),
			Conv:           ParseConversation(body),
			Turn:           ParseTurn(body),
			HasImage:       HasImagePart(body),
		}
	}

	// conversationId：metadata 优先（snake 先于 camel），再顶层 snake、camel；
	// 与 extractKeyFromObject / resolveConversationIDFromObject 的取值顺序一致。
	convID := ""
	if v.Metadata != nil {
		convID = strOrEmpty(v.Metadata["conversation_id"])
		if convID == "" {
			convID = strOrEmpty(v.Metadata["conversationId"])
		}
	}
	if convID == "" {
		convID = strOrEmpty(v.ConversationID)
	}
	if convID == "" {
		convID = strOrEmpty(v.ConversationIDCa)
	}

	promptCacheKey := strOrEmpty(v.PromptCacheKey)
	key := convID
	if key == "" {
		key = promptCacheKey
	}
	if key == "" {
		if !hasUserIDParts(v.Metadata, v.UserID) {
			key = deriveKeyMessages(v.Messages)
		}
	}

	return RequestAnalysis{
		Key:            key,
		ConversationID: convID,
		PromptCacheKey: promptCacheKey,
		Conv:           parseConversationMessages(v.Messages),
		Turn:           parseTurnMessages(v.Messages),
		HasImage:       hasImagePartMessages(v.Messages),
	}
}

func extractPromptCacheKey(body []byte) string {
	var p struct {
		PromptCacheKey any `json:"prompt_cache_key"`
	}
	if json.Unmarshal(body, &p) != nil {
		return ""
	}
	return strOrEmpty(p.PromptCacheKey)
}

// hasUserIDParts 同 hasUserIDKey（metadata.user_id 或顶层 user_id 非空字符串）。
func hasUserIDParts(meta map[string]any, userID any) bool {
	if meta != nil && strOrEmpty(meta["user_id"]) != "" {
		return true
	}
	return strOrEmpty(userID) != ""
}

// deriveKeyMessages 同 deriveKey，但吃已解码的 messages（content 为原始 JSON）：
// 口径逐条对齐 messageText / userContentSignature 的老实现（全部经 any 解码再编码）。
func deriveKeyMessages(msgs []turnMessage) string {
	if len(msgs) == 0 {
		return ""
	}
	systemText, firstUserText := "", ""
	for i := range msgs {
		m := &msgs[i]
		switch m.Role {
		case "system", "developer":
			if systemText == "" {
				systemText = messageTextRaw(m.Content)
			}
		case "user":
			if firstUserText == "" {
				firstUserText = userContentSignatureRaw(m.Content)
			}
		}
		if firstUserText != "" && systemText != "" {
			break
		}
	}
	if firstUserText == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(systemText + "\x00" + firstUserText))
	return derivedKeyPrefix + hex.EncodeToString(sum[:16])
}

// messageTextRaw 同 messageText（content 直接从原始 JSON 解析）：
// 字符串形态取原值；数组形态只拼对象 part 里 text 为字符串的部分；其它形态空串。
func messageTextRaw(raw json.RawMessage) string {
	tb := bytes.TrimSpace(raw)
	if len(tb) == 0 || bytes.Equal(tb, []byte("null")) {
		return ""
	}
	switch tb[0] {
	case '"':
		if v, ok := jsonStringValue(raw); ok {
			return v
		}
		var v string
		if json.Unmarshal(raw, &v) != nil {
			return ""
		}
		return v
	case '[':
		var parts []json.RawMessage
		if json.Unmarshal(raw, &parts) != nil {
			return ""
		}
		var b strings.Builder
		for _, pr := range parts {
			t := strings.TrimSpace(string(pr))
			if t == "" || t[0] != '{' {
				continue
			}
			var p map[string]any
			if json.Unmarshal(pr, &p) != nil {
				continue
			}
			b.WriteString(strOrEmpty(p["text"]))
		}
		return b.String()
	}
	return ""
}

// userContentSignatureRaw 同 userContentSignature（content 直接从原始 JSON 解析）：
// 文本 part 无缝拼接，非文本 part 只写 "[type]" 占位（不带内容摘要，粘性键不随
// 图片 URL 重签漂移）；含非文本 part 时整串 TrimSpace。
func userContentSignatureRaw(raw json.RawMessage) string {
	tb := bytes.TrimSpace(raw)
	if len(tb) == 0 || bytes.Equal(tb, []byte("null")) {
		return ""
	}
	if tb[0] == '"' {
		if str, ok := jsonStringValue(raw); ok {
			return str
		}
		var str string
		if json.Unmarshal(raw, &str) != nil {
			return ""
		}
		return str
	}
	if tb[0] != '[' {
		return ""
	}
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var b strings.Builder
	hasNonText := false
	for _, pr := range parts {
		var p struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(pr, &p) != nil {
			return ""
		}
		if p.Type == "" || p.Type == "text" {
			b.WriteString(p.Text)
			continue
		}
		hasNonText = true
		b.WriteString("\n[" + p.Type + "]\n")
	}
	out := b.String()
	if !hasNonText {
		return out
	}
	return strings.TrimSpace(out)
}

// HasImagePart 报告聊天请求体是否带 image_url part（原 server.hasImagePart 搬来 session，
// 供 AnalyzeRequest 的兜底路径与等价性测试共用）。
func HasImagePart(body []byte) bool {
	var peek struct {
		Messages []struct {
			Content []struct {
				Type string `json:"type"`
			} `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &peek) != nil {
		return false
	}
	for _, m := range peek.Messages {
		for _, p := range m.Content {
			if p.Type == "image_url" {
				return true
			}
		}
	}
	return false
}

// hasImagePartMessages 在已解码的 messages 上复刻 HasImagePart 的口径：老实现是整包
// 解码失败即 false——content 不是数组、数组元素不是对象等形态都算「解码失败」→ 直接
// false（不能跳过继续找，也不能只扫到第一张图就 true：后面一条坏消息会让整包解码失败）。
func hasImagePartMessages(msgs []turnMessage) bool {
	found := false
	for _, m := range msgs {
		b := bytes.TrimSpace(m.Content)
		if len(b) == 0 || bytes.Equal(b, []byte("null")) {
			continue
		}
		if b[0] != '[' {
			return false
		}
		var parts []struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(m.Content, &parts); err != nil {
			return false
		}
		for _, p := range parts {
			if p.Type == "image_url" {
				found = true
			}
		}
	}
	return found
}
