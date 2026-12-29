// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// session_dead_gate.go 短窗连续多号 12153（ErrSessionDead）止损熔断门。
//
// 背景：当上游对对话/搜索接口触发实时设备风控（例如外部 X-Device-Token 过期或离线降级、
// 设备平台画像与令牌不一致、或同出口 IP 批量实时吊销）时，每次出站请求可能“发一个号即当场
// 返回 401 并在认证中心同步吊销 RT（12153）”。既有换号逻辑在单号 12153 禁用后会立即换下
// 一个健康号重发同一笔请求，叠加客户端自动重试，会在 1 分钟内把整池本来健康的账号逐个推
// 上去送死。
//
// 策略：按「域 + 出口」（(realm, exit)）独立计数——
//   - 在 sessionDeadBurstWindow（60s）内同一 (realm, exit) 出现 >= sessionDeadBurstThreshold（2）个
//     不同且原先未禁用的账号连续遭遇 12153 时，激活该 (realm, exit) 的止损熔断门，持续
//     sessionDeadBurstPause（2m，覆盖多波客户端自动重试周期）。
//   - 单号 12153 永不触发（正常偶发过期或异地挤兑照常禁用并换号）；已禁用的号复测再次返回
//     12153 不计入。
//   - 熔断激活期内：
//     1) 触发本次熔断的请求立即把同 (realm, exit) 其余号标进 tried，别的出口或另一域有号
//     可无缝切换，否则跳过 rotateBackoff 立即止损回 503；
//     2) 后续普通对话/搜索请求在选号前直接跳过已熔断 (realm, exit) 的全部账号（0 上游请求，
//     直接返回 503 + Retry-After），避免客户端重试波继续逐号消耗健康号；
//     3) 激活期内新命中不续期（保守自然解除）；
//     4) 面板单号测活（pinned）放行，且任意同 (realm, exit) 账号请求成功（含单号测活通过）
//     时立即提前解除熔断门并清空窗口计数。
//   - 进程内内存态，重启清零；国内版与国际版严格隔离，代理池不同出口严格隔离。
package server

import (
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/logfmt"
)

// sessionDeadBurstWindow 短窗连续多号 12153 判定滑动窗。var 仅供测试注入短窗。
var sessionDeadBurstWindow = 60 * time.Second

// sessionDeadBurstPause 止损熔断门激活时长（2 分钟覆盖客户端多波自动重试，到期自然解除，
// 单号测活或同出口成功请求可提前解除）。var 仅供测试注入短窗。
var sessionDeadBurstPause = 2 * time.Minute

// sessionDeadBurstThreshold 触发止损熔断的不同账号数阈值。取 2：单号偶发 12153 永不误触发，
// 同域同出口 60s 内连掉 2 个不同号即立刻刹车，保住池内其余健康号。
const sessionDeadBurstThreshold = 2

// sessionDeadCircuitCode 触发或命中 12153 止损熔断门时返回给客户端的错误码。
const sessionDeadCircuitCode = "session_dead_circuit_open"

// sessionDeadKey 按「域 + 出口」隔离 12153 止损熔断门。
type sessionDeadKey struct {
	realm string
	exit  string
}

type sessionDeadActive struct {
	key   sessionDeadKey
	until time.Time
}

func normalizeSessionDeadRealm(realm string) string {
	if realm == "" {
		return "cn"
	}
	return realm
}

// sessionDeadGate 短窗连续多号 12153 止损熔断状态机（Handler 内嵌，零值可用）。
type sessionDeadGate struct {
	mu    sync.Mutex
	hits  map[sessionDeadKey]map[string]time.Time // (realm, exit) → uid → 最近一次 12153 时刻
	until map[sessionDeadKey]time.Time            // (realm, exit) → 止损熔断截止时刻
}

// note 记录账号 uid 在 key=(realm, exit) 上发生的一次新 12153（label 仅用于日志，不含 IP）。
// 返回记账后该 (realm, exit) 的熔断门是否处于激活态及截止时刻：
//   - 已激活（now < until）：不续期、不记账 → (true, until)；
//   - 未激活：记录 hits[key][uid]=now（同号覆盖不累计），剪枝窗外旧记录；不同账号数达阈值
//     即激活至 now+sessionDeadBurstPause、清空判定窗并打 WARN 日志 → (true, until)。
func (g *sessionDeadGate) note(key sessionDeadKey, label, uid string) (bool, time.Time) {
	key.realm = normalizeSessionDeadRealm(key.realm)
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if until, ok := g.until[key]; ok {
		if now.Before(until) {
			return true, until
		}
		delete(g.until, key)
	}
	if g.hits == nil {
		g.hits = map[sessionDeadKey]map[string]time.Time{}
	}
	if g.until == nil {
		g.until = map[sessionDeadKey]time.Time{}
	}
	hits := g.hits[key]
	if hits == nil {
		hits = map[string]time.Time{}
		g.hits[key] = hits
	}
	hits[uid] = now
	for u, t := range hits {
		if now.Sub(t) > sessionDeadBurstWindow {
			delete(hits, u)
		}
	}
	if len(hits) >= sessionDeadBurstThreshold {
		until := now.Add(sessionDeadBurstPause)
		g.until[key] = until
		on := ""
		if label != "" {
			on = "（" + label + "）"
		}
		log.Printf("WARN: [server] 12153 止损熔断: %s 内 %d 个 %s 账号%s连续返回 12153 会话吊销，暂停该出口派发至 %s（请检查外部 X-Device-Token 时效/离线降级、设备平台画像或出口风控；到期自动恢复，单号测活通过可提前解除）",
			sessionDeadBurstWindow, len(hits), key.realm, on, until.Format(time.RFC3339))
		delete(g.hits, key)
		return true, until
	}
	return false, time.Time{}
}

// active 报告指定 (realm, exit) 的熔断门当前是否处于激活态，并惰性清理已过期条目。
func (g *sessionDeadGate) active(key sessionDeadKey) (bool, time.Time) {
	key.realm = normalizeSessionDeadRealm(key.realm)
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	until, ok := g.until[key]
	if !ok {
		return false, time.Time{}
	}
	if !now.Before(until) {
		delete(g.until, key)
		return false, time.Time{}
	}
	return true, until
}

// activeForRealm 返回匹配 realm（空串匹配全部域）且仍在激活期内的熔断条目，顺手剪枝过期条目。
// 正常无熔断时零分配快速返回 nil。
func (g *sessionDeadGate) activeForRealm(realm string) []sessionDeadActive {
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.until) == 0 {
		return nil
	}
	var out []sessionDeadActive
	for k, until := range g.until {
		if !now.Before(until) {
			delete(g.until, k)
			continue
		}
		if realm != "" && k.realm != realm {
			continue
		}
		out = append(out, sessionDeadActive{key: k, until: until})
	}
	return out
}

// clear 在指定 (realm, exit) 上有账号请求成功时调用：清空该分组的窗口命中记录；
// 若原先正处于激活熔断态则提前解除并记录 INFO 日志，返回 true。
func (g *sessionDeadGate) clear(key sessionDeadKey, label, acctLabel string) bool {
	key.realm = normalizeSessionDeadRealm(key.realm)
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.hits, key)
	until, ok := g.until[key]
	if !ok {
		return false
	}
	delete(g.until, key)
	if !now.Before(until) {
		return false
	}
	on := "该出口"
	if label != "" {
		on = label
	}
	log.Printf("INFO: [server] 12153 止损熔断已解除: %s 账号 %s 请求成功，提前恢复%s派发",
		key.realm, acctLabel, on)
	return true
}

// isAccountDisabled 返回 uid 在池中此刻是否已禁用；用于避免对已禁用号复测回 12153 时重复触发熔断。
func (h *Handler) isAccountDisabled(uid string) bool {
	if h == nil || h.cfg.Pool == nil || uid == "" {
		return false
	}
	st, ok := h.cfg.Pool.Status(uid)
	return ok && st.Disabled
}

func (h *Handler) sessionDeadKeyFor(acct *auth.Auth) (sessionDeadKey, string) {
	if acct == nil {
		return sessionDeadKey{realm: "cn"}, ""
	}
	exit, label := "", ""
	if h != nil && h.cfg.Pool != nil {
		exit, label = h.cfg.Pool.ExitOf(acct.UID)
	}
	return sessionDeadKey{
		realm: normalizeSessionDeadRealm(acct.Realm()),
		exit:  exit,
	}, label
}

// excludeSessionDeadExits 在选号前将当前处于 12153 止损熔断的 (realm, exit) 账号加入 tried。
// 仅当确实排除了原本不在 tried 中的账号（避免把密钥分组范围外的熔断出口误算给本次请求）时，
// 返回 blocked=true 及最早解除时刻 earliestUntil。
func (h *Handler) excludeSessionDeadExits(tried map[string]bool, realm string) (blocked bool, earliestUntil time.Time) {
	if h == nil || h.cfg.Pool == nil {
		return false, time.Time{}
	}
	actives := h.sessionDead.activeForRealm(realm)
	if len(actives) == 0 {
		return false, time.Time{}
	}
	for _, act := range actives {
		excludedAny := false
		for _, uid := range h.cfg.Pool.UIDsInRealmExit(act.key.realm, act.key.exit) {
			if tried[uid] {
				continue
			}
			tried[uid] = true
			excludedAny = true
		}
		if excludedAny {
			blocked = true
			if earliestUntil.IsZero() || act.until.Before(earliestUntil) {
				earliestUntil = act.until
			}
		}
	}
	return blocked, earliestUntil
}

// noteSessionDeadBurst 在对话或搜索遇到 12153（ErrSessionDead）并完成账号禁用后记录止损熔断门。
//   - wasDisabled=true（例如手动复测本来就已禁用的号）时不计入，防止误触；
//   - 激活后在非单号测活场景把同 (realm, exit) 的其余账号全部标进 tried；
//   - 若池内其他未熔断出口/域已无可接账号，返回 stop=true 指示调用方立即终止轮转（跳过退避）。
func (h *Handler) noteSessionDeadBurst(acct *auth.Auth, wasDisabled bool, tried map[string]bool, model, realm string, cnFirst, pinned bool) (key sessionDeadKey, active bool, until time.Time, stop bool) {
	if h == nil || h.cfg.Pool == nil || acct == nil || wasDisabled {
		return sessionDeadKey{}, false, time.Time{}, false
	}
	key, label := h.sessionDeadKeyFor(acct)
	active, until = h.sessionDead.note(key, label, acct.UID)
	if !active {
		return key, false, time.Time{}, false
	}
	if pinned {
		return key, true, until, true
	}
	for _, u := range h.cfg.Pool.SameExitInRealm(acct.UID) {
		tried[u] = true
	}
	checkRealm := realm
	if cnFirst {
		checkRealm = h.cnFirstRealm(tried, model)
	}
	return key, true, until, !h.cfg.Pool.ServableIgnoringInFlight(tried, model, checkRealm)
}

// clearSessionDeadBurst 在账号成功完成对话或搜索后清除该账号所属 (realm, exit) 的 12153 熔断态与计数。
func (h *Handler) clearSessionDeadBurst(acct *auth.Auth) {
	if h == nil || acct == nil {
		return
	}
	key, label := h.sessionDeadKeyFor(acct)
	h.sessionDead.clear(key, label, logfmt.Label(acct.UID, acct.Nickname))
}

// sessionDeadCircuitError 构造 12153 止损熔断门返回给客户端的错误说明、gateway_hint 与 Retry-After 秒数。
func sessionDeadCircuitError(until time.Time) (msg, hint string, retryAfterSec int) {
	wait := time.Until(until)
	if wait < 0 {
		wait = 0
	}
	retryAfterSec = int(wait.Seconds()) + 1
	msg = "session-dead circuit breaker open: multiple accounts on this exit were revoked (12153) within a short window, dispatching paused to protect remaining accounts; check X-Device-Token / device platform or retry after cooldown"
	hint = fmt.Sprintf("session_dead_circuit_open: multiple accounts returned 12153 on this exit within %s; dispatching paused until %s to protect healthy accounts; check X-Device-Token freshness/downgrade, device_platform alignment, or run a single-account liveness probe to resume early",
		sessionDeadBurstWindow, until.Format(time.RFC3339))
	return msg, hint, retryAfterSec
}
