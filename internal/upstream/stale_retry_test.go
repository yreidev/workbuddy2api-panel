// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

type stubTimeoutNetErr struct{}

func (stubTimeoutNetErr) Error() string   { return "i/o timeout" }
func (stubTimeoutNetErr) Timeout() bool   { return true }
func (stubTimeoutNetErr) Temporary() bool { return true }

func TestShouldRetryStaleReusedConn(t *testing.T) {
	writeClosed := &net.OpError{Op: "write", Net: "tcp", Err: net.ErrClosed}
	writeReset := &net.OpError{Op: "write", Net: "tcp", Err: syscall.ECONNRESET}
	readReset := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}

	cases := []struct {
		name         string
		err          error
		reused       bool
		wroteOK      bool
		gotFirstByte bool
		elapsed      time.Duration
		want         bool
	}{
		{"复用连接写阶段已关闭（不限耗时）", writeClosed, true, false, false, 5 * time.Second, true},
		{"复用连接写阶段 ECONNRESET", writeReset, true, false, false, 3 * time.Second, true},
		{"复用连接未写完即 EPIPE", syscall.EPIPE, true, false, false, 100 * time.Millisecond, true},
		{"复用连接未写完即 EOF", io.EOF, true, false, false, 100 * time.Millisecond, true},
		{"复用连接小正文写出后毫秒级 EOF", io.EOF, true, true, false, 50 * time.Millisecond, true},
		{"复用连接小正文写出后毫秒级 server closed idle", errors.New("http: server closed idle connection"), true, true, false, 50 * time.Millisecond, true},
		{"复用连接小正文写出后毫秒级读 reset", readReset, true, true, false, 50 * time.Millisecond, true},
		{"复用连接已写出且超 2s 后 EOF 不重试防重复扣费", io.EOF, true, true, false, 2 * time.Second, false},
		{"复用连接已写出且超 2s 后读 reset 不重试", readReset, true, true, false, 3 * time.Second, false},
		{"新建连接写失败绝不重试", writeClosed, false, false, false, 10 * time.Millisecond, false},
		{"已收到响应首字节绝不重试", writeClosed, true, false, true, 10 * time.Millisecond, false},
		{"调用方取消绝不重试", context.Canceled, true, false, false, 10 * time.Millisecond, false},
		{"超时错误绝不重试", stubTimeoutNetErr{}, true, false, false, 10 * time.Millisecond, false},
		{"代理路由错误绝不重试", &RouteError{Proxy: "p1", Err: net.ErrClosed}, true, false, false, 10 * time.Millisecond, false},
		{"代理拨号错误绝不重试", &proxyDialError{err: net.ErrClosed}, true, false, false, 10 * time.Millisecond, false},
		{"普通未知错误不重试", errors.New("unexpected protocol error"), true, false, false, 10 * time.Millisecond, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldRetryStaleReusedConn(tc.err, tc.reused, tc.wroteOK, tc.gotFirstByte, tc.elapsed); got != tc.want {
				t.Fatalf("shouldRetryStaleReusedConn = %v, want %v", got, tc.want)
			}
		})
	}
}

type staleTraceRT struct {
	mu      sync.Mutex
	calls   int
	closed  int
	reqIDs  []string
	handler func(call int, req *http.Request) (*http.Response, error)
}

func (r *staleTraceRT) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.calls++
	n := r.calls
	r.reqIDs = append(r.reqIDs, req.Header.Get("X-Request-ID"))
	r.mu.Unlock()
	return r.handler(n, req)
}

func (r *staleTraceRT) CloseIdleConnections() {
	r.mu.Lock()
	r.closed++
	r.mu.Unlock()
}

func TestChatStreamRetriesStaleReusedConn(t *testing.T) {
	globalAcct := &auth.Auth{UID: "u-global", AccessToken: "at-g", Domain: "www.workbuddy.ai"}
	reqBody := []byte(`{"model":"deepseek-v4.1-flash-sg","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	t.Run("复用连接写阶段 use of closed network connection 清池重拨成功且保留请求头", func(t *testing.T) {
		rt := &staleTraceRT{
			handler: func(call int, req *http.Request) (*http.Response, error) {
				tr := httptrace.ContextClientTrace(req.Context())
				if call == 1 {
					if tr != nil && tr.GotConn != nil {
						tr.GotConn(httptrace.GotConnInfo{Reused: true})
					}
					return nil, &net.OpError{Op: "write", Net: "tcp", Err: net.ErrClosed}
				}
				if tr != nil && tr.GotConn != nil {
					tr.GotConn(httptrace.GotConnInfo{Reused: false})
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader("data: [DONE]\n\n")),
				}, nil
			},
		}
		c := &Client{ChatHTTP: &http.Client{Transport: rt}, GlobalEnabled: true, ChatBaseGlobal: "https://www.workbuddy.ai"}
		rc, status, _, err := c.ChatStreamContext(context.Background(), globalAcct, reqBody, "", ChatMeta{})
		if err != nil || status != http.StatusOK {
			t.Fatalf("重拨应成功：status=%d err=%v", status, err)
		}
		_ = rc.Close()
		if rt.calls != 2 || rt.closed != 1 {
			t.Fatalf("calls=%d closed=%d，期望 2/1", rt.calls, rt.closed)
		}
		if rt.reqIDs[0] == "" || rt.reqIDs[0] != rt.reqIDs[1] {
			t.Fatalf("重试前后 X-Request-ID 应一致：%v", rt.reqIDs)
		}
	})

	t.Run("新建连接失败不重试", func(t *testing.T) {
		rt := &staleTraceRT{
			handler: func(_ int, req *http.Request) (*http.Response, error) {
				if tr := httptrace.ContextClientTrace(req.Context()); tr != nil && tr.GotConn != nil {
					tr.GotConn(httptrace.GotConnInfo{Reused: false})
				}
				return nil, &net.OpError{Op: "write", Net: "tcp", Err: net.ErrClosed}
			},
		}
		c := &Client{ChatHTTP: &http.Client{Transport: rt}, GlobalEnabled: true, ChatBaseGlobal: "https://www.workbuddy.ai"}
		_, _, _, err := c.ChatStreamContext(context.Background(), globalAcct, reqBody, "", ChatMeta{})
		if err == nil {
			t.Fatal("新建连接失败应返回错误")
		}
		if rt.calls != 1 {
			t.Fatalf("新建连接失败不应重试：calls=%d", rt.calls)
		}
	})

	t.Run("已收到响应首字节不重试", func(t *testing.T) {
		rt := &staleTraceRT{
			handler: func(_ int, req *http.Request) (*http.Response, error) {
				if tr := httptrace.ContextClientTrace(req.Context()); tr != nil {
					if tr.GotConn != nil {
						tr.GotConn(httptrace.GotConnInfo{Reused: true})
					}
					if tr.GotFirstResponseByte != nil {
						tr.GotFirstResponseByte()
					}
				}
				return nil, io.EOF
			},
		}
		c := &Client{ChatHTTP: &http.Client{Transport: rt}, GlobalEnabled: true, ChatBaseGlobal: "https://www.workbuddy.ai"}
		_, _, _, err := c.ChatStreamContext(context.Background(), globalAcct, reqBody, "", ChatMeta{})
		if err == nil {
			t.Fatal("收到首字节后失败应返回错误")
		}
		if rt.calls != 1 {
			t.Fatalf("已收到首字节不应重试：calls=%d", rt.calls)
		}
	})

	t.Run("重拨后仍失败最多试两次不死循环", func(t *testing.T) {
		rt := &staleTraceRT{
			handler: func(_ int, req *http.Request) (*http.Response, error) {
				if tr := httptrace.ContextClientTrace(req.Context()); tr != nil && tr.GotConn != nil {
					tr.GotConn(httptrace.GotConnInfo{Reused: true})
				}
				return nil, &net.OpError{Op: "write", Net: "tcp", Err: net.ErrClosed}
			},
		}
		c := &Client{ChatHTTP: &http.Client{Transport: rt}, GlobalEnabled: true, ChatBaseGlobal: "https://www.workbuddy.ai"}
		_, _, _, err := c.ChatStreamContext(context.Background(), globalAcct, reqBody, "", ChatMeta{})
		if err == nil {
			t.Fatal("两次均失败应返回错误")
		}
		if rt.calls != 2 {
			t.Fatalf("最多只应重试 1 次（总计 2 次）：calls=%d", rt.calls)
		}
	})

	t.Run("真实本地 TCP 回环复用被服务端掐断的空闲连接发大正文 POST 自动重拨成功", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer ln.Close()

		var accepted atomic.Int32
		firstConnClosed := make(chan struct{})
		done := make(chan struct{})
		defer close(done)

		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				n := accepted.Add(1)
				go func(c net.Conn, idx int32) {
					defer c.Close()
					br := bufio.NewReader(c)
					req, err := http.ReadRequest(br)
					if err != nil {
						return
					}
					_, _ = io.Copy(io.Discard, req.Body)
					_ = req.Body.Close()
					body := "data: [DONE]\n\n"
					_, _ = fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nContent-Length: %d\r\nConnection: keep-alive\r\n\r\n%s", len(body), body)
					if idx == 1 {
						// 模拟边缘节点在连接空闲后主动关闭 TCP（先等客户端把连接放回空闲池）
						select {
						case <-time.After(30 * time.Millisecond):
						case <-done:
							return
						}
						_ = c.Close()
						close(firstConnClosed)
						return
					}
					<-done
				}(conn, n)
			}
		}()

		tr := &http.Transport{
			MaxIdleConns:    10,
			IdleConnTimeout: 10 * time.Second,
		}
		defer tr.CloseIdleConnections()
		c := &Client{
			ChatHTTP:      &http.Client{Transport: tr},
			GlobalEnabled: true, ChatBaseGlobal: "http://" + ln.Addr().String(),
		}

		// 第一次请求：建立 keep-alive 连接并读完 body 归还空闲池。
		rc1, st1, _, err := c.ChatStreamContext(context.Background(), globalAcct, reqBody, "", ChatMeta{})
		if err != nil || st1 != http.StatusOK {
			t.Fatalf("第一次请求失败：status=%d err=%v", st1, err)
		}
		_, _ = io.Copy(io.Discard, rc1)
		_ = rc1.Close()

		<-firstConnClosed

		// 第二次请求发送大正文（64 KiB），即便复用到已关连接也能自动清池重拨成功。
		bigBody := []byte(`{"model":"deepseek-v4.1-flash-sg","stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("x", 64*1024) + `"}]}`)
		rc2, st2, _, err := c.ChatStreamContext(context.Background(), globalAcct, bigBody, "", ChatMeta{})
		if err != nil || st2 != http.StatusOK {
			t.Fatalf("大正文第二次请求应自动恢复成功：status=%d err=%v", st2, err)
		}
		_, _ = io.Copy(io.Discard, rc2)
		_ = rc2.Close()

		if got := accepted.Load(); got < 2 {
			t.Fatalf("应重新建立第二条连接：accepted=%d", got)
		}
	})

	t.Run("生产 routedTransport（ProfileWorkBuddy + req 线序栈）复用已关空闲连接发 64 KiB POST 自动重拨成功且保持线序", func(t *testing.T) {
		t.Cleanup(func() { SetTLSMimic(true) })
		SetTLSMimic(true)

		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer ln.Close()

		var accepted atomic.Int32
		firstConnClosed := make(chan struct{})
		secondConnHeader := make(chan []string, 1)
		done := make(chan struct{})
		defer close(done)

		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				n := accepted.Add(1)
				go func(c net.Conn, idx int32) {
					defer c.Close()
					br := bufio.NewReader(c)
					if idx == 2 {
						_, _ = br.ReadString('\n')
						var lines []string
						var cl int
						for {
							line, err := br.ReadString('\n')
							if err != nil {
								return
							}
							line = strings.TrimRight(line, "\r\n")
							if line == "" {
								break
							}
							lines = append(lines, line)
							if strings.HasPrefix(line, "Content-Length:") {
								_, _ = fmt.Sscanf(strings.TrimPrefix(line, "Content-Length:"), "%d", &cl)
							}
						}
						if cl > 0 {
							_, _ = io.CopyN(io.Discard, br, int64(cl))
						}
						secondConnHeader <- lines
					} else {
						req, err := http.ReadRequest(br)
						if err != nil {
							return
						}
						_, _ = io.Copy(io.Discard, req.Body)
						_ = req.Body.Close()
					}
					body := "data: [DONE]\n\n"
					_, _ = fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nContent-Length: %d\r\nConnection: keep-alive\r\n\r\n%s", len(body), body)
					if idx == 1 {
						select {
						case <-time.After(30 * time.Millisecond):
						case <-done:
							return
						}
						_ = c.Close()
						close(firstConnClosed)
						return
					}
					<-done
				}(conn, n)
			}
		}()

		routes := newRouteTable(newTransport(nil))
		rt := routedTransport{routes}
		defer rt.CloseIdleConnections()

		c := &Client{
			ChatHTTP:       &http.Client{Transport: rt},
			GlobalEnabled:  true,
			ChatBaseGlobal: "http://" + ln.Addr().String(),
			routes:         routes,
		}

		rc1, st1, _, err := c.ChatStreamContext(context.Background(), globalAcct, reqBody, "", ChatMeta{})
		if err != nil || st1 != http.StatusOK {
			t.Fatalf("第一次请求失败：status=%d err=%v", st1, err)
		}
		_, _ = io.Copy(io.Discard, rc1)
		_ = rc1.Close()

		<-firstConnClosed

		bigBody := []byte(`{"model":"deepseek-v4.1-flash-sg","stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("x", 64*1024) + `"}]}`)
		rc2, st2, _, err := c.ChatStreamContext(context.Background(), globalAcct, bigBody, "", ChatMeta{})
		if err != nil || st2 != http.StatusOK {
			t.Fatalf("WorkBuddy 线序栈大正文重拨应成功：status=%d err=%v", st2, err)
		}
		_, _ = io.Copy(io.Discard, rc2)
		_ = rc2.Close()

		if got := accepted.Load(); got < 2 {
			t.Fatalf("应重新建立第二条连接：accepted=%d", got)
		}
		wire := <-secondConnHeader
		if len(wire) < 2 || wire[len(wire)-1] != "Connection: keep-alive" || !strings.HasPrefix(wire[len(wire)-2], "Host:") {
			t.Fatalf("重拨后的 WorkBuddy 线序尾部异常：%v", wire[max(0, len(wire)-4):])
		}
	})
}

func TestSearchRetriesStaleReusedConn(t *testing.T) {
	globalAcct := &auth.Auth{UID: "u-global", AccessToken: "at-g", Domain: "www.workbuddy.ai"}

	t.Run("搜索复用旧连接写失败自动重拨成功且 X-Request-ID 不变", func(t *testing.T) {
		rt := &staleTraceRT{
			handler: func(call int, req *http.Request) (*http.Response, error) {
				tr := httptrace.ContextClientTrace(req.Context())
				if call == 1 {
					if tr != nil && tr.GotConn != nil {
						tr.GotConn(httptrace.GotConnInfo{Reused: true})
					}
					return nil, &net.OpError{Op: "write", Net: "tcp", Err: net.ErrClosed}
				}
				if tr != nil && tr.GotConn != nil {
					tr.GotConn(httptrace.GotConnInfo{Reused: false})
				}
				return jsonResp(http.StatusOK, `{"code":0,"provider":"bocha","results":[{"title":"ok","url":"https://example.com","snippet":"hi"}],"total_results":1}`), nil
			},
		}
		c := &Client{HTTP: &http.Client{Transport: rt}, GlobalEnabled: true, ChatBaseGlobal: "https://www.workbuddy.ai"}
		out, err := c.Search(context.Background(), globalAcct, SearchQuery{Query: "golang"}, ChatMeta{})
		if err != nil || out == nil || len(out.Results) != 1 {
			t.Fatalf("搜索重拨应成功：out=%+v err=%v", out, err)
		}
		if rt.calls != 2 || rt.closed != 1 {
			t.Fatalf("calls=%d closed=%d，期望 2/1", rt.calls, rt.closed)
		}
		if rt.reqIDs[0] == "" || rt.reqIDs[0] != rt.reqIDs[1] {
			t.Fatalf("重试前后 X-Request-ID 应一致：%v", rt.reqIDs)
		}
	})

	t.Run("搜索新建连接失败不重试", func(t *testing.T) {
		rt := &staleTraceRT{
			handler: func(_ int, req *http.Request) (*http.Response, error) {
				if tr := httptrace.ContextClientTrace(req.Context()); tr != nil && tr.GotConn != nil {
					tr.GotConn(httptrace.GotConnInfo{Reused: false})
				}
				return nil, &net.OpError{Op: "write", Net: "tcp", Err: net.ErrClosed}
			},
		}
		c := &Client{HTTP: &http.Client{Transport: rt}, GlobalEnabled: true, ChatBaseGlobal: "https://www.workbuddy.ai"}
		if _, err := c.Search(context.Background(), globalAcct, SearchQuery{Query: "golang"}, ChatMeta{}); err == nil {
			t.Fatal("新建连接失败应返回错误")
		}
		if rt.calls != 1 {
			t.Fatalf("新建连接失败不应重试：calls=%d", rt.calls)
		}
	})
}
