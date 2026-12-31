// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// Package scheduler 定时任务：签到 / 活跃上报 / 猫猫旅行 / token keepalive 四类独立排程。
// 签到成功后重新查余额，余额 > 0 的冷却账号自动解冻。
package scheduler

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/logfmt"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

// TaskPacing 后台任务节流与随机抖动配置：
// Configured=true 时严格按字段生效（允许显式设为 0 关闭）；Configured=false（零值/单测）回落内置包级默认变量且不附加随机抖动。
type TaskPacing struct {
	Configured            bool          // true = 启用配置值；false = 回落包级默认
	SlotJitter            time.Duration // 整点/周期任务启动随机延迟上限（0 = 准点）
	KindStagger           time.Duration // 同槽位多类任务错峰基础间隔（0 = 不错峰）
	AccountDelay          time.Duration // 后台任务账号间基础间隔（0 = 不额外等待）
	AccountJitter         time.Duration // 后台任务账号间随机附加间隔上限（0 = 固定间隔）
	KeepaliveAccountDelay time.Duration // Token 保活专用账号间大间隔（0 = 沿用 AccountDelay；>0 时按此基础间隔 + AccountJitter 错峰且不阻塞整点槽位）
}

// Config 调度器依赖。
//
// 任务开关用「禁用」命名而非「启用」：零值 Config 即四类任务都启用（hours 回落默认），
// 与引入开关前的行为逐字一致（老调用方/老测试无需改动）。
type Config struct {
	Pool           *pool.Pool
	Upstream       *upstream.Client
	CheckinHours   []int // 默认 [9, 21]
	TravelHours    []int // 默认 [9,21]：一趟派出 + 一趟领奖闭环
	ActivityHours  []int // 默认 [10]
	KeepaliveHours []int // 默认 [22]
	BlackcatHours  []int // 默认 [23]：夜猫子（23:00–08:00 计数窗口）
	GrowthHours    []int // 默认 [1]：成长任务队列（Sequential 族每日零点解锁一环，
	// 01:00 自动扫描+执行；避开零点整防解锁竞态）

	// ExpiringSoonWindow 快过期积分窗口：签到/余额刷新查余额时，把到期时间
	// <= now+window 的套餐余额标记为"快过期"（pool 据此做最早到期优先，见
	// entry.creditsEarliestExpiry）。<=0 时不做路由门槛；展示仍使用完整逐包数据。
	ExpiringSoonWindow time.Duration

	// CheckinDisabled 显式关闭签到排程（对应 config 的 schedule.checkin_enabled=false）。
	// 禁用后不再有任何签到时点。旅行不再搭签到便车（已剥离为独立排程）。
	CheckinDisabled bool
	CheckinSpread   bool // 个人号在当天各签到时点之间随机均分
	// TravelDisabled 显式关闭猫猫旅行排程（schedule.travel_enabled=false）。
	TravelDisabled bool
	// ActivityDisabled 显式关闭活跃上报排程（schedule.activity_enabled=false）。
	ActivityDisabled bool
	// KeepaliveDisabled 显式关闭 token 保活排程（schedule.keepalive_enabled=false）。
	KeepaliveDisabled bool
	// BlackcatDisabled 显式关闭夜猫子排程（schedule.blackcat_enabled=false）。
	BlackcatDisabled bool
	// GrowthDisabled 显式关闭成长任务自动排程（schedule.growth_enabled=false）。
	GrowthDisabled bool

	// KeepaliveRenewBefore 定时保活提前续期窗口：定时保活仅刷新距过期不足该时长（或无到期时间）的账号，
	// 避免对 30 天有效期 token 每天无条件轮换；<=0 表示每次定时保活都全量刷新。面板手动「全部保活」始终全量刷新。
	KeepaliveRenewBefore time.Duration

	// TaskPacing 后台任务节流与随机抖动配置（支持运行期 SetTaskPacing 热更新）。
	TaskPacing TaskPacing

	// IncludeDisabledInTasks 让「保号类」四任务（签到 / 活跃上报 / token 保活 / 余额刷新）
	// 对已禁用（disabled）的账号也执行（schedule.include_disabled_in_tasks）。
	// 缺省 false = 保持「禁用的跳过」既有语义；打开后禁用号照常签到保号，但**仍不参与
	// 选号**——pool.pick 侧的 disabled 过滤与本开关无关。
	IncludeDisabledInTasks bool

	// GrowthHook 成长任务队列执行回调（panel.RunGrowthQueueOnce：扫描全部账号
	// 待办并执行，与面板「执行全部待办」按钮同管线）。调度器只管时点不管实现——
	// panel 在 scheduler 之后构造，用 SetGrowthHook 事后挂载；nil 时到点跳过。
	GrowthHook func()
}

// Scheduler 调度器。
type Scheduler struct {
	cfg Config

	// mu/adoptTried 领养当日失败记录：uid → 自然日（CST）。门槛未达的账号当日不再重试，
	// 避免同日多趟对上游重试轰炸；进程重启即清零（无需持久化）。
	mu         sync.Mutex
	adoptTried map[string]string

	// schedMu 保护排程参数（时点/开关/节流配置）；Reconfigure/SetTaskPacing 可在运行期热改（面板保存配置时调用）。
	// rearmSchedule/rearmBalance 是「排程已变，立即重算」通知：Run 与余额刷新循环各自消费，
	// 分别用独立 channel（同 channel 被两个 select 消费会丢信号）。
	schedMu       sync.Mutex
	rearmSchedule chan struct{}
	rearmBalance  chan struct{}
	randInt64N    func(int64) int64
	checkinPlan   checkinPlan

	// balanceInterval 余额刷新间隔（纳秒，0=暂停）。atomic 读写：执行循环每轮读当前值，
	// SetBalanceInterval 可任意时刻热改（面板保存配置）。
	balanceInterval atomic.Int64

	// 会话上报与心跳（session_heartbeat.go）：登录后发 sessions/report + 首次 heartbeat，
	// 之后按周期发 sessions/heartbeat（尊重服务端 next_heartbeat_seconds）；刷新被拒后只读探测 sessions/status。
	sessionHeartbeatInterval atomic.Int64
	rearmSessionHeartbeat    chan struct{}
	sessionLoginCh           chan *auth.Auth
	sessionCtxMu             sync.Mutex
	sessionCtx               context.Context
	statusProbeMu            sync.Mutex
	statusProbeAt            map[string]time.Time
	lowRefreshMu             sync.Mutex
	lowRefreshInFlight       map[string]bool

	// 测活（liveness.go）：livenessFn 由 main 在 server 建好后接上；livenessInterval 定时测活间隔
	// （纳秒，0=暂停），rearmLiveness 是它的重算通知；livenessRunning 保证全部测活和定时测活同时只跑一批。
	livenessMu        sync.Mutex
	livenessFn        LivenessFunc
	providerLiveness  func(context.Context, func(context.Context) bool)
	providerCheckin   func(context.Context, bool)
	providerKeepalive func(context.Context, bool)
	livenessInterval  atomic.Int64
	rearmLiveness     chan struct{}
	livenessRunning   atomic.Bool
	keepaliveRunning  atomic.Bool
	asyncWG           sync.WaitGroup
}

// New 构建。
func New(cfg Config) *Scheduler {
	if len(cfg.CheckinHours) == 0 {
		cfg.CheckinHours = []int{9, 21}
	}
	cfg.CheckinHours = distinctHours(cfg.CheckinHours)
	if len(cfg.TravelHours) == 0 {
		cfg.TravelHours = []int{9, 21}
	}
	if len(cfg.ActivityHours) == 0 {
		cfg.ActivityHours = []int{10}
	}
	if len(cfg.KeepaliveHours) == 0 {
		cfg.KeepaliveHours = []int{22}
	}
	if len(cfg.BlackcatHours) == 0 {
		cfg.BlackcatHours = []int{23}
	}
	return &Scheduler{
		cfg:                   cfg,
		adoptTried:            make(map[string]string),
		rearmSchedule:         make(chan struct{}, 1),
		rearmBalance:          make(chan struct{}, 1),
		rearmLiveness:         make(chan struct{}, 1),
		rearmSessionHeartbeat: make(chan struct{}, 1),
		sessionLoginCh:        make(chan *auth.Auth, 64),
	}
}

// ExpiringSoonWindow 返回当前快过期路由窗口（读取时与热配置写在 schedMu 下同步）。
func (s *Scheduler) ExpiringSoonWindow() time.Duration {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	return s.cfg.ExpiringSoonWindow
}

// SetExpiringSoonWindow 热更新快过期路由窗口。窗口变化时清空池内旧快照，避免在下一轮
// 余额刷新覆盖前，继续用旧窗口得出的最早到期顺序选号。
func (s *Scheduler) SetExpiringSoonWindow(d time.Duration) {
	if d < 0 {
		d = 0
	}
	s.schedMu.Lock()
	changed := s.cfg.ExpiringSoonWindow != d
	s.cfg.ExpiringSoonWindow = d
	poolRef := s.cfg.Pool
	s.schedMu.Unlock()
	if changed && poolRef != nil {
		poolRef.ClearExpiringSnapshots()
	}
}

// SetGrowthHook 挂载/替换成长任务队列回调（panel 构造晚于 scheduler，事后接线）。
func (s *Scheduler) SetGrowthHook(fn func()) {
	s.schedMu.Lock()
	s.cfg.GrowthHook = fn
	s.schedMu.Unlock()
}

// includeDisabledInTasks 返回保号类任务是否应覆盖禁用账号（配置快照，供循环开头取一次）。
func (s *Scheduler) includeDisabledInTasks() bool {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	return s.cfg.IncludeDisabledInTasks
}

// SetIncludeDisabledInTasks 热更新「保号类任务是否覆盖禁用账号」
// （schedule.include_disabled_in_tasks）。
// 用独立 setter 而非并入 Reconfigure：后者已有 12 个位置参数，继续追加会让调用点难以
// 校对；本开关语义独立（只影响账号过滤，不影响时点），单独设值更清晰。
func (s *Scheduler) SetIncludeDisabledInTasks(v bool) {
	s.schedMu.Lock()
	s.cfg.IncludeDisabledInTasks = v
	s.schedMu.Unlock()
}

// KeepaliveRenewBefore 返回定时保活提前续期窗口（0 = 每次定时保活均全量强制刷新）。
func (s *Scheduler) KeepaliveRenewBefore() time.Duration {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	return s.cfg.KeepaliveRenewBefore
}

// SetKeepaliveRenewBefore 热更新定时保活提前续期窗口（负值归 0）。
func (s *Scheduler) SetKeepaliveRenewBefore(d time.Duration) {
	if d < 0 {
		d = 0
	}
	s.schedMu.Lock()
	s.cfg.KeepaliveRenewBefore = d
	s.schedMu.Unlock()
}

// TaskPacing 返回当前后台任务节流与随机抖动配置快照。
func (s *Scheduler) TaskPacing() TaskPacing {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	return s.cfg.TaskPacing
}

// SetTaskPacing 热更新后台任务节流与随机抖动配置，并唤醒周期任务按新抖动重算下一轮等待。
func (s *Scheduler) SetTaskPacing(p TaskPacing) {
	p.SlotJitter = max(p.SlotJitter, 0)
	p.KindStagger = max(p.KindStagger, 0)
	p.AccountDelay = max(p.AccountDelay, 0)
	p.AccountJitter = max(p.AccountJitter, 0)
	p.KeepaliveAccountDelay = max(p.KeepaliveAccountDelay, 0)
	s.schedMu.Lock()
	s.cfg.TaskPacing = p
	s.schedMu.Unlock()
	poke(s.rearmBalance)
	poke(s.rearmLiveness)
	poke(s.rearmSessionHeartbeat)
}

// SetRandomSource 仅供测试注入确定性随机源；生产代码不应调用。
func (s *Scheduler) SetRandomSource(fn func(n int64) int64) {
	s.schedMu.Lock()
	s.randInt64N = fn
	s.schedMu.Unlock()
}

// randomN 将测试注入的越界值限制在 [0, n) 内。
func randomN(fn func(int64) int64, n int64) int64 {
	if fn == nil {
		fn = rand.Int64N
	}
	return min(max(fn(n), 0), n-1)
}

func (s *Scheduler) randomDuration(limit time.Duration) time.Duration {
	if limit <= 0 {
		return 0
	}
	s.schedMu.Lock()
	fn := s.randInt64N
	s.schedMu.Unlock()
	return time.Duration(randomN(fn, int64(limit)+1))
}

// shuffle 只打乱调用方独占的切片（Fisher-Yates）。
func shuffle[T any](items []T, fn func(int64) int64) {
	for i := len(items) - 1; i > 0; i-- {
		j := randomN(fn, int64(i+1))
		items[i], items[j] = items[j], items[i]
	}
}

func shuffleTasks[T any](s *Scheduler, items []T) {
	s.schedMu.Lock()
	configured, fn := s.cfg.TaskPacing.Configured, s.randInt64N
	s.schedMu.Unlock()
	if configured {
		shuffle(items, fn)
	}
}

func (s *Scheduler) taskAccounts() []pool.Status {
	accounts := s.cfg.Pool.List()
	shuffleTasks(s, accounts)
	return accounts
}

func (s *Scheduler) slotJitter() time.Duration {
	s.schedMu.Lock()
	p := s.cfg.TaskPacing
	s.schedMu.Unlock()
	if !p.Configured || p.SlotJitter <= 0 {
		return 0
	}
	return p.SlotJitter
}

func (s *Scheduler) kindStaggerDelay(idx int) time.Duration {
	if idx <= 0 {
		return 0
	}
	s.schedMu.Lock()
	p := s.cfg.TaskPacing
	s.schedMu.Unlock()
	if !p.Configured {
		return batchKindStagger * time.Duration(idx)
	}
	if p.KindStagger <= 0 {
		return 0
	}
	return p.KindStagger*time.Duration(idx) + s.randomDuration(p.AccountJitter)
}

func (s *Scheduler) accountGapDelay(fallback time.Duration) time.Duration {
	s.schedMu.Lock()
	p := s.cfg.TaskPacing
	s.schedMu.Unlock()
	if !p.Configured {
		return fallback
	}
	if p.AccountDelay <= 0 && p.AccountJitter <= 0 {
		return 0
	}
	return p.AccountDelay + s.randomDuration(p.AccountJitter)
}

func (s *Scheduler) sleepAccountGap(ctx context.Context, fallback time.Duration) bool {
	return sleepCtx(ctx, s.accountGapDelay(fallback))
}

func (s *Scheduler) hasDedicatedKeepaliveDelay() bool {
	s.schedMu.Lock()
	p := s.cfg.TaskPacing
	s.schedMu.Unlock()
	return p.Configured && p.KeepaliveAccountDelay > 0
}

func (s *Scheduler) keepaliveGapDelay() time.Duration {
	s.schedMu.Lock()
	p := s.cfg.TaskPacing
	s.schedMu.Unlock()
	if p.Configured && p.KeepaliveAccountDelay > 0 {
		return p.KeepaliveAccountDelay + s.randomDuration(p.AccountJitter)
	}
	return s.accountGapDelay(keepaliveAccountDelay)
}

// SleepAccountGap 按当前 TaskPacing（或未配置时的 fallback）在账号间休眠；ctx 取消立即返回 false。
// 供外部多平台任务（如 Trae 国内版签到、Trae/Qoder 定时测活）复用同一套后台节流与随机抖动。
func (s *Scheduler) SleepAccountGap(ctx context.Context, fallback time.Duration) bool {
	return s.sleepAccountGap(ctx, fallback)
}

func (s *Scheduler) periodicWait(interval time.Duration) time.Duration {
	if interval <= 0 {
		return 0
	}
	j := s.slotJitter()
	if j <= 0 {
		return interval
	}
	if j > interval {
		j = interval
	}
	return interval + s.randomDuration(j)
}

// Reconfigure 热更新排程参数（面板保存配置后调用）：改时点/开关并通知运行中的循环重算。
// 空 hours 视为「未配置」保留原值（与 config.normalize 的回落语义一致）。
func (s *Scheduler) Reconfigure(checkinHours, travelHours, activityHours, keepaliveHours, blackcatHours, growthHours []int,
	checkinDisabled, travelDisabled, activityDisabled, keepaliveDisabled, blackcatDisabled, growthDisabled bool) {
	s.schedMu.Lock()
	if len(checkinHours) > 0 {
		checkinHours = distinctHours(checkinHours)
		if !slices.Equal(s.cfg.CheckinHours, checkinHours) {
			s.cfg.CheckinHours = checkinHours
			s.checkinPlan.hour = nil
		}
	}
	if len(travelHours) > 0 {
		s.cfg.TravelHours = travelHours
	}
	if len(activityHours) > 0 {
		s.cfg.ActivityHours = activityHours
	}
	if len(keepaliveHours) > 0 {
		s.cfg.KeepaliveHours = keepaliveHours
	}
	if len(blackcatHours) > 0 {
		s.cfg.BlackcatHours = blackcatHours
	}
	if len(growthHours) > 0 {
		s.cfg.GrowthHours = growthHours
	}
	s.cfg.CheckinDisabled = checkinDisabled
	s.cfg.TravelDisabled = travelDisabled
	s.cfg.ActivityDisabled = activityDisabled
	s.cfg.KeepaliveDisabled = keepaliveDisabled
	s.cfg.BlackcatDisabled = blackcatDisabled
	s.cfg.GrowthDisabled = growthDisabled
	s.schedMu.Unlock()
	poke(s.rearmSchedule)
	poke(s.rearmBalance)
}

// poke 非阻塞发一次唤醒信号（已有待处理信号则忽略，语义等价）。
func poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// nextFire 返回 now 之后最近的一个整点触发时间；hours 为本地小时（0-23）。
func nextFire(now time.Time, hours []int) time.Time {
	var earliest time.Time
	for _, h := range hours {
		t := time.Date(now.Year(), now.Month(), now.Day(), h, 0, 0, 0, now.Location())
		if !t.After(now) {
			t = t.Add(24 * time.Hour)
		}
		if earliest.IsZero() || t.Before(earliest) {
			earliest = t
		}
	}
	return earliest
}

// taskKind 调度任务类型。
type taskKind int

const (
	taskCheckin taskKind = iota
	taskTravel
	taskActivity
	taskKeepalive
	taskBlackcat
	taskGrowth
)

// nextWake 返回 now 之后最近的唤醒时刻，以及该时刻需要执行的全部任务。
// 多类任务若配到同一小时（如签到与旅行都含 9），该时刻多类任务需一并执行。
// 已显式禁用的任务不进候选（nextFire 对其零值返回零时间，nextWake 再跳过零时点）。
// 排程参数在 schedMu 下快照，与 Reconfigure 的并发写隔离。
func (s *Scheduler) nextWake(now time.Time) (time.Time, []taskKind) {
	s.schedMu.Lock()
	checkinHours, keepaliveHours, blackcatHours := s.cfg.CheckinHours, s.cfg.KeepaliveHours, s.cfg.BlackcatHours
	travelHours, activityHours := s.cfg.TravelHours, s.cfg.ActivityHours
	checkinOff, keepaliveOff, blackcatOff := s.cfg.CheckinDisabled, s.cfg.KeepaliveDisabled, s.cfg.BlackcatDisabled
	growthHours, growthOff := s.cfg.GrowthHours, s.cfg.GrowthDisabled
	travelOff, activityOff := s.cfg.TravelDisabled, s.cfg.ActivityDisabled
	s.schedMu.Unlock()

	type slot struct {
		at   time.Time
		kind taskKind
	}
	var slots []slot
	if !checkinOff {
		slots = append(slots, slot{nextFire(now, checkinHours), taskCheckin})
	}
	if !travelOff {
		slots = append(slots, slot{nextFire(now, travelHours), taskTravel})
	}
	if !activityOff {
		slots = append(slots, slot{nextFire(now, activityHours), taskActivity})
	}
	if !keepaliveOff {
		slots = append(slots, slot{nextFire(now, keepaliveHours), taskKeepalive})
	}
	if !blackcatOff {
		slots = append(slots, slot{nextFire(now, blackcatHours), taskBlackcat})
	}
	if !growthOff {
		slots = append(slots, slot{nextFire(now, growthHours), taskGrowth})
	}
	var earliest time.Time
	for _, sl := range slots {
		if sl.at.IsZero() {
			continue
		}
		if earliest.IsZero() || sl.at.Before(earliest) {
			earliest = sl.at
		}
	}
	if earliest.IsZero() {
		return time.Time{}, nil
	}
	var kinds []taskKind
	for _, sl := range slots {
		if !sl.at.IsZero() && sl.at.Equal(earliest) {
			kinds = append(kinds, sl.kind)
		}
	}
	return earliest, kinds
}

// wakeupGraceDelay 迟到唤醒补跑的派发前网络宽限：Windows Modern Standby exit 后
// 网络栈/DNS 1-2s 才恢复（issue #152 实测 dial tcp lookup no such host 与
// Kernel-Power 507 standby exit ≤1s 重合），宽限 5s 覆盖 90%+ 唤醒场景。
// 只对迟到补跑生效（准点触发零延迟），零配置。测试可缩短（与
// travelAccountDelay「测试可置 0」同口径）。
var wakeupGraceDelay = 5 * time.Second

// wakeupLateThreshold 迟到判定阈值：now 晚于槽位计划时刻超过 1s 才算迟到补跑。
// 毫秒级抖动（timer 正常触发的偏移量级）不算，避免准点触发被误宽限。
const wakeupLateThreshold = 1 * time.Second

// awaitWakeupGrace 迟到唤醒补跑派发前的网络宽限：槽位时刻已过点超过阈值
// （机器刚从睡眠唤醒）时先等满 wakeupGraceDelay 让网络栈/DNS 就绪再派发。
// 准点/阈值内抖动零延迟直接放行。ctx 取消立即返回 false（优雅停机不等宽限
// 睡满，本批放弃，下轮 nextWake 照旧从"现在"起算）。返回是否继续派发。
func awaitWakeupGrace(ctx context.Context, planned time.Time) bool {
	if late := time.Since(planned); late <= wakeupLateThreshold {
		return ctx.Err() == nil // 准点触发：零延迟放行
	}
	log.Printf("wakeup grace %s: late catch-up for slot %s", wakeupGraceDelay, planned.Format("15:04"))
	return sleepCtx(ctx, wakeupGraceDelay)
}

// wallclockCheckStep 墙钟校验段长：等待槽位时单次 timer 的最大时长，每段醒来用
// 墙钟重判是否到点。值是「时点精度」与「空闲唤醒频率」的折中——60s 段内时点
// 偏差上限 60s，对签到/保活类任务足够。
const wallclockCheckStep = time.Minute

// slotWake waitSlot 的三态结果。
type slotWake int

const (
	slotFired  slotWake = iota // 墙钟已到达计划时点：补跑本批
	slotRearm                  // 排程已变（Reconfigure）：上层重算下一次唤醒
	slotCancel                 // ctx 取消：上层优雅退出
)

// waitSlot 分段等待到 next 的**墙钟**时刻（next 由 nextFire 用 time.Date 构造、
// 不携带单调读数，time.Until 对它是纯墙钟差）。
//
// 为什么不一把 time.NewTimer(time.Until(next)) 睡到底：timer 的等待基于单调时钟，
// macOS / Windows Modern Standby 睡眠会冻结它——睡眠时长不足整个等待时，fire
// 被顺延「睡眠时长」（墙钟已过点、timer 还要继续等），时点被错过且不会立即补跑；
// 睡眠时长超过整个等待时倒是无害的（唤醒瞬间 timer 到期，awaitWakeupGrace 补跑）。
// 分段睡、每段醒来用墙钟重判，把冻结的影响限制在一段之内：睡眠结束后的第一段
// 末尾必然发现「墙钟已越过时点」并立即补跑，偏差上限 = step + 睡眠落段余量。
//
// ctx 取消 / rearmSchedule（在线改配置重排）在每段的 select 里随时返回，段长
// 不影响两者响应性。返回三态见 slotWake。
func (s *Scheduler) waitSlot(ctx context.Context, next time.Time, step time.Duration) slotWake {
	for {
		wallRemain := time.Until(next)
		if wallRemain <= 0 {
			return slotFired
		}
		d := wallRemain
		if d > step {
			d = step
		}
		timer := time.NewTimer(d)
		select {
		case <-ctx.Done():
			timer.Stop()
			return slotCancel
		case <-s.rearmSchedule:
			timer.Stop()
			return slotRearm
		case <-timer.C:
			// 段末回到循环顶用墙钟重判：正常推进时若干段后到点；单调时钟被
			// 睡眠冻结时，墙钟大幅前进，至多一段之后即到点补跑。
		}
	}
}

// schedNow 供测试替换（默认 time.Now）：Run 用它计算下一次唤醒时刻。
var schedNow = time.Now

// waitJitter 等待整点启动随机抖动延迟，同时响应 ctx 取消与 Reconfigure 重排通知，
// 避免在长达数十秒至数十分钟的随机延迟期间修改排程或关闭任务后仍按旧快照派发。
func (s *Scheduler) waitJitter(ctx context.Context, d time.Duration) slotWake {
	if d <= 0 {
		return slotFired
	}
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		timer.Stop()
		return slotCancel
	case <-s.rearmSchedule:
		timer.Stop()
		return slotRearm
	case <-timer.C:
		return slotFired
	}
}

// cappedSlotJitter 计算本次整点槽位的随机延迟上限：若紧邻下一排程槽位不足 j，自动收缩上限避让。
func (s *Scheduler) cappedSlotJitter(planned, firedAt time.Time) time.Duration {
	j := s.slotJitter()
	if j <= 0 {
		return 0
	}
	if following, _ := s.nextWake(planned); !following.IsZero() {
		gap := following.Sub(firedAt) - time.Minute
		if gap <= 0 {
			return 0
		}
		if j > gap {
			j = gap
		}
	}
	return j
}

// Run 主循环，阻塞直到 ctx 取消。
// Reconfigure 触发 rearmSchedule 时提前唤醒重算（新时点/开关立即生效）。
func (s *Scheduler) Run(ctx context.Context) {
	defer s.asyncWG.Wait()
	cursor := schedNow()
	spillover := false
	for {
		next, kinds := s.nextWake(cursor)
		if next.IsZero() {
			// 四类任务全部禁用：不空转，等重排通知（在线改配置重新启用）或退出信号。
			select {
			case <-ctx.Done():
				return
			case <-s.rearmSchedule:
				cursor, spillover = schedNow(), false
				continue
			}
		}
		switch s.waitSlot(ctx, next, wallclockCheckStep) {
		case slotCancel:
			return
		case slotRearm:
			cursor, spillover = schedNow(), false
			continue // 排程已变：重算下一次唤醒
		case slotFired:
			firedAt := schedNow()
			startedOnTime := !spillover && firedAt.Sub(next) <= wakeupLateThreshold
			// 到点任务在排程时确定（不依赖唤醒时刻的小时数），迟到唤醒也不会漏跑。
			// 迟到唤醒（睡眠跨过槽位时刻，timer 在唤醒瞬间才到期）先等网络宽限：
			// 唤醒瞬间 DNS 未就绪，零宽限派发等于把唯一一次补跑机会打在注定失败
			// 的窗口里（issue #152）；准点触发与上一槽位顺延（spillover）不额外等网络宽限。
			if spillover {
				if ctx.Err() != nil {
					return
				}
			} else if !awaitWakeupGrace(ctx, next) {
				return // ctx 取消：放弃本批，优雅退出
			}
			// 整点启动随机偏移：仅对准点触发的槽位生效（避开 :00:00 准秒齐发；迟到补跑与顺延槽位不再叠加等待）。
			if startedOnTime {
				if j := s.cappedSlotJitter(next, firedAt); j > 0 {
					if delay := s.randomDuration(j); delay > 0 {
						log.Printf("scheduler: 槽位 %s 随机延迟 %s 后启动", next.Format("15:04"), delay.Truncate(time.Second))
						switch s.waitJitter(ctx, delay) {
						case slotCancel:
							return
						case slotRearm:
							cursor, spillover = schedNow(), false
							continue
						case slotFired:
						}
					}
				}
			}
			// 唤醒时全部并行派发：每类一个 goroutine，慢任务族（如活跃上报
			// 多号 × 间隔 ≈ 数分钟睡眠）不再阻塞同槽其他任务族；返回前等全部任务收尾。
			cutoff := next
			if now := schedNow(); (!startedOnTime && !spillover) || now.Sub(next) > 2*time.Hour {
				cutoff = now
			}
			s.runBatchAt(ctx, next, cutoff, kinds)
			// 以本批生效的 cutoff 为游标基准：cutoff 之前已过期的历史槽位不重放，
			// 本批执行期间（含迟到补跑或随机抖动 + 多账号节流）刚跨过的后续槽位（<= 2h）顺延补跑，
			// 避免分散签到留给未来时点的账号和收尾任务被游标跳过。
			doneAt := schedNow()
			following, _ := s.nextWake(cutoff)
			if !following.IsZero() && !following.After(doneAt) && doneAt.Sub(following) <= 2*time.Hour {
				cursor = cutoff
				spillover = true
			} else {
				cursor = doneAt
				spillover = false
			}
		}
	}
}

// checkinAccountDelay 签到账号间限速，避免整点全池连发撞上游 429。测试可置 0。
var checkinAccountDelay = 1500 * time.Millisecond

// keepaliveAccountDelay token 保活账号间限速，避免连发刷新撞上游 429。测试可置 0。
var keepaliveAccountDelay = 1500 * time.Millisecond

// batchKindStagger 同整点槽位多类任务错峰间隔（如 09:00 同时触发签到与旅行时错开首波）。测试可置 0。
var batchKindStagger = 3 * time.Second

// taskRetryDelay 签到/保活/余额刷新遇瞬时 429/5xx/网络错误时的基础退避间隔。测试可置 0。
var taskRetryDelay = 3 * time.Second

// taskMaxRetries 签到/保活瞬时错误最大重试次数。
const taskMaxRetries = 2

// balanceRefreshConcurrency 余额刷新最大并发数，避免全池同时建连打爆容器 DNS 或上游。
const balanceRefreshConcurrency = 3

// isSoftRateError 判断错误是否为上游 429 软限流（ErrSoftRate）。
// 签到与余额查询内部已由 upstream.retryBillingTransient 处理 5xx/网络重试，调度层只补 429 退避，避免嵌套放大。
func isSoftRateError(err error) bool {
	if err == nil || upstream.IsAlreadyCheckin(err) || errors.Is(err, context.Canceled) {
		return false
	}
	var ue *upstream.Error
	return errors.As(err, &ue) && ue.Kind == upstream.ErrSoftRate
}

// isTransientKeepaliveError 判断保活刷新错误是否可安全重试：
// 严格收敛到 upstream.IsSafeRefreshRetry（仅刷新接口自身 429 或发包前 DNS/拨号/TLS 失败），
// 绝不对 HTTP 5xx、发包后超时/断流、12153 或代理 RouteError 重放一次性 refreshToken。
func isTransientKeepaliveError(err error) bool {
	return upstream.IsSafeRefreshRetry(err)
}

// fetchUserResource 查余额并在调度层补 1 次 429 退避重试（5xx/网络/DNS 重试由 upstream.retryBillingTransient 负责）。
func (s *Scheduler) fetchUserResource(ctx context.Context, a *auth.Auth, soon time.Duration) (remain, total, expiring int64, earliestAt time.Time, earliestRemaining int64, err error) {
	err = retryTask(ctx, 1, isSoftRateError, func() error {
		var e error
		remain, total, expiring, earliestAt, earliestRemaining, e = s.cfg.Upstream.UserResourceDetailedWithExpiryCtx(ctx, a, soon)
		return e
	})
	return remain, total, expiring, earliestAt, earliestRemaining, err
}

// retryTask 按给定可重试判定做有限次线性退避重试；ctx 取消立即返回当前错误。
func retryTask(ctx context.Context, maxRetries int, retryable func(error) bool, fn func() error) error {
	return retryTaskWithHook(ctx, maxRetries, retryable, nil, fn)
}

func retryTaskWithHook(ctx context.Context, maxRetries int, retryable func(error) bool, onRetry func(attempt int, err error, wait time.Duration), fn func() error) error {
	err := fn()
	for attempt := 1; err != nil && attempt <= maxRetries && retryable(err); attempt++ {
		wait := taskRetryDelay * time.Duration(attempt)
		if onRetry != nil {
			onRetry(attempt, err, wait)
		}
		if !sleepCtx(ctx, wait) {
			return err
		}
		err = fn()
	}
	return err
}

// runBatch 并行派发一批任务（同一唤醒时刻的多类任务），等全部完成返回。
// 同槽位存在多类任务时按序错开（TaskPacing.KindStagger 或 batchKindStagger），避免整点多族并发砸向上游；
// ctx 取消时由各任务内部的可取消等待快速收尾。
func (s *Scheduler) runBatch(ctx context.Context, kinds []taskKind) {
	s.runBatchAt(ctx, time.Time{}, time.Time{}, kinds)
}

func (s *Scheduler) runBatchAt(ctx context.Context, planned, cutoff time.Time, kinds []taskKind) {
	var wg sync.WaitGroup
	for i, k := range kinds {
		wg.Add(1)
		go func(idx int, k taskKind) {
			defer wg.Done()
			if d := s.kindStaggerDelay(idx); d > 0 && !sleepCtx(ctx, d) {
				return
			}
			switch k {
			case taskCheckin:
				s.runCheckinAt(ctx, planned, cutoff)
			case taskTravel:
				s.runTravel(ctx)
			case taskActivity:
				s.runActivity(ctx)
			case taskKeepalive:
				if s.hasDedicatedKeepaliveDelay() {
					// 保活启用独立大间隔错峰（如 3m–5m）时脱离整点槽位异步跑，避免多账号慢速续期
					// 阻塞后续整点的夜猫子 / 成长任务；退出前仍由 asyncWG 等待收尾。
					s.asyncWG.Add(1)
					go func() {
						defer s.asyncWG.Done()
						s.runKeepalive(ctx, false)
					}()
				} else {
					s.runKeepalive(ctx, false)
				}
			case taskBlackcat:
				s.runBlackcat(ctx)
			case taskGrowth:
				// 成长任务队列：回调在 panel 侧异步启动（返回不等执行完），nil 未挂载则跳过。
				s.schedMu.Lock()
				hook := s.cfg.GrowthHook
				s.schedMu.Unlock()
				if hook != nil {
					hook()
				}
			}
		}(i, k)
	}
	wg.Wait()
}

// sleepCtx 可取消的等待：ctx 取消立即返回 false（优雅停机不必等限速睡醒），
// 等满返回 true。d<=0 立即放行。
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// RunCheckinNow 立即对所有账号执行签到 + 余额刷新 + 解冻。
// 冷却中的账号也参与（签到就是为了解冻它们）；禁用账号默认跳过——
// 若 schedule.include_disabled_in_tasks 打开则一并执行（禁用只关选号，不停保号）。
// 旅行已从签到剥离为独立排程（travel_hours），不再搭签到便车。
// 末尾追加连登管家（streak.go）：可兑换档位自动兑换 + 抽奖次数自动抽完——
// 连登兑换按天数解锁，挂在每日签到后即「到天数那天自动完成兑换→抽奖闭环」。
func (s *Scheduler) RunCheckinNow() {
	s.runCheckin(context.Background())
}

// runCheckin 签到遍历，账号间限速 checkinAccountDelay；调度层补 429 重试（5xx/网络重试由 upstream.retryBillingTransient 负责），随 ctx 取消立即退出。
func (s *Scheduler) runCheckin(ctx context.Context) {
	s.runCheckinAt(ctx, time.Time{}, time.Time{})
}

func (s *Scheduler) runCheckinAt(ctx context.Context, planned, cutoff time.Time) {
	first := true
	expiringSoon := s.ExpiringSoonWindow()
	includeDisabled := s.includeDisabledInTasks()
	accounts := s.taskAccounts()
	var streakRetries []pool.Status
	finish := true
	spread := false
	day := ""
	if !planned.IsZero() {
		day = planned.Format(time.DateOnly)
		accounts, streakRetries, finish, spread = s.spreadCheckin(accounts, planned, cutoff, includeDisabled)
	}
	for _, st := range accounts {
		if ctx.Err() != nil {
			return
		}
		a := s.checkinAuth(st, includeDisabled)
		if a == nil {
			continue
		}
		if !first {
			if !s.sleepAccountGap(ctx, checkinAccountDelay) {
				return
			}
		}
		first = false
		// 企业版无签到体系：上游对 POST /v2/billing/meter/daily-checkin 直接
		// 400 code 10001「企业账号不支持该操作」。跳过签到，但**不 continue**——
		// 下方余额查询照常跑（企业额度走 get-enterprise-user-usage 口径，且是
		// credit_floor 判定与面板额度展示的唯一数据源）。
		// 国际版个人号自桌面端 5.12.5 起已开放每日签到（productFeatures.DisableCheckin=false），
		// 与国内版共用 /v2/billing/meter/{checkin-activity-status,daily-checkin}（按域走各自 base）；
		// 后续的连登兑换 runStreakBonus 因国际版 UserGrowth 仍关闭继续跳过 global。
		if !a.IsEnterprise() {
			if err := retryTask(ctx, taskMaxRetries, isSoftRateError, func() error {
				return s.cfg.Upstream.DailyCheckin(a)
			}); err != nil {
				// "今天已签到"是幂等成功（上游对重复签到返回 code!=0），不再当失败打 error 行。
				if upstream.IsAlreadyCheckin(err) {
					s.cfg.Pool.ClearSessionDead(st.UID)
					s.cfg.Pool.NoteCheckinDone(st.UID)
					log.Printf("checkin %s: 今天已签到（幂等）", logfmt.Label(st.UID, st.Nickname))
				} else {
					log.Printf("checkin %s: %v", logfmt.Label(st.UID, st.Nickname), err)
					if upstream.IsSessionDead(err) {
						if !st.Disabled && s.cfg.Pool.NoteSessionDeadAuth(a) {
							log.Printf("checkin %s: 连续 %d 次 12153 session dead — 禁用", logfmt.Label(st.UID, st.Nickname), pool.SessionDeadThreshold())
							s.probeSessionStatus(ctx, a, false)
						}
						// 会话已明确 12153 吊销：同轮不再继续查余额/跑连登，避免重复撞 401。
						continue
					}
				}
				// 其余业务错误也继续走余额查询
			} else {
				// 首次签到成功此前静默——排查「签到到底跑没跑」时无迹可循（幂等行只在
				// 重复触发时出现），成功也落一行。
				s.cfg.Pool.ClearSessionDead(st.UID)
				s.cfg.Pool.NoteCheckinDone(st.UID)
				log.Printf("checkin %s: 签到成功", logfmt.Label(st.UID, st.Nickname))
			}
		}
		if ctx.Err() != nil {
			return
		}
		// 分桶查余额：配置窗口内的积分单独标记，同时记录最早未来到期批次。
		remain, total, expiring, earliestAt, earliestRemaining, err := s.fetchUserResource(ctx, a, expiringSoon)
		if err != nil {
			log.Printf("user-resource %s: %v", logfmt.Label(st.UID, st.Nickname), err)
			if upstream.IsSessionDead(err) && !st.Disabled {
				if s.cfg.Pool.NoteSessionDeadAuth(a) {
					log.Printf("user-resource %s: 连续 %d 次 12153 session dead — 禁用", logfmt.Label(st.UID, st.Nickname), pool.SessionDeadThreshold())
					s.probeSessionStatus(ctx, a, false)
				}
			}
		} else {
			s.cfg.Pool.ClearSessionDead(st.UID)
			s.cfg.Pool.ApplyBalance(st.UID, remain, total, expiring, earliestAt, earliestRemaining)
		}
		// 分散签到时连登管家跟着本号走，查余额失败也照常检查补偿；若失败则记入同日后续时点重试。
		if spread && ctx.Err() == nil && !st.Disabled && canRunStreakBonus(a) {
			if s.streakBonusAccount(a) {
				s.clearStreakRetry(day, st.UID)
			} else {
				s.noteStreakRetry(day, st.UID)
			}
		}
	}
	for _, st := range streakRetries {
		if ctx.Err() != nil {
			return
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
		if s.streakBonusAccount(a) {
			s.clearStreakRetry(day, st.UID)
		}
	}
	if !finish || ctx.Err() != nil {
		return
	}
	if !spread {
		s.runStreakBonus(ctx)
	}
	if ctx.Err() == nil {
		s.schedMu.Lock()
		providerCheckin := s.providerCheckin
		s.schedMu.Unlock()
		if providerCheckin != nil {
			providerCheckin(ctx, includeDisabled)
		}
	}
}

// SetProviderCheckin 挂载多平台账号（如 Trae 国内版）的自动与全量签到回调。
func (s *Scheduler) SetProviderCheckin(fn func(context.Context, bool)) {
	s.schedMu.Lock()
	s.providerCheckin = fn
	s.schedMu.Unlock()
}

// SetProviderKeepalive 挂载多平台账号（如商汤小浣熊）的定时保活与低频设备心跳回调。
func (s *Scheduler) SetProviderKeepalive(fn func(context.Context, bool)) {
	s.schedMu.Lock()
	s.providerKeepalive = fn
	s.schedMu.Unlock()
}

// RunActivityNow 立即对池内所有可用账号执行一次对话活跃上报。
// 禁用账号默认跳过（schedule.include_disabled_in_tasks 打开时一并上报）；
// 无 AccessToken 的跳过；账号间限速 activityAccountDelay。
// CN 与 global 账号**都上报**（PR #45 实测国际版 /v2/report 在 workbuddy.ai 上
// code=0 OK，点亮连登）；一条上报同时点亮 growth 连登 + 解锁 first_buddy 任务。
// 上报成功后续跑 streak 自检（checkActivityStreak）：回读连登天数，发现
// 「上报 200 但 streak 没涨」的静默丢弃（只读 oracle，不做重试）。
// RunActivityNow 是无 ctx 的外部入口（面板/测试一次性触发）；排程主循环走
// runActivity（ctx 取消时立即放弃剩余账号，不等限速睡满）。
func (s *Scheduler) RunActivityNow() {
	s.runActivity(context.Background())
}

// runActivity 活跃上报遍历，随 ctx 取消立即退出。
func (s *Scheduler) runActivity(ctx context.Context) {
	first := true
	includeDisabled := s.includeDisabledInTasks()
	for _, st := range s.taskAccounts() {
		if st.Disabled && !includeDisabled {
			continue
		}
		if st.ProxyBlocked != "" {
			continue // 代理池拦着（代理不通、在等代理、没绑代理）：请求出不去
		}
		a := s.cfg.Pool.AuthByUID(st.UID)
		if a == nil || a.AccessTokenValue() == "" {
			continue
		}
		// 企业版跳过活跃上报：/v2/report 本身返回 200（不报错），但它唯一的作用是
		// 点亮 growth 连登天数 / 解锁 first_buddy 领养——这两者对企业号都是 403
		// （「growth system is only available for personal users」），即**零收益**。
		// 该类"静默无效"最易被忽略（日志无异常），故显式跳过，不给上游多发一次请求。
		if a.IsEnterprise() {
			continue
		}
		// global 账号同样上报（PR #45 实测国际版 /v2/report 在 workbuddy.ai 上 code=0 OK，
		// 点亮连登）；realmBase 路由/头由 upstream.billingJSON/BillingHeaders 按 realm 切，
		// 无需改动 upstream。此处曾按「D4 门控：global 无活跃体系」跳过 global，实测该
		// 判断不成立——国际版 /v2/report 可用，跳过即国际版账号永远点不亮连登（上游
		// a190252 同口径修复）。国际版个人号也支持签到，旅行仍仅限国内版。
		if !first {
			if !s.sleepAccountGap(ctx, activityAccountDelay) {
				return // 优雅停机：不等限速睡满，剩余账号下轮再报
			}
		}
		first = false
		if err := s.cfg.Upstream.ReportChatActivity(a, upstream.NewConversationID(), ""); err != nil {
			log.Printf("activity %s: %v", logfmt.Label(a.UID, a.Nickname), err)
			continue
		}
		s.checkActivityStreak(a) // 上报成功 → 回读 streak 自检
	}
}

// checkActivityStreak 上报成功后回读连登天数（只读 oracle，发现静默失败）。
// 背景：REPORT-active-map.md §2 实测「上报 200 但静默丢弃」（缺 userId 时 progress 不动），
// 上报 200 ≠ streak 计分——需要回读验证闭环。
// 异常检测口径：days==0 → warn（report OK but streak.days=0 (silent drop?)）；
// GET 失败 → warn 但不影响主流程（上报本身已成功，按天幂等，不做重试）。
// 日志每号一行、一眼可 grep：`activity %s: streak days=%d`（成功也打，方便对账）。
// 返回 true 表示「上报 OK 但 streak 可疑」（days==0 或回读失败），供测试断言。
func (s *Scheduler) checkActivityStreak(a *auth.Auth) bool {
	days, err := s.cfg.Upstream.GrowthStreak(a)
	if err != nil {
		log.Printf("activity %s: streak check failed (report OK): %v", logfmt.Label(a.UID, a.Nickname), err)
		return true
	}
	if days == 0 {
		log.Printf("activity %s: report OK but streak.days=0 (silent drop?)", logfmt.Label(a.UID, a.Nickname))
		return true
	}
	log.Printf("activity %s: streak days=%d", logfmt.Label(a.UID, a.Nickname), days)
	return false
}

// RunKeepaliveNow 立即对所有账号刷新 token；session 死亡的自动禁用。
// 禁用账号默认跳过；若 schedule.include_disabled_in_tasks 打开，禁用号也会续期 token
// （这是轮换用法下把闲置号保持可用的关键），但**不再对已禁用的号重复计数 12153**——
// 它已经是终态，再计一次只会打出一行「— 禁用」的误导日志。
// 12153 禁用走 Pool.NoteSessionDead 的**连续计数**语义：一次刷新失败不再立即杀号，
// 连续 sessionDeadThreshold 次（3 次）才禁用（P0-1：13 个 disabled 号全是历史误判）。
// 刷新成功 → ClearSessionDead 清计数（错误判定的账号有复活路径）。
func (s *Scheduler) RunKeepaliveNow() {
	s.runKeepalive(context.Background(), true)
}

// runKeepalive token 保活遍历，账号间按节流配置限速；
// force=false（定时触发）时按 KeepaliveRenewBefore 跳过尚远未过期的账号，避免对 30 天 token 每天无条件轮换；
// force=true（面板手动触发）始终刷新全部符合条件的账号。
// 重试严格限定在安全窗口内：429 最多重试 2 次、发包前网络错最多补打 1 次，绝不对 5xx/发包后超时/12153/RouteError 重放旧 RT，
// 且每次重试前记录首次失败原因，避免掩盖现场。
func (s *Scheduler) runKeepalive(ctx context.Context, force bool) {
	if !s.keepaliveRunning.CompareAndSwap(false, true) {
		log.Printf("keepalive: 上一轮保活仍在进行中，跳过本次触发")
		return
	}
	defer s.keepaliveRunning.Store(false)
	first := true
	includeDisabled := s.includeDisabledInTasks()
	renewBefore := s.KeepaliveRenewBefore()
	var skipped, attempted int
	for _, st := range s.taskAccounts() {
		if ctx.Err() != nil {
			return
		}
		if st.Disabled && !includeDisabled {
			continue
		}
		if st.ProxyBlocked != "" {
			continue // 代理池拦着（代理不通、在等代理、没绑代理）：请求出不去
		}
		a := s.cfg.Pool.AuthByUID(st.UID)
		if a == nil || a.RefreshTokenValue() == "" {
			continue
		}
		if !force && s.cfg.Upstream.IsRefreshTokenDead(a) {
			continue // 12153 已确认吊销的 RT：定时保活跳过（内部先核对磁盘是否已有外部新凭证）；手动保活 force=true 仍可试
		}
		if !force && renewBefore > 0 && !a.NeedsRefresh(renewBefore) {
			skipped++
			continue
		}
		if !first {
			if !sleepCtx(ctx, s.keepaliveGapDelay()) {
				return
			}
		}
		first = false
		attempted++
		attempt := 0
		label := logfmt.Label(st.UID, st.Nickname)
		if err := retryTaskWithHook(ctx, taskMaxRetries, func(err error) bool {
			attempt++
			if isSoftRateError(err) {
				return true
			}
			return attempt == 1 && isTransientKeepaliveError(err)
		}, func(n int, err error, wait time.Duration) {
			log.Printf("keepalive %s: 第 %d 次刷新失败（%v），%s 后重试", label, n, err, wait)
		}, func() error {
			return s.cfg.Upstream.RefreshToken(a)
		}); err != nil {
			log.Printf("keepalive %s: %v", label, err)
			var ue *upstream.Error
			if errors.As(err, &ue) && ue.Kind == upstream.ErrSessionDead && !st.Disabled {
				if s.cfg.Pool.NoteSessionDeadAuth(a) {
					log.Printf("keepalive %s: 连续 %d 次 12153 session dead — 禁用", label, pool.SessionDeadThreshold())
					s.probeSessionStatus(ctx, a, false)
				}
			}
			continue
		}
		s.cfg.Pool.ClearSessionDead(st.UID) // 刷新成功清误判计数，失败不该累计
		if a.FilePath != "" && !s.cfg.Upstream.HasSavedRefresh(a) {
			if err := a.SaveAtomic(); err != nil {
				log.Printf("keepalive %s save: %v", label, err)
			}
		}
	}
	if skipped > 0 {
		log.Printf("keepalive: 已跳过 %d 个距过期超过 %s 的账号（本次刷新 %d 个）", skipped, renewBefore, attempted)
	}
	if ctx.Err() == nil {
		s.schedMu.Lock()
		providerKeepalive := s.providerKeepalive
		s.schedMu.Unlock()
		if providerKeepalive != nil {
			providerKeepalive(ctx, includeDisabled)
		}
	}
}

// RunBalanceRefreshNow 限并发查询余额并更新池内 credits。
// 账号范围：默认跳过禁用账号；schedule.include_disabled_in_tasks 打开时一并刷新
// （轮换用法下据此判断下一个该启用谁）。注意 ReenableIfCredits 对 disabled 是
// no-op，所以本开关**不会**导致禁用号被自动解冻——它只让已有账号的积分保持新鲜。
// 解冻语义与签到一致（ReenableIfCredits：余额 > 0 的冷却账号自动解冻），
// 不做签到；token 平时不主动刷新，仅在上游返回非 12153 的 401 时由 upstream 按需刷新重试一次。
// 供两类入口复用：后台周期任务（StartBalanceRefresh）与面板手动全量刷新。
func (s *Scheduler) RunBalanceRefreshNow() {
	s.runBalanceRefresh(context.Background(), false)
}

// RefreshBalanceAsync 后台刷新单个账号的余额（本地积分估算跌破保底时由 Pool 的
// credit-low 回调触发）：与周期余额刷新同一套 fetchUserResource + ApplyBalance 口径；
// 跳过已禁用或被代理拦截的账号，同账号在途去重避免叠发；遇 12153 与周期余额刷新同口径计次。
func (s *Scheduler) RefreshBalanceAsync(uid string) {
	if uid == "" || s.cfg.Pool == nil || s.cfg.Upstream == nil {
		return
	}
	st, ok := s.cfg.Pool.Status(uid)
	if !ok || st.Disabled || st.ProxyBlocked != "" {
		return
	}
	a := s.cfg.Pool.AuthByUID(uid)
	if a == nil {
		return
	}
	s.lowRefreshMu.Lock()
	if s.lowRefreshInFlight == nil {
		s.lowRefreshInFlight = make(map[string]bool)
	}
	if s.lowRefreshInFlight[uid] {
		s.lowRefreshMu.Unlock()
		return
	}
	s.lowRefreshInFlight[uid] = true
	s.lowRefreshMu.Unlock()

	s.sessionCtxMu.Lock()
	parent := s.sessionCtx
	s.sessionCtxMu.Unlock()
	if parent == nil {
		parent = context.Background()
	}
	go func() {
		defer func() {
			s.lowRefreshMu.Lock()
			delete(s.lowRefreshInFlight, uid)
			s.lowRefreshMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		defer cancel()
		remain, total, expiring, earliestAt, earliestRemaining, err := s.fetchUserResource(ctx, a, s.ExpiringSoonWindow())
		if err != nil {
			log.Printf("balance low-refresh %s: %v", logfmt.Label(uid, a.Nickname), err)
			if upstream.IsSessionDead(err) && !st.Disabled {
				if s.cfg.Pool.NoteSessionDeadAuth(a) {
					log.Printf("balance low-refresh %s: 连续 %d 次 12153 session dead — 禁用", logfmt.Label(uid, a.Nickname), pool.SessionDeadThreshold())
					s.probeSessionStatus(ctx, a, false)
				}
			}
			return
		}
		s.cfg.Pool.ClearSessionDead(uid)
		s.cfg.Pool.ApplyBalance(uid, remain, total, expiring, earliestAt, earliestRemaining)
	}()
}

// runBalanceRefresh 限制并发数（balanceRefreshConcurrency）查询余额；
// 调度层补 1 次 429 重试（5xx/网络/DNS 重试由 upstream.retryBillingTransient 负责），随 ctx 取消停止新派发。
// paced=true（后台周期刷新）时在账号派发间叠加节流与随机抖动，避免多号瞬间突发打向上游；
// paced=false（面板手动点击「刷新余额」）不额外休眠，保持交互响应。
func (s *Scheduler) runBalanceRefresh(ctx context.Context, paced bool) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, balanceRefreshConcurrency)
	expiringSoon := s.ExpiringSoonWindow()
	includeDisabled := s.includeDisabledInTasks()
	first := true
	for _, st := range s.taskAccounts() {
		if ctx.Err() != nil {
			break
		}
		if st.Disabled && !includeDisabled {
			continue
		}
		if st.ProxyBlocked != "" {
			continue // 代理池拦着（代理不通、在等代理、没绑代理）：请求出不去
		}
		a := s.cfg.Pool.AuthByUID(st.UID)
		if a == nil {
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		if paced && !first {
			if !s.sleepAccountGap(ctx, 0) {
				<-sem
				break
			}
		}
		first = false
		if ctx.Err() != nil {
			<-sem
			break
		}
		wg.Add(1)
		go func(a *auth.Auth, uid string, disabled bool) {
			defer wg.Done()
			defer func() { <-sem }()
			remain, total, expiring, earliestAt, earliestRemaining, err := s.fetchUserResource(ctx, a, expiringSoon)
			if err != nil {
				log.Printf("balance %s: %v", logfmt.Label(uid, a.Nickname), err)
				var ue *upstream.Error
				if errors.As(err, &ue) && ue.Kind == upstream.ErrSessionDead && !disabled {
					if s.cfg.Pool.NoteSessionDeadAuth(a) {
						log.Printf("balance %s: 连续 %d 次 12153 session dead — 禁用", logfmt.Label(uid, a.Nickname), pool.SessionDeadThreshold())
						s.probeSessionStatus(ctx, a, false)
					}
				}
				return
			}
			s.cfg.Pool.ClearSessionDead(uid)
			s.cfg.Pool.ApplyBalance(uid, remain, total, expiring, earliestAt, earliestRemaining)
		}(a, st.UID, st.Disabled)
	}
	wg.Wait()
}

// StartBalanceRefresh 后台周期性余额刷新（独立 ticker goroutine，ctx 取消即停）。
// interval<=0 不启动（schedule.balance_refresh_enabled=false 时 main 不调用即可）。
// 独立于 Run 的小时制排程：余额是分钟级观测量，不值得为它扩展 nextFire 的粒度。
// 运行期可用 SetBalanceInterval 热改间隔（下一轮生效）。
func (s *Scheduler) StartBalanceRefresh(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	s.balanceInterval.Store(int64(interval))
	go func() {
		var logged time.Duration
		for {
			cur := time.Duration(s.balanceInterval.Load())
			if cur != logged {
				log.Printf("scheduler: 余额后台刷新每 %s（暂停中显示 0s）", cur)
				logged = cur
			}
			if cur <= 0 {
				// 被热改暂停：等重排通知（重新启用时唤醒）或退出。
				select {
				case <-ctx.Done():
					return
				case <-s.rearmBalance:
					continue
				}
			}
			timer := time.NewTimer(s.periodicWait(cur))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-s.rearmBalance:
				timer.Stop() // 间隔已变：立刻按新值重算
			case <-timer.C:
				s.runBalanceRefresh(ctx, true)
			}
		}
	}()
}

// SetBalanceInterval 热改余额刷新间隔；<=0 表示暂停循环（面板关闭该开关时）。
func (s *Scheduler) SetBalanceInterval(d time.Duration) {
	if d < 0 {
		d = 0
	}
	s.balanceInterval.Store(int64(d))
	poke(s.rearmBalance)
}
