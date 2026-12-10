// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/glob"
	"github.com/yreidev/workbuddy2api-panel/internal/targets"
)

// routedKey 请求上下文标记：模型名已经在入口路由过（Claude Code / Codex 入口先路由再翻译），
// chatCompletions 不再路由第二遍——规则目标写错、不在目录里时，第二遍可能又命中别的规则。
type routedKey struct{}

// routeModel 模型路由（单目标兼容封装）：返回命中的第一个候选模型名。
func (h *Handler) routeModel(ctx context.Context, model string) (string, bool) {
	cands, ok := h.routeModels(ctx, model)
	if !ok || len(cands) == 0 {
		return model, false
	}
	return cands[0], true
}

// routeModels 模型路由：按规则表从上往下找第一条匹配的规则，展开单 * 通配后返回有序候选模型列表并记录日志。
func (h *Handler) routeModels(ctx context.Context, model string) ([]string, bool) {
	return h.matchRouteModels(ctx, model, true)
}

// matchRouteModels 模型路由核心实现；logHit 控制命中时是否打印 INFO 日志（/v1/models 目录合成传 false 避免刷屏）。
//
// 默认（override_catalog=false）只改写上游目录里没有的名字：客户端发的是目录已有模型名就直通，
// 规则里写 * 兜底也不会动到它；当某条规则显式开启 override_catalog=true 时，即使目录已有同名模型
// 也按该规则改写或纳入有序候选池。
//
// 显式已注册渠道前缀（cn: / global: / traework:cn: 等，不区分前缀大小写）的请求仅在规则自身的 match
// 也显式带已注册前缀时才参与匹配；普通裸规则不会劫持显式前缀请求。面板单号与定时测活请求始终跳过路由。
func (h *Handler) matchRouteModels(ctx context.Context, model string, logHit bool) ([]string, bool) {
	if model == "" || ctx.Value(routedKey{}) != nil || livenessFrom(ctx) != "" {
		return nil, false
	}
	routes := h.loadLive().ModelRoutes
	if len(routes) == 0 {
		return nil, false
	}
	inTarget, inNative, inExplicit := targets.ParseFold(model)
	fallbackChecked, skipFallback := false, false
	explicitChecked, skipExplicit := false, false
	for _, rt := range routes {
		_, _, ruleExplicit := targets.ParseFold(rt.Match)
		if inExplicit && !ruleExplicit {
			continue
		}
		captured, hasCap, ok := glob.MatchCapture(rt.Match, model)
		if !ok {
			continue
		}
		if !rt.OverrideCatalog {
			if !inExplicit {
				if !fallbackChecked {
					fallbackChecked = true
					skipFallback = h.skipCatalogFallbackRoute(ctx, model)
				}
				if skipFallback {
					continue
				}
			} else {
				if !explicitChecked {
					explicitChecked = true
					skipExplicit = h.skipExplicitCatalogFallbackRoute(inTarget, inNative)
				}
				if skipExplicit {
					continue
				}
			}
		}
		eff := rt.EffectiveTargets()
		out := make([]string, 0, len(eff))
		for _, tmpl := range eff {
			cand := strings.TrimSpace(glob.ExpandStar(tmpl, captured, hasCap))
			if cand == "" {
				continue
			}
			if pt, native, exp := targets.ParseFold(cand); exp {
				if strings.TrimSpace(native) == "" {
					continue
				}
				cand = targets.Public(pt, native)
			}
			if !slices.Contains(out, cand) {
				out = append(out, cand)
			}
		}
		if len(out) == 0 {
			continue
		}
		if logHit {
			log.Printf("INFO: [server] model route %s -> %s (rule %q, override=%v)",
				model, strings.Join(out, " -> "), rt.Match, rt.OverrideCatalog)
		}
		return out, true
	}
	return nil, false
}

// skipExplicitCatalogFallbackRoute 判定显式渠道前缀请求在 override_catalog=false 时是否因渠道已知目录已有该模型而跳过。
func (h *Handler) skipExplicitCatalogFallbackRoute(target, native string) bool {
	if native == "" {
		return false
	}
	switch target {
	case "workbuddy:cn":
		if h.cfg.Upstream == nil {
			return true
		}
		if h.cfg.Upstream.RealmHasModel("cn", native) {
			return true
		}
		if len(h.fetchDynamicModels()) == 0 {
			return h.cfg.Pool != nil && h.cfg.Pool.HasAccounts()
		}
		return h.cfg.Upstream.RealmHasModel("cn", native)
	case "workbuddy:global":
		if h.cfg.Upstream == nil || !h.cfg.GlobalEnabled {
			return false
		}
		if h.cfg.Upstream.RealmHasModel("global", native) {
			return true
		}
		ids, _ := h.fetchGlobalModels()
		if len(ids) == 0 {
			return false
		}
		return h.cfg.Upstream.RealmHasModel("global", native)
	default:
		if h.cfg.Providers == nil {
			return false
		}
		has, _ := h.cfg.Providers.CatalogHasKnownModel(target, native)
		return has
	}
}

// skipCatalogFallbackRoute 判定默认路由规则（override_catalog=false）是否应跳过改写：
// 密钥设了非 WorkBuddy 默认上游、未装配 WorkBuddy 上游、或 WorkBuddy 目录中已有该模型（及未知时的主池兜底）均跳过。
func (h *Handler) skipCatalogFallbackRoute(ctx context.Context, model string) bool {
	if p := principalFrom(ctx); p.key != nil {
		defaultTarget := p.key.DefaultTarget
		if h.cfg.Keys != nil {
			if current, ok := h.cfg.Keys.Get(p.key.ID, time.Now()); ok {
				defaultTarget = current.DefaultTarget
			}
		}
		if defaultTarget != "" && !targets.WorkBuddy(defaultTarget) {
			return true
		}
	}
	hasProviders := h.cfg.Providers != nil && len(h.cfg.Providers.List()) > 0
	if h.cfg.Upstream == nil {
		return !hasProviders
	}
	has, known := h.catalogHas(model)
	hasPool := h.cfg.Pool != nil && h.cfg.Pool.HasAccounts()
	return has || !known && (hasPool || !hasProviders)
}

// catalogHas 模型目录里有没有这个名字：国内版域目录与企业号目录，开了国际版再加国际版目录。
// known=false 表示国内版目录拉不到，判断不了。目录按需拉取，各自有缓存与失败冷却。
func (h *Handler) catalogHas(model string) (has, known bool) {
	if len(h.fetchDynamicModels()) == 0 {
		return false, false
	}
	if h.cfg.Upstream.RealmHasModel("cn", model) {
		return true, true
	}
	if h.cfg.GlobalEnabled {
		h.fetchGlobalModels()
		return h.cfg.Upstream.RealmHasModel("global", model), true
	}
	return false, true
}
