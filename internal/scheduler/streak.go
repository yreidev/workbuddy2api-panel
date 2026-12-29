// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// streak.go 连登管家：签到排程后自动检查连登兑换档位 → 可兑换即兑换 → 按抽奖次数抽奖。
//
// 背景（2026-09-12）：成长中心连登档位（7d/14d/28d）按连续登录天数解锁，兑换发
// credit/energy/补签卡/抽奖次数；抽奖次数只能从兑换获得。兑换按钮在 UI 上恒可点，
// 但未解锁时服务端 403「连续登录天数不足」——所以放在每日签到后跑一遍（幂等），
// 到天数那天自动完成「兑换 → 抽奖」闭环，无需人工盯。
package scheduler

import (
	"context"
	"encoding/json"
	"log"
	"time"
	"unicode/utf8"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/logfmt"
)

// RunStreakBonusNow 对所有可用账号执行连登兑换 + 抽奖（幂等：locked/无次数自动跳过）。
// 由签到排程（RunCheckinNow）末尾调用；也可面板手动触发。
func (s *Scheduler) RunStreakBonusNow() {
	s.runStreakBonus(context.Background())
}

func (s *Scheduler) runStreakBonus(ctx context.Context) {
	first := true
	for _, st := range s.taskAccounts() {
		if ctx.Err() != nil {
			return
		}
		if st.Disabled {
			continue
		}
		if st.ProxyBlocked != "" {
			continue // 代理池拦着（代理不通、在等代理、没绑代理）：请求出不去
		}
		a := s.cfg.Pool.AuthByUID(st.UID)
		if !canRunStreakBonus(a) {
			continue
		}
		if !first {
			if !s.sleepAccountGap(ctx, 0) {
				return
			}
		}
		first = false
		s.streakBonusAccount(a)
	}
}

// 只有国内版个人号有成长体系，国际版和企业号不发连登请求。
func canRunStreakBonus(a *auth.Auth) bool {
	return a != nil && a.AccessTokenValue() != "" && !a.IsGlobal() && !a.IsEnterprise()
}

// streakBonusAccount 单账号：补签保连登 → 礼包/补偿 → 兑换所有已解锁档位 → 抽完所有 chances。
// 返回 false 表示连登/补偿链路遇到错误，分散签到时可在同日后续时点重试。
func (s *Scheduler) streakBonusAccount(a *auth.Auth) bool {
	ok := true
	// 0. 补签保连登：昨日漏签且有补签卡则补上（连续天数一断就要重攒 7 天）。
	s.makeupYesterday(a)
	// 0.5 礼包/补偿（每号一次，无则业务错误静默跳过）。
	if credit, err := s.cfg.Upstream.ClaimGift(a); err == nil {
		log.Printf("streak-bonus %s: 🎊 新手礼包 +%dc", logfmt.Label(a.UID, a.Nickname), credit)
	}
	if result, err := s.cfg.Upstream.ClaimAvailableCompensation(a); err != nil {
		log.Printf("streak-bonus %s: 补偿检查/领取失败: %v", logfmt.Label(a.UID, a.Nickname), err)
		ok = false
	} else if result.NewlyClaimed {
		log.Printf("streak-bonus %s: 🎊 补偿领取 +%dc", logfmt.Label(a.UID, a.Nickname), result.Credit)
		// 签到的余额查询在连登管家之前；补偿到账后再读一次，立即更新余额与解冻状态。
		remain, total, expiring, earliestAt, earliestRemaining, balanceErr := s.cfg.Upstream.UserResourceDetailedWithExpiry(a, s.ExpiringSoonWindow())
		if balanceErr != nil {
			log.Printf("streak-bonus %s: 补偿已领取，余额刷新失败: %v", logfmt.Label(a.UID, a.Nickname), balanceErr)
		} else {
			s.cfg.Pool.ReenableIfCredits(a.UID, remain, total)
			s.cfg.Pool.SetCreditsDetailed(a.UID, remain, total, expiring, earliestAt, earliestRemaining)
		}
	}

	full, err := s.cfg.Upstream.GrowthStreakFull(a)
	if err != nil {
		log.Printf("streak-bonus %s: %v", logfmt.Label(a.UID, a.Nickname), err)
		return false
	}
	statuses := map[string]string{
		"7d":  full.RedemptionStatus.Tier7dStatus,
		"14d": full.RedemptionStatus.Tier14dStatus,
		"28d": full.RedemptionStatus.Tier28dStatus,
	}
	for _, tier := range full.RedemptionStatus.Tiers {
		status := statuses[tier.Tier]
		if status == "locked" || status == "claimed" {
			continue
		}
		if err := s.cfg.Upstream.GrowthRedeemTier(a, tier.Tier, int64(tier.Credit)); err != nil {
			// 未解锁（403）属预期，静默；其余记日志。
			log.Printf("streak-bonus %s: redeem %s: %v", logfmt.Label(a.UID, a.Nickname), tier.Tier, err)
			ok = false
			continue
		}
		log.Printf("streak-bonus %s: ★ 兑换 %s 档（+%dc +%de 卡×%d 抽奖×%d）",
			a.UID, tier.Tier, tier.Credit, tier.Energy, tier.Cards, tier.Chances)
	}
	// 抽奖：按当前 chances 全抽完（兑换刚发的次数已在服务端累加）。
	chances, err := s.cfg.Upstream.LotteryChances(a)
	if err != nil {
		log.Printf("streak-bonus %s: lottery summary: %v", logfmt.Label(a.UID, a.Nickname), err)
		return false
	}
	for i := 0; i < chances; i++ {
		raw, err := s.cfg.Upstream.LotteryDraw(a)
		if err != nil {
			log.Printf("streak-bonus %s: draw: %v", logfmt.Label(a.UID, a.Nickname), err)
			return false
		}
		log.Printf("streak-bonus %s: 🎲 第%d抽 %s", logfmt.Label(a.UID, a.Nickname), i+1, compactJSON(raw))
	}
	if chances > 0 {
		log.Printf("streak-bonus %s: 抽奖完成 %d 次", logfmt.Label(a.UID, a.Nickname), chances)
	}
	return ok
}

// compactJSON 裁剪奖品载荷（日志单行可读）。按字节截到 220 后退回到字符边界，
// 不把中文奖品名切成半个字。
func compactJSON(raw json.RawMessage) string {
	s := string(raw)
	if len(s) <= 220 {
		return s
	}
	cut := 220
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// streakNow 供测试固定时钟（默认 time.Now）：补签日期与“昨天”的判定基准。
var streakNow = time.Now

// makeupYesterday 昨日漏签且有补签卡时自动补签（保住连登连续天数）。
// 无卡 / 无漏签 / 查询失败均静默（不影响主流程）。
func (s *Scheduler) makeupYesterday(a *auth.Auth) {
	missed, err := s.cfg.Upstream.HeatmapYesterdayMissed(a)
	if err != nil || !missed {
		return
	}
	full, err := s.cfg.Upstream.GrowthStreakFull(a)
	if err != nil || full.MakeupCards.Balance <= 0 {
		return
	}
	yesterday := streakNow().AddDate(0, 0, -1).Format("2006-01-02")
	if err := s.cfg.Upstream.UseMakeupCard(a, yesterday); err != nil {
		log.Printf("streak-bonus %s: 补签 %s 失败: %v", logfmt.Label(a.UID, a.Nickname), yesterday, err)
		return
	}
	log.Printf("streak-bonus %s: ★ 已用补签卡补签 %s（保连登）", logfmt.Label(a.UID, a.Nickname), yesterday)
}
