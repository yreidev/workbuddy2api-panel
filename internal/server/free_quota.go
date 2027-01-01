// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// free_quota.go 国内版限免模型全池限额耗尽后的积分授权兜底逻辑。
//
// 仅在 pool.free_quota_credit_fallback=true（默认关闭）且当前池内已无可用免费额度账号时触发：
//  1. 候选筛选仅限国内版健康、未满载、处于 6000–6008 / 6023 限频冷却且余额高于生效积分保底的账号；
//  2. 若本请求刚拿到的错误体已明确携带 LIMIT_AUTHORIZE / authorizeContinue / pending_auth，直接授权；
//     否则先只读调用 POST /v2/chat/rate-limit/progress 确认服务端状态为 pending_auth（若已 authorized /
//     normal 则直接清冷却放行，不重复授权；若 exhausted 或不在限免管控表内则记负缓存跳过）；
//  3. 授权成功后清除该号该模型的限频冷却与免费成本缓存，由当前请求原位重试一次；后续请求直接走该号无需重复授权，
//     直到 reset_at 服务端自动切回免费或该号余额跌破积分保底。
package server

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/logfmt"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

const (
	// maxFreeQuotaFallbackCandidates 单次请求最多尝试探测/授权的兜底账号数，避免大号池全耗尽时拖慢响应。
	maxFreeQuotaFallbackCandidates = 3

	freeQuotaDeniedNegMaxTTL = 30 * time.Minute
	freeQuotaErrNegTTL       = 2 * time.Minute
	freeQuotaAuthFailNegTTL  = 5 * time.Minute
	freeQuotaNegMaxEntries   = 2048
)

// freeQuotaNegCache 记录 (uid, model) 近期被服务端判定不可授权（exhausted / 非限免模型 / 授权失败）
// 的负缓存截止时刻，避免后续请求反复打 /progress 或 /authorize。零值可用，并发安全。
type freeQuotaNegCache struct {
	mu    sync.Mutex
	until map[string]time.Time
}

func freeQuotaNegKey(uid, model string) string {
	return uid + "\x00" + model
}

func (c *freeQuotaNegCache) active(uid, model string, now time.Time) bool {
	if c == nil || uid == "" || model == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.until) == 0 {
		return false
	}
	k := freeQuotaNegKey(uid, model)
	u, ok := c.until[k]
	if !ok {
		return false
	}
	if !now.Before(u) {
		delete(c.until, k)
		return false
	}
	return true
}

func (c *freeQuotaNegCache) set(uid, model string, until time.Time) {
	if c == nil || uid == "" || model == "" || until.IsZero() {
		return
	}
	now := time.Now()
	if !until.After(now) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.until == nil {
		c.until = make(map[string]time.Time)
	}
	if len(c.until) >= freeQuotaNegMaxEntries {
		for k, u := range c.until {
			if !now.Before(u) {
				delete(c.until, k)
			}
		}
		if len(c.until) >= freeQuotaNegMaxEntries {
			c.until = make(map[string]time.Time)
		}
	}
	c.until[freeQuotaNegKey(uid, model)] = until
}

func freeQuotaDeniedUntil(now, cooldownUntil, resetAt time.Time) time.Time {
	capAt := now.Add(freeQuotaDeniedNegMaxTTL)
	best := resetAt
	if best.IsZero() || !best.After(now) {
		best = cooldownUntil
	}
	if best.IsZero() || !best.After(now) || best.After(capAt) {
		return capAt
	}
	return best
}

func cloneBoolMap(src map[string]bool) map[string]bool {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]bool, len(src))
	for k, v := range src {
		if v {
			out[k] = true
		}
	}
	return out
}

func (h *Handler) canTryFreeQuotaCreditFallback(pinned, bareModel, realm string, exec *candidateExecState) bool {
	if pinned != "" || bareModel == "" || h.cfg.Pool == nil || h.cfg.Upstream == nil {
		return false
	}
	if exec != nil && exec.skipSlotWait {
		return false // 多目标路由且后续还有其他活跃候选时，优先把机会留给用户显式配置的下一候选
	}
	if realm != "" && realm != "cn" {
		return false
	}
	return h.loadLive().FreeQuotaCreditFallback
}

// noteFreeQuotaPostAuthRateLimit 若某账号刚刚经积分授权放行后立刻又撞 6004/6023，写入短期负缓存，
// 防止后续请求反复在同一账号上空刷 /authorize。
func (h *Handler) noteFreeQuotaPostAuthRateLimit(uid, model string) {
	h.freeQuotaNeg.set(uid, model, time.Now().Add(freeQuotaAuthFailNegTTL))
}

func (h *Handler) noteFreeQuotaAuxSessionDead(a *auth.Auth, err error) {
	var ue *upstream.Error
	if a == nil || !errors.As(err, &ue) || ue.Kind != upstream.ErrSessionDead {
		return
	}
	if h.cfg.Pool.DisableAuth(a, "free quota api session dead") {
		h.notifySessionDead(a)
	}
}

// tryFreeQuotaCreditFallback 在池内已无可用免费额度账号时，尝试挑选满足积分保底的国内版受限账号
// 并通过官方 /v2/chat/rate-limit/authorize 授权消耗积分继续使用。成功返回已解除冷却的账号。
func (h *Handler) tryFreeQuotaCreditFallback(
	ctx context.Context,
	model string,
	forbiddenSkip map[string]bool,
	attempted map[string]bool,
	signals map[string]upstream.FreeQuotaLimitSignal,
) *auth.Auth {
	if ctx.Err() != nil || model == "" || h.cfg.Pool == nil || h.cfg.Upstream == nil {
		return nil
	}
	cands := h.cfg.Pool.FreeQuotaCreditCandidates(model, forbiddenSkip)
	if len(cands) == 0 {
		return nil
	}
	now := time.Now()
	triedCount := 0
	for _, cand := range cands {
		if ctx.Err() != nil || triedCount >= maxFreeQuotaFallbackCandidates {
			break
		}
		uid := cand.Auth.UID
		if attempted[uid] || h.freeQuotaNeg.active(uid, model, now) {
			continue
		}
		// 权限前置校验：必须在发起带扣费副作用的 /authorize（或 /progress）前确认客户端密钥允许该账号及域的模型，
		// 避免跨域合池或分组模型规则下越权替国内版账号开通当日积分扣费。
		if !h.workbuddyAccountAllowed(ctx, uid, model) {
			continue
		}
		attempted[uid] = true
		triedCount++

		sig, hasSig := signals[uid]
		if hasSig && sig.ExplicitDenied {
			h.freeQuotaNeg.set(uid, model, freeQuotaDeniedUntil(now, cand.Until, sig.ResetAt))
			continue
		}

		// 预冷却候选的 AccessToken 可能已在冷却期内临近/超过有效期：发辅助接口前先按主路径同口径做单飞到期续期，
		// 避免拿过期令牌撞 401 误入负缓存；刷新成功同步落盘防止一次性 RT 丢失。
		if cand.Auth.NeedsRefresh(h.cfg.RefreshSkew) {
			didRefresh, err := h.cfg.Upstream.RefreshTokenIfNeeded(cand.Auth, h.cfg.RefreshSkew)
			if err != nil {
				h.noteFreeQuotaAuxSessionDead(cand.Auth, err)
				h.freeQuotaNeg.set(uid, model, time.Now().Add(freeQuotaErrNegTTL))
				log.Printf("WARN: [server] free_quota_fallback refresh acct=%s model=%s failed: %v",
					logfmt.Label(cand.Auth.UID, cand.Auth.Nickname), model, err)
				continue
			}
			if didRefresh {
				h.cfg.Pool.ClearSessionDead(uid)
				if !h.cfg.Upstream.HasSavedRefresh(cand.Auth) {
					if err := cand.Auth.SaveAtomic(); err != nil {
						log.Printf("ERR: [server] free_quota_fallback refresh acct=%s: save auth failed: %v",
							logfmt.Label(cand.Auth.UID, cand.Auth.Nickname), err)
					}
				}
			}
		}

		needAuthorize := hasSig && sig.CanAuthorize
		if !needAuthorize {
			snaps, err := h.cfg.Upstream.FreeQuotaProgress(ctx, cand.Auth, []string{model})
			if err != nil {
				h.noteFreeQuotaAuxSessionDead(cand.Auth, err)
				h.freeQuotaNeg.set(uid, model, time.Now().Add(freeQuotaErrNegTTL))
				log.Printf("WARN: [server] free_quota_progress acct=%s model=%s failed: %v",
					logfmt.Label(cand.Auth.UID, cand.Auth.Nickname), model, err)
				continue
			}
			var matched *upstream.FreeQuotaSnapshot
			for i := range snaps {
				if snaps[i].Model == model {
					matched = &snaps[i]
					break
				}
			}
			if matched == nil || matched.Status == upstream.FreeQuotaStatusExhausted {
				var resetAt time.Time
				if matched != nil {
					resetAt = matched.ResetAt
				}
				h.freeQuotaNeg.set(uid, model, freeQuotaDeniedUntil(now, cand.Until, resetAt))
				continue
			}
			if matched.Status == upstream.FreeQuotaStatusNormal && hasSig {
				// 该账号在本请求刚刚于对话接口触发限额，而 /progress 仍回 normal（服务端状态滞后或非限免原因）：
				// 不清冷却立即重打，记短期负缓存跳过，防止同请求空转。
				h.freeQuotaNeg.set(uid, model, time.Now().Add(freeQuotaErrNegTTL))
				continue
			}
			if matched.Granted() {
				h.cfg.Pool.ClearModelRateCooldown(uid, model)
				if matched.Status == upstream.FreeQuotaStatusAuthorized {
					authUntil := matched.ResetAt
					if authUntil.IsZero() {
						authUntil = cand.Until
					}
					h.cfg.Pool.MarkModelFreeQuotaAuthorized(uid, model, authUntil)
				}
				log.Printf("INFO: [server] free_quota_credit_fallback acct=%s model=%s status=%s (already granted on upstream)",
					logfmt.Label(cand.Auth.UID, cand.Auth.Nickname), model, matched.Status)
				return cand.Auth
			}
			if matched.Status != upstream.FreeQuotaStatusPendingAuth {
				h.freeQuotaNeg.set(uid, model, time.Now().Add(freeQuotaErrNegTTL))
				continue
			}
		}

		snap, err := h.cfg.Upstream.AuthorizeFreeQuotaCredit(ctx, cand.Auth, model)
		if err != nil {
			h.noteFreeQuotaAuxSessionDead(cand.Auth, err)
			h.freeQuotaNeg.set(uid, model, time.Now().Add(freeQuotaAuthFailNegTTL))
			log.Printf("WARN: [server] free_quota_authorize acct=%s model=%s failed: %v",
				logfmt.Label(cand.Auth.UID, cand.Auth.Nickname), model, err)
			continue
		}
		if !snap.Granted() {
			h.freeQuotaNeg.set(uid, model, freeQuotaDeniedUntil(now, cand.Until, snap.ResetAt))
			continue
		}
		h.cfg.Pool.ClearModelRateCooldown(uid, model)
		if snap.Status == upstream.FreeQuotaStatusAuthorized {
			authUntil := snap.ResetAt
			if authUntil.IsZero() {
				authUntil = cand.Until
			}
			h.cfg.Pool.MarkModelFreeQuotaAuthorized(uid, model, authUntil)
		}
		resetText := "-"
		if !snap.ResetAt.IsZero() {
			resetText = snap.ResetAt.Format("2006-01-02 15:04:05")
		}
		log.Printf("INFO: [server] free_quota_credit_fallback acct=%s model=%s status=%s reset_at=%s",
			logfmt.Label(cand.Auth.UID, cand.Auth.Nickname), model, snap.Status, resetText)
		return cand.Auth
	}
	return nil
}
