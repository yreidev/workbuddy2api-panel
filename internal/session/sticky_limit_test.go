// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package session

import (
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
)

func TestRouterMaxPerAccountAndExpiry(t *testing.T) {
	p := pool.New("")
	p.Add(&auth.Auth{UID: "a1"})
	p.Add(&auth.Auth{UID: "a2"})

	r := New(Config{
		TTL:                50 * time.Millisecond,
		GCInterval:         time.Hour, // 不依赖后台 GC，验证按 TTL 惰性释放
		AvailableForModel:  p.WeightedAvailableUIDsForModelRealm,
		AssignableForModel: p.CheapestWeightedUIDsForModelRealm,
		MaxPerAccount:      1,
		AccountLimit:       p.AccountStickyLimit,
		HasAccountLimits:   p.HasStickyLimitOverrides,
	})

	u1, ok := r.ResolveForModel("s1", "m", "cn", nil)
	if !ok {
		t.Fatal("s1 应成功分配")
	}
	u2, ok := r.ResolveForModel("s2", "m", "cn", nil)
	if !ok || u2 == u1 {
		t.Fatalf("s2 应分配到另一空闲号: u1=%s u2=%s ok=%v", u1, u2, ok)
	}
	// 两个号都已满（上限 1）：s3 无法分配，但 s1/s2 老会话续用不受阻断。
	if u3, ok := r.ResolveForModel("s3", "m", "cn", nil); ok {
		t.Fatalf("全池满额时不应分配 s3，却得到 %s", u3)
	}
	if full := r.FullUIDsFor("s3"); !full["a1"] || !full["a2"] {
		t.Fatalf("FullUIDsFor(s3) 应包含 a1 和 a2: %v", full)
	}
	if full := r.FullUIDsFor("s1"); full[u1] {
		t.Fatalf("FullUIDsFor(s1) 不应包含 s1 自己绑定的号 %s: %v", u1, full)
	}
	if got, ok := r.ResolveForModel("s1", "m", "cn", nil); !ok || got != u1 {
		t.Fatalf("老会话 s1 应继续命中原号 %s: got=%s ok=%v", u1, got, ok)
	}
	counts := r.AccountCounts()
	if counts["a1"] != 1 || counts["a2"] != 1 {
		t.Fatalf("AccountCounts 异常: %v", counts)
	}
	if exp := r.EarliestExpiryFor(map[string]bool{"a1": true, "a2": true}); exp.IsZero() {
		t.Fatal("EarliestExpiryFor 应返回非零到期时间")
	}

	// 等 TTL 过期后（未触发后台 GC），s3 应立即可分配。
	time.Sleep(70 * time.Millisecond)
	if _, ok := r.ResolveForModel("s3", "m", "cn", nil); !ok {
		t.Fatal("老会话 TTL 过期后应立即允许分配新会话 s3")
	}
}

func TestRouterPerAccountLimitAndPriorityFallback(t *testing.T) {
	p := pool.New("")
	p.Add(&auth.Auth{UID: "hi"})
	p.Add(&auth.Auth{UID: "lo"})
	p.SetPriority("hi", -1)
	p.SetPriority("lo", 1)

	one := 1
	p.SetAccountMaxStickySessions("hi", &one) // 全局不限（0），仅对高优先级号 hi 限 1 个会话

	r := New(Config{
		TTL:                time.Minute,
		GCInterval:         time.Hour,
		AvailableForModel:  p.WeightedAvailableUIDsForModelRealm,
		AssignableForModel: p.CheapestWeightedUIDsForModelRealm,
		MaxPerAccount:      0,
		AccountLimit:       p.AccountStickyLimit,
		HasAccountLimits:   p.HasStickyLimitOverrides,
	})

	// s1 落到高优先级号 hi。
	if u, ok := r.ResolveForModel("s1", "m", "cn", nil); !ok || u != "hi" {
		t.Fatalf("s1 应选高优先级 hi: got=%s ok=%v", u, ok)
	}
	// hi 已满 1 个：新会话 s2 应顺延到次优先级 lo。
	if u, ok := r.ResolveForModel("s2", "m", "cn", nil); !ok || u != "lo" {
		t.Fatalf("hi 满额后 s2 应顺延到 lo: got=%s ok=%v", u, ok)
	}
	// 关键回归：s2 第二轮续用时，hi 仍满额（不能接 s2），s2 必须继续稳粘在 lo 上而非被误判淘汰。
	if u, ok := r.ResolveForModel("s2", "m", "cn", nil); !ok || u != "lo" {
		t.Fatalf("s2 续用应稳粘在 lo: got=%s ok=%v", u, ok)
	}
	// lo 未设上限（跟随全局 0），s3 也应落到 lo。
	if u, ok := r.ResolveForModel("s3", "m", "cn", nil); !ok || u != "lo" {
		t.Fatalf("lo 不限时 s3 应落到 lo: got=%s ok=%v", u, ok)
	}

	// 热更新全局上限为 1，同时给 lo 显式覆盖 0（不限）：已绑定的 s2/s3 不受影响，s4 仍可落 lo。
	r.SetMaxPerAccount(1)
	zero := 0
	p.SetAccountMaxStickySessions("lo", &zero)
	if u, ok := r.ResolveForModel("s4", "m", "cn", nil); !ok || u != "lo" {
		t.Fatalf("lo 显式覆盖 0 后应不受全局上限 1 约束: got=%s ok=%v", u, ok)
	}
}

func TestRouterWarmPickRespectsStickyLimit(t *testing.T) {
	p := pool.New("")
	p.Add(&auth.Auth{UID: "a1"})
	p.Add(&auth.Auth{UID: "a2"})

	r := New(Config{
		TTL:                time.Minute,
		GCInterval:         time.Hour,
		AvailableForModel:  p.WeightedAvailableUIDsForModelRealm,
		AssignableForModel: p.CheapestWeightedUIDsForModelRealm,
		MaxPerAccount:      1,
	})

	// s1 曾在 a1 成功过（写入 warm），随后解绑，a1 被 s2 占满。
	r.Bind("s1", "a1")
	r.Unbind("s1")
	r.Bind("s2", "a1")

	// s1 重新解析时，a1 虽在 warm 中但已满额，必须跳过 a1 分到 a2。
	if u, ok := r.ResolveForModel("s1", "m", "cn", nil); !ok || u != "a2" {
		t.Fatalf("回温应跳过已满额的 a1 并分配到 a2: got=%s ok=%v", u, ok)
	}
}
