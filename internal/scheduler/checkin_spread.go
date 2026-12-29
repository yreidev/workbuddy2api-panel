// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package scheduler

import (
	"log"
	"slices"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
)

// checkinPlan 记尚未派发的个人号及同日连登补偿待重试账号，由 schedMu 保护。签到结果以账号池为准。
type checkinPlan struct {
	day         string
	hour        map[string]int
	streakRetry map[string]struct{}
}

func distinctHours(hours []int) []int {
	hours = slices.Clone(hours)
	slices.Sort(hours)
	return slices.Compact(hours)
}

// SetCheckinSpread 热更新分散签到开关，切换模式后按剩余时点重新排期。
func (s *Scheduler) SetCheckinSpread(v bool) {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	if s.cfg.CheckinSpread != v {
		s.cfg.CheckinSpread = v
		s.checkinPlan = checkinPlan{}
	}
}

// CheckinSpreadEnabled 只有至少两个不同的签到时点才能分散。
func (s *Scheduler) CheckinSpreadEnabled() bool {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	return s.cfg.CheckinSpread && len(s.cfg.CheckinHours) > 1
}

func (s *Scheduler) checkinAuth(st pool.Status, includeDisabled bool) *auth.Auth {
	if (st.Disabled && !includeDisabled) || st.ProxyBlocked != "" {
		return nil
	}
	a := s.cfg.Pool.AuthByUID(st.UID)
	if a == nil || a.RefreshTokenValue() == "" {
		return nil
	}
	return a
}

// spreadCheckin 在单次加锁内统一判定分散模式与当前时点排期。
// cutoff 用于迟到补跑时剔除已过期且后续不会再执行的时点，避免账号漏签。
// 返回值为本次待签到账号、同日需补试连登补偿的已签账号、是否执行收尾任务，
// 以及本次是否按分散模式执行（false 时回退全量路径）。
func (s *Scheduler) spreadCheckin(accounts []pool.Status, planned, cutoff time.Time, includeDisabled bool) ([]pool.Status, []pool.Status, bool, bool) {
	var pending []string
	for _, st := range accounts {
		if !st.Enterprise && !st.CheckinDone && s.checkinAuth(st, includeDisabled) != nil {
			pending = append(pending, st.UID)
		}
	}

	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	hours := s.cfg.CheckinHours
	if !s.cfg.CheckinSpread || len(hours) < 2 {
		return accounts, nil, true, false // 分散模式未启用或热更新已关闭：回退全量签到
	}
	i, ok := slices.BinarySearch(hours, planned.Hour())
	if !ok || s.cfg.CheckinDisabled {
		return nil, nil, false, true // 等待期间自动签到已停用或本时点已移除
	}
	remaining := remainingCheckinHours(hours[i:], planned, cutoff)
	last := len(remaining) == 1
	plan := &s.checkinPlan
	day := planned.Format(time.DateOnly)
	if plan.day != day {
		plan.streakRetry = nil
	}
	// 已派发的号若仍未签，会和新增账号一样触发重排；已过期的历史/中间时点也要回收。
	if plan.day != day || !plan.matches(pending, remaining) {
		slots := slices.Clone(remaining)
		shuffle(slots, s.randInt64N)
		plan.day = day
		plan.hour = make(map[string]int, len(pending))
		// 账号已打乱，按随机时点轮转，每个时点的账号数最多相差一个。
		for i, uid := range pending {
			plan.hour[uid] = slots[i%len(slots)]
		}
		if len(pending) > 0 {
			used := slots[:min(len(pending), len(slots))]
			slices.Sort(used)
			log.Printf("scheduler: %s 分散签到，待签 %d 个账号，时点 %v", day, len(pending), used)
		}
	}
	var streakRetries []pool.Status
	selected := slices.DeleteFunc(accounts, func(st pool.Status) bool {
		if st.Enterprise {
			return !last
		}
		if h, ok := plan.hour[st.UID]; ok && h == planned.Hour() {
			delete(plan.hour, st.UID)
			return false
		}
		if _, retry := plan.streakRetry[st.UID]; retry && !st.Disabled && st.ProxyBlocked == "" {
			streakRetries = append(streakRetries, st)
		}
		return true
	})
	return selected, streakRetries, last, true
}

func (s *Scheduler) noteStreakRetry(day, uid string) {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	if !s.cfg.CheckinSpread || s.checkinPlan.day != day {
		return
	}
	if s.checkinPlan.streakRetry == nil {
		s.checkinPlan.streakRetry = make(map[string]struct{})
	}
	s.checkinPlan.streakRetry[uid] = struct{}{}
}

func (s *Scheduler) clearStreakRetry(day, uid string) {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	if s.checkinPlan.day != day || len(s.checkinPlan.streakRetry) == 0 {
		return
	}
	delete(s.checkinPlan.streakRetry, uid)
}

func remainingCheckinHours(tail []int, planned, cutoff time.Time) []int {
	if len(tail) <= 1 || cutoff.IsZero() || !cutoff.After(planned) {
		return tail
	}
	remaining := make([]int, 0, len(tail))
	remaining = append(remaining, tail[0])
	y, m, d := planned.Date()
	loc := planned.Location()
	for _, h := range tail[1:] {
		if time.Date(y, m, d, h, 0, 0, 0, loc).After(cutoff) {
			remaining = append(remaining, h)
		}
	}
	return remaining
}

func (p *checkinPlan) matches(pending []string, remaining []int) bool {
	if len(p.hour) != len(pending) {
		return false
	}
	for _, uid := range pending {
		h, ok := p.hour[uid]
		if !ok || !slices.Contains(remaining, h) {
			return false
		}
	}
	return true
}
