// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"context"
	"log"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/glob"
	"github.com/yreidev/workbuddy2api-panel/internal/targets"
)

// routedKey 请求上下文标记：模型名已经在入口路由过（Claude Code / Codex 入口先路由再翻译），
// chatCompletions 不再路由第二遍——规则目标写错、不在目录里时，第二遍可能又命中别的规则。
type routedKey struct{}

// routeModel 模型路由：按规则表从上往下找第一条匹配的规则改写模型名。
//
// 默认（override_catalog=false）只改写上游目录里没有的名字：客户端发的是目录已有裸模型名就直通，
// 规则里写 * 兜底也不会动到它；当某条规则显式开启 override_catalog=true 时，即使目录已有同名裸模型
// 也按该规则改写（用于把裸模型名锁定到指定渠道）。带显式渠道前缀（cn: / global: / traework:cn: 等）
// 的名字始终视为调用方明确指定，直通不改。
func (h *Handler) routeModel(ctx context.Context, model string) (string, bool) {
	if model == "" || ctx.Value(routedKey{}) != nil {
		return model, false
	}
	if _, _, explicit := targets.Parse(model); explicit {
		return model, false
	}
	if _, bare := resolveModel(model); bare != model {
		return model, false
	}
	routes := h.loadLive().ModelRoutes
	if len(routes) == 0 {
		return model, false
	}
	fallbackChecked, skipFallback := false, false
	for _, rt := range routes {
		if !glob.Match(rt.Match, model) {
			continue
		}
		if !rt.OverrideCatalog {
			if !fallbackChecked {
				fallbackChecked = true
				skipFallback = h.skipCatalogFallbackRoute(ctx, model)
			}
			if skipFallback {
				continue
			}
		}
		log.Printf("INFO: [server] model route %s -> %s (rule %q, override=%v)", model, rt.Target, rt.Match, rt.OverrideCatalog)
		return rt.Target, true
	}
	return model, false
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
	if h.cfg.Upstream == nil {
		return true
	}
	has, known := h.catalogHas(model)
	return has || !known && (h.cfg.Pool.HasAccounts() || len(h.cfg.Providers.List()) == 0)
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
