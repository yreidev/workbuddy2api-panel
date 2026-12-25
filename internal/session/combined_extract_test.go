// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package session

import "testing"

// TestExtractKeyAndConversationIDMatchesSeparate 合并的一次解析与 ExtractKey、ResolveConversationID
// 两个单独调用结果完全一致（含 metadata 优先、snake/camel、prompt_cache_key、user_id 闸、内容派生、坏 JSON）。
func TestExtractKeyAndConversationIDMatchesSeparate(t *testing.T) {
	bodies := []string{
		`{"metadata":{"conversation_id":"c-md"},"conversation_id":"c-top"}`,
		`{"metadata":{"conversationId":"c-md-camel"},"conversationId":"c-top-camel"}`,
		`{"conversation_id":"c-top","prompt_cache_key":"k"}`,
		`{"prompt_cache_key":"k-only"}`,
		`{"user_id":"u1","messages":[{"role":"user","content":"hi"}]}`,
		`{"messages":[{"role":"system","content":"be nice"},{"role":"user","content":"hello"}]}`,
		`{"metadata":{"user_id":"u2"},"conversation_id":"c-gated","messages":[{"role":"user","content":"x"}]}`,
		`{broken`,
		``,
	}
	for _, b := range bodies {
		k, c := ExtractKeyAndConversationID([]byte(b))
		if kw, cw := ExtractKey([]byte(b)), ResolveConversationID([]byte(b)); k != kw || c != cw {
			t.Fatalf("body=%q combined=(%q,%q) separate=(%q,%q)", b, k, c, kw, cw)
		}
	}
}
