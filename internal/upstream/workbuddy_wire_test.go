// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// captureWorkBuddyWire 启动原始 TCP 回环监听，经真实 routedTransport（ProfileWorkBuddy）
// 发出请求，返回未经过 Go http.ReadRequest 规范化的原始请求头行。
func captureWorkBuddyWire(t *testing.T, run func(baseURL string, c *Client)) []string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	captured := make(chan []string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			captured <- nil
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		_, _ = br.ReadString('\n') // request line
		var lines []string
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				break
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			lines = append(lines, line)
		}
		captured <- lines
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 20\r\nConnection: close\r\n\r\n{\"code\":0,\"data\":{}}")
	}()

	routes := newRouteTable(newTransport(nil))
	rt := routedTransport{routes}
	defer rt.CloseIdleConnections()

	baseURL := "http://" + ln.Addr().String()
	c := &Client{
		HTTP:           &http.Client{Transport: rt},
		ChatHTTP:       &http.Client{Transport: rt},
		ChatBaseCN:     baseURL,
		BillingBaseCN:  baseURL,
		WebBaseCN:      baseURL,
		ChatBaseGlobal: baseURL,
		GlobalEnabled:  true,
		routes:         routes,
	}
	run(baseURL, c)
	_ = ln.Close()
	select {
	case lines := <-captured:
		if len(lines) == 0 {
			t.Fatal("未捕获到 WorkBuddy HTTP/1.1 原始请求头")
		}
		return lines
	case <-time.After(5 * time.Second):
		t.Fatal("等待 WorkBuddy HTTP/1.1 原始请求头超时")
		return nil
	}
}

func headerNamesAndMap(t *testing.T, lines []string) ([]string, map[string]string) {
	t.Helper()
	names := make([]string, 0, len(lines))
	m := make(map[string]string, len(lines))
	for _, line := range lines {
		name, val, ok := strings.Cut(line, ":")
		if !ok {
			t.Fatalf("无效 HTTP 头行：%q", line)
		}
		names = append(names, name)
		m[name] = strings.TrimSpace(val)
	}
	return names, m
}

func TestWorkBuddyWireChatOrderAndCasing(t *testing.T) {
	t.Cleanup(func() { SetTLSMimic(true) })
	SetTLSMimic(true)

	ent := cnAuth()
	ent.EnterpriseID = "corp-cn"
	ent.DepartmentFullName = "dept-rd"
	ent.DepartmentSet = true

	lines := captureWorkBuddyWire(t, func(_ string, c *Client) {
		c.DeviceToken = "dt-fixture-value"
		c.PassthroughIP = true
		rc, status, _, err := c.ChatStreamContext(
			context.Background(),
			ent,
			[]byte(`{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
			"198.51.100.7",
			ChatMeta{
				ConversationID:        "01930000-0000-7000-8000-000000000001",
				ConversationRequestID: "0123456789abcdef0123456789abcdef",
				ExpertID:              "exp-1",
				ExpertTeamTask:        true,
				Protected:             true,
			},
		)
		if err != nil || status != http.StatusOK {
			t.Fatalf("ChatStreamContext 失败: status=%d err=%v", status, err)
		}
		_ = rc.Close()
	})

	names, kv := headerNamesAndMap(t, lines)
	want := []string{
		"Accept",
		"Content-Type",
		"X-Requested-With",
		"x-stainless-arch",
		"x-stainless-lang",
		"x-stainless-os",
		"x-stainless-package-version",
		"x-stainless-retry-count",
		"x-stainless-runtime",
		"x-stainless-runtime-version",
		"x-stainless-timeout",
		"X-Conversation-ID",
		"X-IDE-Type",
		"X-IDE-Name",
		"X-IDE-Version",
		"X-Agent-Intent",
		"X-Agent-Runtime",
		"X-Client-Version",
		"X-Client-Platform",
		"X-Client-Product",
		"X-Private-Data",
		"X-Device-Token",
		"X-Expert-Id",
		"X-Expert-Team-Task",
		"X-Moderation-Type",
		"X-Request-ID",
		"X-Conversation-Message-ID",
		"X-Conversation-Request-ID",
		"X-Root-Request-ID",
		"X-Agent-Type",
		"X-Agent-Core",
		"X-Feature-Module",
		"X-Auth-Method",
		"X-Userinfo",
		"baggage",
		"X-Agent-Purpose",
		"traceparent",
		"b3",
		"X-B3-TraceId",
		"X-B3-SpanId",
		"X-B3-Sampled",
		"X-Trace-ID",
		"X-Product",
		"User-Agent",
		"Authorization",
		"X-User-Id",
		"X-Enterprise-Id",
		"X-Department-Info",
		"X-Tenant-Id",
		"X-Domain",
		"X-Forwarded-For",
		"X-Real-IP",
		"X-Client-IP",
		"Content-Length",
		"Accept-Encoding",
		"Host",
		"Connection",
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("对话 HTTP/1.1 线序或大小写偏离 5.13.2 规范：\ngot:  %v\nwant: %v", names, want)
	}
	if kv["Connection"] != "keep-alive" {
		t.Fatalf("Connection = %q，期望 keep-alive", kv["Connection"])
	}
	if kv["x-stainless-os"] != "MacOS" || kv["X-Device-Token"] != "dt-fixture-value" {
		t.Fatalf("关键头值异常：x-stainless-os=%q X-Device-Token=%q", kv["x-stainless-os"], kv["X-Device-Token"])
	}

	t.Run("启用 Content-Encoding: gzip 时严格位于 X-Agent-Purpose 与 traceparent 之间", func(t *testing.T) {
		gzLines := captureWorkBuddyWire(t, func(baseURL string, c *Client) {
			req, _ := newAccountRequest(withWorkBuddyWire(context.Background(), wbWireChat), cnAuth(), http.MethodPost, baseURL+chatCompletionsPath, bytes.NewReader([]byte{0x1f, 0x8b, 0x08, 0x00}))
			c.ChatHeaders(req, cnAuth(), "", ChatMeta{
				ConversationID:        "01930000-0000-7000-8000-000000000001",
				ConversationRequestID: "0123456789abcdef0123456789abcdef",
			})
			req.Header.Set("Content-Encoding", "gzip")
			resp, err := doDecoded(c.HTTP, req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
		})
		gzNames, gzKV := headerNamesAndMap(t, gzLines)
		if gzKV["Content-Encoding"] != "gzip" {
			t.Fatalf("Content-Encoding = %q，期望 gzip", gzKV["Content-Encoding"])
		}
		purposeIdx, encIdx, tpIdx := -1, -1, -1
		for i, name := range gzNames {
			switch name {
			case "X-Agent-Purpose":
				purposeIdx = i
			case "Content-Encoding":
				encIdx = i
			case "traceparent":
				tpIdx = i
			}
		}
		if purposeIdx < 0 || encIdx != purposeIdx+1 || tpIdx != encIdx+1 {
			t.Fatalf("Content-Encoding 线序位置异常（应在 X-Agent-Purpose 与 traceparent 之间）：purpose=%d enc=%d traceparent=%d names=%v",
				purposeIdx, encIdx, tpIdx, gzNames)
		}
	})
}

func TestWorkBuddyWireFrameworkConfigCloseAndRefreshTrace(t *testing.T) {
	t.Cleanup(func() { SetTLSMimic(true) })
	SetTLSMimic(true)

	t.Run("GET /v3/config 保留 Connection: close 不重复发 keep-alive", func(t *testing.T) {
		lines := captureWorkBuddyWire(t, func(baseURL string, c *Client) {
			_ = c.configFetchOnce(cnAuth(), baseURL, nil, 5*time.Second)
		})
		names, kv := headerNamesAndMap(t, lines)
		want := []string{
			"Accept",
			"X-Requested-With",
			"X-Request-ID",
			"X-Product",
			"User-Agent",
			"Authorization",
			"X-User-Id",
			"X-Domain",
			"X-Client-Version",
			"X-Client-Platform",
			"X-Client-Product",
			"Accept-Encoding",
			"Host",
			"Connection",
		}
		if !reflect.DeepEqual(names, want) {
			t.Fatalf("/v3/config 线序/大小写不匹配：\ngot:  %v\nwant: %v", names, want)
		}
		if kv["Connection"] != "close" {
			t.Fatalf("/v3/config 必须发送 Connection: close，实际 %q", kv["Connection"])
		}
	})

	t.Run("刷新令牌保留空值 X-B3-ParentSpanId 与原始链路头大小写", func(t *testing.T) {
		lines := captureWorkBuddyWire(t, func(baseURL string, c *Client) {
			a := cnAuth()
			a.RefreshToken = "rt-fixture"
			req, _ := newAccountRequest(withWorkBuddyWire(context.Background(), wbWireFramework), a, http.MethodPost, baseURL+"/v2/plugin/auth/token/refresh", bytes.NewReader([]byte("{}")))
			c.RefreshHeaders(req, a)
			newDaemonTrace().setRoot(req)
			resp, err := doDecoded(c.HTTP, req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
		})
		names, kv := headerNamesAndMap(t, lines)
		want := []string{
			"Accept",
			"Content-Type",
			"X-Requested-With",
			"X-Refresh-Token",
			"X-Auth-Refresh-Source",
			"X-Trace-ID",
			"b3",
			"X-B3-TraceId",
			"X-B3-ParentSpanId",
			"X-B3-SpanId",
			"X-B3-Sampled",
			"X-Request-ID",
			"X-Product",
			"User-Agent",
			"Authorization",
			"X-User-Id",
			"X-Domain",
			"X-Client-Version",
			"X-Client-Platform",
			"X-Client-Product",
			"Content-Length",
			"Accept-Encoding",
			"Host",
			"Connection",
		}
		if !reflect.DeepEqual(names, want) {
			t.Fatalf("刷新令牌线序/大小写不匹配：\ngot:  %v\nwant: %v", names, want)
		}
		if kv["Connection"] != "keep-alive" {
			t.Fatalf("Connection = %q，期望 keep-alive", kv["Connection"])
		}
		if v, ok := kv["X-B3-ParentSpanId"]; !ok || v != "" {
			t.Fatalf("空值头 X-B3-ParentSpanId 应保留为空串：present=%v val=%q", ok, v)
		}
	})
}

func TestWorkBuddyWireAxiosDirectAndEmptyPost(t *testing.T) {
	t.Cleanup(func() { SetTLSMimic(true) })
	SetTLSMimic(true)

	t.Run("AuthService 积分查询：axios/1.16.1 UA 在业务头后、Content-Length 前", func(t *testing.T) {
		lines := captureWorkBuddyWire(t, func(baseURL string, c *Client) {
			req, _ := newAccountRequest(withWorkBuddyWire(context.Background(), wbWireAxiosDirect), cnAuth(), http.MethodPost, baseURL+"/billing/meter/get-user-resource-summary", bytes.NewReader([]byte("{}")))
			c.authServiceHeaders(req, cnAuth())
			req.Header.Set("Accept-Language", "zh")
			resp, err := doDecoded(c.HTTP, req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
		})
		names, kv := headerNamesAndMap(t, lines)
		want := []string{
			"Accept",
			"Content-Type",
			"Authorization",
			"X-User-Id",
			"X-Domain",
			"Accept-Language",
			"X-Request-ID",
			"X-Client-Version",
			"X-Client-Platform",
			"X-Client-Product",
			"User-Agent",
			"Content-Length",
			"Accept-Encoding",
			"Host",
			"Connection",
		}
		if !reflect.DeepEqual(names, want) {
			t.Fatalf("AuthService 线序/大小写不匹配：\ngot:  %v\nwant: %v", names, want)
		}
		if kv["User-Agent"] != axiosUserAgent || kv["Connection"] != "keep-alive" {
			t.Fatalf("UA=%q Connection=%q", kv["User-Agent"], kv["Connection"])
		}
	})

	t.Run("sessions/report 空体 POST：Host → Connection → Content-Length: 0 尾序", func(t *testing.T) {
		lines := captureWorkBuddyWire(t, func(_ string, c *Client) {
			if err := c.ReportSession(context.Background(), cnAuth()); err != nil {
				t.Fatal(err)
			}
		})
		names, kv := headerNamesAndMap(t, lines)
		want := []string{
			"Accept",
			"Authorization",
			"X-Domain",
			"X-Request-ID",
			"X-Client-Version",
			"X-Client-Platform",
			"X-Client-Product",
			"X-Device-Id",
			"X-Channel-Device-Id",
			"X-Device-Name",
			"X-Client-Platform-Version",
			"User-Agent",
			"Accept-Encoding",
			"Host",
			"Connection",
			"Content-Length",
		}
		if !reflect.DeepEqual(names, want) {
			t.Fatalf("sessions/report 线序/大小写不匹配：\ngot:  %v\nwant: %v", names, want)
		}
		if kv["Content-Length"] != "0" || kv["Connection"] != "keep-alive" {
			t.Fatalf("Content-Length=%q Connection=%q", kv["Content-Length"], kv["Connection"])
		}
	})
}

func TestWorkBuddyWireUndiciFetch(t *testing.T) {
	t.Cleanup(func() { SetTLSMimic(true) })
	SetTLSMimic(true)

	t.Run("联网搜索：host 与 connection 置顶小写，undici 默认头小写置尾且无重复头", func(t *testing.T) {
		lines := captureWorkBuddyWire(t, func(_ string, c *Client) {
			c.DeviceToken = "dt-search"
			_, _ = c.Search(context.Background(), cnAuth(), SearchQuery{Query: "golang"}, ChatMeta{
				ConversationID:        "01930000-0000-7000-8000-000000000002",
				ConversationRequestID: "0123456789abcdef0123456789abcdef",
			})
		})
		names, kv := headerNamesAndMap(t, lines)
		want := []string{
			"host",
			"connection",
			"Accept",
			"Content-Type",
			"X-Requested-With",
			"User-Agent",
			"Authorization",
			"X-Agent-Intent",
			"X-Agent-Runtime",
			"X-Agent-Core",
			"X-Conversation-ID",
			"X-Conversation-Request-ID",
			"X-Conversation-Message-ID",
			"X-Request-ID",
			"X-Product",
			"X-IDE-Type",
			"X-IDE-Name",
			"X-IDE-Version",
			"X-User-Id",
			"X-Department-Info",
			"X-Client-Version",
			"X-Client-Platform",
			"X-Client-Product",
			"X-Device-Token",
			"accept-language",
			"sec-fetch-mode",
			"accept-encoding",
			"content-length",
		}
		if !reflect.DeepEqual(names, want) {
			t.Fatalf("联网搜索 undici 线序/大小写不匹配：\ngot:  %v\nwant: %v", names, want)
		}
		if kv["connection"] != "keep-alive" || kv["accept-encoding"] != acceptEncodingNodeFetch {
			t.Fatalf("connection=%q accept-encoding=%q", kv["connection"], kv["accept-encoding"])
		}
		if v, ok := kv["X-Department-Info"]; !ok || v != "" {
			t.Fatalf("空值 X-Department-Info 应保留：present=%v val=%q", ok, v)
		}
	})

	t.Run("网页一次性登录码：默认 accept 与 user-agent 小写置尾且无 req/v3 UA 泄漏", func(t *testing.T) {
		lines := captureWorkBuddyWire(t, func(_ string, c *Client) {
			a := cnAuth()
			a.RefreshToken = "rt-fixture"
			_, _ = c.fetchDeviceAuthCode(a)
		})
		names, kv := headerNamesAndMap(t, lines)
		want := []string{
			"host",
			"connection",
			"Content-Type",
			"X-User-Id",
			"Authorization",
			"X-Domain",
			"X-Refresh-Token",
			"accept",
			"accept-language",
			"sec-fetch-mode",
			"user-agent",
			"accept-encoding",
			"content-length",
		}
		if !reflect.DeepEqual(names, want) {
			t.Fatalf("device/auth/code undici 线序/大小写不匹配：\ngot:  %v\nwant: %v", names, want)
		}
		if kv["user-agent"] != "node" || kv["accept"] != "*/*" || kv["content-length"] != "0" {
			t.Fatalf("undici 默认头值异常：ua=%q accept=%q cl=%q", kv["user-agent"], kv["accept"], kv["content-length"])
		}
	})
}

func TestWorkBuddyWireBrowserPassthroughAndFallback(t *testing.T) {
	t.Cleanup(func() { SetTLSMimic(true) })

	t.Run("官网网页请求 Host 置顶并还原 Sec-CH-UA 大小写，不混用 axios 尾置 Host", func(t *testing.T) {
		SetTLSMimic(true)
		lines := captureWorkBuddyWire(t, func(baseURL string, c *Client) {
			req, _ := newAccountRequest(withWorkBuddyWire(context.Background(), wbWireBrowser), cnAuth(), http.MethodPost, baseURL+"/v2/activity/growth/tasks", bytes.NewReader([]byte("{}")))
			c.webHeaders(req, cnAuth(), webPageGrowthCenter)
			req.Header.Set("Cookie", "session=fixture")
			resp, err := doDecoded(c.HTTP, req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
		})
		names, kv := headerNamesAndMap(t, lines)
		if names[0] != "Host" || names[1] != "Connection" || kv["Connection"] != "keep-alive" {
			t.Fatalf("网页请求应 Host/Connection 置顶：%v", names[:min(4, len(names))])
		}
		if _, ok := kv["Sec-CH-UA"]; !ok {
			t.Fatalf("网页请求应还原 Sec-CH-UA 大小写：%v", names)
		}
		if kv["Cookie"] != "session=fixture" {
			t.Fatalf("Cookie 丢失：%q", kv["Cookie"])
		}
	})

	t.Run("client_name=SaaS 透传不改写头序且绝不泄漏 req/v3 默认 UA", func(t *testing.T) {
		SetTLSMimic(true)
		lines := captureWorkBuddyWire(t, func(baseURL string, c *Client) {
			c.ClientName = "SaaS"
			req, _ := newAccountRequest(withWorkBuddyWire(context.Background(), c.desktopWireKind(wbWireAxiosDirect)), cnAuth(), http.MethodPost, baseURL+"/billing/meter/get-user-resource-summary", bytes.NewReader([]byte("{}")))
			c.authServiceHeaders(req, cnAuth()) // SaaS 下不设 UA
			resp, err := doDecoded(c.HTTP, req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
		})
		names, kv := headerNamesAndMap(t, lines)
		if names[0] != "Host" {
			t.Fatalf("SaaS 透传应保留标准库 Host 置顶：%v", names)
		}
		if strings.Contains(kv["User-Agent"], "req/v3") {
			t.Fatalf("透传路径绝不能泄漏 req/v3 默认 UA：%q", kv["User-Agent"])
		}
		if _, hasConn := kv["Connection"]; hasConn {
			t.Fatalf("SaaS 透传不应注入 Connection: keep-alive：%v", lines)
		}
	})

	t.Run("关闭 tls_fingerprint 立即回落 Go 标准库头序与大小写", func(t *testing.T) {
		SetTLSMimic(false)
		lines := captureWorkBuddyWire(t, func(_ string, c *Client) {
			rc, status, _, err := c.ChatStreamContext(context.Background(), cnAuth(), []byte(`{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`), "", ChatMeta{})
			if err != nil || status != http.StatusOK {
				t.Fatalf("回落标准库失败: status=%d err=%v", status, err)
			}
			_ = rc.Close()
		})
		names, kv := headerNamesAndMap(t, lines)
		if names[0] != "Host" {
			t.Fatalf("关闭 tls_fingerprint 应回落标准库 Host 置顶：%v", names[:min(5, len(names))])
		}
		if _, ok := kv["Traceparent"]; !ok {
			t.Fatalf("关闭 tls_fingerprint 应回落标准库规范化 Traceparent：%v", names)
		}
		if _, hasConn := kv["Connection"]; hasConn {
			t.Fatalf("关闭 tls_fingerprint 不应注入 Connection: keep-alive：%v", lines)
		}
	})

	t.Run("未列出的动态扩展头落于业务头与尾协议头之间，绝不跑到 Host/Connection 之后", func(t *testing.T) {
		SetTLSMimic(true)
		lines := captureWorkBuddyWire(t, func(baseURL string, c *Client) {
			req, _ := newAccountRequest(withWorkBuddyWire(context.Background(), wbWireFramework), cnAuth(), http.MethodPost, baseURL+"/v2/report", bytes.NewReader([]byte("[]")))
			c.BillingHeaders(req, cnAuth())
			req.Header.Set("X-Custom-Z", "z")
			req.Header.Set("X-Custom-A", "a")
			resp, err := doDecoded(c.HTTP, req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
		})
		names, _ := headerNamesAndMap(t, lines)
		n := len(names)
		if n < 6 {
			t.Fatalf("头数量异常：%v", names)
		}
		tail := names[n-6:]
		wantTail := []string{"X-Custom-A", "X-Custom-Z", "Content-Length", "Accept-Encoding", "Host", "Connection"}
		if !reflect.DeepEqual(tail, wantTail) {
			t.Fatalf("动态头尾部位置不匹配：\ngot:  %v\nwant: %v", tail, wantTail)
		}
	})
}
