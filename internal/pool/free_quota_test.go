// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package pool

import (
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

func TestFreeQuotaCreditCandidatesFilteringAndOrdering(t *testing.T) {
	aCNHigh := &auth.Auth{UID: "cn-high", Domain: "www.codebuddy.cn"}
	aCNLowFloor := &auth.Auth{UID: "cn-low", Domain: "www.codebuddy.cn"}
	aCNOverrideOpen := &auth.Auth{UID: "cn-override", Domain: "www.codebuddy.cn"}
	aCNExpiring := &auth.Auth{UID: "cn-expiring", Domain: "www.codebuddy.cn"}
	aCNPriority := &auth.Auth{UID: "cn-prio", Domain: "www.codebuddy.cn"}
	aCNBlocked11102 := &auth.Auth{UID: "cn-11102", Domain: "www.codebuddy.cn"}
	aCNPool14024 := &auth.Auth{UID: "cn-14024", Domain: "www.codebuddy.cn"}
	aGlobal := &auth.Auth{UID: "gl-1", Domain: "www.workbuddy.ai"}
	aCNDisabled := &auth.Auth{UID: "cn-disabled", Domain: "www.codebuddy.cn"}
	aCNBusy := &auth.Auth{UID: "cn-busy", Domain: "www.codebuddy.cn"}

	p := New("")
	for _, a := range []*auth.Auth{
		aCNHigh, aCNLowFloor, aCNOverrideOpen, aCNExpiring, aCNPriority,
		aCNBlocked11102, aCNPool14024, aGlobal, aCNDisabled, aCNBusy,
	} {
		p.Add(a)
	}
	p.SetCreditFloor(100)
	p.SetPreferExpiring(true)
	p.SetMaxInFlight(1)

	p.SetCredits("cn-high", 800, 1000)
	p.SetCredits("cn-low", 50, 1000) // 低于全局保底 100，应被排除
	p.SetCredits("cn-override", 50, 1000)
	zeroFloor := int64(0)
	p.SetAccountCreditFloor("cn-override", &zeroFloor) // 单号显式关闭保底且余额>0，应入选
	p.SetCreditsDetailed("cn-expiring", 300, 1000, 100, time.Now().Add(24*time.Hour), 100)
	p.SetCredits("cn-prio", 200, 1000)
	p.SetPriority("cn-prio", -1) // 优先级更高
	p.SetCredits("cn-11102", 500, 1000)
	p.SetCredits("cn-14024", 500, 1000)
	p.SetCredits("gl-1", 900, 1000)
	p.SetCredits("cn-disabled", 900, 1000)
	p.SetCredits("cn-busy", 900, 1000)

	reset := time.Now().Add(2 * time.Hour)
	model := "deepseek-v4.1-flash"
	for _, uid := range []string{"cn-high", "cn-low", "cn-override", "cn-expiring", "gl-1", "cn-disabled", "cn-busy"} {
		p.CooldownSoftForModel(uid, 10*time.Minute, reset, model, "6004 model rate limit")
	}
	// 6023 同样属于限免模型限频，应入选
	p.CooldownSoftForModel("cn-prio", 10*time.Minute, reset, model, "6023 model rate limit")
	// 11102 / 14024 / 瞬时 6001/6002/6005/6006 不得进入限免积分兜底候选
	p.BlockModelBackoff("cn-11102", model, "11102 model not available")
	p.CooldownModel("cn-14024", model, 30*time.Minute, "14024 model pool limit")
	aCNTransient := &auth.Auth{UID: "cn-6006", Domain: "www.codebuddy.cn"}
	p.Add(aCNTransient)
	p.SetCredits("cn-6006", 900, 1000)
	p.CooldownModel("cn-6006", model, 30*time.Second, "6006 model rate limit")
	p.Disable("cn-disabled", "manual")
	if !p.Acquire("cn-busy") {
		t.Fatal("Acquire cn-busy failed")
	}
	defer p.Release("cn-busy")

	cands := p.FreeQuotaCreditCandidates(model, nil)
	got := make([]string, len(cands))
	for i, c := range cands {
		got[i] = c.Auth.UID
	}
	// 排序预期：priority(-1) cn-prio > prefer_expiring cn-expiring > 余额降序 cn-high(800) > cn-override(50)
	want := []string{"cn-prio", "cn-expiring", "cn-high", "cn-override"}
	if len(got) != len(want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidates[%d] = %s, want %s (full=%v)", i, got[i], want[i], got)
		}
	}

	// skip 参数生效
	candsSkipped := p.FreeQuotaCreditCandidates(model, map[string]bool{"cn-prio": true})
	if len(candsSkipped) != 3 || candsSkipped[0].Auth.UID != "cn-expiring" {
		t.Fatalf("skip filter failed: %+v", candsSkipped)
	}

	// floor=0 时已知 0 积分空号（credits=0, total>0）不入选
	p.SetCreditFloor(0)
	p.SetCredits("cn-low", 0, 1000)
	for _, c := range p.FreeQuotaCreditCandidates(model, nil) {
		if c.Auth.UID == "cn-low" {
			t.Fatalf("known 0-credit account cn-low should be skipped when floor=0")
		}
	}
}

func TestClearModelRateCooldownAndFreeCost(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1", Domain: "www.codebuddy.cn"})
	reset := time.Now().Add(time.Hour)

	// 1. 6004 / 6023 可被 ClearModelRateCooldown 清除
	p.CooldownSoftForModel("u1", 10*time.Minute, reset, "deepseek-v4.1-flash", "6004 model rate limit")
	p.CooldownSoftForModel("u1", 10*time.Minute, reset, "glm-5.3-flash", "6023 model rate limit")
	p.BlockModelBackoff("u1", "gpt-5.5", "11102 model not available")
	p.CooldownModel("u1", "claude-4", 10*time.Minute, "14024 model pool limit")

	if !p.ClearModelRateCooldown("u1", "deepseek-v4.1-flash") {
		t.Fatalf("6004 cooldown should be cleared")
	}
	if !p.ClearModelRateCooldown("u1", "glm-5.3-flash") {
		t.Fatalf("6023 cooldown should be cleared")
	}
	// 11102 / 14024 / 瞬时 6001/6002/6005/6006 绝不能被误清
	p.CooldownModel("u1", "rpm-model", 30*time.Second, "6006 model rate limit")
	if p.ClearModelRateCooldown("u1", "rpm-model") {
		t.Fatalf("transient 6006 cooldown must NOT be cleared by ClearModelRateCooldown")
	}
	if p.ClearModelRateCooldown("u1", "gpt-5.5") {
		t.Fatalf("11102 model block must NOT be cleared by ClearModelRateCooldown")
	}
	if p.ClearModelRateCooldown("u1", "claude-4") {
		t.Fatalf("14024 model pool limit must NOT be cleared by ClearModelRateCooldown")
	}
	if p.PickExcludingForModel(nil, "deepseek-v4.1-flash") == nil {
		t.Fatalf("cleared 6004 model should be pickable immediately")
	}
	if p.PickExcludingForModel(nil, "gpt-5.5") != nil {
		t.Fatalf("11102 model should stay blocked")
	}

	// 2. ClearModelFreeCost 只清免费（0）成本缓存，保留真实收费成本
	p.NoteModelCost("u1", "deepseek-v4.1-flash", 0, 1000)
	p.NoteModelCost("u1", "paid-model", 2.5, 1000)
	p.ClearModelFreeCost("u1", "deepseek-v4.1-flash")
	p.ClearModelFreeCost("u1", "paid-model")

	p.mu.RLock()
	e := p.byUID["u1"]
	_, freeStillCached := e.modelCost["deepseek-v4.1-flash"]
	paidEntry, paidStillCached := e.modelCost["paid-model"]
	p.mu.RUnlock()
	if freeStillCached {
		t.Fatalf("zero-cost cache should be cleared after credit authorization")
	}
	if !paidStillCached || paidEntry.CostPer1k <= 0 {
		t.Fatalf("paid cost cache should be preserved, got %+v", paidEntry)
	}
}

func TestMarkModelFreeQuotaAuthorizedKeepsPaidTierAndFloorProtection(t *testing.T) {
	p := New("")
	p.SetRandomSource(func(int64) int64 { return 0 })
	aAuth := &auth.Auth{UID: "cn-auth", Domain: "www.codebuddy.cn"}
	aFresh := &auth.Auth{UID: "cn-fresh", Domain: "www.codebuddy.cn"}
	p.Add(aAuth)
	p.SetCredits("cn-auth", 500, 1000)
	p.NoteModelCost("cn-auth", "deepseek-v4.1-flash", 0, 1000)

	// 1. 授权后旧 0 成本缓存被清，且后续单笔 0 扣费响应不会写回 tier 0 免费层
	p.MarkModelFreeQuotaAuthorized("cn-auth", "deepseek-v4.1-flash", time.Now().Add(time.Hour))
	p.NoteModelCost("cn-auth", "deepseek-v4.1-flash", 0, 500)

	p.mu.RLock()
	e := p.byUID["cn-auth"]
	_, zeroWritten := e.modelCost["deepseek-v4.1-flash"]
	tier, _ := e.costTierOf("deepseek-v4.1-flash", time.Now())
	p.mu.RUnlock()
	if zeroWritten {
		t.Fatalf("zero-cost observation must not revert authorized account to free cache")
	}
	if tier != 2 {
		t.Fatalf("authorized account costTier = %d, want 2 (paid)", tier)
	}

	// 2. 池内新加入未观测号 cn-fresh（tier 1）时，必须严格优先于已授权烧积分的 cn-auth（tier 2）
	p.Add(aFresh)
	p.SetCredits("cn-fresh", 100, 1000) // 积分比 cn-auth 低，但属于未观测免费候选
	picked := p.PickHealthyExcludingForRealm(nil, "deepseek-v4.1-flash", "cn")
	if picked == nil || picked.UID != "cn-fresh" {
		t.Fatalf("picked = %v, want cn-fresh ahead of credit-authorized cn-auth", picked)
	}

	// 3. 即使未注入 modelRateOf 且尚无实测收费记录，余额跌破 credit_floor 时必须立即拦截已授权号
	p.SetCreditFloor(100)
	p.SetCredits("cn-auth", 50, 1000)
	if got := p.PickHealthyExcludingForRealm(map[string]bool{"cn-fresh": true}, "deepseek-v4.1-flash", "cn"); got != nil {
		t.Fatalf("authorized account below credit_floor must be blocked, got %s", got.UID)
	}

	// 4. 授权过期后恢复正常免费层学习
	p.mu.Lock()
	p.byUID["cn-auth"].freeQuotaAuthUntil["deepseek-v4.1-flash"] = time.Now().Add(-time.Second)
	p.mu.Unlock()
	p.NoteModelCost("cn-auth", "deepseek-v4.1-flash", 0, 1000)
	p.mu.RLock()
	tierAfter, _ := p.byUID["cn-auth"].costTierOf("deepseek-v4.1-flash", time.Now())
	p.mu.RUnlock()
	if tierAfter != 0 {
		t.Fatalf("after reset_at expiry, zero-cost observation should restore tier 0, got %d", tierAfter)
	}
}

func TestPickHealthyVsEarliestExpirySplit(t *testing.T) {
	p := New("")
	aCooled := &auth.Auth{UID: "cn-waf", Domain: "www.codebuddy.cn"}
	p.Add(aCooled)
	p.SetCredits("cn-waf", 500, 1000)
	p.Cooldown("cn-waf", CoolSoft, 10*time.Minute, "waf 403 block")

	if got := p.PickHealthyExcludingForRealm(nil, "deepseek-v4.1-flash", "cn"); got != nil {
		t.Fatalf("PickHealthyExcludingForRealm should return nil when only cooled accounts exist, got %s", got.UID)
	}
	if got := p.PickEarliestExpiryExcludingForRealm(nil, "deepseek-v4.1-flash", "cn"); got == nil || got.UID != "cn-waf" {
		t.Fatalf("PickEarliestExpiryExcludingForRealm = %v, want cn-waf", got)
	}
}
