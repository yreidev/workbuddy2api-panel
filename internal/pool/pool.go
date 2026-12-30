// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// Pool 账号池核心：结构定义、构造（New/Set* 注入）、在途租约（Acquire/Release）
// 与账号增删（Add/SyncToDir/upsertLocked）。选号/冷却/状态/持久化见同包其他文件。
package pool

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

type Pool struct {
	mu    sync.RWMutex
	byUID map[string]*entry
	// groups 账号分组（见 groups.go），随状态文件持久化。
	groups  []Group
	stateFp string
	dirty   atomic.Bool // 内存有变更待落盘
	// store 池状态快照镜像（redisstore.Store）；nil = 无需镜像（未配置 Redis / Noop 之外也可能 nil）。
	// SaveState/LoadState 经它接线，与本地 state.json 并存作启动恢复备份。
	store StoreSnapshotter
	// 熔断器调优（SetBreaker 注入；默认值见 defaultBreaker*）。
	breakerThreshold   int
	breakerCooldown    time.Duration
	breakerCooldownMax time.Duration
	// softRateMax 软冷却指数退避的封顶（SetSoftRateMax 注入；默认 defaultSoftRateMax）。
	softRateMax time.Duration
	// costExploreInterval costTier 条件探索窗口（issue #136 方案 a′，SetCostExploreInterval
	// 注入；默认 defaultCostExploreInterval 30m）。tier 0 垄断 + tier 1 存在且距上次
	// 探索 ≥ 窗口时，本次 pick 生效层切 tier 1-only（探索=搭车改道，零新增上游请求）。
	// 0 = 关停（完全回到现状行为）。
	costExploreInterval time.Duration
	// exploreLast 各 (realm, 模型) 的上次探索时刻，键 = realm + "\x1f" + model。
	// 运行态（不持久化，同 lastUsed/usedSeq 口径）：重启归零 → 每个仍冻结的
	// (域, 模型) 多至 1 次即时重探；已毕业号经 ModelCosts 恢复 tier，学费不重付。
	// 只在探索事件时写入（tier 1 枯竭期间停走，陈旧无害）；不做对称清理。
	exploreLast map[string]time.Time
	// costExploreEvents 累计探索事件数（/status 透出；pick 写锁内 ++，无需 atomic）。
	costExploreEvents int64
	// degradeThreshold / degradeCooldown / degradeCooldownMax 连败降权参数
	// （SetDegrade 注入；默认值见 defaultDegrade*，issue #114）。
	degradeThreshold   int
	degradeCooldown    time.Duration
	degradeCooldownMax time.Duration
	// creditFloor 积分保底（SetCreditFloor 注入；0 = 关闭，缺省即现状）。
	// 账号 credits < floor 时不再参与选号——防止收费请求把余额打穿、连免费模型都
	// 402 冷却到次日签到。签到回血（SetCreditsDetailed）越过 floor 即自动恢复。
	// 全池触底且无免费模型可接时选号返回 nil（硬语义：宁 503 不打穿）。
	// 收费与否的判据见 floorBlockedForRealmModel：本地实测台账优先，缺失时用上游目录
	// 倍率（modelRateOf 注入）兜底，避免「无观测的高价新模型」绕过保底。
	creditFloor int64
	// creditLowHook 本地估算跌破积分保底时的回调（SetCreditLowHook 注入；main 用
	// scheduler.RefreshBalanceAsync 装配，向云端查真实余额）。p.mu 解锁后才调用。
	creditLowHook func(uid string)
	// stickyLimitOverrides 当前配置了单账号粘性会话上限覆盖（maxStickySessions != nil）的账号数；
	// 供 session.Router 快路径 O(1) 判断是否存在单号覆盖，避免全池未配置上限时每请求拿锁。
	stickyLimitOverrides atomic.Int32
	// modelRateOf 按 (realm, 模型) 查上游目录积分倍率（"0.79" / "" = 未知）。
	// 由 main 用 upstream.Client.ModelRate 注入——pool 不依赖 upstream 包（避免
	// 循环依赖与分层破坏），nil 时倍率兜底不生效（退化为仅本地台账判定）。
	// 仅在持 p.mu 时由 floorBlockedForRealmModel 调用；回调不得反向调用 Pool 方法。
	modelRateOf func(realm, model string) string
	// modelServes 按模型目录判断某个号能不能接某个模型（企业号各有自己的目录，企业专属
	// 模型不派给个人号）。由 main 用 upstream.Client.ServesModel 注入；nil = 不按目录过滤。
	// 仅在持 p.mu 时调用；回调不得反向调用 Pool 方法。
	modelServes func(uid, realm string, enterprise bool, model string) bool
	// channelBlocked 按渠道判断某个原生模型是否被全局屏蔽（models.blocked，经 livecfg 无锁读取）。
	// 仅在持 p.mu 时调用；回调不得反向调用 Pool 方法。
	channelBlocked func(target, model string) bool
	// 加权路由的闲置补偿调优（SetWeights 注入；默认值见 defaultIdle*）。
	idleWeightPerHour float64
	idleWeightMax     float64
	// preferExpiring 最早到期优先路由开关（默认 true）。开启且快过期窗口内存在有效
	// 批次时，选号在成本层内先按最早到期排序；关闭后只使用普通加权路由。
	preferExpiring bool
	// maxInFlight 单账号最大在途请求数；0 = 不限（租约关闭）。
	maxInFlight int
	// maxInFlightGlobal global 域单账号在途上限分档（WAF 403 修复 P1-1：global 域
	// WAF 风控更紧，压低并发）；0 = 未设置，回落 maxInFlight（不分档，零回归）。
	maxInFlightGlobal int
	// maxRPM / maxRPMGlobal 国内版、国际版单号每分钟请求数上限；0 = 不限（见 rpm.go）。
	maxRPM       int
	maxRPMGlobal int
	// maxTPM / maxTPMGlobal 国内版、国际版单号每分钟 Token 数上限；0 = 不限（见 tpm.go）。
	maxTPM       int64
	maxTPMGlobal int64
	// inFlightWait 能接请求的号在途都满时，请求最多等多久空位（SetInFlightWait 注入；默认
	// defaultInFlightWait 30s，0 = 不等）。见 slotwait.go。
	inFlightWait time.Duration
	// slotMu / slotFreed 放出在途名额的通知（见 SlotFreed）；slotFreed 为 nil = 没人在等。
	slotMu    sync.Mutex
	slotFreed chan struct{}
	// waveThreshold / waveWindow / wavePause 风控波熔断参数（SetRestrictionWave 注入；
	// 默认值见 defaultRestrictionWave*，threshold 0 = 关闭）。waveHits 是各域窗口内
	// 被 11140 限制的记录，运行态，不持久化（重启后从零记起）。
	waveThreshold int
	waveWindow    time.Duration
	wavePause     time.Duration
	waveHits      map[string][]restrictionHit
	// exitKey 号的出口（SetExitKey，代理池装上）：风控波按出口分两层；nil 照旧整域暂停。调用时持着
	// p.mu，它只取代理池自己的锁，不回调号池。
	exitKey func(uid string) (key, label string)
	// randInt64N 仅供测试注入确定性随机源；nil 时用 math/rand/v2 全局源。
	// 生产代码不应设置此字段。
	randInt64N func(n int64) int64
	// persistFails 本地 state.json 连续落盘失败计数（仅 saveLocked 在持锁下读写，无需 atomic）。
	// 用于落盘失败的日志节流：首败/每 N 次提醒/恢复各打一条，避免磁盘满时刷屏。
	persistFails int
	// pickSeq 单调递增的选号序号：每次 pick 选中账号时自增并记到 entry.usedSeq，
	// 为 LRU 兜底/防惊群提供与 time.Now() 精度无关的严格全序（Windows ~0.5ms 精度下
	// lastUsed 墙钟会全等）。仅 pick 写锁路径读写，无需 atomic。
	pickSeq uint64
	// stopCh 关闭信号：Close 关闭它使 startFlusher 的后台 goroutine 退出。
	// nil = 未启动 flusher（stateFp 为空时 New 不起 flusher）。
	stopCh chan struct{}
	// closeOnce 保证 Close 幂等（多次调用不重复 close channel）。
	closeOnce sync.Once
}

// defaultBreaker* 熔断器默认参数（FreeBuff2API 参考口径）。
func New(stateFp string) *Pool {
	p := &Pool{
		byUID:              map[string]*entry{},
		stateFp:            stateFp,
		breakerThreshold:   defaultBreakerThreshold,
		breakerCooldown:    defaultBreakerCooldown,
		breakerCooldownMax: defaultBreakerCooldownMax,
		idleWeightPerHour:  defaultIdleWeightPerHour,
		idleWeightMax:      defaultIdleWeightMax,
		preferExpiring:     true,
		degradeThreshold:   defaultDegradeThreshold,
		degradeCooldown:    defaultDegradeCooldown,
		degradeCooldownMax: defaultDegradeCooldownMax,
		// 探索缺省 30m：tier 0 垄断下的 tier 1 探索窗口（issue #136）。用户经
		// config 显式 "0" 关停（SetCostExploreInterval(0)）。
		costExploreInterval: defaultCostExploreInterval,
		exploreLast:         map[string]time.Time{},
		inFlightWait:        defaultInFlightWait,
		waveThreshold:       defaultRestrictionWaveThreshold,
		waveWindow:          defaultRestrictionWaveWindow,
		wavePause:           defaultRestrictionWavePause,
	}
	if stateFp != "" {
		p.load()
		p.startFlusher()
	}
	return p
}

// Close 停止后台落盘 goroutine 并做最后一次落盘（幂等）。
// 进程退出前调用，消除 startFlusher 的 goroutine 泄漏；不调用也不影响正确性
// （进程退出即回收），仅是生命周期卫生。
func (p *Pool) Close() {
	if p.stopCh == nil {
		return
	}
	p.closeOnce.Do(func() {
		close(p.stopCh)
	})
	p.Flush()
}

// SetBreaker 注入熔断器参数（main 从 config 解析后调用）。非正值保留原值（用默认）。
func (p *Pool) SetBreaker(threshold int, cooldown, cooldownMax time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if threshold > 0 {
		p.breakerThreshold = threshold
	}
	if cooldown > 0 {
		p.breakerCooldown = cooldown
	}
	if cooldownMax > 0 {
		p.breakerCooldownMax = cooldownMax
	}
}

// SetSoftRateMax 注入软冷却指数退避的封顶时长（main 从 config 解析后调用）。
// 非正值保留原值（用默认 2h），风格同 SetBreaker。
func (p *Pool) SetSoftRateMax(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d > 0 {
		p.softRateMax = d
	}
}

// SetCostExploreInterval 注入 costTier 条件探索窗口（main 从 config 解析后调用，
// issue #136）。0 = 关停（完全回到现状行为）；正值覆盖默认 30m。
// 注意：与 SetSoftRateMax「非正值保留默认」不同，0 在这里是**合法值**（关停开关，
// 与 config 的 "0" 关停语义对齐）——不设 0 语义就无法关停探索。
func (p *Pool) SetCostExploreInterval(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d < 0 {
		return // 负值非法，保留现值
	}
	p.costExploreInterval = d
}

// CostExploreStatus 透出探索台账（/status 用）：累计探索事件数 + 各 (域, 模型)
// 的最近探索时刻（键内 \x1f 分隔符输出为 "|"，与 model_costs 行对照即可读出
// 「探索→毕业」全链路）。RLock 只读遍历；map 大小受「服务过的 (域, 模型)」集合
// 约束（与 modelCost 同界，天然有界）。
func (p *Pool) CostExploreStatus() (events int64, last map[string]time.Time) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	last = make(map[string]time.Time, len(p.exploreLast))
	for k, ts := range p.exploreLast {
		// 键 realm+"\x1f"+model → 输出 "|"（JSON 安全可读；\x1f 不可打印）。
		last[strings.ReplaceAll(k, "\x1f", "|")] = ts
	}
	return p.costExploreEvents, last
}

// SetWeights 注入加权路由的闲置补偿参数。非正值保留原值（用默认）。
func (p *Pool) SetWeights(idlePerHour, idleMax float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if idlePerHour > 0 {
		p.idleWeightPerHour = idlePerHour
	}
	if idleMax > 0 {
		p.idleWeightMax = idleMax
	}
}

// SetPreferExpiring 注入最早到期优先路由开关（main 从 config 解析后调用）。
func (p *Pool) SetPreferExpiring(enabled bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.preferExpiring = enabled
}

// SetDegrade 注入连败降权参数（main 从 config 解析后调用，issue #114）。
// 非正值保留原值（用默认，见 defaultDegrade*），风格同 SetBreaker/SetSoftRateMax。
func (p *Pool) SetDegrade(threshold int, cooldown, cooldownMax time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if threshold > 0 {
		p.degradeThreshold = threshold
	}
	if cooldown > 0 {
		p.degradeCooldown = cooldown
	}
	if cooldownMax > 0 {
		p.degradeCooldownMax = cooldownMax
	}
}

// CreditFloor 透出生效的积分保底值（/status 用）。0 = 关闭。
func (p *Pool) CreditFloor() int64 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.creditFloor
}

// SetCreditLowHook 注入「本地积分估算跌破积分保底」的回调（main 用 scheduler.RefreshBalanceAsync 装配）。
// 回调在 p.mu 解锁后调用，不得阻塞（可自行起 goroutine）；nil = 关闭。
func (p *Pool) SetCreditLowHook(fn func(uid string)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.creditLowHook = fn
}

// SetCreditFloor 注入积分保底线（main 从 config 解析后调用）。
// 0 = 关闭（缺省即现状，零回归）；负值非法保留原值（0）。
// 语义见 Pool.creditFloor 字段注释。
func (p *Pool) SetCreditFloor(n int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n >= 0 {
		p.creditFloor = n
	}
}

// effectiveCreditFloorLocked 返回账号当前生效的积分保底值：单号覆盖优先（0 = 显式关闭，>0 = 独立保底），
// 未覆盖（nil）时回落全局 pool.credit_floor。调用方须已持有 p.mu。
func (p *Pool) effectiveCreditFloorLocked(e *entry) int64 {
	if e != nil && e.creditFloor != nil {
		if *e.creditFloor <= 0 {
			return 0
		}
		return *e.creditFloor
	}
	return p.creditFloor
}

// SetAccountCreditFloor 设置单账号积分保底覆盖：nil = 清除覆盖（跟随全局），0 = 显式关闭本号保底，
// >0 = 本号独立保底（负值钳为 0）。账号不存在返回 false。
func (p *Pool) SetAccountCreditFloor(uid string, floor *int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.byUID[uid]
	if !ok {
		return false
	}
	var next *int64
	if floor != nil {
		v := max(*floor, int64(0))
		next = &v
	}
	if !equalInt64Ptr(e.creditFloor, next) {
		e.creditFloor = next
		p.dirty.Store(true)
	}
	return true
}

// SetAccountMaxStickySessions 设置单账号活跃粘性会话数上限覆盖：nil = 清除覆盖（跟随全局），
// 0 = 显式不限制，>0 = 本号最多同时绑定的未过期粘性会话数（负值钳为 0）。账号不存在返回 false。
func (p *Pool) SetAccountMaxStickySessions(uid string, limit *int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.byUID[uid]
	if !ok {
		return false
	}
	var next *int
	if limit != nil {
		v := max(*limit, 0)
		next = &v
	}
	if !equalIntPtr(e.maxStickySessions, next) {
		e.maxStickySessions = next
		p.recountStickyLimitOverridesLocked()
		p.dirty.Store(true)
	}
	return true
}

// AccountStickyLimit 查询单账号的活跃粘性会话数上限覆盖：ok=true 表示存在显式单号覆盖（0=显式不限），
// ok=false 表示跟随全局 session_sticky.max_per_account。
func (p *Pool) AccountStickyLimit(uid string) (int, bool) {
	if !p.HasStickyLimitOverrides() {
		return 0, false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	e, ok := p.byUID[uid]
	if !ok || e.maxStickySessions == nil {
		return 0, false
	}
	return max(*e.maxStickySessions, 0), true
}

// HasStickyLimitOverrides 报告池内是否存在任一配置了单号粘性会话上限覆盖的账号（无锁快路径）。
func (p *Pool) HasStickyLimitOverrides() bool {
	return p.stickyLimitOverrides.Load() > 0
}

// recountStickyLimitOverridesLocked 重算单号粘性会话上限覆盖计数。调用方须持有 p.mu 写锁。
func (p *Pool) recountStickyLimitOverridesLocked() {
	var n int32
	for _, e := range p.byUID {
		if e.maxStickySessions != nil {
			n++
		}
	}
	p.stickyLimitOverrides.Store(n)
}

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func equalInt64Ptr(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func equalIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// SetModelRateOf 注入上游目录积分倍率查表（main 用 upstream.Client.ModelRate 装配）。
// 供积分保底兜底判定「未实测过的模型是否收费」——本地台账无观测时，不能因为
// 「没学过」就放行，否则高价新模型会把触底号一次性打穿（kimi-k3-1 实案：
// 全池无观测 → 保底全部放行 → 两笔扣 111 分打穿到 0 并硬冷却到次日 04:00）。
// fn 可为 nil（清注入）；回调只在持 p.mu 时被调用，不得反向调用 Pool 方法。
func (p *Pool) SetModelRateOf(fn func(realm, model string) string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.modelRateOf = fn
}

// SetModelServes 注入按模型目录的选号过滤（main 用 upstream.Client.ServesModel 装配）。
// fn 可为 nil（清注入）；回调只在持 p.mu 时被调用，不得反向调用 Pool 方法。
func (p *Pool) SetModelServes(fn func(uid, realm string, enterprise bool, model string) bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.modelServes = fn
}

// SetChannelBlocked 注入渠道级模型屏蔽回调（main 用 livecfg.Snapshot.IsChannelBlocked 装配）。
// 回调在持 p.mu 时被调用，不得反向调用 Pool 方法。
func (p *Pool) SetChannelBlocked(fn func(target, model string) bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.channelBlocked = fn
}

// servableFor 账号对该模型可选：healthyForModel（禁用/暂停/冷却）、未被单号/分组/渠道屏蔽、且按目录能接这个模型。
// 调用方必须已持有 p.mu（读锁或写锁）。
func (p *Pool) servableFor(e *entry, now time.Time, model string) bool {
	if !e.healthyForModel(now, model) {
		return false
	}
	if p.refusedModelLocked(e, model) != nil {
		return false
	}
	return p.servesModel(e, model)
}

// HasRoutableAccountForModel 报告指定 realm 在调用方可见分组范围内是否存在参与选号的账号，
// 以及其中是否有至少一个账号对该模型不处于确定性拒接（单号/分组/渠道屏蔽、企业目录不含、未过期 11102）。
// 临时限流（6004）、账号级冷却与在途繁忙仍视为可服务，避免 /v1/models 因瞬时限流抖动。
func (p *Pool) HasRoutableAccountForModel(realm, model string, keyGroups []string) (hasAccounts, canServe bool) {
	if p == nil || model == "" {
		return false, false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := time.Now()
	for _, e := range p.byUID {
		if realm != "" && e.a.Realm() != realm {
			continue
		}
		if e.excluded() {
			continue
		}
		if len(keyGroups) > 0 && !slices.ContainsFunc(e.groups, func(g string) bool { return slices.Contains(keyGroups, g) }) {
			continue
		}
		hasAccounts = true
		if !p.servesModel(e, model) || p.refusedModelLocked(e, model) != nil {
			continue
		}
		if mc, ok := e.modelCooldowns[model]; ok && modelDenied(mc.Reason) && now.Before(mc.Until) {
			continue
		}
		return true, true
	}
	return hasAccounts, false
}

// servesModel 按目录判断账号能不能接这个模型；未注入或模型为空时放行。调用方必须已持有 p.mu。
func (p *Pool) servesModel(e *entry, model string) bool {
	if p.modelServes == nil || model == "" {
		return true
	}
	return p.modelServes(e.a.UID, e.a.Realm(), e.a.IsEnterprise(), model)
}

// SetMaxInFlight 注入单账号最大在途请求数；0 = 不限。负值保留原值。
func (p *Pool) SetMaxInFlight(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n >= 0 {
		p.maxInFlight = n
	}
}

// SetMaxInFlightGlobal 注入 global 域单账号在途上限（WAF 403 修复 P1-1 分档）；
// 0 = 未设置，global 账号回落 maxInFlight（不分档）。负值保留原值。
func (p *Pool) SetMaxInFlightGlobal(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n >= 0 {
		p.maxInFlightGlobal = n
	}
}

// inFlightLimit 报告账号的生效在途上限（global 分档优先，回落 maxInFlight）；
// 0 = 不限。调用方需已持 p.mu（或快照过 limit，见 Acquire）。
func (p *Pool) inFlightLimit(e *entry) int {
	if p.maxInFlightGlobal > 0 && e.a.Realm() == "global" {
		return p.maxInFlightGlobal
	}
	return p.maxInFlight
}

// SetStore 注入池状态快照镜像（redisstore.Store）。nil 表示不镜像（纯本地恢复）。
// 必须在 SyncToDir 之前调用，使"择新恢复"发生在账号对齐之前。
func (p *Pool) SetStore(s StoreSnapshotter) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.store = s
}

// RestoreFromSnapshot 择新恢复：比较本地 state.json 与 Redis 快照，采用较新者。
// 无快照、快照无 savedAt、或本地不存在/不可读时，都会被判定为"本地优先/跳过快照"，
// 同时打一条恢复来源日志。必须在 SyncToDir 之前调用（SyncToDir 只增删不入值）。
// Acquire 为 uid 占一个在途名额（会话粘性命中后调用）；池上限内返回 true。
// 名额用 entry.inFlight 原子自增，满额返回 false。上限按账号 realm 分档
// （global 档 maxInFlightGlobal，P1-1；未设置回落 maxInFlight）。
// 同时检查最近 60 秒 Token 上限（见 tpm.go）与记一次每分钟请求数（见 rpm.go），任一到上限返回 false；
// 先查 TPM 再扣 RPM，避免 TPM 已满时白白消耗 RPM 名额。
func (p *Pool) Acquire(uid string) bool {
	p.mu.RLock()
	e, ok := p.byUID[uid]
	if !ok {
		p.mu.RUnlock()
		return false
	}
	limit, rpm, tpm := p.inFlightLimit(e), p.rpmLimit(e), p.tpmLimit(e)
	p.mu.RUnlock()
	if !acquireSlot(e, limit) {
		return false
	}
	now := time.Now()
	// 先检每分钟 Token 上限再扣 RPM 名额：任一超限都退回刚占的在途名额；没真正放出名额，不叫醒排队的请求。
	if e.tpm.full(tpm, now) || !e.rpm.take(rpm, now) {
		e.inFlight.Add(-1)
		return false
	}
	return true
}

// acquireSlot 在途名额 CAS 自增；limit <= 0 不限时计数仍累加（供状态观测），但永不拒绝。
func acquireSlot(e *entry, limit int) bool {
	if limit <= 0 {
		e.inFlight.Add(1)
		return true
	}
	for {
		cur := e.inFlight.Load()
		if cur >= int64(limit) {
			return false
		}
		if e.inFlight.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

// Release 释放一个在途名额。幂等减到 0 为止（防重复释放扣成负数）。放出名额后叫醒在等空位的
// 请求（见 slotwait.go）。
func (p *Pool) Release(uid string) {
	p.mu.RLock()
	e, ok := p.byUID[uid]
	p.mu.RUnlock()
	if !ok {
		return
	}
	for {
		cur := e.inFlight.Load()
		if cur <= 0 {
			return
		}
		if e.inFlight.CompareAndSwap(cur, cur-1) {
			p.notifySlotFreed()
			return
		}
	}
}

// SetRandomSource 仅供测试注入确定性随机源；生产代码不应调用。
// 注入源取 n∈[0,n) 后，pickWeighted 的抽签结果完全可预测。
func (p *Pool) SetRandomSource(fn func(n int64) int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.randInt64N = fn
}

// Add 加入账号；已存在则保留原状态、更新凭证（upsert 单账号，不影响其他账号）。
func (p *Pool) Add(a *auth.Auth) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.upsertLocked(a)
}

// SyncToDir 用最新扫描结果对齐池：新账号加入、消失的账号剔除（状态保留）。
// 剔除结果持久化回 state.json，避免已删账号在下次启动时被 load() 复活。
func (p *Pool) SyncToDir(auths []*auth.Auth) {
	p.mu.Lock()
	defer p.mu.Unlock()
	seen := make(map[string]bool, len(auths))
	for _, a := range auths {
		seen[a.UID] = true
		p.upsertLocked(a)
	}
	changed := false
	for uid := range p.byUID {
		if !seen[uid] {
			delete(p.byUID, uid)
			changed = true
		}
	}
	if changed {
		p.recountStickyLimitOverridesLocked()
		p.saveLocked()
	}
}

// Remove 从池中移除账号并立即落盘（管理面板用）。返回被移除账号的凭证
// （含 FilePath，供调用方删除 auth 文件）；uid 不存在返回 nil。
// 在途请求的 Release 对已删条目是 no-op，无需等待。
func (p *Pool) Remove(uid string) *auth.Auth {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.byUID[uid]
	if !ok {
		return nil
	}
	if e.a != nil {
		e.a.Retire()
	}
	delete(p.byUID, uid)
	p.recountStickyLimitOverridesLocked()
	p.dirty.Store(true)
	p.saveLocked()
	return e.a
}

// upsertLocked 更新或插入单个账号；已存在则只换凭证、保留 credits/cooling 状态。
// 调用方必须已持有 p.mu；Add 与 SyncToDir 共用此 upsert 逻辑。
func (p *Pool) upsertLocked(a *auth.Auth) {
	if e, ok := p.byUID[a.UID]; ok {
		prevAT := ""
		if e.a != nil {
			prevAT = e.a.AccessTokenValue()
		}
		if e.a != nil && e.a != a {
			e.a.Retire()
		}
		e.a = a // 保留 credits/cooling 状态
		// 非启动占位替换且换入了新令牌（如重新导入 / 重新登录）：清掉旧会话的 report/revoked 观测。
		if prevAT != "" && prevAT != a.AccessTokenValue() {
			e.lastSessionReportAt = time.Time{}
			e.lastSessionHeartbeatAt = time.Time{}
			e.nextSessionHeartbeatAt = time.Time{}
			e.sessionErr = ""
			e.sessionErrAt = time.Time{}
			e.sessionRevoked = nil
			p.dirty.Store(true)
		}
		return
	}
	p.byUID[a.UID] = &entry{a: a}
}

// Pick 返回 healthy 中积分最高的账号；无可用返回 nil。
