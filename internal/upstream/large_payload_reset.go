// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// large_payload_reset.go 处理大于 2 MiB 的对话请求在边缘网关被重置（ECONNRESET / EPIPE / EOF）的
// 诊断识别与轻量只读鉴权探针复核：
//   - APISIX / OpenResty 边缘鉴权在拒绝失效 token 时，若线上传输请求体 <= 2 MiB 会正常返回 HTTP 401；
//     超过 2 MiB（2,097,152 B）时边缘不等读完请求体即直接重置连接，客户端只见到 ECONNRESET / EPIPE / EOF。
//   - 识别到线上传输体 > 2 MiB 且首字节前被对端重置时（已排除取消、代理路由错、超时及陈旧空闲连接重拨）：
//     1. 对官方入口（或与 billing 同源）发 1 次轻量只读余额汇总探针（POST /billing/meter/get-user-resource-summary，
//     不扣费、不触发刷新）；若探针明确返回 HTTP 401，则直接升级为标准 401 *Error，跳过故障切换并进入既有
//     RefreshAfter401 单飞刷新 / 12153 禁用闭环；
//     2. 若探针未确认 401（或未配置同源探针），包装为 *LargePayloadResetError 保留完整诊断上下文，供日志与
//     面板请求记录清晰定位，且不污染国内版前门熔断器、不穷举多个 HTTPDNS IP 重复重发大包。
package upstream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/debuglog"
	"github.com/yreidev/workbuddy2api-panel/internal/logfmt"
)

const (
	// edgeLargeBodyResetThreshold 边缘 APISIX / OpenResty 拒收失效 token 时仍会回 401 的请求体上限；
	// 线上传输字节严格大于该值（2,097,153 B 起）时，边缘常直接 TCP RST 而非返回 401。
	edgeLargeBodyResetThreshold = 2 << 20
	// largeBodyProbeTimeout 轻量只读鉴权探针的超时上限，防止探针拖慢正常错误返回。
	largeBodyProbeTimeout = 5 * time.Second
)

// chatPayloadMeta 一次对话出站载荷的体积与探针去重状态（单次 ChatStreamContext 共享 probed 标记，
// 避免切备用入口后重复发送只读探针）。
type chatPayloadMeta struct {
	rawBytes int
	gzipped  bool
	probed   *bool
}

// LargePayloadResetError 表示线上传输体 > 2 MiB 的对话请求在收到响应首字节前遭遇对端重置。
// 实现 Unwrap 保持底层错误链完整。
type LargePayloadResetError struct {
	WireBytes int   // 线上传输体字节数（开启 gzip 时为压缩后大小）
	RawBytes  int   // 压缩前请求体字节数
	Gzipped   bool  // 是否发送了 Content-Encoding: gzip
	Probed    bool  // 是否已执行过只读鉴权探针（且未确认 401）
	Err       error // 底层传输层错误
}

func (e *LargePayloadResetError) Error() string {
	if e == nil {
		return ""
	}
	wireMiB := float64(e.WireBytes) / (1 << 20)
	if e.Gzipped && e.RawBytes > 0 && e.RawBytes != e.WireBytes {
		rawMiB := float64(e.RawBytes) / (1 << 20)
		return fmt.Sprintf("large body reset (wire %.1f MiB > 2 MiB, raw %.1f MiB; possible edge 401): %v", wireMiB, rawMiB, e.Err)
	}
	return fmt.Sprintf("large body reset (wire %.1f MiB > 2 MiB; possible edge 401): %v", wireMiB, e.Err)
}

func (e *LargePayloadResetError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// IsLargePayloadReset 判断 err 链中是否包含 *LargePayloadResetError。
func IsLargePayloadReset(err error) (*LargePayloadResetError, bool) {
	var lre *LargePayloadResetError
	if errors.As(err, &lre) && lre != nil {
		return lre, true
	}
	return nil, false
}

// isLargeBodyEdgeResetErr 判定一次对话传输层失败是否符合「>2 MiB 线上传输体在首字节前被边缘重置」的特征：
//   - 线上传输体严格大于 2 MiB；
//   - 尚未收到服务端任何响应首字节；
//   - 排除调用方取消、代理路由/拨号失败与网络超时；
//   - 底层为连接重置 / 管道破裂 / 对端意外关闭（ECONNRESET / EPIPE / ECONNABORTED / EOF / UnexpectedEOF）。
func isLargeBodyEdgeResetErr(err error, wireBytes int, gotFirstByte bool) bool {
	if err == nil || wireBytes <= edgeLargeBodyResetThreshold || gotFirstByte {
		return false
	}
	if IsRouteError(err) || isProxyDialError(err) {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false
	}
	if errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "connection reset") || strings.Contains(lower, "broken pipe")
}

// probeEdgeAuthRefusal 对大于 2 MiB 的疑似边缘重置发起一次轻量只读余额汇总探针
// （POST /billing/meter/get-user-resource-summary，空 JSON 体 {}），确认是否为边缘 401 鉴权拒收：
//   - 仅当目标为官方入口或与当前账号 billingBase 同源、且账号持有 accessToken 时执行；
//   - 绝不触发 RefreshAfter401（保留原始 401 状态与正文交由上层统一单飞处理）；
//   - 仅当探针明确返回 HTTP 401 时返回 confirmed=true，其余状态码或网络错误均返回 false。
func (c *Client) probeEdgeAuthRefusal(ctx context.Context, a *auth.Auth, origin string) (raw []byte, header http.Header, confirmed bool) {
	if c == nil || a == nil || strings.TrimSpace(a.AccessTokenValue()) == "" {
		return nil, nil, false
	}
	billing := c.billingBase(a)
	if !isOfficialChatOrigin(origin) && failoverOrigin(billing) != failoverOrigin(origin) {
		return nil, nil, false
	}
	probeCtx, cancel := withBoundedTimeout(ctx, largeBodyProbeTimeout)
	defer cancel()
	req, err := newAccountRequest(
		withWorkBuddyWire(probeCtx, c.desktopWireKind(wbWireAxiosDirect)),
		a,
		http.MethodPost,
		billing+resourceSummaryPath,
		bytes.NewReader([]byte("{}")),
	)
	if err != nil {
		return nil, nil, false
	}
	c.authServiceHeaders(req, a)
	withBillingLanguage(a)(req)
	hc := c.HTTP
	if hc == nil {
		hc = c.chatHTTP()
	}
	resp, err := doDecoded(hc, req)
	if err != nil {
		debuglog.Printf("[upstream] large_body_probe acct=%s: probe transport failed: %v", logfmt.Label(a.UID, a.Nickname), err)
		return nil, nil, false
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		return body, resp.Header, true
	}
	debuglog.Printf("[upstream] large_body_probe acct=%s: probe status=%d (not 401)", logfmt.Label(a.UID, a.Nickname), resp.StatusCode)
	return nil, nil, false
}
