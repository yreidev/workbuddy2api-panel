// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// Package debuglog 调试模式开关：打开后额外输出排查用的诊断日志（时序、计数、状态、
// 取消来源），带固定的 "DEBUG: " 前缀，便于和默认日志区分、也便于关掉后零输出。
//
// 约定：调试日志绝不打印提示词、响应正文、请求头或任何令牌（历史上 WB2A_DEBUG_CHAT
// 把带令牌的请求头打到标准输出，被移除；调试模式不重蹈覆辙）。
package debuglog

import (
	"log"
	"sync/atomic"
)

var enabled atomic.Bool

// Set 打开或关闭调试模式。进程启动时按配置（debug）与环境变量（WB2A_DEBUG）设定。
func Set(on bool) { enabled.Store(on) }

// Enabled 报告调试模式是否已打开。
func Enabled() bool { return enabled.Load() }

// Printf 调试模式打开时以 "DEBUG: " 前缀输出一行日志；关闭时直接返回，不格式化。
func Printf(format string, args ...any) {
	if !enabled.Load() {
		return
	}
	log.Printf("DEBUG: "+format, args...)
}
