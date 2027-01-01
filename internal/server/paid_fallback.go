// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// models.paid_on_rate_limit「限流时用积分」（issue #60）。
//
// issue #60 记录的是官方客户端在用户选择「消耗积分继续使用该模型」时显示的提示；
// 官方客户端是否把请求的模型名加上 -paid 后缀（如 cn:deepseek-v4.1-flash →
// cn:deepseek-v4.1-flash-paid）未确认，网关按此假设实现。网关开关打开时给候选链里
// 每个 WorkBuddy 候选追加同名 -paid 积分候选：原候选（含它全部账号轮换）撞到
// 模型级限流（6000–6008 / 14024）后，同一请求自动顺延到积分候选再试一次，消耗
// 积分继续。国内版与国际版同一规则（cn: / global: 前缀原样保留）。默认关闭。
package server

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/yreidev/workbuddy2api-panel/internal/livecfg"
	"github.com/yreidev/workbuddy2api-panel/internal/targets"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

// paidFallbackSuffix 是网关「限流时用积分」给候选模型名加的候选后缀（如
// cn:deepseek-v4.1-flash → cn:deepseek-v4.1-flash-paid）。官方客户端是否使用这个
// 后缀未确认（issue #60 只记录「消耗积分继续使用该模型」的提示）。
const paidFallbackSuffix = "-paid"

// paidFallbackBase 报告 cand 是否是以 -paid 结尾的积分候选，是则返回去掉后缀的
// 原候选名。是否真是网关追加的积分候选还要看候选链里有没有原候选（调用方判）。
func paidFallbackBase(cand string) (string, bool) {
	if !strings.HasSuffix(cand, paidFallbackSuffix) {
		return "", false
	}
	return strings.TrimSuffix(cand, paidFallbackSuffix), true
}

// paidFallbackCandidate 给一个 WorkBuddy 候选生成对应的 -paid 积分候选名。
// 非 WorkBuddy 候选、原生模型名已经带 -paid 后缀的候选不再追加（防二次后缀）。
func (h *Handler) paidFallbackCandidate(ctx context.Context, cand string) (string, bool) {
	_, target, native := h.targetModel(ctx, cand)
	if target != "" && !targets.WorkBuddy(target) {
		return "", false
	}
	if native == "" || strings.HasSuffix(strings.ToLower(native), paidFallbackSuffix) {
		return "", false
	}
	// 在入参候选名上直接加后缀（不换成 resolved 规范名）：调用方按「原候选在入参
	// 候选链里」识别追加的积分候选，必须与入参逐字一致（如 workbuddy:cn:xxx）。
	return cand + paidFallbackSuffix, true
}

// withPaidFallbackCandidates 在 models.paid_on_rate_limit 开启时，给候选链里的
// 每个 WorkBuddy 候选追加它的 -paid 积分候选（紧跟在原候选之后）。返回的
// paidSet 只标记这次自动追加的候选（-paid 候选名 → 原候选名），供候选分发只对
// 自动追加的候选做限流门控 / 依附过滤 / 分层继承——用户自己配置的 -paid 名不受
// 影响。默认关闭时原样返回（paidSet=nil），零改动。
func (h *Handler) withPaidFallbackCandidates(ctx context.Context, cands []string) ([]string, map[string]string) {
	if !h.loadLive().PaidOnRateLimit || len(cands) == 0 {
		return cands, nil
	}
	origSet := make(map[string]bool, len(cands))
	for _, c := range cands {
		origSet[c] = true
	}
	seen := make(map[string]bool, len(cands)*2)
	out := make([]string, 0, len(cands)*2)
	paidSet := make(map[string]string)
	for _, c := range cands {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
		paid, ok := h.paidFallbackCandidate(ctx, c)
		if !ok || origSet[paid] || seen[paid] {
			continue
		}
		seen[paid] = true
		out = append(out, paid)
		paidSet[paid] = c
	}
	return out, paidSet
}

// realmHasModelForCrossRealm 跨域分流用的目录判断：自动追加的 -paid 积分候选
// （autoPaid）在目录里查不到时按去掉后缀的原模型判（原模型在哪个域，积分候选就
// 按哪个域分）；用户显式请求的 m-paid 只查自身。
func (h *Handler) realmHasModelForCrossRealm(realm, model string, autoPaid bool) bool {
	if h.cfg.Upstream == nil {
		return false
	}
	if h.cfg.Upstream.RealmHasModel(realm, model) {
		return true
	}
	if autoPaid {
		if base, ok := paidFallbackBase(model); ok {
			return h.cfg.Upstream.RealmHasModel(realm, base)
		}
	}
	return false
}

// paidHiddenOrBlocked 同 isWorkBuddyHiddenOrBlocked，但自动追加的 -paid 积分候选
// （autoPaid）也继承原模型的隐藏/渠道禁用：隐藏了原模型，积分候选不能绕过；
// 用户显式请求的 m-paid 只查自身。
func paidHiddenOrBlocked(live livecfg.Snapshot, realm, bare string, autoPaid bool) bool {
	if isWorkBuddyHiddenOrBlocked(live, realm, bare) {
		return true
	}
	if autoPaid {
		if base, ok := paidFallbackBase(bare); ok {
			return isWorkBuddyHiddenOrBlocked(live, realm, base)
		}
	}
	return false
}

// isModelRateLimitFailure 报告 candidateWriter 暂存的失败响应是不是模型级限流
// （6000–6008 / 14024）——「到达限流 → 用积分继续」的唯一触发条件。
//
// 有上游原文时 error.message 就是上游 body（upstream.IsModelRateLimit 判业务码）；
// 号都已在模型级冷却里（没真发上游）时 message 是网关文案，原因在 gateway_hint
// 的 "upstream: ..." 里（如 "6004 model rate limit"）。
func isModelRateLimitFailure(buf []byte) bool {
	var env struct {
		Error struct {
			Message     string `json:"message"`
			GatewayHint string `json:"gateway_hint"`
		} `json:"error"`
	}
	if json.Unmarshal(buf, &env) != nil {
		return false
	}
	if upstream.IsModelRateLimit(env.Error.Message) {
		return true
	}
	hint := env.Error.GatewayHint
	return strings.Contains(hint, "model rate limit") || strings.Contains(hint, "model pool limit")
}
