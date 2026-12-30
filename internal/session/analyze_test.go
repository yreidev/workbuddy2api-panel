// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package session

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestAnalyzeRequestMatchesLegacy AnalyzeRequest 一次解码的结果必须与五个老函数逐个一致
// （含多模态 content、tool_calls、metadata 优先级、user_id 闸、畸形 payload 的回退路径）。
func TestAnalyzeRequestMatchesLegacy(t *testing.T) {
	bodies := []string{
		``,
		`null`,
		`{}`,
		`{broken`,
		`{"messages":[{"role":"system","content":"be nice"},{"role":"user","content":"hello"}]}`,
		`{"messages":[{"role":"developer","content":[{"type":"text","text":"sys"}]},{"role":"user","content":[{"type":"text","text":"hi "},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"x"}}]},{"role":"assistant","content":"answer","tool_calls":[{"id":"c1","function":{"name":"read"}}]},{"role":"user","content":"next"}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url"},{"type":"text","text":"look"}]}]}`,
		`{"messages":[{"role":"user","content":null},{"role":"user","content":""},{"role":"user","content":123}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":""}]}]}`,
		`{"messages":[{"role":"user","content":[]}]}`,
		`{"messages":[{"role":"user","content":[1,2,3]}]}`,
		`{"messages":[{"role":"user","content":"has image"},{"role":"user","content":[{"type":"image_url"}]}]}`,
		`{"messages":[{"role":"user","content":"x"},{"role":"assistant","content":"y"},{"role":"user","content":"z"}]}`,
		`{"messages":[{"role":"assistant","content":"only assistant"}]}`,
		`{"messages":[{"role":"user","content":"a"},{"role":"tool","content":"tool out"},{"role":"assistant","content":"done"}]}`,
		`{"metadata":{"conversation_id":"c-md"},"conversation_id":"c-top","messages":[{"role":"user","content":"hi"}]}`,
		`{"metadata":{"conversationId":"c-md-camel"},"messages":[{"role":"user","content":"hi"}]}`,
		`{"conversationId":"c-top-camel","messages":[{"role":"user","content":"hi"}]}`,
		`{"prompt_cache_key":"k","messages":[{"role":"user","content":"hi"}]}`,
		`{"user_id":"u1","messages":[{"role":"user","content":"hi"}]}`,
		`{"metadata":{"user_id":"u2"},"messages":[{"role":"user","content":"hi"}]}`,
		`{"messages":[{"role":"system","content":"s"},{"role":"user","content":[{"type":"image_url","image_url":{"url":"a"}}]},{"role":"assistant","content":"r"},{"role":"user","content":"again"}]}`,
		`{"messages":[{"role":"user","content":"hi"}],"metadata":{"conversation_id":123},"conversation_id":"c-top"}`,
		// 下面几条走回退路径（typed 解码失败）：语义必须与老函数一致。
		`{"messages":{"role":"user"},"conversation_id":"c1","prompt_cache_key":"k"}`,
		`{"messages":[{"role":123,"content":"hi"}]}`,
		`{"messages":[1,2,3]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url"}]},{"role":"user","content":"text content"}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url"}]},{"role":"user","content":{"a":1}}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url"}]},{"role":"user","content":null}]}`,
		`{"messages":["not an object",{"role":"user","content":"x"}]}`,
		`{"messages":null,"user_id":"u"}`,
		`{"metadata":"not an object","conversation_id":"c"}`,
	}
	for i, b := range bodies {
		got := AnalyzeRequest([]byte(b))
		want := RequestAnalysis{
			Key:            ExtractKey([]byte(b)),
			ConversationID: ResolveConversationID([]byte(b)),
			PromptCacheKey: extractPromptCacheKey([]byte(b)),
			Conv:           ParseConversation([]byte(b)),
			Turn:           ParseTurn([]byte(b)),
			HasImage:       HasImagePart([]byte(b)),
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("case %d body=%s\n got=%+v\nwant=%+v", i, b, got, want)
		}
	}
}

func TestJSONStringValueInvalidUTF8Fallback(t *testing.T) {
	raw := json.RawMessage([]byte{'"', 'a', 0xff, '"'})
	if _, ok := jsonStringValue(raw); ok {
		t.Fatal("invalid UTF-8 不应走快路径")
	}
	if got, want := contentSignature(raw), "a�"; got != want {
		t.Fatalf("contentSignature=%q, want %q (json.Unmarshal 的 U+FFFD 语义)", got, want)
	}
	body := []byte(`{"messages":[{"role":"user","content":"a` + "\xff" + `"}]}`)
	got := AnalyzeRequest(body)
	want := RequestAnalysis{
		Key: ExtractKey(body), ConversationID: ResolveConversationID(body), PromptCacheKey: extractPromptCacheKey(body),
		Conv: ParseConversation(body), Turn: ParseTurn(body), HasImage: HasImagePart(body),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("invalid UTF-8 body AnalyzeRequest 与老函数不一致: %+v vs %+v", got, want)
	}
}
