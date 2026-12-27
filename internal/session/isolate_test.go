// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package session

import (
	"fmt"
	"testing"
	"time"
)

func TestAccountIDIsolatorConversationID(t *testing.T) {
	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
	iso := NewAccountIDIsolator()
	iso.now = func() time.Time { return now }

	// 首次使用该显式会话 ID 的账号原样透传。
	if got := iso.ConversationID("u1", "conv-client", nil); got != "conv-client" {
		t.Fatalf("u1 首次使用应原样透传，got %q", got)
	}
	if got := iso.ConversationID("u1", "conv-client", nil); got != "conv-client" {
		t.Fatalf("u1 续聊应继续原样透传，got %q", got)
	}
	// 换到 u2 / u3 各自得到独立的带连字符 UUID v7，且同账号稳定复用。
	u2a := iso.ConversationID("u2", "conv-client", nil)
	u2b := iso.ConversationID("u2", "conv-client", nil)
	u3 := iso.ConversationID("u3", "conv-client", nil)
	if u2a == "conv-client" || !uuidV7Dashed.MatchString(u2a) || u2a != u2b {
		t.Fatalf("u2 应稳定得到独立 UUID v7: %q / %q", u2a, u2b)
	}
	if u3 == "conv-client" || u3 == u2a || !uuidV7Dashed.MatchString(u3) {
		t.Fatalf("u3 应得到与 u1/u2 均不同的 UUID v7: %q", u3)
	}
	// 回到 u1 仍原样透传。
	if got := iso.ConversationID("u1", "conv-client", nil); got != "conv-client" {
		t.Fatalf("回到 u1 仍应原样透传，got %q", got)
	}

	// 重启后内存清空，但 priorUIDs（WarmUIDs）里记录此前是 u1 用过该会话：新号 u2 不得复用原始值。
	restarted := NewAccountIDIsolator()
	restarted.now = func() time.Time { return now }
	if got := restarted.ConversationID("u2", "conv-restart", []string{"u1"}); got == "conv-restart" || !uuidV7Dashed.MatchString(got) {
		t.Fatalf("重启后历史号为 u1，u2 不得复用原始值: got %q", got)
	}
	if got := restarted.ConversationID("u1", "conv-restart", []string{"u1"}); got != "conv-restart" {
		t.Fatalf("历史归属号 u1 回来仍应原样透传: got %q", got)
	}

	// 超过 TTL 过期后，新号可重新认领。
	now = now.Add(convIDTTL + time.Minute)
	if got := iso.ConversationID("u2", "conv-client", nil); got != "conv-client" {
		t.Fatalf("过期后 u2 应可重新认领，got %q", got)
	}
}

func TestAccountIDIsolatorTurnAndTraceID(t *testing.T) {
	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
	iso := NewAccountIDIsolator()
	iso.now = func() time.Time { return now }

	if got := iso.TurnID("u1", "rid-1"); got != "rid-1" {
		t.Fatalf("u1 应原样透传 TurnID，got %q", got)
	}
	r2a := iso.TurnID("u2", "rid-1")
	r2b := iso.TurnID("u2", "rid-1")
	r3 := iso.TurnID("u3", "rid-1")
	if r2a == "rid-1" || !uuidV7Plain.MatchString(r2a) || r2a != r2b || r3 == r2a || r3 == "rid-1" {
		t.Fatalf("不同账号 TurnID 应按号隔离且稳定: u2=%q/%q u3=%q", r2a, r2b, r3)
	}

	if got := iso.TraceID("u1", "trace-1"); got != "trace-1" {
		t.Fatalf("u1 应原样透传 TraceID，got %q", got)
	}
	if got := iso.TraceID("u1", "trace-1"); got != "trace-1" {
		t.Fatalf("u1 重试应继续原样透传 TraceID，got %q", got)
	}
	if got := iso.TraceID("u2", "trace-1"); got != "" {
		t.Fatalf("换号后 TraceID 应返回空串（回落该号轮次 ID），got %q", got)
	}

	// nil 与空串安全。
	var nilIso *AccountIDIsolator
	if nilIso.ConversationID("u1", "c", nil) != "c" || nilIso.TurnID("u1", "r") != "r" || nilIso.TraceID("u1", "t") != "t" {
		t.Fatal("nil isolator 应退化为原样返回")
	}
	if iso.ConversationID("u1", "", nil) != "" || iso.TurnID("u1", "") != "" || iso.TraceID("u1", "") != "" {
		t.Fatal("空入参应返回空串")
	}

	// 超限淘汰不会 panic 且控制规模。
	small := NewAccountIDIsolator()
	for i := 0; i < 32; i++ {
		small.TurnID("u1", fmt.Sprintf("r-%d", i))
	}
}

func TestAccountIDIsolatorCacheKey(t *testing.T) {
	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
	iso := NewAccountIDIsolator()
	iso.now = func() time.Time { return now }

	if got := iso.CacheKey("u1", "ck-client", nil); got != "ck-client" {
		t.Fatalf("u1 首次使用应原样透传 prompt_cache_key，got %q", got)
	}
	if got := iso.CacheKey("u1", "ck-client", nil); got != "ck-client" {
		t.Fatalf("u1 续聊应继续原样透传 prompt_cache_key，got %q", got)
	}
	k2a := iso.CacheKey("u2", "ck-client", nil)
	k2b := iso.CacheKey("u2", "ck-client", nil)
	k3 := iso.CacheKey("u3", "ck-client", nil)
	if k2a == "ck-client" || !uuidV7Dashed.MatchString(k2a) || k2a != k2b || k3 == k2a || k3 == "ck-client" {
		t.Fatalf("换号后 prompt_cache_key 必须按号稳定隔离: u2=%q/%q u3=%q", k2a, k2b, k3)
	}

	// 跨重启：历史用号为 u1，u2 不得复用原始 clientKey。
	restarted := NewAccountIDIsolator()
	restarted.now = func() time.Time { return now }
	if got := restarted.CacheKey("u2", "ck-restart", []string{"u1"}); got == "ck-restart" || !uuidV7Dashed.MatchString(got) {
		t.Fatalf("重启后历史号为 u1，u2 不得复用原始 prompt_cache_key: %q", got)
	}
	if got := restarted.CacheKey("u1", "ck-restart", []string{"u1"}); got != "ck-restart" {
		t.Fatalf("历史归属号 u1 回来应继续原样透传: %q", got)
	}

	// nil 与空串安全。
	var nilIso *AccountIDIsolator
	if nilIso.CacheKey("u1", "ck", nil) != "ck" || iso.CacheKey("u1", "", nil) != "" {
		t.Fatal("nil 或空串处理异常")
	}
}
