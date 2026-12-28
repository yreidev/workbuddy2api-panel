// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// idle.go 聊天 SSE 流中空闲监控：活跃吐数据续命不掐，静默超过阈值才断流（释放租约）。
package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/debuglog"
)

// ErrIdleWatchdog 空闲看门狗到点掐流：上游静默超过 idle_timeout，cancel 的是本次
// 请求派生的上游 ctx（chatStreamOnce 里的 reqCtx），不是客户端请求 ctx。
// Read 遇到非 EOF 读错误且看门狗已触发时把它包进错误链，上层据此区分「上游停滞」与
// 「客户端断开」——两者都会让 Read 返回 context canceled，只看读错误分不出来。
var ErrIdleWatchdog = errors.New("upstream idle watchdog: stream silent past idle_timeout")

// IsIdleWatchdog 报告错误是否由空闲看门狗掐流引起（见 ErrIdleWatchdog）。
func IsIdleWatchdog(err error) bool { return errors.Is(err, ErrIdleWatchdog) }

// idleMonitoringBody 包在聊天 SSE body 外层：
// 每次读到底层数据（n>0）就刷新 lastRead；后台 goroutine 周期检查，
// 静默超过 idle 就 cancel 请求 context，中断阻塞中的 Read。
type idleMonitoringBody struct {
	rc       io.ReadCloser
	mu       sync.Mutex
	lastRead time.Time
	stopOnce sync.Once
	stopCh   chan struct{}
	cancel   context.CancelFunc
	fired    atomic.Bool // 看门狗是否已到点掐流（供 Read 标注取消来源）
}

func (b *idleMonitoringBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.mu.Lock()
		b.lastRead = time.Now()
		b.mu.Unlock()
	}
	if err != nil && !errors.Is(err, io.EOF) && b.fired.Load() {
		// 排除正常 io.EOF，防止流刚好读完与看门狗触发竞态时把成功收尾误判成断流；
		// 两个 %w 同时保留 ErrIdleWatchdog 与 context.Canceled（供上层超时判定沿用）。
		return n, fmt.Errorf("%w: %w", ErrIdleWatchdog, err)
	}
	return n, err
}

// Close 停掉后台 goroutine、先关闭底流再取消请求 context，避免正常收尾时与 readLoop 竞态。
func (b *idleMonitoringBody) Close() error {
	b.stopOnce.Do(func() { close(b.stopCh) })
	err := b.rc.Close()
	b.cancel()
	return err
}

func (b *idleMonitoringBody) idleFor() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return time.Since(b.lastRead)
}

// monitorBody 若 idle<=0 直接返回原底流（禁用空闲监控）；
// 否则包上流中空闲监控。计时从返回 body 之后开始——首字节阶段由
// Transport.ResponseHeaderTimeout 管，这里不抢跑。
func monitorBody(rc io.ReadCloser, idle time.Duration, cancel context.CancelFunc) io.ReadCloser {
	if idle <= 0 {
		return rc
	}
	b := &idleMonitoringBody{
		rc:       rc,
		lastRead: time.Now(),
		stopCh:   make(chan struct{}),
		cancel:   cancel,
	}
	go func() {
		t := time.NewTicker(idleTick(idle))
		defer t.Stop()
		for {
			select {
			case <-b.stopCh:
				return
			case <-t.C:
				if idleFor := b.idleFor(); idleFor > idle {
					debuglog.Printf("[upstream] idle watchdog fired: 已静默 %s（idle_timeout=%s），取消派生的上游 ctx",
						idleFor.Round(time.Millisecond), idle)
					b.fired.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	return b
}

// idleTick 返回监控周期：idle/4，钳在 [10ms, 1s]。小 idle 也能快速发现，大小值避免空转。
func idleTick(idle time.Duration) time.Duration {
	d := idle / 4
	if d > time.Second {
		d = time.Second
	}
	if d < 10*time.Millisecond {
		d = 10 * time.Millisecond
	}
	return d
}
