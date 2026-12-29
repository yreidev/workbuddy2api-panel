// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

// makeLargeChatBody 生成原始大小大于 minRawBytes 的合法 JSON 对话体：
// incompressible=true 时直接生成超过 minRawBytes 字节的随机原文再做 base64 编码，
// 确保真实信息熵高于 minRawBytes，无论不同 Go 版本的 gzip 实现如何压缩，线上传输体仍严格大于 minRawBytes。
func makeLargeChatBody(t *testing.T, minRawBytes int, incompressible bool) []byte {
	t.Helper()
	var content string
	if incompressible {
		raw := make([]byte, minRawBytes+128*1024)
		if _, err := rand.Read(raw); err != nil {
			t.Fatal(err)
		}
		content = base64.StdEncoding.EncodeToString(raw)
	} else {
		content = strings.Repeat("a", minRawBytes)
	}
	body := []byte(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"` + content + `"}]}`)
	if incompressible {
		gz, err := gzipBytes(body)
		if err != nil {
			t.Fatalf("gzip 测试样本失败: %v", err)
		}
		if len(gz) <= minRawBytes {
			t.Fatalf("不可压缩测试样本经 gzip 后仅 %d B，未超过 %d B", len(gz), minRawBytes)
		}
	}
	return body
}

func resetErr() error {
	return &net.OpError{
		Op:   "write",
		Net:  "tcp",
		Addr: &net.TCPAddr{IP: net.ParseIP("203.0.113.10"), Port: 443},
		Err:  os.NewSyscallError("write", syscall.ECONNRESET),
	}
}

func TestIsLargeBodyEdgeResetErrBoundaries(t *testing.T) {
	if isLargeBodyEdgeResetErr(resetErr(), edgeLargeBodyResetThreshold, false) {
		t.Fatal("恰好 2 MiB（2,097,152 B）不应归类为 >2 MiB 边缘重置")
	}
	if !isLargeBodyEdgeResetErr(resetErr(), edgeLargeBodyResetThreshold+1, false) {
		t.Fatal("2 MiB + 1 B 遇到 ECONNRESET 应识别为 >2 MiB 边缘重置")
	}
	if isLargeBodyEdgeResetErr(resetErr(), edgeLargeBodyResetThreshold+1, true) {
		t.Fatal("已收到首字节后不应归类为首字节前边缘重置")
	}
	if isLargeBodyEdgeResetErr(context.Canceled, edgeLargeBodyResetThreshold+1, false) {
		t.Fatal("调用方取消不应归类为边缘重置")
	}
	if isLargeBodyEdgeResetErr(context.DeadlineExceeded, edgeLargeBodyResetThreshold+1, false) {
		t.Fatal("超时不应归类为边缘重置")
	}
	if isLargeBodyEdgeResetErr(&RouteError{Proxy: "p1", Err: resetErr()}, edgeLargeBodyResetThreshold+1, false) {
		t.Fatal("代理路由错不应归类为边缘重置")
	}
	if !isLargeBodyEdgeResetErr(syscall.EPIPE, edgeLargeBodyResetThreshold+1024, false) {
		t.Fatal("EPIPE 应识别为 >2 MiB 边缘重置")
	}
	if !isLargeBodyEdgeResetErr(io.EOF, edgeLargeBodyResetThreshold+1024, false) {
		t.Fatal("EOF 应识别为 >2 MiB 边缘重置")
	}
}

type largeBodyRTFunc func(*http.Request) (*http.Response, error)

func (f largeBodyRTFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestLargeBodyResetBillingProbeUpgradesTo401AndSkipsFailover(t *testing.T) {
	var chatCalls, probeCalls atomic.Int32
	rt := largeBodyRTFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case chatCompletionsPath:
			chatCalls.Add(1)
			return nil, resetErr()
		case resourceSummaryPath:
			probeCalls.Add(1)
			if req.Method != http.MethodPost {
				t.Errorf("探针应为 POST，got %s", req.Method)
			}
			if got := req.Header.Get("Authorization"); got != "Bearer expired-at" {
				t.Errorf("探针应携带原账号 Bearer，got %q", got)
			}
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("<html><title>401 Authorization Required</title></html>")),
			}, nil
		default:
			t.Fatalf("意外请求路径: %s", req.URL.Path)
			return nil, nil
		}
	})

	hc := &http.Client{Transport: rt}
	c := &Client{
		HTTP:          hc,
		ChatHTTP:      hc,
		ChatBaseCN:    cnProductEndpoint,
		BillingBaseCN: cnProductEndpoint,
	}
	// 关闭 gzip，测试原始大包直发；另单独测试不可压缩 gzip 场景。
	c.UpstreamGzip.Store(false)
	acct := &auth.Auth{UID: "u-large-401", AccessToken: "expired-at", RefreshToken: "rt-1"}
	body := makeLargeChatBody(t, edgeLargeBodyResetThreshold+1024, false)

	rc, status, respBody, err := c.ChatStreamContext(context.Background(), acct, body, "", ChatMeta{})
	if rc != nil {
		_ = rc.Close()
		t.Fatal("401 不应返回流")
	}
	if status != http.StatusUnauthorized {
		t.Fatalf("探针确认 401 后 status = %d, want 401", status)
	}
	if !IsRefreshableError(err) {
		t.Fatalf("应返回可按需刷新的 401 *Error，got %v", err)
	}
	if !strings.Contains(string(respBody), "401 Authorization Required") {
		t.Fatalf("应保留探针 401 响应体，got %q", string(respBody))
	}
	if chatCalls.Load() != 1 {
		t.Fatalf("探针确认 401 后不得再切备用入口重发大包，chatCalls=%d", chatCalls.Load())
	}
	if probeCalls.Load() != 1 {
		t.Fatalf("应恰好发出 1 次只读余额探针，probeCalls=%d", probeCalls.Load())
	}
	// 主入口熔断器不应被单账号 401 污染。
	if c.failover.isOpen(cnProductEndpoint) {
		t.Fatal("探针确认 401 后不得触发主入口熔断")
	}
}

func TestLargeBodyResetProbe12153UpgradesToSessionDead(t *testing.T) {
	rt := largeBodyRTFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case chatCompletionsPath:
			return nil, resetErr()
		case resourceSummaryPath:
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"code":12153,"msg":"refresh token revoked"}`)),
			}, nil
		default:
			t.Fatalf("意外路径: %s", req.URL.Path)
			return nil, nil
		}
	})
	hc := &http.Client{Transport: rt}
	c := &Client{HTTP: hc, ChatHTTP: hc, ChatBaseCN: cnProductEndpoint, BillingBaseCN: cnProductEndpoint}
	c.UpstreamGzip.Store(true)
	acct := &auth.Auth{UID: "u-dead", AccessToken: "at-dead"}
	// 不可压缩内容确保 gzip 后仍 > 2 MiB。
	body := makeLargeChatBody(t, edgeLargeBodyResetThreshold+64*1024, true)

	_, status, _, err := c.ChatStreamContext(context.Background(), acct, body, "", ChatMeta{})
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", status)
	}
	var ue *Error
	if !errors.As(err, &ue) || ue.Kind != ErrSessionDead {
		t.Fatalf("探针返回 12153 应归类 ErrSessionDead，got %v", err)
	}
}

func TestLargeBodyResetProbeHealthyKeepsDiagnosticErrorAndProtectsBreaker(t *testing.T) {
	var chatHosts []string
	var probeCalls atomic.Int32
	rt := largeBodyRTFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case chatCompletionsPath:
			chatHosts = append(chatHosts, req.URL.Host)
			return nil, resetErr()
		case resourceSummaryPath:
			probeCalls.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"Packages":[]}}`)),
			}, nil
		default:
			t.Fatalf("意外路径: %s", req.URL.Path)
			return nil, nil
		}
	})
	hc := &http.Client{Transport: rt}
	c := &Client{HTTP: hc, ChatHTTP: hc, ChatBaseCN: cnProductEndpoint, BillingBaseCN: cnProductEndpoint}
	c.UpstreamGzip.Store(true)
	acct := &auth.Auth{UID: "u-ok", AccessToken: "at-ok"}
	body := makeLargeChatBody(t, edgeLargeBodyResetThreshold+64*1024, true)

	// 连续跑 4 次（超过默认熔断阈值 3），验证主入口熔断器不会被 >2 MiB 重置误触发。
	for i := 0; i < 4; i++ {
		_, status, _, err := c.ChatStreamContext(context.Background(), acct, body, "", ChatMeta{})
		if status != 0 {
			t.Fatalf("round %d: status=%d want 0", i, status)
		}
		lre, ok := IsLargePayloadReset(err)
		if !ok {
			t.Fatalf("round %d: 应包装为 *LargePayloadResetError，got %T %v", i, err, err)
		}
		if !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("round %d: Unwrap 应保留 ECONNRESET", i)
		}
		if lre.WireBytes <= edgeLargeBodyResetThreshold || !lre.Gzipped {
			t.Fatalf("round %d: 元数据异常 %+v", i, lre)
		}
		if !strings.Contains(lre.Error(), "possible edge 401") {
			t.Fatalf("round %d: 错误文本应含诊断说明，got %q", i, lre.Error())
		}
	}
	// 每轮允许主入口 + 1 次备用入口（不换多 IP），且每轮只发 1 次探针（共 4 次而非 8 次）。
	if probeCalls.Load() != 4 {
		t.Fatalf("每轮切备用入口后不应重复发探针，probeCalls=%d want 4", probeCalls.Load())
	}
	if len(chatHosts) != 8 {
		t.Fatalf("4 轮应为每轮主+备共 8 次（不穷举 HTTPDNS IP），got %v", chatHosts)
	}
	if c.failover.isOpen(cnProductEndpoint) {
		t.Fatal(">2 MiB 重置不得把主入口打进熔断状态")
	}
}

func TestLargeBodyResetSkippedWhenGzipShrinksBelow2MiBAndCustomRelay(t *testing.T) {
	t.Run("3 MiB 重复文本经 gzip 压到 2 MiB 以下不误触发大包重置与探针", func(t *testing.T) {
		var probeCalls atomic.Int32
		rt := largeBodyRTFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == resourceSummaryPath {
				probeCalls.Add(1)
				return &http.Response{StatusCode: 401, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(nil))}, nil
			}
			return nil, resetErr()
		})
		hc := &http.Client{Transport: rt}
		c := &Client{HTTP: hc, ChatHTTP: hc, ChatBaseCN: cnProductEndpoint, BillingBaseCN: cnProductEndpoint}
		c.UpstreamGzip.Store(true)
		acct := &auth.Auth{UID: "u-comp", AccessToken: "at"}
		body := makeLargeChatBody(t, 3<<20, false)

		_, _, _, err := c.ChatStreamContext(context.Background(), acct, body, "", ChatMeta{})
		if _, ok := IsLargePayloadReset(err); ok {
			t.Fatalf("gzip 压缩后线上传输体 <= 2 MiB，不应判为 *LargePayloadResetError: %v", err)
		}
		if probeCalls.Load() != 0 {
			t.Fatalf("不应触发只读探针，probeCalls=%d", probeCalls.Load())
		}
	})

	t.Run("自定义中转与官方 billing 不同源时跳过探针但保留大包诊断包装", func(t *testing.T) {
		var probeCalls atomic.Int32
		relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				return
			}
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}))
		defer relay.Close()

		billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			probeCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer billing.Close()

		c := &Client{
			HTTP:          &http.Client{Timeout: 5 * time.Second},
			ChatHTTP:      &http.Client{Timeout: 5 * time.Second},
			ChatBaseCN:    relay.URL,
			BillingBaseCN: billing.URL,
		}
		c.UpstreamGzip.Store(false)
		acct := &auth.Auth{UID: "u-relay", AccessToken: "at"}
		body := makeLargeChatBody(t, edgeLargeBodyResetThreshold+1024, false)

		_, _, _, err := c.ChatStreamContext(context.Background(), acct, body, "", ChatMeta{})
		lre, ok := IsLargePayloadReset(err)
		if !ok {
			t.Fatalf("自定义中转大包重置应保留 *LargePayloadResetError 诊断包装，got %T %v", err, err)
		}
		if probeCalls.Load() != 0 {
			t.Fatalf("不同源自定义中转不得向官方 billing 发探针，probeCalls=%d", probeCalls.Load())
		}
		if lre.WireBytes <= edgeLargeBodyResetThreshold {
			t.Fatalf("WireBytes 应 > 2 MiB，got %d", lre.WireBytes)
		}
	})
}
