// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 积分保底（credit floor）：账号余额低于 floor 时，对实测收费模型（tier 2）
// 不再参与选号——防止收费请求把余额打穿、连免费模型都 402 冷却到次日签到。
// tier 0（免费）与 tier 1（无观测）不受影响：保底保的是「还有余额可用」，
// 不是「什么都别调」。签到回血（SetCreditsDetailed）后自动恢复。
package pool

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

// TestCreditFloorBlocksPaidBelowFloor 触底号被拦在 tier 2 之外：
// 低于 floor 的号即便积分权重再高，也不能对实测收费模型出票。
func TestCreditFloorBlocksPaidBelowFloor(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.SetRandomSource(func(n int64) int64 { return 0 })
	p.Add(&auth.Auth{UID: "poor"})
	p.Add(&auth.Auth{UID: "rich"})

	// poor 触底 + 实测收费；rich 余额充足 + 实测收费。
	p.SetCredits("poor", 30, 0)
	p.SetCredits("rich", 1_000_000, 0)
	p.NoteModelCost("poor", "hy4-preview", 2.9, 1000)
	p.NoteModelCost("rich", "hy4-preview", 5.0, 1000)

	for i := 0; i < 20; i++ {
		a := p.PickExcludingForRealm(nil, "hy4-preview", "")
		if a == nil {
			t.Fatalf("第 %d 次选号返回 nil，want rich（触底号被 floor 拦截，rich 应承接）", i)
		}
		if a.UID == "poor" {
			t.Fatalf("第 %d 次选中 poor（credits=30 < floor=100 且模型实测收费），floor 应拦截", i)
		}
	}
}

// TestCreditFloorAllowsFreeBelowFloor 触底号对免费模型（tier 0）照常可选：
// 保底的目的恰是「留点余额让免费模型还能用」，免费请求 credit=0 不再扣减。
func TestCreditFloorAllowsFreeBelowFloor(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.SetRandomSource(func(n int64) int64 { return 0 })
	p.Add(&auth.Auth{UID: "poor"})
	p.SetCredits("poor", 30, 0)
	p.NoteModelCost("poor", "hy4-preview", 0, 1000) // 实测免费

	a := p.PickExcludingForRealm(nil, "hy4-preview", "")
	if a == nil {
		t.Fatal("触底号对免费模型应照常可选，got nil")
	}
	if a.UID != "poor" {
		t.Fatalf("选中 %v，want poor（免费模型不受 floor 限制）", a.UID)
	}
}

// TestCreditFloorAllowsUnknownBelowFloor 触底号对无观测模型（tier 1）照常可选：
// 未知模型的实际价格未学，第一笔成功即入账毕业；若 floor 连 tier 1 都拦，
// 账本过期/重启清零后触底号会被永久锁死在「学不回来」的死锁里。
func TestCreditFloorAllowsUnknownBelowFloor(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.SetRandomSource(func(n int64) int64 { return 0 })
	p.Add(&auth.Auth{UID: "poor"})
	p.SetCredits("poor", 30, 0)
	// 无任何 NoteModelCost：hy4-preview 对 poor 是 tier 1。

	a := p.PickExcludingForRealm(nil, "hy4-preview", "")
	if a == nil {
		t.Fatal("触底号对无观测模型应照常可选，got nil")
	}
	if a.UID != "poor" {
		t.Fatalf("选中 %v，want poor（tier 1 不受 floor 限制）", a.UID)
	}
}

// TestCreditFloorAllBelowReturnsNil 全池触底 + 全 tier 2 时选号返回 nil：
// floor 是硬语义，宁可 503 也不放行收费请求打穿保底（放行=回到「烧到 0」现状）。
func TestCreditFloorAllBelowReturnsNil(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.Add(&auth.Auth{UID: "a"})
	p.Add(&auth.Auth{UID: "b"})
	for _, uid := range []string{"a", "b"} {
		p.SetCredits(uid, 10, 0)
		p.NoteModelCost(uid, "hy4-preview", 2.9, 1000)
	}

	if a := p.PickExcludingForRealm(nil, "hy4-preview", ""); a != nil {
		t.Fatalf("全池触底且全 tier 2，want nil，got %v（floor 硬语义：不放行）", a.UID)
	}
}

// TestCreditFloorRecoversAfterCheckin 签到回血后自动恢复：floor 只读当前 credits，
// SetCreditsDetailed 刷回权威余额越过 floor 即刻放行，无需任何复位操作。
func TestCreditFloorRecoversAfterCheckin(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.SetRandomSource(func(n int64) int64 { return 0 })
	p.Add(&auth.Auth{UID: "only"})
	p.SetCredits("only", 30, 0)
	p.NoteModelCost("only", "hy4-preview", 2.9, 1000)

	if a := p.PickExcludingForRealm(nil, "hy4-preview", ""); a != nil {
		t.Fatalf("触底期应被拦，got %v", a.UID)
	}
	// 签到回血：权威余额刷新到 floor 之上。
	p.SetCreditsDetailed("only", 500, 0, 0, time.Time{}, 0)
	a := p.PickExcludingForRealm(nil, "hy4-preview", "")
	if a == nil {
		t.Fatal("回血后（credits=500 ≥ floor=100）应恢复可选，got nil")
	}
	if a.UID != "only" {
		t.Fatalf("选中 %v，want only", a.UID)
	}
}

// TestCreditFloorZeroDisables floor=0（默认）完全关闭：行为与引入前逐字一致。
func TestCreditFloorZeroDisables(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	// 不调用 SetCreditFloor：零值即默认关闭。
	p.SetRandomSource(func(n int64) int64 { return 0 })
	p.Add(&auth.Auth{UID: "poor"})
	p.SetCredits("poor", 1, 0)
	p.NoteModelCost("poor", "hy4-preview", 2.9, 1000)

	a := p.PickExcludingForRealm(nil, "hy4-preview", "")
	if a == nil || a.UID != "poor" {
		t.Fatalf("floor=0 应关闭保底（触底收费号照常可选），got %v", a)
	}
}

// TestCreditFloorBoundaryAtFloor credits 恰好等于 floor 时不拦：
// 语义是「低于 floor 才拦」（credits < floor），等于 floor 仍在安全线之上。
func TestCreditFloorBoundaryAtFloor(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.SetRandomSource(func(n int64) int64 { return 0 })
	p.Add(&auth.Auth{UID: "edge"})
	p.NoteModelCost("edge", "hy4-preview", 2.9, 1000)
	// 顺序注意：NoteModelCost 会实扣余额（本地插值），设置边界值必须放在观测之后。
	p.SetCredits("edge", 100, 0)

	a := p.PickExcludingForRealm(nil, "hy4-preview", "")
	if a == nil || a.UID != "edge" {
		t.Fatalf("credits=100 == floor=100 应放行（低于才拦），got %v", a)
	}
}

// TestCreditFloorStickyPathBlocked 粘性路径同样被 floor 约束：
// 触底号即便被会话粘住，对收费模型也不得继续出票（PickByUIDForModel 返回 nil，
// handler 侧解绑换号）。
func TestCreditFloorStickyPathBlocked(t *testing.T) {
	p := New("")
	p.SetCreditFloor(100)
	p.Add(&auth.Auth{UID: "sticky"})
	p.SetCredits("sticky", 30, 0)
	p.NoteModelCost("sticky", "hy4-preview", 2.9, 1000)

	if a := p.PickByUIDForModel("sticky", "hy4-preview"); a != nil {
		t.Fatalf("粘性号触底 + 收费模型应被 floor 拦（want nil），got %v", a.UID)
	}
	// 免费模型不受影响：同一粘性号照常出票。
	p.NoteModelCost("sticky", "free-model", 0, 1000)
	if a := p.PickByUIDForModel("sticky", "free-model"); a == nil {
		t.Fatal("粘性号触底 + 免费模型应照常出票，got nil")
	}
}

// ---------------------------------------------------------------------------
// 目录倍率兜底：堵住「无观测 = 放行」漏洞
// ---------------------------------------------------------------------------

// rates 构造 (realm, 模型) → 上游目录倍率的查表函数（倍率是字符串，如 "1.62"）。
func rates(m map[string]map[string]string) func(realm, model string) string {
	return func(realm, model string) string { return m[realm][model] }
}

// TestCreditFloorBlocksUnobservedPaidModelByCatalogRate 实案回归（kimi-k3-1）：
// 某模型**全池无实测观测**（tier 1）时，仅看本地台账会恒判「放行」——而该模型
// 在上游目录里是明确收费的（x1.62），两笔就能把 100 分的号打穿到 0 并硬冷却
// 到次日 04:00。目录倍率必须堵住这个洞。
//
// 用**单账号**断言而非「多账号看选中谁」：后者会被权重/随机源干扰——即便 floor
// 失效，rich 也可能因为权重高而被选中，测试假绿（实测踩到过）。单账号池里
// 「返回 nil」与「返回 poor」是 floor 生效与否的干净二分。
func TestCreditFloorBlocksUnobservedPaidModelByCatalogRate(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	// 上游目录：kimi-k3-1 = x1.62 收费。
	p.SetModelRateOf(rates(map[string]map[string]string{
		"global": {"kimi-k3-1": "1.62"},
	}))

	g := &auth.Auth{UID: "poor"}
	auth.BackfillRealmFor(g, "global")
	p.Add(g)
	p.SetCredits("poor", 30, 0) // 触底
	// 刻意**不**调 NoteModelCost：无实测观测（实案形态）。

	if a := p.PickExcludingForRealm(nil, "kimi-k3-1", "global"); a != nil {
		t.Fatalf("触底号应被目录倍率 x1.62 拦住（无观测不得等同放行），got %v", a)
	}

	// 对照：回血越过 floor 即恢复可选（证明拦截确实由 floor 触发，而非模型被禁）。
	p.SetCredits("poor", 500, 0)
	if a := p.PickExcludingForRealm(nil, "kimi-k3-1", "global"); a == nil {
		t.Fatal("回血越过 floor 后应恢复可选，got nil")
	}
}

// TestCreditFloorUnobservedFreeModelStillAllowed 目录判免费的无观测模型照常放行：
// 兜底只拦收费，不得把「没学过」一刀切禁掉（否则新上的免费模型没人接）。
func TestCreditFloorUnobservedFreeModelStillAllowed(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.SetRandomSource(func(n int64) int64 { return 0 })
	p.SetModelRateOf(rates(map[string]map[string]string{
		"global": {"new-free": "0.00"},
	}))

	g := &auth.Auth{UID: "poor"}
	auth.BackfillRealmFor(g, "global")
	p.Add(g)
	p.SetCredits("poor", 30, 0)

	a := p.PickExcludingForRealm(nil, "new-free", "global")
	if a == nil || a.UID != "poor" {
		t.Fatalf("目录倍率 x0.00 的免费模型应放行触底号，got %v", a)
	}
}

// TestCreditFloorUnknownRateStillAllowed 目录未覆盖该模型（倍率未知）→ 放行。
// 有意保守：目录未覆盖的多为内部/别名模型，拦了会让号永久失联。
func TestCreditFloorUnknownRateStillAllowed(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.SetRandomSource(func(n int64) int64 { return 0 })
	p.SetModelRateOf(rates(map[string]map[string]string{
		"global": {"known-paid": "3.31"}, // 目录里没有 unknown-model
	}))

	g := &auth.Auth{UID: "poor"}
	auth.BackfillRealmFor(g, "global")
	p.Add(g)
	p.SetCredits("poor", 30, 0)

	a := p.PickExcludingForRealm(nil, "unknown-model", "global")
	if a == nil || a.UID != "poor" {
		t.Fatalf("目录未覆盖的模型应放行（倍率未知不惩罚），got %v", a)
	}
}

// TestCreditFloorNoRateTableKeepsLegacyBehavior 未注入倍率表（nil）时退化为
// 仅本地台账判定——零回归：老部署/未装配场景下行为与引入前一致。
func TestCreditFloorNoRateTableKeepsLegacyBehavior(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.SetRandomSource(func(n int64) int64 { return 0 })
	// 不调 SetModelRateOf。

	p.Add(&auth.Auth{UID: "poor"})
	p.SetCredits("poor", 30, 0)

	a := p.PickExcludingForRealm(nil, "unobserved", "")
	if a == nil || a.UID != "poor" {
		t.Fatalf("未注入倍率表时应退化为放行（零回归），got %v", a)
	}
}

// TestCreditFloorLocalLedgerFreeBeatsCatalogPaid 本地实测优先于目录：某号实测该
// 模型免费（限免/夜间优惠），目录牌价收费时以实测为准——实测是更强的证据。
func TestCreditFloorLocalLedgerFreeBeatsCatalogPaid(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.SetRandomSource(func(n int64) int64 { return 0 })
	p.SetModelRateOf(rates(map[string]map[string]string{
		"global": {"hy4-preview-f": "0.29"}, // 目录牌价收费
	}))

	g := &auth.Auth{UID: "poor"}
	auth.BackfillRealmFor(g, "global")
	p.Add(g)
	p.SetCredits("poor", 30, 0)
	p.NoteModelCost("poor", "hy4-preview-f", 0, 1000) // 实测免费（限免中）

	a := p.PickExcludingForRealm(nil, "hy4-preview-f", "global")
	if a == nil || a.UID != "poor" {
		t.Fatalf("实测免费应优先于目录牌价收费，got %v", a)
	}
}

// TestCreditFloorBlocksFallbackPath 全冷却兜底路径同样受保底约束。
// 背景：floor 把健康号全拦掉 → cands 为空 → 走
// pickEarliestExpiryLocked 兜底，而兜底原本不看保底 → 触底号被「捞回来」继续接
// 收费模型，表现为同一条 floor WARN 反复刷同一个号（credits=1 < floor=150 仍持续
// 中选）。兜底是最后一道选号路径，保底在它之前挡不住就等于没挡。
func TestCreditFloorBlocksFallbackPath(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(150)
	p.SetModelRateOf(rates(map[string]map[string]string{"global": {"kimi-k3": "1.62"}}))

	poor := &auth.Auth{UID: "poor"}
	auth.BackfillRealmFor(poor, "global")
	p.Add(poor)
	p.SetCredits("poor", 1, 0)
	// 置入软冷却：让 healthy 候选为空，强制走兜底路径。
	p.Cooldown("poor", CoolSoft, 2*time.Minute, "test")

	if a := p.PickExcludingForRealm(nil, "kimi-k3", "global"); a != nil {
		t.Fatalf("兜底路径应受保底约束：触底号 credits=1 < floor=150 不得被捞出，got %v", a)
	}
}

// TestCreditFloorFallbackAllowsFreeModel 兜底路径对**免费**模型照常放行：保底只拦
// 收费，不得让触底号连免费模型也接不到（那等于变相禁用）。
func TestCreditFloorFallbackAllowsFreeModel(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(150)
	p.SetModelRateOf(rates(map[string]map[string]string{"global": {"hy3": "0.00"}}))

	poor := &auth.Auth{UID: "poor"}
	auth.BackfillRealmFor(poor, "global")
	p.Add(poor)
	p.SetCredits("poor", 1, 0)
	p.Cooldown("poor", CoolSoft, 2*time.Minute, "test")

	if a := p.PickExcludingForRealm(nil, "hy3", "global"); a == nil {
		t.Fatal("兜底路径对免费模型应放行触底号，got nil")
	}
}

// TestCreditFloorStickyBlockedByCatalogRate 粘性路径同判据：粘性号触底 + 目录判
// 收费 → PickByUIDForModel 返回 nil，handler 解绑换号（避免钉在打穿的号上）。
func TestCreditFloorStickyBlockedByCatalogRate(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.SetModelRateOf(rates(map[string]map[string]string{
		"global": {"kimi-k3-1": "1.62"},
	}))

	g := &auth.Auth{UID: "poor"}
	auth.BackfillRealmFor(g, "global")
	p.Add(g)
	p.SetCredits("poor", 30, 0)

	if a := p.PickByUIDForModel("poor", "kimi-k3-1"); a != nil {
		t.Fatalf("粘性号触底且目录判收费应返回 nil（解绑换号），got %v", a)
	}
	// 回血后恢复：越过 floor 即放行。
	p.SetCredits("poor", 500, 0)
	if a := p.PickByUIDForModel("poor", "kimi-k3-1"); a == nil {
		t.Fatal("回血越过 floor 后粘性号应恢复可选，got nil")
	}
}

// TestCreditFloorCrossRealmUsesAccountRealmRate 跨域合池选号（realm 为空）时，保底按账号自己所在域的
// 目录倍率判收费：同名模型国内版收费、国际版免费，两号都触底 → 只能选国际版号；反过来只能选国内版号。
// 随机源恒取 0（必选积分最高者），并让「本该被拦的号」积分更高：倍率查错域时会选到它，测试即失败。
func TestCreditFloorCrossRealmUsesAccountRealmRate(t *testing.T) {
	withNoPickGap(t)
	cases := []struct {
		name     string
		cnRate   string
		glRate   string
		cnCredit int64
		glCredit int64
		want     string
	}{
		{"国内版收费、国际版免费", "1.00", "0.00", 50, 30, "g"},
		{"国内版免费、国际版收费", "0.00", "1.00", 30, 50, "c"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New("")
			p.SetCostExploreInterval(0)
			p.SetRandomSource(func(n int64) int64 { return 0 })
			p.SetCreditFloor(100)
			p.SetModelRateOf(rates(map[string]map[string]string{
				"cn":     {"m": tc.cnRate},
				"global": {"m": tc.glRate},
			}))
			c := &auth.Auth{UID: "c"}
			auth.BackfillRealmFor(c, "cn")
			g := &auth.Auth{UID: "g"}
			auth.BackfillRealmFor(g, "global")
			p.Add(c)
			p.Add(g)
			p.SetCredits("c", tc.cnCredit, 0)
			p.SetCredits("g", tc.glCredit, 0)

			a := p.PickExcludingForRealm(nil, "m", "")
			if a == nil || a.UID != tc.want {
				t.Fatalf("got %v want %s", a, tc.want)
			}
		})
	}
}

// TestCreditFloorFractionalCreditRealtime 小数 usage.credit 逐笔累计：旧 int64(credit+0.5)
// 把 0.3 四舍五入成 0，积分保底永远等不到触发；现在累计满 1 即扣，估算 101→99.8 时立即拦。
func TestCreditFloorFractionalCreditRealtime(t *testing.T) {
	withNoPickGap(t)
	p := New("")
	p.SetCostExploreInterval(0)
	p.SetCreditFloor(100)
	p.SetRandomSource(func(n int64) int64 { return 0 })
	p.Add(&auth.Auth{UID: "edge"})
	p.SetCredits("edge", 101, 0)
	for i := 0; i < 3; i++ {
		p.NoteModelCost("edge", "paid-model", 0.3, 1000)
	}
	if a := p.PickExcludingForRealm(nil, "paid-model", ""); a == nil || a.UID != "edge" {
		t.Fatalf("3×0.3 后估算 100.1 仍应放行，got %v", a)
	}
	p.NoteModelCost("edge", "paid-model", 0.3, 1000) // 估算 99.8 < 100
	if a := p.PickExcludingForRealm(nil, "paid-model", ""); a != nil {
		t.Fatalf("第 4 笔后估算 99.8 < floor 应立即拦住，got %v", a.UID)
	}
}

// TestCreditLowHookFiresOnFloorCross 本地估算跌破积分保底 → 触发云端余额刷新回调（节流）。
func TestCreditLowHookFiresOnFloorCross(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.SetCreditFloor(100)
	p.SetCredits("u1", 101, 0)
	var got []string
	p.SetCreditLowHook(func(uid string) { got = append(got, uid) })
	for i := 0; i < 3; i++ {
		p.NoteModelCost("u1", "m", 0.3, 1000)
	}
	if len(got) != 0 {
		t.Fatalf("估算 100.1 未跌破 floor 不应触发: %v", got)
	}
	p.NoteModelCost("u1", "m", 0.3, 1000)
	if len(got) != 1 || got[0] != "u1" {
		t.Fatalf("跌破 floor 应触发一次云端余额刷新回调: %v", got)
	}
	p.NoteModelCost("u1", "m", 0.3, 1000)
	if len(got) != 1 {
		t.Fatalf("同一账号 30s 内应节流，got %v", got)
	}
}

// TestCreditsEstimatedStatus 本地估算值经 Status 透出；SetCreditsDetailed 重置零头。
func TestCreditsEstimatedStatus(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.SetCredits("u1", 100, 0)
	p.NoteModelCost("u1", "m", 0.3, 1000)
	st, _ := p.Status("u1")
	if st.CreditsEstimated < 99.69 || st.CreditsEstimated > 99.71 {
		t.Errorf("CreditsEstimated=%v want ~99.7", st.CreditsEstimated)
	}
	p.SetCreditsDetailed("u1", 88, 100, 0, time.Time{}, 0)
	st, _ = p.Status("u1")
	if st.CreditsEstimated != 88 {
		t.Errorf("SetCreditsDetailed 后 CreditsEstimated=%v want 88", st.CreditsEstimated)
	}
}

// TestNoteModelCostZeroBalanceClearsFrac 余额扣到 0 后清掉小数零头：估算不能变负。
func TestNoteModelCostZeroBalanceClearsFrac(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.SetCredits("u1", 1, 0)
	p.NoteModelCost("u1", "m", 1.3, 1000) // 整数结转 1 → credits=0，还剩 0.3 零头必须清掉
	st, _ := p.Status("u1")
	if st.Credits != 0 || st.CreditsEstimated != 0 {
		t.Fatalf("credits=%d estimated=%v want 0/0", st.Credits, st.CreditsEstimated)
	}

	p2 := New("")
	p2.Add(&auth.Auth{UID: "u2"})
	p2.SetCredits("u2", 0, 0)
	p2.NoteModelCost("u2", "m", 0.3, 1000) // 余额已是 0 再扣 0.3，也不能变负
	st2, _ := p2.Status("u2")
	if st2.CreditsEstimated != 0 {
		t.Fatalf("estimated=%v want 0", st2.CreditsEstimated)
	}
}

// TestCreditsEstimatedJSONZeroIsPresent 估算舍入为 0 时 credits_estimated 仍要输出（不能 omitempty）。
func TestCreditsEstimatedJSONZeroIsPresent(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.SetCredits("u1", 1, 0)
	p.NoteModelCost("u1", "m", 0.999, 1000) // 估算 0.001 → 舍入 0
	st, _ := p.Status("u1")
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"credits_estimated":0`) {
		t.Fatalf("credits_estimated 为 0 时也应输出字段: %s", b)
	}
}

// TestApplyBalanceAtomic 一次持锁提交解冻 + 余额 + 到期明细（替代 ReenableIfCredits + SetCreditsDetailed）。
func TestApplyBalanceAtomic(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.Cooldown("u1", CoolHard, time.Hour, "余额不足")
	at := time.Now().Add(2 * time.Hour)
	p.ApplyBalance("u1", 500, 1000, 120, at, 120)
	st, _ := p.Status("u1")
	if st.Cooling {
		t.Fatal("ApplyBalance 应清 CoolHard 解冻")
	}
	if st.Credits != 500 || st.CreditsTotal != 1000 || st.CreditsExpiring != 120 {
		t.Fatalf("credits=%d total=%d expiring=%d want 500/1000/120", st.Credits, st.CreditsTotal, st.CreditsExpiring)
	}
	if st.CreditsEarliestRemaining != 120 || !st.CreditsEarliestExpiry.Equal(at) {
		t.Fatalf("earliest=%v/%d want %v/120", st.CreditsEarliestExpiry, st.CreditsEarliestRemaining, at)
	}
	if p.Pick() == nil {
		t.Fatal("ApplyBalance 后账号应可被选中")
	}
}
