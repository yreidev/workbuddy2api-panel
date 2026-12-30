// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// Package panel 内嵌式 Web 管理面板：账号池总览、单号运维（解冻/禁用/签到/
// 刷新余额/移除）、浏览器内 OAuth 添加账号（免重启热加载进池）、手动批量
// 签到/保活，以及运行日志环形缓冲（镜像 log 包与 chat 表格日志）。
//
// 设计约束：
//   - 前端源码在 web/（React + HeroUI），构建产物 dist/ 不进版本库，构建时 go:embed 进二进制、
//     与二进制同体部署；没构建前端也能编译，只是页面显示构建指引（见 index.go）；
//   - 鉴权复用网关 api_key（Bearer），与 /v1/* 同一口径；api_key 为空 = 不鉴权
//     （仅本机/私网使用）。面板 HTML 本身无秘密，可匿名加载，密钥只发给 /panel/api/*；
//   - 不改写既有池语义：所有运维操作落到 pool 已有入口（Revive/Disable/Remove...），
//     添加账号走 auth.SaveAtomic + pool.Add，重启后与 auths/ 目录天然对齐。
package panel

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yreidev/workbuddy2api-panel/internal/apikeys"
	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/changelog"
	"github.com/yreidev/workbuddy2api-panel/internal/httpauth"
	"github.com/yreidev/workbuddy2api-panel/internal/livecfg"
	"github.com/yreidev/workbuddy2api-panel/internal/logarchive"
	"github.com/yreidev/workbuddy2api-panel/internal/logfmt"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/providers"
	"github.com/yreidev/workbuddy2api-panel/internal/proxies"
	"github.com/yreidev/workbuddy2api-panel/internal/reqlog"
	"github.com/yreidev/workbuddy2api-panel/internal/scheduler"
	"github.com/yreidev/workbuddy2api-panel/internal/selfupdate"
	"github.com/yreidev/workbuddy2api-panel/internal/targets"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
	"github.com/yreidev/workbuddy2api-panel/internal/usage"
)

// Config 面板依赖（main 装配注入）。
type Config struct {
	Providers *providers.Manager
	Pool      *pool.Pool
	Upstream  *upstream.Client
	Scheduler *scheduler.Scheduler // 手动触发签到/保活；nil 时对应接口返回 501
	AuthDir   string               // OAuth 登录完成后凭证落盘目录
	APIKey    string               // 管理员密钥，空 = 不鉴权（与主服务同语义）；与 Live 同时给出时 Live 优先
	Keys      *apikeys.Store       // 客户端密钥（nil = 密钥接口返回 501）
	RedisMode string               // "upstash" / "noop"，仅观测透出
	Version   string               // 网关版本号（语义化版本，不带 v）

	// ProviderLiveness 与 Handler 创建后装配，nil 时新平台测活返回 501。
	ProviderLiveness func(context.Context, string, string) (providers.LivenessResponse, error)

	// Changelog 内嵌的更新日志原文（docs/CHANGELOG.md），「本次更新」弹窗从这里取条目。
	Changelog string
	// UpdateURL 更新检查读取的远端更新日志地址；空 = GitHub 上 main 分支的 docs/CHANGELOG.md（测试可替换）。
	UpdateURL string
	// AnnouncementURLs 公告源地址列表（按序主备回退）；空 = GitHub Raw + jsDelivr 镜像（测试可替换）。
	AnnouncementURLs []string
	// Updater 一键更新（下载新版到数据目录并原地重启）；nil = 面板不提供一键更新。
	Updater *selfupdate.Updater

	// Live 运行期可变配置（在线改配置立即生效）。
	Live *livecfg.Holder

	// ConfigPath config.json 路径与加载器（配置页读写用）。
	// LoadConfig 返回解析后的配置对象（前端展示/校验用，具体类型由 main 注入的闭包决定）；
	// nil 时配置页返回 501。
	ConfigPath string
	LoadConfig func() (any, error)
	// SaveConfig 校验并落盘配置，返回需要重启才能生效的字段列表；随后由 main 注入的
	// ApplyConfig 闭包完成热生效（池参数/排程/密钥/脱敏）。error 时配置不写盘。
	SaveConfig func(raw []byte) (restartRequired []string, err error)
	// SaveUpdateChannel 轻量保存 panel.update_channel 并热更新 live 快照，不触动其他运行期配置。
	SaveUpdateChannel func(channel string) error

	// StickyCount 返回粘性会话绑定数；nil 时报告 0。
	StickyCount  func() int
	StickyCounts func() map[string]int
	StickyLimit  func() int

	// Usage 逐请求用量记录器（nil = 用量接口返回 501）。
	Usage *usage.Recorder
	// RequestLog 请求指标与归档（nil = 对应接口返回 501）。
	RequestLog *reqlog.Recorder
	// TaskLog / SystemLog 运行日志里任务、系统两个频道的留存归档：每行入环后按频道落盘，
	// 按时间范围查历史、日志留存的占用与清空都读这里（nil = 这个频道不落盘）。
	TaskLog   *logarchive.Store
	SystemLog *logarchive.Store
	// CreditLog 积分获取流水的留存（签到、领奖等领到的积分逐笔落盘，见 upstream.Earning）：
	// 积分获取页、日志留存的占用与清空读这里（nil = 积分获取接口返回 501）。
	CreditLog *logarchive.Store

	// ProbeFile 模型输出上限探测结果文件（scripts/probe_max_tokens.py --panel-out
	// 写入；空或文件不存在 = model_probes 端点返回空集，面板不显示任何实测标注）。
	// 只读展示：网关不解析、不依赖其内容做任何路由/出站决策。
	ProbeFile string

	// Proxies 代理池（按号代理，见 proxies.go）。nil = 代理接口返回 501，加号、删号、导出凭证照旧不碰代理。
	Proxies *proxies.Registry
}

// Panel 管理面板 handler。挂载方式：外层 mux Handle("/panel/", panel)，
// 本 mux 的 pattern 均带 /panel 前缀（外层不做前缀剥离）。
type Panel struct {
	cfg     Config
	mux     *http.ServeMux
	started time.Time
	logs    *Ring

	// logins 进行中的 OAuth 设备授权会话（state → 会话信息）。
	// poll 成功或超时（loginTTL）后剔除；面板常驻进程，容量天然有界。
	loginMu sync.Mutex
	logins  map[string]loginSession

	// taskMu/taskLocks 一键完成任务的 per-account 互斥：同一账号的任务动作
	// （单任务 / 全量）同时只允许一条在跑。重复点击直接返回 409"仍在执行"，
	// 而不是并发跑两遍浪费上游请求（动作虽幂等，expert 系每遍含 8 次真实对话）。
	// 不同账号之间不互斥（并行照旧）。TryLock 语义，锁条目常驻（账号数有界）。
	taskMu    sync.Mutex
	taskLocks map[string]*sync.Mutex

	// 任务中心执行队列（taskcenter.go）。
	queueOnce sync.Once
	q         *queueState

	// assets 前端产物（dist/ 之内）。默认是 go:embed 的那份，测试可替换成合成的文件系统。
	// gzipped 是按文件名缓存的压缩结果（index.go）。
	assets  fs.FS
	gzipped sync.Map

	// releases 内嵌更新日志的解析结果；upd 后台更新检查的最近结果（update.go）。
	releases []changelog.Release
	upd      updateState
	// ann 后台官方公告拉取的最近结果（announcements.go）。
	ann announcementState
}

// tryLockAccount 尝试锁定账号的任务执行；已在执行返回 false。
func (p *Panel) tryLockAccount(uid string) bool {
	p.taskMu.Lock()
	if p.taskLocks == nil {
		p.taskLocks = make(map[string]*sync.Mutex)
	}
	mu := p.taskLocks[uid]
	if mu == nil {
		mu = &sync.Mutex{}
		p.taskLocks[uid] = mu
	}
	p.taskMu.Unlock()
	return mu.TryLock()
}

// unlockAccount 释放账号任务锁（与 tryLockAccount 配对）。
func (p *Panel) unlockAccount(uid string) {
	p.taskMu.Lock()
	mu := p.taskLocks[uid]
	p.taskMu.Unlock()
	if mu != nil {
		mu.Unlock()
	}
}

// loginTTL 授权 URL 的最长有效期：超时的 state 直接回收，
// 防止"开了添加账号弹窗就走开"的会话永久滞留。
const loginTTL = 15 * time.Minute

// loginSession 进行中的 OAuth 会话：创建时刻 + realm（cn/global，用于落盘与端点切换）。
type loginSession struct {
	target  *auth.Auth // 重新登录绑定原账号，普通添加为 nil
	created time.Time
	realm   string              // "cn" / "global"，缺省 cn
	trace   upstream.LoginTrace // 这次登录的链路（发起授权时生成，轮询、取账号沿用）
	// pool 选的代理池（空 = 默认池，proxies.NoPool = 不绑）；hold、proxy 登录在池里占的位子和代理
	// （登录请求走这个代理，新号也绑在它上面）。没装代理池时都为空。
	pool, hold, proxy string
}

// New 构建面板。
func New(cfg Config) *Panel {
	if cfg.RedisMode == "" {
		cfg.RedisMode = "noop"
	}
	p := &Panel{
		cfg:      cfg,
		mux:      http.NewServeMux(),
		started:  time.Now(),
		logs:     NewRing(500),
		logins:   map[string]loginSession{},
		assets:   embeddedDist(),
		releases: changelog.Parse(cfg.Changelog),
	}
	if cfg.TaskLog != nil || cfg.SystemLog != nil {
		p.logs.SetSink(p.archiveLogLine)
	}
	p.routes()
	return p
}

// Logs 返回日志环形缓冲（main 经 MultiWriter 镜像 log 与 chat 表格日志进来）。
func (p *Panel) Logs() *Ring { return p.logs }

func (p *Panel) routes() {
	p.mux.HandleFunc("GET /panel/{$}", p.index)
	for _, name := range rootFiles {
		p.mux.HandleFunc("GET /panel/"+name, p.rootFile(name))
	}
	p.mux.HandleFunc("GET /panel/assets/{file}", p.asset)
	p.mux.HandleFunc("GET /panel/api/overview", p.withAuth(p.overview))
	p.mux.HandleFunc("GET /panel/api/version", p.withAuth(p.version))
	p.mux.HandleFunc("POST /panel/api/version/check", p.withAuth(p.versionCheck))
	p.mux.HandleFunc("POST /panel/api/version/channel", p.withAuth(p.versionChannel))
	p.mux.HandleFunc("GET /panel/api/announcements", p.withAuth(p.announcements))
	p.mux.HandleFunc("POST /panel/api/announcements/check", p.withAuth(p.announcementsCheck))
	p.mux.HandleFunc("POST /panel/api/update", p.withAuth(p.selfUpdate))
	p.mux.HandleFunc("POST /panel/api/update/rollback", p.withAuth(p.selfUpdateRollback))
	p.mux.HandleFunc("GET /panel/api/logs", p.withAuth(p.logsHandler))
	p.mux.HandleFunc("GET /panel/api/logs/archive", p.withAuth(p.logsArchive))
	p.mux.HandleFunc("GET /panel/api/log_storage", p.withAuth(p.logStorage))
	p.mux.HandleFunc("POST /panel/api/log_storage/{kind}/clear", p.withAuth(p.logStorageClear))
	p.mux.HandleFunc("GET /panel/api/request_metrics", p.withAuth(p.requestMetrics))
	p.mux.HandleFunc("GET /panel/api/request_logs", p.withAuth(p.requestLogs))
	p.mux.HandleFunc("GET /panel/api/credit_log", p.withAuth(p.creditLog))
	p.mux.HandleFunc("GET /panel/api/models", p.withAuth(p.models))
	p.mux.HandleFunc("GET /panel/api/device_token", p.withAuth(p.deviceTokenStatus))
	p.mux.HandleFunc("POST /panel/api/device_token/refresh", p.withAuth(p.deviceTokenRefresh))
	p.mux.HandleFunc("PUT /panel/api/device_token", p.withAuth(p.deviceTokenPush))
	p.mux.HandleFunc("DELETE /panel/api/device_token", p.withAuth(p.deviceTokenDelete))
	p.mux.HandleFunc("GET /panel/api/accounts/{uid}/device_token", p.withAuth(p.accountDeviceTokenStatus))
	p.mux.HandleFunc("PUT /panel/api/accounts/{uid}/device_token", p.withAuth(p.accountDeviceTokenPush))
	p.mux.HandleFunc("DELETE /panel/api/accounts/{uid}/device_token", p.withAuth(p.accountDeviceTokenDelete))
	p.mux.HandleFunc("POST /panel/api/login/start", p.withAuth(p.loginStart))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/relogin", p.withAuth(p.loginStart))
	p.mux.HandleFunc("GET /panel/api/login/poll", p.withAuth(p.loginPoll))
	p.mux.HandleFunc("GET /panel/api/login/regions", p.withAuth(p.loginRegions))
	p.mux.HandleFunc("POST /panel/api/import", p.withAuth(p.importAccounts))
	p.mux.HandleFunc("POST /panel/api/import/cockpit", p.withAuth(p.importAccounts)) // 旧路径，外部脚本可能还在用
	p.mux.HandleFunc("POST /panel/api/accounts/export", p.withAuth(p.accountsExport))
	p.mux.HandleFunc("POST /panel/api/accounts/batch", p.withAuth(p.accountsBatch))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/revive", p.withAuth(p.accountAction("revive")))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/disable", p.withAuth(p.accountAction("disable")))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/pause", p.withAuth(p.accountAction("pause")))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/resume", p.withAuth(p.accountAction("resume")))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/note", p.withAuth(p.accountNote))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/blocked_models", p.withAuth(p.accountBlockedModels))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/groups", p.withAuth(p.accountGroups))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/priority", p.withAuth(p.accountPriority))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/credit_floor", p.withAuth(p.accountCreditFloor))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/sticky_limit", p.withAuth(p.accountStickyLimit))
	p.mux.HandleFunc("GET /panel/api/groups", p.withAuth(p.groupsList))
	p.mux.HandleFunc("POST /panel/api/groups", p.withAuth(p.groupCreate))
	p.mux.HandleFunc("POST /panel/api/groups/{id}", p.withAuth(p.groupUpdate))
	p.mux.HandleFunc("POST /panel/api/groups/{id}/delete", p.withAuth(p.groupDelete))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/checkin", p.withAuth(p.accountCheckin))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/balance", p.withAuth(p.accountBalance))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/remove", p.withAuth(p.accountAction("remove")))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/liveness", p.withAuth(p.accountLiveness))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/session_status", p.withAuth(p.accountSessionStatus))
	p.mux.HandleFunc("GET /panel/api/accounts/{uid}/tasks", p.withAuth(p.accountTasks))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/tasks/accept", p.withAuth(p.accountTaskAccept))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/tasks/accept_all", p.withAuth(p.taskAcceptAll))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/tasks/claim", p.withAuth(p.accountTaskClaim))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/tasks/auto", p.withAuth(p.accountTaskAuto))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/tasks/auto_all", p.withAuth(p.accountTaskAutoAll))
	p.mux.HandleFunc("POST /panel/api/accounts/{uid}/compensation/claim", p.withAuth(p.accountCompensationClaim))
	p.mux.HandleFunc("GET /panel/api/compensation", p.withAuth(p.compensationStatus))
	p.mux.HandleFunc("POST /panel/api/compensation/claim_all", p.withAuth(p.compensationClaimAll))
	p.mux.HandleFunc("POST /panel/api/tasks/scan_all", p.withAuth(p.tasksScanAll))
	p.mux.HandleFunc("POST /panel/api/tasks/run_queue", p.withAuth(p.tasksRunQueue))
	p.mux.HandleFunc("GET /panel/api/tasks/queue", p.withAuth(p.tasksQueueStatus))
	p.mux.HandleFunc("GET /panel/api/school/vouchers", p.withAuth(p.schoolVouchers))
	p.mux.HandleFunc("POST /panel/api/checkin_all", p.withAuth(p.checkinAll))
	p.mux.HandleFunc("POST /panel/api/travel_all", p.withAuth(p.travelAll))
	p.mux.HandleFunc("POST /panel/api/liveness_all", p.withAuth(p.livenessAll))
	p.mux.HandleFunc("POST /panel/api/activity_all", p.withAuth(p.activityAll))
	p.mux.HandleFunc("POST /panel/api/keepalive_all", p.withAuth(p.keepaliveAll))
	p.mux.HandleFunc("POST /panel/api/balance_all", p.withAuth(p.balanceAll))
	p.mux.HandleFunc("GET /panel/api/packages", p.withAuth(p.packages))
	p.mux.HandleFunc("GET /panel/api/usage", p.withAuth(p.usage))
	p.mux.HandleFunc("POST /panel/api/usage/save", p.withAuth(p.usageSave))
	p.mux.HandleFunc("GET /panel/api/model_probes", p.withAuth(p.modelProbes))
	p.mux.HandleFunc("GET /panel/api/config", p.withAuth(p.getConfig))
	p.registerProviderRoutes()
	p.mux.HandleFunc("GET /panel/api/keys", p.withAuth(p.keysList))
	p.mux.HandleFunc("POST /panel/api/keys", p.withAuth(p.keyCreate))
	p.mux.HandleFunc("POST /panel/api/keys/{id}", p.withAuth(p.keyUpdate))
	p.mux.HandleFunc("POST /panel/api/keys/{id}/regenerate", p.withAuth(p.keyRegenerate))
	p.mux.HandleFunc("POST /panel/api/keys/{id}/delete", p.withAuth(p.keyDelete))
	p.mux.HandleFunc("POST /panel/api/config", p.withAuth(p.saveConfig))
	p.mux.HandleFunc("GET /panel/api/proxies", p.withAuth(p.proxiesList))
	p.mux.HandleFunc("POST /panel/api/proxies/preview", p.withAuth(p.proxiesPreview))
	p.mux.HandleFunc("POST /panel/api/proxies/import", p.withAuth(p.proxiesImport))
	p.mux.HandleFunc("GET /panel/api/proxies/export", p.withAuth(p.proxiesExport))
	p.mux.HandleFunc("POST /panel/api/proxies/test_all", p.withAuth(p.proxiesTestAll))
	p.mux.HandleFunc("POST /panel/api/proxies/scheme", p.withAuth(p.proxiesSwitchScheme))
	p.mux.HandleFunc("POST /panel/api/proxies/delete", p.withAuth(p.proxiesDelete))
	p.mux.HandleFunc("POST /panel/api/proxies/delete_unavailable", p.withAuth(p.proxiesDeleteUnavailable))
	p.mux.HandleFunc("POST /panel/api/proxies/settings", p.withAuth(p.proxiesSettings))
	p.mux.HandleFunc("POST /panel/api/proxies/bind", p.withAuth(p.proxiesBind))
	p.mux.HandleFunc("POST /panel/api/proxies/{id}", p.withAuth(p.proxyUpdate))
	p.mux.HandleFunc("POST /panel/api/proxies/{id}/test", p.withAuth(p.proxyTest))
	p.mux.HandleFunc("POST /panel/api/proxy_pools", p.withAuth(p.proxyPoolCreate))
	p.mux.HandleFunc("POST /panel/api/proxy_pools/{id}", p.withAuth(p.proxyPoolUpdate))
	p.mux.HandleFunc("POST /panel/api/proxy_pools/{id}/delete", p.withAuth(p.proxyPoolDelete))
	p.mux.HandleFunc("POST /panel/api/proxy_pools/{id}/rebalance", p.withAuth(p.proxyPoolRebalance))
}

// ServeHTTP 统一入口：先写安全响应头再分发，保证页面、静态资源、API
// 与 401 错误响应全都带上（API 也可能在浏览器里被直接打开）。
func (p *Panel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)
	p.mux.ServeHTTP(w, r)
}

// withAuth 与 server 包同口径的 Bearer 鉴权（经 httpauth 常量时间比较）；
// api_key 为空时放行。密钥经 livecfg 快照读取：面板里改了 api_key，下一个请求
// 即用新值（无需重启）。
func (p *Panel) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !httpauth.VerifyBearer(r, p.apiKey()) {
			writeErr(w, http.StatusUnauthorized, "invalid_api_key")
			return
		}
		next(w, r)
	}
}

// apiKey 当前生效密钥（Live 优先，回落静态字段）。
func (p *Panel) apiKey() string {
	if p.cfg.Live != nil {
		return p.cfg.Live.Load().APIKey
	}
	return p.cfg.APIKey
}

// checkinOnAdd 返回添加 / 导入账号后是否立即尝试签到（默认 false，交由定时签到错峰）。
func (p *Panel) checkinOnAdd() bool {
	return p.cfg.Live != nil && p.cfg.Live.Load().CheckinOnAdd
}

// expiringSoonWindow 返回调度器当前生效的快过期路由窗口；测试面板无调度器时返回 0。
func (p *Panel) expiringSoonWindow() time.Duration {
	if p.cfg.Scheduler == nil {
		return 0
	}
	return p.cfg.Scheduler.ExpiringSoonWindow()
}

// ---------------------------------------------------------------------------
// 只读接口
// ---------------------------------------------------------------------------

// overview 总览：池计数 + 每账号状态 + 面板元信息。
func (p *Panel) overview(w http.ResponseWriter, r *http.Request) {
	// 用 WithPaused 而不是 CountsDetailed：后者把暂停号并进 disabled（/status 的
	// 「不可用」口径），而概况卡片要分开展示（issue #125）；被代理池拦着的号也单独计（proxy_blocked）。
	total, healthy, cooling, disabled, paused, proxyBlocked, inFlightFull := p.cfg.Pool.CountsDetailedWithPaused()
	sticky := 0
	if p.cfg.StickyCount != nil {
		sticky = p.cfg.StickyCount()
	}
	stickyMax := 0
	if p.cfg.StickyLimit != nil {
		stickyMax = p.cfg.StickyLimit()
	}
	accounts := p.cfg.Pool.List()
	if p.cfg.StickyCounts != nil {
		if counts := p.cfg.StickyCounts(); len(counts) > 0 {
			for i := range accounts {
				accounts[i].StickySessions = counts[accounts[i].UID]
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":                p.cfg.Version,
		"uptime_sec":             int(time.Since(p.started).Seconds()),
		"auth_required":          p.apiKey() != "",
		"redis_mode":             p.cfg.RedisMode,
		"sticky_sessions":        sticky,
		"sticky_enabled":         p.cfg.StickyCounts != nil,
		"sticky_max_per_account": stickyMax,
		"credit_floor":           p.cfg.Pool.CreditFloor(),
		"total":                  total,
		"healthy":                healthy,
		"cooling":                cooling,
		"disabled":               disabled,
		"paused":                 paused,
		"proxy_blocked":          proxyBlocked,
		"in_flight_full":         inFlightFull,
		"accounts":               accounts,
		// model_locks 模型级限流全清单（哪些模型不能用、锁了几个号、还要锁多久）：
		// 与 accounts 的账号池视图互补，前端「模型锁池」表直接渲染。无锁时为 null。
		"model_locks": p.cfg.Pool.ModelLockView(),
		// proxies 代理池的概况（总览的提醒、账号池卡片上的代理），没装代理池时为 null。
		"proxies": p.proxyOverview(),
	})
}

// proxyOverview 总览里代理池的部分：有没有用代理池、要提醒的数、每个号的代理情况。
func (p *Panel) proxyOverview() map[string]any {
	if p.cfg.Proxies == nil {
		return nil
	}
	v, accounts := p.proxyAccountsAndView()
	return map[string]any{
		"pools":         len(v.Pools),
		"proxies":       len(v.Proxies),
		"require_bound": v.Settings.RequireBound,
		"warnings":      v.Warnings,
		"accounts":      accounts,
	}
}

// logsHandler 返回日志环形缓冲快照（时间升序，含频道标记 chat/task/sys）。
func (p *Panel) logsHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"entries": p.logs.Snapshot()})
}

// requestMetrics 返回进程内请求指标、最近 100 条与归档状态。
func (p *Panel) requestMetrics(w http.ResponseWriter, r *http.Request) {
	if p.cfg.RequestLog == nil {
		writeErr(w, http.StatusNotImplemented, "request logger not available")
		return
	}
	writeJSON(w, http.StatusOK, p.cfg.RequestLog.Snapshot())
}

// requestLogs 从 JSONL 归档读取最近请求；limit 默认 200、最大 1000。
// 支持按 outcome/account/model/client_ip/user_agent 过滤（字符串字段为包含匹配）
// 与 from/to 时间区间（闭区间，unix 秒或 RFC3339）——面板「运行日志」的筛选框、
// 来源查询与「今天 / 自定义区间」都走这里。
func (p *Panel) requestLogs(w http.ResponseWriter, r *http.Request) {
	if p.cfg.RequestLog == nil {
		writeErr(w, http.StatusNotImplemented, "request logger not available")
		return
	}
	limit := 200
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 1000 {
		limit = 1000
	}
	q := r.URL.Query()
	rows, err := p.cfg.RequestLog.ReadArchive(limit, reqlog.Filter{
		Outcome:   q.Get("outcome"),
		Account:   q.Get("account"),
		Model:     q.Get("model"),
		ClientIP:  q.Get("client_ip"),
		UserAgent: q.Get("user_agent"),
		APIKey:    q.Get("api_key"),
		From:      parseTimeParam(q.Get("from")),
		To:        parseTimeParam(q.Get("to")),
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 空结果回 []（而不是 JSON null）：前端把 null 与"归档关闭"混在一起会走错分支，
	// 显示成不满足筛选条件的最近请求。
	if rows == nil {
		rows = []reqlog.Event{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": rows, "limit": limit})
}

// models 实时查询上游模型列表与 reasoning 实际档位（直连上游，不读路由层 1h 缓存）：
// 回答"该模型到底支持哪几档思考"。顺带刷新 client 的 effort 降级能力缓存。
// 与 /v1/models 同口径的双域输出：CN 域模型加 "cn:" 前缀、global 域加 "global:" 前缀
// （gateway 路由协议，前端显示的 id 就是调用时要填的完整 model 值）。
// 各域独立探测、独立容错：某域无可用账号则整域跳过；两域全空时才报错
// （有错误明细回 502，一个账号都没有回 503）。
func (p *Panel) models(w http.ResponseWriter, r *http.Request) {
	out := make([]map[string]any, 0)
	var fetchErrs []string

	// CN 域：有可用 CN 账号才查；优先用个人号拉，遇 12153 时立即隔离并切换其他可用账号。
	const maxCatalogAttempts = 3
	if uids := p.cfg.Pool.CatalogUIDsForRealm("cn"); len(uids) > 0 {
		attempts := 0
		var lastErr error
		var okCN bool
		for _, uid := range uids {
			if attempts >= maxCatalogAttempts {
				break
			}
			acct := p.cfg.Pool.AuthByUID(uid)
			if acct == nil {
				continue
			}
			attempts++
			infos, err := p.cfg.Upstream.FetchModels(acct)
			if err == nil {
				p.cfg.Pool.ClearSessionDead(uid)
				for _, mi := range infos {
					out = append(out, panelModelEntry("cn", mi, mi.Efforts, mi.DefaultEffort, p.cfg.Upstream.HTTP))
				}
				okCN = true
				break
			}
			lastErr = err
			if upstream.IsSessionDead(err) {
				if p.cfg.Pool.DisableAuth(acct, "refresh session dead") {
					log.Printf("WARN: [panel] /panel/api/models: CN 账号 %s 刷新返回 12153，已禁用并切换其他账号重试", logfmt.Label(acct.UID, acct.Nickname))
					if p.cfg.Scheduler != nil {
						p.cfg.Scheduler.ProbeSessionStatusAsync(acct)
					}
				}
				continue
			}
			if upstream.IsRouteError(err) {
				continue
			}
			break
		}
		if !okCN && lastErr != nil {
			fetchErrs = append(fetchErrs, "cn: "+lastErr.Error())
		}
	}
	// 企业专属模型：只有池里企业号自己的目录里有，请求只派给这些企业号。
	for _, mi := range p.cfg.Upstream.EnterpriseOnlyModels("cn") {
		entry := panelModelEntry("cn", mi, mi.Efforts, mi.DefaultEffort, p.cfg.Upstream.HTTP)
		entry["enterprise_only"] = true
		entry["is_default"] = false // 企业目录的默认模型不是池子的默认，免得出现两个默认（与 /v1/models 一致）
		out = append(out, entry)
	}

	// global 域：路由开关开且有可用 global 账号才查（独立目录端点，FetchGlobalModelInfosWithErr；
	// Upstream.GlobalEnabled 是探测侧同一道闸，与 main 装配的 config global.enabled 一致）。
	if p.cfg.Upstream.GlobalEnabled {
		if uids := p.cfg.Pool.CatalogUIDsForRealm("global"); len(uids) > 0 {
			attempts := 0
			var okGlobal bool
			for _, uid := range uids {
				if attempts >= maxCatalogAttempts {
					break
				}
				acct := p.cfg.Pool.AuthByUID(uid)
				if acct == nil {
					continue
				}
				attempts++
				infos, err := p.cfg.Upstream.FetchGlobalModelInfosWithErr(acct)
				if err == nil && len(infos) > 0 {
					p.cfg.Pool.ClearSessionDead(uid)
					efforts, defaults := p.cfg.Upstream.GlobalEffortSnapshot()
					for _, mi := range infos {
						out = append(out, panelModelEntry("global", mi, efforts[mi.ID], defaults[mi.ID], p.cfg.Upstream.HTTP))
					}
					okGlobal = true
					break
				}
				if upstream.IsSessionDead(err) {
					if p.cfg.Pool.DisableAuth(acct, "refresh session dead") {
						log.Printf("WARN: [panel] /panel/api/models: global 账号 %s 刷新返回 12153，已禁用并切换其他账号重试", logfmt.Label(acct.UID, acct.Nickname))
						if p.cfg.Scheduler != nil {
							p.cfg.Scheduler.ProbeSessionStatusAsync(acct)
						}
					}
					continue
				}
				if upstream.IsRouteError(err) {
					continue
				}
				break
			}
			if !okGlobal && attempts > 0 {
				fetchErrs = append(fetchErrs, "global: 上游未返回可用模型")
			}
		}
	}

	platformModels, platformErrors := p.cfg.Providers.CatalogDetails(r.Context(), nil, true)
	for _, pm := range platformModels {
		if efforts, ok := pm["reasoning_supported_efforts"]; ok {
			pm["supported_efforts"] = efforts
		}
		if def, ok := pm["reasoning_default_effort"]; ok {
			pm["default_effort"] = def
		}
	}
	out = append(out, platformModels...)
	fetchErrs = append(fetchErrs, platformErrors...)
	if len(out) == 0 {
		if len(fetchErrs) > 0 {
			writeErr(w, http.StatusBadGateway, "fetch models: "+strings.Join(fetchErrs, "; "))
			return
		}
		writeErr(w, http.StatusServiceUnavailable, "没有可用账号：请先在面板添加账号再查询")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "models": out, "warnings": fetchErrs})
}

// panelModelEntry 构造单个模型条目（两域共用）：id 带 realm 前缀（调用值即显示值），
// context_length / max_output_tokens 走四级查找链，effort 档位按 realm 域取
// EffortListing（远端权威 ∪ 静态兜底表）——与 /v1/models 同一口径，两侧不再漂移。
func panelModelEntry(realm string, mi upstream.ModelInfo, remoteEfforts []string, remoteDefault string, httpc *http.Client) map[string]any {
	entry := map[string]any{
		"target":               "workbuddy:" + realm,
		"id":                   realm + ":" + mi.ID,
		"name":                 mi.Name,
		"default_effort":       mi.DefaultEffort,
		"supported_efforts":    mi.Efforts,
		"can_disable_thinking": mi.CanDisableThinking,
		"supports_reasoning":   mi.SupportsReasoning,
		"supports_images":      mi.SupportsImages,
		"credits":              mi.Credits,
		"description":          mi.Description,
		"tags":                 mi.Tags,
		"vendor":               mi.Vendor,
		"is_default":           mi.IsDefault,
		"supports_tool_call":   mi.SupportsToolCall,
		"only_reasoning":       mi.OnlyReasoning,
		"reasoning_effort":     mi.ReasoningEffort,
		"reasoning_summary":    mi.ReasoningSummary,
	}
	// 限时优惠（modelPromotions）：credits 是牌价，promo_* 是当前生效折扣
	//（WorkBuddy 客户端显示的就是这个生效价）。前端据此显示「生效价+标签+划线牌价」。
	if mi.PromoFactor != nil {
		entry["promo_factor"] = *mi.PromoFactor
		entry["promo_credits"] = mi.PromoCredits
	}
	if mi.PromoLabel != "" {
		entry["promo_label"] = mi.PromoLabel
	}
	if mi.PromoNote != "" {
		entry["promo_note"] = mi.PromoNote
	}
	if mi.MaxAllowedSize > 0 {
		entry["max_allowed_size"] = mi.MaxAllowedSize
	}
	entry["context_length"] = upstream.ContextWindowListingV4(mi.ID, mi.ContextWindow, httpc)
	if mo, ok := upstream.MaxOutputTokensListingV4(mi.ID, mi.MaxTokens, httpc); ok {
		entry["max_output_tokens"] = mo
	}
	if efforts, def := upstream.EffortListing(realm, mi.ID, remoteEfforts, remoteDefault); efforts != nil {
		entry["supported_efforts"] = efforts
		if def != "" {
			entry["default_effort"] = def
		}
	}
	return entry
}

// modelProbes 返回模型输出上限的探测结果（scripts/probe_max_tokens.py --panel-out
// 写入的契约文件），供前端在「模型与档位」的实测列做风险标注。
//
// 设计边界：纯只读透传——文件缺失/未配置返回空集（面板退化为无标注，与历史行为
// 一致），网关自身不解析字段语义、不据此做任何路由或出站决策；上游改了限制后
// 重跑一次工具、下次查询即刷新，无需重启网关。
func (p *Panel) modelProbes(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"probes": map[string]json.RawMessage{}, "exists": false}
	if p.cfg.ProbeFile == "" {
		writeJSON(w, http.StatusOK, out)
		return
	}
	raw, err := os.ReadFile(p.cfg.ProbeFile)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, out)
			return
		}
		writeErr(w, http.StatusInternalServerError, "read probes: "+err.Error())
		return
	}
	var f struct {
		Version int                        `json:"version"`
		Probes  map[string]json.RawMessage `json:"probes"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		writeErr(w, http.StatusBadGateway, "parse probes: "+err.Error())
		return
	}
	if f.Probes == nil {
		f.Probes = map[string]json.RawMessage{}
	}
	out["probes"] = f.Probes
	out["exists"] = true
	if fi, err := os.Stat(p.cfg.ProbeFile); err == nil {
		out["updated_at"] = fi.ModTime().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------------------------------------------------------------------------
// 账号运维
// ---------------------------------------------------------------------------

// noteMaxRunes 账号备注最长几个字。
const noteMaxRunes = 40

// accountNote 改账号备注（只在面板上显示）：请求体 {"note": "..."}，去掉首尾空白后存进号池状态，空串清除。
func (p *Panel) accountNote(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	var body struct {
		Note *string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Note == nil {
		writeErr(w, http.StatusBadRequest, "请求体要有 note 字段")
		return
	}
	note := strings.TrimSpace(*body.Note)
	if strings.IndexFunc(note, unicode.IsControl) >= 0 {
		writeErr(w, http.StatusBadRequest, "备注不能有换行或控制字符")
		return
	}
	if utf8.RuneCountInString(note) > noteMaxRunes {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("备注最多 %d 个字", noteMaxRunes))
		return
	}
	if !p.cfg.Pool.SetNote(uid, note) {
		writeErr(w, http.StatusNotFound, "account not found")
		return
	}
	// 备注是使用者随手写的，可能有手机号之类，日志里不记内容。
	if note == "" {
		log.Printf("panel: note uid=%s 清除了备注", uid)
	} else {
		log.Printf("panel: note uid=%s 改了备注", uid)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "note": note})
}

// accountCheckin 单号签到：DailyCheckin + 余额查询解冻（已签到等业务错误不阻塞余额刷新），
// 与 scheduler.RunCheckinNow 的单号语义一致。
func (p *Panel) accountCheckin(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	a := p.cfg.Pool.AuthByUID(uid)
	if a == nil {
		writeErr(w, http.StatusNotFound, "account not found")
		return
	}
	checkinMsg := ""
	checkinDone := false
	// 企业版无签到体系（上游 400 code 10001「企业账号不支持该操作」）：不发起该调用，
	// 端点退化为「刷新额度」——企业额度走 get-enterprise-user-usage 口径（见 upstream）。
	// 国际版个人号自桌面端 5.12.5 起开放每日签到（DisableCheckin=false），与国内版共用签到端点。
	// 前端对企业号不渲染「签到」按钮；此处是 API 侧防御（外部脚本/旧缓存前端仍可能调用）。
	if a.IsEnterprise() {
		checkinMsg = "企业账号无签到体系（已跳过签到，仅刷新额度）"
	} else if err := p.cfg.Upstream.DailyCheckin(a); err != nil {
		checkinMsg = err.Error() // "今天已签到"等业务错误照常查余额
		// 幂等拒绝同样是「今日已签」，标记后按钮显示「已签」。
		if upstream.IsAlreadyCheckin(err) {
			p.cfg.Pool.NoteCheckinDone(uid)
			checkinDone = true
		}
	} else {
		p.cfg.Pool.NoteCheckinDone(uid)
		checkinDone = true
	}
	resp := map[string]any{"ok": true, "checkin_done": checkinDone}
	if a.IsEnterprise() {
		resp["enterprise"] = true
	}
	if checkinMsg != "" {
		resp["checkin_message"] = checkinMsg
	}
	remain, total, expiring, earliestAt, earliestRemaining, err := p.cfg.Upstream.UserResourceDetailedWithExpiry(a, p.expiringSoonWindow())
	if err != nil {
		resp["balance_error"] = err.Error()
		writeJSON(w, http.StatusOK, resp)
		return
	}
	p.cfg.Pool.ReenableIfCredits(uid, remain, total)
	p.cfg.Pool.SetCreditsDetailed(uid, remain, total, expiring, earliestAt, earliestRemaining)
	resp["credits"] = remain
	resp["credits_total"] = total
	log.Printf("panel: checkin uid=%s msg=%q credits=%d/%d", uid, checkinMsg, remain, total)
	writeJSON(w, http.StatusOK, resp)
}

// accountBalance 单号余额刷新：更新余额与到期快照，不触碰冷却状态。
func (p *Panel) accountBalance(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	a := p.cfg.Pool.AuthByUID(uid)
	if a == nil {
		writeErr(w, http.StatusNotFound, "account not found")
		return
	}
	remain, total, expiring, earliestAt, earliestRemaining, err := p.cfg.Upstream.UserResourceDetailedWithExpiry(a, p.expiringSoonWindow())
	if err != nil {
		writeErr(w, http.StatusBadGateway, "user resource: "+err.Error())
		return
	}
	p.cfg.Pool.SetCreditsDetailed(uid, remain, total, expiring, earliestAt, earliestRemaining)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "credits": remain, "credits_total": total})
}

// accountSessionStatus 单号只读探测 GET /v2/plugin/auth/sessions/status，返回服务端会话吊销详情并同步池状态。
func (p *Panel) accountSessionStatus(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	a := p.cfg.Pool.AuthByUID(uid)
	if a == nil {
		writeErr(w, http.StatusNotFound, "account not found")
		return
	}
	res, err := p.cfg.Upstream.CheckSessionStatus(r.Context(), a)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "session status: "+err.Error())
		return
	}
	var revoked *pool.SessionRevokedInfo
	if res.Revoked {
		info := pool.SessionRevokedInfo{
			Reason:    res.Reason,
			Title:     res.Title,
			Content:   res.Content,
			RevokedAt: res.RevokedAt,
			CheckedAt: time.Now().UTC(),
		}
		p.cfg.Pool.RecordSessionRevoked(a, info)
		revoked = &info
	} else if res.HTTPStatus >= 200 && res.HTTPStatus < 300 {
		p.cfg.Pool.ClearSessionRevoked(uid)
	}
	resp := map[string]any{
		"ok":     true,
		"status": res,
	}
	if revoked != nil {
		resp["session_revoked"] = revoked
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---------------------------------------------------------------------------
// 批量任务
// ---------------------------------------------------------------------------

// checkinAll 手动触发全量签到（异步执行，进度看日志区/账号状态变化）。
func (p *Panel) checkinAll(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Scheduler == nil {
		writeErr(w, http.StatusNotImplemented, "scheduler not available")
		return
	}
	go p.cfg.Scheduler.RunCheckinNow()
	log.Printf("panel: 手动全量签到已触发（含猫猫旅行）")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "started": true})
}

// travelAll 手动触发全量猫猫旅行巡检（异步执行）。
func (p *Panel) travelAll(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Scheduler == nil {
		writeErr(w, http.StatusNotImplemented, "scheduler not available")
		return
	}
	go p.cfg.Scheduler.RunTravelNow()
	log.Printf("panel: 手动全量旅行巡检已触发")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "started": true})
}

// activityAll 手动触发全量活跃上报（异步执行；点亮连登 + 解锁领养前置）。
func (p *Panel) activityAll(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Scheduler == nil {
		writeErr(w, http.StatusNotImplemented, "scheduler not available")
		return
	}
	go p.cfg.Scheduler.RunActivityNow()
	log.Printf("panel: 手动全量活跃上报已触发")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "started": true})
}

// keepaliveAll 手动触发全量 token 保活（异步执行）。
func (p *Panel) keepaliveAll(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Scheduler == nil {
		writeErr(w, http.StatusNotImplemented, "scheduler not available")
		return
	}
	go p.cfg.Scheduler.RunKeepaliveNow()
	log.Printf("panel: 手动全量保活已触发")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "started": true})
}

// balanceAll 手动全量刷新余额：并发查上游、写回池内 credits（含解冻语义），
// 完成后返回——面板紧接着拉 overview 即是最新值。账号量小（个位数），
// 同步等待（上限受短 RPC 超时约束）比"触发后盲刷"体验更确定。
func (p *Panel) balanceAll(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Scheduler == nil {
		writeErr(w, http.StatusNotImplemented, "scheduler not available")
		return
	}
	p.cfg.Scheduler.RunBalanceRefreshNow()
	p.syncNicknames()
	log.Printf("panel: 手动全量余额刷新完成")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accounts": p.cfg.Pool.List()})
}

// syncNicknames 手动刷新时的昵称同步（issue #94：上游改名免重登）。
// 只在面板手动「刷新」路径调用——后台余额定时器不触发（用户明确要求资料接口
// 仅手动触达）。逐号拉 /console/account，只取 nickname（手机号等敏感字段在
// upstream.FetchAccountProfile 内即被丢弃）；单号失败静默跳过，不打断余额刷新
// 的既有结果。
func (p *Panel) syncNicknames() {
	type job struct {
		uid string
		a   *auth.Auth
	}
	var jobs []job
	for _, st := range p.cfg.Pool.List() {
		if st.Disabled {
			continue
		}
		if a := p.cfg.Pool.AuthByUID(st.UID); a != nil && a.AccessTokenValue() != "" {
			jobs = append(jobs, job{uid: st.UID, a: a})
		}
	}
	if len(jobs) == 0 {
		return
	}
	var (
		mu      sync.Mutex
		updated int
		failed  int
		sem     = make(chan struct{}, 3)
		wg      sync.WaitGroup
	)
	for _, j := range jobs {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			nick, err := p.cfg.Upstream.FetchAccountProfile(j.a)
			if err != nil {
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}
			if p.cfg.Pool.SetNickname(j.uid, nick) {
				mu.Lock()
				updated++
				mu.Unlock()
			}
		}(j)
	}
	wg.Wait()
	if updated > 0 || failed > 0 {
		log.Printf("panel: 昵称同步：更新 %d 个，失败 %d 个（未变化不计数）", updated, failed)
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// usage 返回逐请求用量聚合。统计窗口三选一：
//   - from/to（unix 秒）：显式区间，用于「今天」与「自定义」——区间由浏览器按
//     本地时区算好再发，服务端时区与浏览器不一致时「今天」才不会被算错；
//   - hours：滚动窗口（默认 72，上限 1440=60 天），卡片汇总/按域/按账号/按模型/
//     时序**全部**按该窗口统计；显式 hours=0 表示全部历史（含 90 天前折叠出的日桶）；
//   - 都不给：等同于 hours=72（保持旧调用方行为）。
func (p *Panel) usage(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Usage == nil {
		writeErr(w, http.StatusNotImplemented, "usage recorder not available")
		return
	}
	q := r.URL.Query()
	win := usage.Window{}
	if target := q.Get("target"); target != "" {
		if !targets.Valid(target) {
			writeErr(w, 400, "无效的上游筛选")
			return
		}
		win.Target = target
	}
	win.From = parseTimeParam(q.Get("from"))
	win.To = parseTimeParam(q.Get("to"))
	if win.From.IsZero() && win.To.IsZero() {
		win.Hours = 72
		if v := q.Get("hours"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				win.Hours = n
			}
		}
		if win.Hours > 1440 {
			win.Hours = 1440
		}
	}
	// 昵称仅用于展示，取自池快照（不含任何凭证）。
	nicks := map[string]string{}
	for _, s := range p.cfg.Pool.List() {
		if s.Nickname != "" {
			nicks[s.UID] = s.Nickname
		}
	}
	for _, a := range p.cfg.Providers.List() {
		nicks[a.ID] = a.Name
	}
	// key：只看这个密钥（客户端密钥的 id、admin；- 表示没开鉴权和旧数据）。
	if v, ok := q["key"]; ok && len(v) > 0 && v[0] != "" {
		win.KeySet = true
		if v[0] != "-" {
			win.Key = v[0]
		}
	}
	var currentRate func(realm, model string) string
	if p.cfg.Upstream != nil {
		currentRate = p.cfg.Upstream.ModelRate
	}
	snap := p.cfg.Usage.SnapshotWindow(win, nicks, currentRate)
	names := map[string]string{}
	if p.cfg.Keys != nil {
		for _, k := range p.cfg.Keys.List(time.Now()) {
			names[k.ID] = k.Name
		}
	}
	for i := range snap.ByKey {
		snap.ByKey[i].Extra = keyLabel(snap.ByKey[i].Key, names)
	}
	writeJSON(w, http.StatusOK, snap)
}

// parseTimeParam 解析时间查询参数：unix 秒（前端默认）或 RFC3339（便于手工调
// 接口/写脚本）。空串与非法值都返回零值 = 该侧不设界，不报错——区间参数是可选
// 增强，拼错一个 from 不该让整页用量打不开。
func parseTimeParam(v string) time.Time {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n <= 0 {
			return time.Time{}
		}
		// 兼容秒与毫秒（前端可能直接把 Date.now() 传上来）。
		if n > 1e12 {
			return time.UnixMilli(n)
		}
		return time.Unix(n, 0)
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", v, time.Local); err == nil {
		return t
	}
	return time.Time{}
}

// usageSave 立即把内存中的用量桶落盘（正常由后台 30s 防抖刷新负责）。
func (p *Panel) usageSave(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Usage == nil {
		writeErr(w, http.StatusNotImplemented, "usage recorder not available")
		return
	}
	if err := p.cfg.Usage.Save(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存用量失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// packages 返回未禁用账号的积分包构成，供「积分构成」与「到期提醒」统计对比；
// 已禁用账号不计入可用积分，也不向上游发起查包请求。
//
// 逐个账号向上游查（并发有上限，避免瞬时打满上游限流），失败只在对应账号上
// 标 error，不影响其它账号——一个号 token 失效不该让整页空白。
func (p *Panel) packages(w http.ResponseWriter, r *http.Request) {
	all := p.cfg.Pool.List()
	accts := make([]pool.Status, 0, len(all))
	for _, s := range all {
		if s.Disabled {
			continue
		}
		accts = append(accts, s)
	}
	type row struct {
		UID      string                   `json:"uid"`
		Nickname string                   `json:"nickname"`
		Realm    string                   `json:"realm"`
		Remain   int64                    `json:"remain"`
		Size     int64                    `json:"size"`
		Packages []upstream.CreditPackage `json:"packages"`
		Error    string                   `json:"error,omitempty"`
	}
	out := make([]row, len(accts))

	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i, s := range accts {
		wg.Add(1)
		go func(i int, s pool.Status) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			it := row{UID: s.UID, Nickname: s.Nickname, Realm: s.Realm}
			a := p.cfg.Pool.AuthByUID(s.UID)
			if a == nil {
				it.Error = "account not loaded"
				out[i] = it
				return
			}
			packs, remain, size, err := p.cfg.Upstream.CreditPackages(a)
			if err != nil {
				it.Error = err.Error()
				out[i] = it
				return
			}
			it.Packages = packs
			it.Remain = remain
			it.Size = size
			out[i] = it
		}(i, s)
	}
	wg.Wait()

	// 余额降序：多的在前，便于和少的对比。
	sort.SliceStable(out, func(i, j int) bool { return out[i].Remain > out[j].Remain })
	writeJSON(w, http.StatusOK, map[string]any{"accounts": out})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}
