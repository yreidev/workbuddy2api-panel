// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/reqlog"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

func TestSanitizeAndTerminalLogError(t *testing.T) {
	if got := sanitizeLogError(`Post "https://user:secret@203.0.113.9:8443/v2/chat": read tcp [2001:db8::1]:54321->203.0.113.9:8443: connection reset by peer`); strings.Contains(got, "secret") ||
		strings.Contains(got, "203.0.113.9") || strings.Contains(got, "2001:db8::1") ||
		!strings.Contains(got, "https://<redacted>@<IP>:8443/v2/chat") || !strings.Contains(got, "connection reset by peer") {
		t.Fatalf("sanitizeLogError 脱敏不完整：%q", got)
	}

	if got := terminalLogError(nil); got != "" {
		t.Fatalf("nil 应返回空串，实际 %q", got)
	}
	if got := terminalLogError(&upstream.Error{Kind: upstream.ErrServer, Status: 502, Msg: "502 Bad Gateway"}); got != "" {
		t.Fatalf("有正文的上游错误应返回空串（沿用响应体），实际 %q", got)
	}
	if got := terminalLogError(&upstream.Error{Kind: upstream.ErrServer, Status: 502, Msg: "   "}); got != "upstream server (http 502, empty body)" {
		t.Fatalf("空正文 502 留痕 = %q", got)
	}
	if got := terminalLogError(&upstream.Error{Kind: upstream.ErrWafBlock, Status: 403, Msg: ""}); got != "upstream waf_block (http 403, empty body)" {
		t.Fatalf("空正文 403 留痕 = %q", got)
	}
	if got := terminalLogError(errors.New("read tcp 198.51.100.2:443: EOF")); !strings.HasPrefix(got, "upstream transport error: ") ||
		strings.Contains(got, "198.51.100.2") || !strings.Contains(got, "<IP>:443") || !strings.Contains(got, "EOF") {
		t.Fatalf("传输层错误留痕 = %q", got)
	}
	lre := &upstream.LargePayloadResetError{
		WireBytes: 2<<20 + 512*1024,
		RawBytes:  6 << 20,
		Gzipped:   true,
		Err:       errors.New("write tcp 198.51.100.2:443: connection reset by peer"),
	}
	if got := terminalLogError(lre); !strings.HasPrefix(got, "upstream large body reset ") ||
		!strings.Contains(got, "possible edge 401") || strings.Contains(got, "198.51.100.2") || !strings.Contains(got, "<IP>:443") {
		t.Fatalf(">2 MiB 大包重置留痕 = %q", got)
	}
}

func TestChatTerminalLogErrorTransportAndEmptyBody(t *testing.T) {
	fastRotate(t)

	t.Run("传输层断流保留脱敏根因而不泄露给客户端", func(t *testing.T) {
		up := fullClient(func(*http.Request) (*http.Response, error) {
			return nil, errors.New(`read tcp 198.51.100.4:50000->203.0.113.5:443: read: connection reset by peer`)
		})
		p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
		rl := reqlog.New(reqlog.Config{})
		h := NewHandler(Config{Pool: p, Upstream: up, RequestLog: rl})

		rec := chatReq(h)
		msg, code, _ := fullErrorBody(t, rec)
		if rec.Code != http.StatusServiceUnavailable || code != "no_healthy_account" || !strings.Contains(msg, "all accounts are temporarily unavailable") {
			t.Fatalf("客户端响应应保持安全泛化 503：code=%d errcode=%q msg=%q", rec.Code, code, msg)
		}
		if strings.Contains(msg, "203.0.113.5") || strings.Contains(msg, "connection reset") {
			t.Fatalf("客户端响应不应泄露传输层细节：%q", msg)
		}

		snap := rl.Snapshot()
		if len(snap.Recent) != 1 {
			t.Fatalf("请求日志条数 = %d，应为 1", len(snap.Recent))
		}
		ev := snap.Recent[0]
		if ev.Attempts != 1 || !strings.Contains(ev.Error, "upstream transport error:") ||
			!strings.Contains(ev.Error, "connection reset by peer") || !strings.Contains(ev.Error, "<IP>:443") ||
			strings.Contains(ev.Error, "203.0.113.5") || strings.Contains(ev.Error, "198.51.100.4") {
			t.Fatalf("请求记录应保留脱敏传输层根因：%+v", ev)
		}
	})

	t.Run("上游空正文 502 在请求记录标出状态码", func(t *testing.T) {
		up := fullClient(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusBadGateway,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		})
		p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
		rl := reqlog.New(reqlog.Config{})
		h := NewHandler(Config{Pool: p, Upstream: up, RequestLog: rl})

		rec := chatReq(h)
		msg, code, _ := fullErrorBody(t, rec)
		if rec.Code != http.StatusServiceUnavailable || code != "no_healthy_account" || !strings.Contains(msg, "all accounts are temporarily unavailable") {
			t.Fatalf("客户端响应 = %d %q %q", rec.Code, code, msg)
		}
		ev := rl.Snapshot().Recent[0]
		if ev.Error != "upstream server (http 502, empty body)" {
			t.Fatalf("空正文 502 请求记录原因 = %q，应为 upstream server (http 502, empty body)", ev.Error)
		}
	})

	t.Run("上游非空正文 502 仍保留原响应体", func(t *testing.T) {
		up := fullClient(func(*http.Request) (*http.Response, error) {
			return fullJSONResp(http.StatusBadGateway, `{"msg":"edge bad gateway"}`), nil
		})
		p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
		rl := reqlog.New(reqlog.Config{})
		h := NewHandler(Config{Pool: p, Upstream: up, RequestLog: rl})

		rec := chatReq(h)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
		ev := rl.Snapshot().Recent[0]
		if !strings.Contains(ev.Error, "edge bad gateway") || strings.Contains(ev.Error, "empty body") {
			t.Fatalf("非空正文 502 请求记录原因 = %q，应保留 edge bad gateway 原文", ev.Error)
		}
	})

	t.Run("上游超时在请求记录保留脱敏超时原因", func(t *testing.T) {
		up := fullClient(func(*http.Request) (*http.Response, error) {
			return nil, errors.Join(context.DeadlineExceeded, errors.New("dial tcp 203.0.113.8:443: i/o timeout"))
		})
		p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
		rl := reqlog.New(reqlog.Config{})
		h := NewHandler(Config{Pool: p, Upstream: up, RequestLog: rl})

		rec := chatReq(h)
		_, code, _ := fullErrorBody(t, rec)
		if rec.Code != http.StatusServiceUnavailable || code != "upstream_timeout" {
			t.Fatalf("code=%d errcode=%q body=%s", rec.Code, code, rec.Body)
		}
		ev := rl.Snapshot().Recent[0]
		if !strings.Contains(ev.Error, "upstream timeout:") || !strings.Contains(ev.Error, "<IP>:443") || strings.Contains(ev.Error, "203.0.113.8") {
			t.Fatalf("超时请求记录应含脱敏细节：%+v", ev)
		}
	})

	t.Run("真无可用账号仍记录通用 503 文案", func(t *testing.T) {
		p := testPoolWith()
		rl := reqlog.New(reqlog.Config{})
		h := NewHandler(Config{Pool: p, Upstream: fullClient(nil), RequestLog: rl})

		rec := chatReq(h)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status=%d", rec.Code)
		}
		ev := rl.Snapshot().Recent[0]
		if ev.Attempts != 0 || !strings.Contains(ev.Error, "all accounts are temporarily unavailable") {
			t.Fatalf("真无号请求记录 = %+v", ev)
		}
	})
}

func TestSearchTerminalLogErrorTransportAndEmptyBody(t *testing.T) {
	t.Run("搜索传输层错误写入请求记录并遮 IP", func(t *testing.T) {
		rig := &searchRig{reply: map[string]func() (*http.Response, error){
			"at-a": func() (*http.Response, error) {
				return nil, errors.New("dial tcp 203.0.113.11:443: EOF")
			},
			"at-b": func() (*http.Response, error) {
				return nil, errors.New("dial tcp 203.0.113.12:443: EOF")
			},
		}}
		rl := reqlog.New(reqlog.Config{})
		h, _ := newSearchHandler(t, rig, func(c *Config) { c.RequestLog = rl })

		rec := post(h, "/v1/search/messages", searchMessagesBody)
		if _, msg := anthropicErr(t, rec); rec.Code != http.StatusServiceUnavailable || !strings.Contains(msg, "all accounts are temporarily unavailable") {
			t.Fatalf("code=%d msg=%q", rec.Code, msg)
		}
		ev := rl.Snapshot().Recent[0]
		if !strings.Contains(ev.Error, "upstream transport error:") || !strings.Contains(ev.Error, "<IP>:443") ||
			strings.Contains(ev.Error, "203.0.113.11") || strings.Contains(ev.Error, "203.0.113.12") {
			t.Fatalf("搜索传输层请求记录 = %+v", ev)
		}
	})

	t.Run("搜索空正文 502 写入请求记录", func(t *testing.T) {
		empty502 := replyWith(http.StatusBadGateway, "")
		rig := &searchRig{reply: map[string]func() (*http.Response, error){"at-a": empty502, "at-b": empty502}}
		rl := reqlog.New(reqlog.Config{})
		h, _ := newSearchHandler(t, rig, func(c *Config) { c.RequestLog = rl })

		rec := post(h, "/v1/search/messages", searchMessagesBody)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
		}
		ev := rl.Snapshot().Recent[0]
		if ev.Error != "upstream server (http 502, empty body)" {
			t.Fatalf("搜索空正文 502 请求记录 = %q", ev.Error)
		}
	})
}

func TestChatLargeBodyEdgeResetProbeCloses401Loop(t *testing.T) {
	fastRotate(t)
	largeChatBody := `{"model":"deepseek-v4.1-flash","stream":false,"messages":[{"role":"user","content":"` + strings.Repeat("x", (2<<20)+1024) + `"}]}`

	postLargeChat := func(h *Handler) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(largeChatBody))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("大包 ECONNRESET 经余额探针确认 401 后按需刷新成功并重试返回 200", func(t *testing.T) {
		var refreshCalls atomic.Int32
		up := fullClient(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/v2/chat/completions":
				if req.Header.Get("Authorization") == "Bearer at-old" {
					return nil, syscall.ECONNRESET
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader("data: {\"id\":\"c1\",\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")),
				}, nil
			case "/billing/meter/get-user-resource-summary":
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("<html>401 Authorization Required</html>")),
				}, nil
			case "/v2/plugin/auth/token/refresh":
				refreshCalls.Add(1)
				return fullJSONResp(http.StatusOK, `{"code":0,"data":{"accessToken":"at-new","refreshToken":"rt-new","expiresIn":3600,"domain":"www.workbuddy.cn"}}`), nil
			case "/v2/plugin/account":
				return fullJSONResp(http.StatusOK, `{"code":0,"data":{"uid":"u1","nickname":"n1","type":"personal"}}`), nil
			default:
				t.Fatalf("意外上游路径: %s", req.URL.Path)
				return nil, nil
			}
		})
		up.UpstreamGzip.Store(false)
		acct := &auth.Auth{UID: "u1", AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: 9999999999}
		p := testPoolWith(acct)
		h := NewHandler(Config{Pool: p, Upstream: up, RequestLog: reqlog.New(reqlog.Config{})})

		rec := postLargeChat(h)
		if rec.Code != http.StatusOK {
			t.Fatalf("刷新重试后应返回 200，got %d body=%s", rec.Code, rec.Body.String())
		}
		if refreshCalls.Load() != 1 {
			t.Fatalf("应触发恰好 1 次按需刷新，got %d", refreshCalls.Load())
		}
		if got := acct.AccessTokenValue(); got != "at-new" {
			t.Fatalf("账号 accessToken 应已刷新为 at-new，got %q", got)
		}
	})

	t.Run("大包 ECONNRESET 探针确认 401 且刷新返回 12153 时立即禁用并换号成功", func(t *testing.T) {
		up := fullClient(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/v2/chat/completions":
				if req.Header.Get("Authorization") == "Bearer at-dead" {
					return nil, syscall.ECONNRESET
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader("data: {\"id\":\"c2\",\"choices\":[{\"delta\":{\"content\":\"backup\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")),
				}, nil
			case "/billing/meter/get-user-resource-summary":
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("<html>401 Authorization Required</html>")),
				}, nil
			case "/v2/plugin/auth/token/refresh":
				return fullJSONResp(http.StatusUnauthorized, `{"code":12153,"msg":"invalid_grant: refresh token revoked"}`), nil
			default:
				t.Fatalf("意外上游路径: %s", req.URL.Path)
				return nil, nil
			}
		})
		up.UpstreamGzip.Store(false)
		dead := &auth.Auth{UID: "u-dead", AccessToken: "at-dead", RefreshToken: "rt-dead", ExpiresAt: 9999999999}
		good := &auth.Auth{UID: "u-good", AccessToken: "at-good", RefreshToken: "rt-good", ExpiresAt: 9999999999}
		p := testPoolWith(dead, good)
		p.SetPriority("u-dead", -1) // 负数优先级更高，先选 u-dead
		h := NewHandler(Config{Pool: p, Upstream: up, RequestLog: reqlog.New(reqlog.Config{})})

		rec := postLargeChat(h)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "backup") {
			t.Fatalf("应禁用坏号并换号返回 200，got %d body=%s", rec.Code, rec.Body.String())
		}
		disabled := false
		for _, st := range p.List() {
			if st.UID == "u-dead" {
				disabled = st.Disabled
			}
		}
		if !disabled {
			t.Fatalf("刷新返回 12153 后 u-dead 应被禁用，pool=%+v", p.List())
		}
	})

	t.Run("大包 ECONNRESET 探针返回 200 时保留大包诊断留痕", func(t *testing.T) {
		up := fullClient(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/billing/meter/get-user-resource-summary" {
				return fullJSONResp(http.StatusOK, `{"code":0,"data":{"Packages":[]}}`), nil
			}
			return nil, errors.Join(syscall.ECONNRESET, errors.New("write tcp 203.0.113.20:443: connection reset by peer"))
		})
		up.UpstreamGzip.Store(false)
		p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
		rl := reqlog.New(reqlog.Config{})
		h := NewHandler(Config{Pool: p, Upstream: up, RequestLog: rl})

		rec := postLargeChat(h)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		ev := rl.Snapshot().Recent[0]
		if !strings.Contains(ev.Error, "upstream large body reset") ||
			!strings.Contains(ev.Error, "possible edge 401") ||
			strings.Contains(ev.Error, "203.0.113.20") {
			t.Fatalf("请求记录应写入脱敏的大包重置诊断文案：%+v", ev)
		}
	})
}
