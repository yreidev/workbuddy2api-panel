// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// Package livecfg 运行期可变配置的并发安全持有者。
//
// 背景：进程启动时读入的配置是普通字段（读多写零），但管理面板允许在线改配置，
// 于是少量"可热生效"的字段需要有并发安全的读写点。此处用不可变快照 + atomic 指针：
// 读方 Load 拿到一致视图，写方 Store 整体替换，无锁无数据竞争。
//
// 只承载**读路径深、热改需求强**的少数字段；池参数/排程参数等各有既有 setter
// （pool.SetBreaker、scheduler.Reconfigure 等），不重复收编到这里。
package livecfg

import (
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/glob"
	"github.com/yreidev/workbuddy2api-panel/internal/targets"
)

// Snapshot 一次读取的不可变配置视图。
type Snapshot struct {
	APIKey               string        // 网关/面板共同鉴权密钥；空 = 不鉴权
	SoftCooldown         time.Duration // 429 软冷却基数（<=0 时调用方回退内置默认）
	SanitizeFingerprints bool          // 出站请求体指纹脱敏
	RecordClientInfo     bool          // 请求日志是否记录调用来源（客户端 IP / UA）
	CrossRealm           string        // 跨域负载均衡（pool.cross_realm）：CrossRealmMerge、CrossRealmCNFirst，空或 CrossRealmOff 为关
	// FreeQuotaCreditFallback 国内版限免模型全池触发 6004 / 6023 限额后，是否对满足积分保底的健康国内版账号
	// 调用官方 POST /v2/chat/rate-limit/authorize 授权消耗积分续用（pool.free_quota_credit_fallback，默认 false，热生效）。
	FreeQuotaCreditFallback bool
	UpdateCheck             bool         // 面板定时检查新版本（读 GitHub 上的更新日志）
	UpdateChannel           string       // 更新通道（panel.update_channel）：UpdateChannelPrerelease 含预发布，空或 UpdateChannelStable 仅正式版
	Announcements           bool         // 面板定时拉取官方公告（主源 GitHub Raw，备用 jsDelivr）
	CheckinOnAdd            bool         // 添加 / 导入账号后立即尝试签到（schedule.checkin_on_add，默认 false 交由定时签到错峰）
	ModelRoutes             []ModelRoute // 模型路由规则：按顺序匹配，支持单目标与多目标有序候选池（override_catalog 可覆盖目录已有同名模型）
	// HiddenModels 不对外的模型，键是带域前缀的全名（cn:x / global:x），见 NormalizeHiddenModels；
	// nil = 不隐藏。只读共享，不得修改。
	HiddenModels map[string]struct{}
	// ChannelBlocked 渠道级禁用的模型模式表（target -> 原生模型通配模式列表，如 "workbuddy:global" -> ["gpt-*"]），
	// 见 NormalizeChannelBlocked；nil = 无渠道级屏蔽。只读共享，不得修改。
	ChannelBlocked map[string][]string
	// VisibleMode 控制 GET /v1/models 的全局可见模式：ModelsVisibleWhitelist 仅展示命中 VisibleModels
	// 的条目，空或 ModelsVisibleAll 全量展示。只控制列表展示，不拦截实际对话调用。
	VisibleMode string
	// VisibleModels 白名单模式下允许在 GET /v1/models 中对外展示的模型/通配模式列表（支持 * 通配，
	// 不区分大小写，匹配最终对外 id）。只读共享，不得修改。
	VisibleModels []string
}

// models.visible_mode 的两档（Snapshot.VisibleMode）：控制 /v1/models 列表对外展示范围。
const (
	ModelsVisibleAll       = "all"       // 默认：全量展示
	ModelsVisibleWhitelist = "whitelist" // 白名单模式：仅展示命中 VisibleModels 的条目
)

// pool.cross_realm 的三档（Snapshot.CrossRealm）：不带前缀的模型名怎么在两个域之间分。
const (
	CrossRealmOff     = "off"      // 只走国内版
	CrossRealmMerge   = "merge"    // 两个域都有这个模型时合池选号
	CrossRealmCNFirst = "cn_first" // 国内版优先：国内版此刻没有能接的号才用国际版
)

// panel.update_channel 的两档（Snapshot.UpdateChannel）：更新检查与一键更新追踪哪些版本。
const (
	UpdateChannelStable     = "stable"     // 仅正式版（默认）
	UpdateChannelPrerelease = "prerelease" // 正式版 + 预发布版（alpha / beta / rc）
)

// NormalizeHiddenModels 把 models.hidden 的条目归一成带域前缀的全名集合：带 cn: / global:
// 前缀的只藏那个域，裸名两个域都藏。精确匹配、区分大小写（前缀规则同 server.resolveModel：
// 第一个冒号前恰好是 cn 或 global 才算前缀）。没有有效条目时返回 nil。
func NormalizeHiddenModels(hidden []string) map[string]struct{} {
	out := make(map[string]struct{}, len(hidden)*2)
	for _, m := range hidden {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if target, native, explicit := targets.Parse(m); explicit {
			out[targets.Public(target, native)] = struct{}{}
			continue
		}
		if prefix, bare, ok := strings.Cut(m, ":"); ok && (prefix == "cn" || prefix == "global") {
			out[prefix+":"+bare] = struct{}{}
		} else {
			out["cn:"+m] = struct{}{}
			out["global:"+m] = struct{}{}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// NormalizeChannelBlocked 把 models.blocked 的条目按已注册渠道归组为 target -> 原生模型通配列表。
// 只认显式带渠道前缀的条目（如 global:gpt-*、traework:cn:glm-5.4），同渠道内按不区分大小写去重；空表返回 nil。
func NormalizeChannelBlocked(blocked []string) map[string][]string {
	var out map[string][]string
	for _, m := range blocked {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		target, native, explicit := targets.Parse(m)
		native = strings.TrimSpace(native)
		if !explicit || native == "" {
			continue
		}
		if out == nil {
			out = make(map[string][]string)
		}
		if !slices.ContainsFunc(out[target], func(x string) bool { return strings.EqualFold(x, native) }) {
			out[target] = append(out[target], native)
		}
	}
	return out
}

// IsChannelBlocked 报告指定渠道（如 workbuddy:global、traework:cn）是否全局屏蔽了该原生模型名。
func (s Snapshot) IsChannelBlocked(target, native string) bool {
	if native == "" || len(s.ChannelBlocked) == 0 {
		return false
	}
	for _, pattern := range s.ChannelBlocked[target] {
		if glob.Match(pattern, native) {
			return true
		}
	}
	return false
}

// NormalizeVisibleMode 规整 models.visible_mode：仅认 whitelist，其余均回落 all。
func NormalizeVisibleMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), ModelsVisibleWhitelist) {
		return ModelsVisibleWhitelist
	}
	return ModelsVisibleAll
}

// NormalizeVisibleModels 规整 models.visible 列表：去空白、规整显式渠道前缀（如 workbuddy:cn:x → cn:x），
// 按不区分大小写去重；空表返回 nil。裸名和路由别名原样保留。
func NormalizeVisibleModels(visible []string) []string {
	var out []string
	for _, raw := range visible {
		m := strings.TrimSpace(raw)
		if m == "" {
			continue
		}
		if target, native, explicit := targets.ParseFold(m); explicit {
			native = strings.TrimSpace(native)
			if native == "" {
				continue
			}
			m = targets.Public(target, native)
		}
		if !slices.ContainsFunc(out, func(x string) bool { return strings.EqualFold(x, m) }) {
			out = append(out, m)
		}
	}
	return out
}

// IsModelVisible 报告对外模型 id 在当前全局展示模式下是否应列在 GET /v1/models 中。
// 非 whitelist 模式恒返回 true；whitelist 模式下空名单返回 false，其余按 * 通配不区分大小写匹配最终对外 id。
func (s Snapshot) IsModelVisible(id string) bool {
	if s.VisibleMode != ModelsVisibleWhitelist {
		return true
	}
	if id == "" || len(s.VisibleModels) == 0 {
		return false
	}
	for _, pattern := range s.VisibleModels {
		if glob.Match(pattern, id) {
			return true
		}
	}
	return false
}

// ModelRoute 一条模型路由：客户端发来的模型名匹配 Match（只认 * 通配，不区分大小写）时，
// 按顺序尝试 Target / Targets 中的候选模型。单目标写 Target，多目标写 Targets。
type ModelRoute struct {
	Match           string   `json:"match"`
	Target          string   `json:"target,omitempty"`
	Targets         []string `json:"targets,omitempty"`
	OverrideCatalog bool     `json:"override_catalog,omitempty"`
}

// EffectiveTargets 返回按配置顺序排列的非空候选目标列表。
func (r ModelRoute) EffectiveTargets() []string {
	if len(r.Targets) > 0 {
		return r.Targets
	}
	if r.Target != "" {
		return []string{r.Target}
	}
	return nil
}

// Holder 原子持有当前快照。
type Holder struct {
	p atomic.Pointer[Snapshot]
}

// New 以初始快照构建。
func New(s Snapshot) *Holder {
	h := &Holder{}
	h.Store(s)
	return h
}

// Load 返回当前快照（Holder 为 nil 或从未 Store 时返回零值快照，调用方无需判空）。
func (h *Holder) Load() Snapshot {
	if h == nil {
		return Snapshot{}
	}
	if s := h.p.Load(); s != nil {
		return *s
	}
	return Snapshot{}
}

// Store 整体替换快照。
func (h *Holder) Store(s Snapshot) { h.p.Store(&s) }
