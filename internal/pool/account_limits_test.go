// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package pool

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

func int64Ptr(v int64) *int64 { return &v }
func intPtr(v int) *int       { return &v }

func TestPerAccountCreditFloorOverride(t *testing.T) {
	p := New("")
	p.SetCreditFloor(100) // 全局保底 100
	p.SetModelRateOf(func(realm, model string) string {
		if model == "paid-model" {
			return "1.0"
		}
		return "0"
	})

	p.Add(&auth.Auth{UID: "u-global", AccessToken: "at", RefreshToken: "rt"})
	p.Add(&auth.Auth{UID: "u-off", AccessToken: "at", RefreshToken: "rt"})
	p.Add(&auth.Auth{UID: "u-high", AccessToken: "at", RefreshToken: "rt"})

	// 三号余额均为 150：全局 100 下 u-global 可接，u-high 单号保底 200 被拦，u-off 设 50 分但单号显式关保底 0 仍可接。
	p.SetCredits("u-global", 150, 0)
	p.SetCredits("u-off", 50, 0)
	p.SetCredits("u-high", 150, 0)

	if !p.SetAccountCreditFloor("u-off", int64Ptr(0)) {
		t.Fatal("u-off 设置单号保底失败")
	}
	if !p.SetAccountCreditFloor("u-high", int64Ptr(200)) {
		t.Fatal("u-high 设置单号保底失败")
	}
	if p.SetAccountCreditFloor("missing", int64Ptr(10)) {
		t.Fatal("不存在的账号应返回 false")
	}

	// u-high 余额 150 < 单号保底 200 → 收费模型被拦，免费模型照常放行。
	if a := p.PickByUIDForModel("u-high", "paid-model"); a != nil {
		t.Fatalf("u-high 低于单号保底 200，不应接收费模型: %v", a.UID)
	}
	if a := p.PickByUIDForModel("u-high", "free-model"); a == nil {
		t.Fatal("u-high 免费模型不应受保底拦截")
	}

	// u-off 余额 50 < 全局 100，但单号覆盖为 0（显式关闭）→ 收费模型照常放行。
	if a := p.PickByUIDForModel("u-off", "paid-model"); a == nil {
		t.Fatal("u-off 显式关闭单号保底后，应可接收费模型")
	}

	// 全局保底关闭（0）后，u-high 单号覆盖 200 仍继续生效；清除 u-high 覆盖（nil）后立即恢复。
	p.SetCreditFloor(0)
	if a := p.PickByUIDForModel("u-high", "paid-model"); a != nil {
		t.Fatal("全局保底为 0 时，u-high 单号保底 200 仍应生效")
	}
	if a := p.PickExcludingForModel(map[string]bool{"u-global": true, "u-off": true}, "paid-model"); a != nil {
		t.Fatalf("仅剩 u-high 触单号保底，PickExcludingForModel 不应选出它: %v", a.UID)
	}
	if p.ServableIgnoringInFlight(map[string]bool{"u-global": true, "u-off": true}, "paid-model", "") {
		t.Fatal("仅剩触单号保底账号时 ServableIgnoringInFlight 应为 false")
	}

	// 清除 u-high 覆盖后跟随全局 0，立即可选。
	p.SetAccountCreditFloor("u-high", nil)
	if a := p.PickByUIDForModel("u-high", "paid-model"); a == nil {
		t.Fatal("清除 u-high 单号保底覆盖后应跟随全局 0 放行")
	}
}

func TestPerAccountLimitsPersistAndStickyCounter(t *testing.T) {
	fp := filepath.Join(t.TempDir(), "state.json")
	p := New(fp)
	defer p.Close()

	p.Add(&auth.Auth{UID: "u1", AccessToken: "at", RefreshToken: "rt"})
	p.Add(&auth.Auth{UID: "u2", AccessToken: "at", RefreshToken: "rt"})
	p.Add(&auth.Auth{UID: "u3", AccessToken: "at", RefreshToken: "rt"})

	if p.HasStickyLimitOverrides() {
		t.Fatal("初始不应有单号粘性上限覆盖")
	}
	p.SetAccountCreditFloor("u1", int64Ptr(0))
	p.SetAccountCreditFloor("u2", int64Ptr(250))
	p.SetAccountMaxStickySessions("u1", intPtr(0))
	p.SetAccountMaxStickySessions("u2", intPtr(3))
	if !p.HasStickyLimitOverrides() {
		t.Fatal("设置单号粘性上限后 HasStickyLimitOverrides 应为 true")
	}
	if lim, ok := p.AccountStickyLimit("u1"); !ok || lim != 0 {
		t.Fatalf("u1 应为显式 0 覆盖: lim=%d ok=%v", lim, ok)
	}
	if lim, ok := p.AccountStickyLimit("u2"); !ok || lim != 3 {
		t.Fatalf("u2 应为 3 覆盖: lim=%d ok=%v", lim, ok)
	}
	if _, ok := p.AccountStickyLimit("u3"); ok {
		t.Fatal("u3 未覆盖应返回 ok=false")
	}

	p.Flush()

	// 重新加载 state.json，核对三态（0 / 正数 / nil）与覆盖计数完整恢复。
	p2 := New(fp)
	defer p2.Close()
	p2.SyncToDir([]*auth.Auth{
		{UID: "u1", AccessToken: "at", RefreshToken: "rt"},
		{UID: "u2", AccessToken: "at", RefreshToken: "rt"},
		{UID: "u3", AccessToken: "at", RefreshToken: "rt"},
	})
	if !p2.HasStickyLimitOverrides() {
		t.Fatal("重载后 HasStickyLimitOverrides 应为 true")
	}
	st1, _ := p2.Status("u1")
	if st1.CreditFloor == nil || *st1.CreditFloor != 0 || st1.MaxStickySessions == nil || *st1.MaxStickySessions != 0 {
		t.Fatalf("u1 显式 0 覆盖重载丢失: %+v", st1)
	}
	st2, _ := p2.Status("u2")
	if st2.CreditFloor == nil || *st2.CreditFloor != 250 || st2.MaxStickySessions == nil || *st2.MaxStickySessions != 3 {
		t.Fatalf("u2 正数覆盖重载丢失: %+v", st2)
	}
	st3, _ := p2.Status("u3")
	if st3.CreditFloor != nil || st3.MaxStickySessions != nil {
		t.Fatalf("u3 未覆盖应为 nil: %+v", st3)
	}

	// 移除所有带覆盖的账号后，计数应归零。
	p2.Remove("u1")
	if !p2.HasStickyLimitOverrides() {
		t.Fatal("移除 u1 后仍有 u2 覆盖")
	}
	p2.Remove("u2")
	if p2.HasStickyLimitOverrides() {
		t.Fatal("移除全部带覆盖账号后 HasStickyLimitOverrides 应归零")
	}
	// 确认时间戳断言不会因休眠引起竞态
	_ = time.Now()
}
