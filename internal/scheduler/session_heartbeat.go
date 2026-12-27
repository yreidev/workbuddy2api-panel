// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// session_heartbeat.go 桌面端 5.13.x / 5.14.1 会话生命周期排程：
//   - 登录 / 重新登录后：延迟短暂窗口（官方约 500ms）发送 POST /v2/plugin/auth/sessions/report，
//     随即发送首次 POST /v2/plugin/auth/sessions/heartbeat，记录下次心跳计划；
//   - 运行期周期巡检：按 schedule.session_heartbeat_minutes（默认 30 分钟）与服务端
//     next_heartbeat_seconds 节奏对在线账号发送 sessions/heartbeat（未上报过的存量号先补报一次 report）；
//   - 刷新被拒（12153 / session dead）时：按账号冷却去重后异步调用只读 GET /v2/plugin/auth/sessions/status，
//     将服务端确认的 session_revoked 原因、文案与吊销时刻落到 pool 状态供面板展示。
//
// 约束：
//   - 心跳与状态探测绝不自动触发 RefreshToken，避免把保活演变成高频轮换一次性 refreshToken；
//   - 跳过已禁用（disabled）与被代理池拦截（proxy_blocked）的账号；暂停选号（paused）的健康账号照常心跳。
package scheduler

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/logfmt"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

const (
	sessionHeartbeatConcurrency   = 2
	defaultSessionHeartbeatPeriod = 30 * time.Minute
)

// 包级时间常量便于单测缩短。
var (
	sessionLoginReportDelay  = 500 * time.Millisecond
	sessionStatusProbeWindow = 2 * time.Minute
)

// SetSessionContext 记下服务级生命周期 ctx（供 ProbeSessionStatusAsync 绑定取消；StartSessionHeartbeat 也会自动设置）。
func (s *Scheduler) SetSessionContext(ctx context.Context) {
	s.sessionCtxMu.Lock()
	s.sessionCtx = ctx
	s.sessionCtxMu.Unlock()
}

func (s *Scheduler) sessionRootCtx() context.Context {
	s.sessionCtxMu.Lock()
	defer s.sessionCtxMu.Unlock()
	return s.sessionCtx
}

// SessionHeartbeatInterval 返回当前生效的会话心跳间隔（0 = 暂停）。
func (s *Scheduler) SessionHeartbeatInterval() time.Duration {
	return time.Duration(s.sessionHeartbeatInterval.Load())
}

// SetSessionHeartbeatInterval 热改会话心跳间隔；<=0 表示暂停循环（面板关闭该开关时）。
func (s *Scheduler) SetSessionHeartbeatInterval(d time.Duration) {
	if d < 0 {
		d = 0
	}
	s.sessionHeartbeatInterval.Store(int64(d))
	poke(s.rearmSessionHeartbeat)
}

// StartSessionHeartbeat 启动桌面端会话上报与心跳后台循环（ctx 取消即停）。
// 即使初始 interval<=0 也保持监听 rearmSessionHeartbeat，方便面板热开启无需重启进程。
func (s *Scheduler) StartSessionHeartbeat(ctx context.Context, interval time.Duration) {
	if interval < 0 {
		interval = 0
	}
	s.SetSessionContext(ctx)
	s.sessionHeartbeatInterval.Store(int64(interval))
	go func() {
		var logged time.Duration = -1
		for {
			cur := time.Duration(s.sessionHeartbeatInterval.Load())
			if cur != logged {
				log.Printf("scheduler: 桌面端会话心跳每 %s（暂停中显示 0s）", cur)
				logged = cur
			}
			if cur <= 0 {
				select {
				case <-ctx.Done():
					return
				case <-s.rearmSessionHeartbeat:
					continue
				case <-s.sessionLoginCh:
					// 暂停中丢弃排队的新登录通知，避免热启用后回放过期登录事件。
					continue
				}
			}
			timer := time.NewTimer(s.periodicWait(cur))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-s.rearmSessionHeartbeat:
				timer.Stop()
			case a := <-s.sessionLoginCh:
				timer.Stop()
				if a != nil && s.sessionHeartbeatInterval.Load() > 0 {
					s.handleLoginSessionPresence(ctx, a, cur)
				}
			case <-timer.C:
				s.runSessionHeartbeat(ctx, true, cur)
			}
		}
	}()
}

// NotifySessionLogin 通知调度器某账号刚完成新登录或重新登录：若会话心跳已启用，异步执行一次
// sessions/report + 首次 sessions/heartbeat（不阻塞登录接口返回；未启用或队列满时跳过，
// 后续周期巡检仍会按 HasSessionReported 自动补报）。
func (s *Scheduler) NotifySessionLogin(a *auth.Auth) {
	if s == nil || a == nil || s.sessionHeartbeatInterval.Load() <= 0 {
		return
	}
	select {
	case s.sessionLoginCh <- a:
	default:
	}
}

func (s *Scheduler) handleLoginSessionPresence(ctx context.Context, a *auth.Auth, fallbackInterval time.Duration) {
	if a == nil || a.IsRetired() {
		return
	}
	if delay := sessionLoginReportDelay; delay > 0 {
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
	if a.IsRetired() {
		return
	}
	s.syncAccountSession(ctx, a, fallbackInterval, true)
}

// RunSessionHeartbeatNow 同步执行一轮桌面端会话心跳巡检（测试或运维手动调用）。
func (s *Scheduler) RunSessionHeartbeatNow(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	interval := s.SessionHeartbeatInterval()
	if interval <= 0 {
		interval = defaultSessionHeartbeatPeriod
	}
	s.runSessionHeartbeat(ctx, false, interval)
}

func (s *Scheduler) runSessionHeartbeat(ctx context.Context, paced bool, fallbackInterval time.Duration) {
	if s.cfg.Pool == nil || s.cfg.Upstream == nil {
		return
	}
	if fallbackInterval <= 0 {
		fallbackInterval = defaultSessionHeartbeatPeriod
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, sessionHeartbeatConcurrency)
	first := true
	now := time.Now()
	for _, st := range s.cfg.Pool.List() {
		if ctx.Err() != nil {
			break
		}
		if st.Disabled || st.ProxyBlocked != "" {
			continue
		}
		if nextAt := s.cfg.Pool.NextSessionHeartbeat(st.UID); !nextAt.IsZero() && now.Before(nextAt) {
			continue
		}
		a := s.cfg.Pool.AuthByUID(st.UID)
		if a == nil || a.AccessTokenValue() == "" {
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
		go func(a *auth.Auth) {
			defer wg.Done()
			defer func() { <-sem }()
			s.syncAccountSession(ctx, a, fallbackInterval, false)
		}(a)
	}
	wg.Wait()
}

func (s *Scheduler) syncAccountSession(ctx context.Context, a *auth.Auth, fallbackInterval time.Duration, forceReport bool) {
	if a == nil || a.IsRetired() || s.cfg.Upstream == nil || s.cfg.Pool == nil {
		return
	}
	if st, ok := s.cfg.Pool.Status(a.UID); !ok || st.Disabled || st.ProxyBlocked != "" {
		return
	}
	label := logfmt.Label(a.UID, a.Nickname)
	if forceReport || !s.cfg.Pool.HasSessionReported(a.UID) {
		if err := s.cfg.Upstream.ReportSession(ctx, a); err != nil {
			s.cfg.Pool.RecordSessionReport(a, time.Now(), err.Error())
			log.Printf("WARN: [session] report %s: %v", label, err)
			s.handleSessionPresenceError(ctx, a, err)
			return
		}
		s.cfg.Pool.RecordSessionReport(a, time.Now(), "")
	}
	res, err := s.cfg.Upstream.HeartbeatSession(ctx, a)
	if err != nil {
		s.cfg.Pool.RecordSessionHeartbeat(a, time.Now(), time.Time{}, err.Error())
		log.Printf("WARN: [session] heartbeat %s: %v", label, err)
		s.handleSessionPresenceError(ctx, a, err)
		return
	}
	nextInterval := res.NextInterval
	if nextInterval <= 0 {
		nextInterval = fallbackInterval
	}
	if nextInterval <= 0 {
		nextInterval = defaultSessionHeartbeatPeriod
	}
	now := time.Now()
	s.cfg.Pool.RecordSessionHeartbeat(a, now, now.Add(nextInterval), "")
}

func (s *Scheduler) handleSessionPresenceError(ctx context.Context, a *auth.Auth, err error) {
	var ue *upstream.Error
	if !errors.As(err, &ue) {
		return
	}
	if ue.Kind == upstream.ErrSessionDead || ue.Status == http.StatusUnauthorized {
		s.probeSessionStatus(ctx, a, false)
	}
	if ue.Kind == upstream.ErrSessionDead {
		if s.cfg.Pool.NoteSessionDeadAuth(a) {
			log.Printf("session %s: 连续 %d 次 12153 session dead — 禁用", logfmt.Label(a.UID, a.Nickname), pool.SessionDeadThreshold())
		}
	}
}

// ProbeSessionStatusAsync 在后台异步探测账号的 GET /v2/plugin/auth/sessions/status（供请求热路径在
// 12153 / refresh 失败禁用账号后调用，绝不阻塞换号重试）。受服务生命周期 ctx 与每账号冷却窗口保护。
func (s *Scheduler) ProbeSessionStatusAsync(a *auth.Auth) {
	if s == nil || a == nil {
		return
	}
	ctx := s.sessionRootCtx()
	if ctx == nil || ctx.Err() != nil {
		return
	}
	if !s.claimStatusProbe(a.UID) {
		return
	}
	go func() {
		s.probeSessionStatus(ctx, a, true)
	}()
}

// ProbeSessionStatus 同步探测 GET /v2/plugin/auth/sessions/status 并同步池内吊销详情。
// force=false 时按每账号冷却去重；force=true 时立即探测（供面板手动探测按钮与单测调用）。
func (s *Scheduler) ProbeSessionStatus(ctx context.Context, a *auth.Auth, force bool) (upstream.SessionStatusResult, error) {
	if s == nil || a == nil || s.cfg.Upstream == nil || s.cfg.Pool == nil {
		return upstream.SessionStatusResult{}, errors.New("session status probe unavailable")
	}
	if !force && !s.claimStatusProbe(a.UID) {
		return upstream.SessionStatusResult{}, nil
	}
	return s.execSessionStatusProbe(ctx, a)
}

func (s *Scheduler) probeSessionStatus(ctx context.Context, a *auth.Auth, alreadyClaimed bool) {
	if s == nil || a == nil || s.cfg.Upstream == nil || s.cfg.Pool == nil {
		return
	}
	if !alreadyClaimed && !s.claimStatusProbe(a.UID) {
		return
	}
	_, _ = s.execSessionStatusProbe(ctx, a)
}

func (s *Scheduler) execSessionStatusProbe(ctx context.Context, a *auth.Auth) (upstream.SessionStatusResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := s.cfg.Upstream.CheckSessionStatus(ctx, a)
	label := logfmt.Label(a.UID, a.Nickname)
	if err != nil {
		log.Printf("WARN: [session] status probe %s: %v", label, err)
		return res, err
	}
	if res.Revoked {
		info := pool.SessionRevokedInfo{
			Reason:    res.Reason,
			Title:     res.Title,
			Content:   res.Content,
			RevokedAt: res.RevokedAt,
			CheckedAt: time.Now().UTC(),
		}
		if s.cfg.Pool.RecordSessionRevoked(a, info) {
			log.Printf("WARN: [session] status probe %s: 服务端确认会话已吊销 reason=%q title=%q revoked_at=%s",
				label, info.Reason, info.Title, formatSessionTime(info.RevokedAt))
		}
	} else if res.HTTPStatus >= 200 && res.HTTPStatus < 300 {
		s.cfg.Pool.ClearSessionRevoked(a.UID)
	}
	return res, nil
}

func (s *Scheduler) claimStatusProbe(uid string) bool {
	if uid == "" {
		return false
	}
	win := sessionStatusProbeWindow
	now := time.Now()
	s.statusProbeMu.Lock()
	defer s.statusProbeMu.Unlock()
	if s.statusProbeAt == nil {
		s.statusProbeAt = make(map[string]time.Time)
	}
	if last, ok := s.statusProbeAt[uid]; ok && win > 0 && now.Sub(last) < win {
		return false
	}
	s.statusProbeAt[uid] = now
	if len(s.statusProbeAt) > 256 {
		for k, t := range s.statusProbeAt {
			if win <= 0 || now.Sub(t) >= win {
				delete(s.statusProbeAt, k)
			}
		}
	}
	return true
}

func formatSessionTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}
