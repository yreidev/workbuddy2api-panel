// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

type gzipRTFunc func(*http.Request) (*http.Response, error)

func (f gzipRTFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestGzipBytesRoundTrip 出站 gzip 压缩可被标准 gzip 解开，且对长上下文这种可压缩文本确实变小。
func TestGzipBytesRoundTrip(t *testing.T) {
	src := bytes.Repeat([]byte(`{"role":"user","content":"<hello> & world 你好 1234567890"}`), 4000)
	gz, err := gzipBytes(src)
	if err != nil {
		t.Fatalf("gzipBytes: %v", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(out, src) {
		t.Fatalf("解压结果与原 body 不一致: got %d bytes want %d", len(out), len(src))
	}
	if len(gz) >= len(src) {
		t.Fatalf("压缩后没有变小: %d -> %d", len(src), len(gz))
	}
}

// TestChatStreamContextUpstreamGzip 验证出站 gzip 触发边界（对齐官方 5.13.2 / 5.13.4 GzipRequestProcessor）：
// 两域官方入口大小正文均压缩（无 64KB 阈值），自定义中转、client_name=SaaS 与开关关闭不压。
func TestChatStreamContextUpstreamGzip(t *testing.T) {
	largeBody := []byte(`{"model":"glm-5.2","messages":[{"role":"user","content":"` + strings.Repeat("长上下文文本<tag>&ok ", 5000) + `"}]}`)
	smallBody := []byte(`{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}]}`)

	cnAcct := &auth.Auth{UID: "u-cn", AccessToken: "at-cn"}
	globalAcct := &auth.Auth{UID: "u-gl", AccessToken: "at-gl", Domain: "www.workbuddy.ai"}

	cases := []struct {
		name       string
		enable     bool
		clientName string
		baseCN     string
		baseGlobal string
		globalOn   bool
		acct       *auth.Auth
		body       []byte
		wantGzip   bool
	}{
		{"官方国内入口大包启用gzip", true, "", cnProductEndpoint, "", false, cnAcct, largeBody, true},
		{"官方国内入口小包同样启用gzip", true, "", cnProductEndpoint, "", false, cnAcct, smallBody, true},
		{"官方国际入口大包启用gzip", true, "", cnProductEndpoint, "", true, globalAcct, largeBody, true},
		{"官方国际入口小包同样启用gzip", true, "", cnProductEndpoint, "", true, globalAcct, smallBody, true},
		{"自定义国内中转跳过gzip", true, "", "https://relay.example.com", "", false, cnAcct, largeBody, false},
		{"自定义国际中转跳过gzip", true, "", cnProductEndpoint, "https://relay-gl.example.com", true, globalAcct, largeBody, false},
		{"SaaS旧行为跳过gzip", true, "SaaS", cnProductEndpoint, "", false, cnAcct, largeBody, false},
		{"关闭开关不压", false, "", cnProductEndpoint, "", false, cnAcct, largeBody, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotEncoding string
			var gotBody []byte
			c := &Client{
				ChatBaseCN:     tc.baseCN,
				BillingBaseCN:  tc.baseCN,
				ChatBaseGlobal: tc.baseGlobal,
				GlobalEnabled:  tc.globalOn,
				ClientName:     tc.clientName,
				HTTP: &http.Client{Transport: gzipRTFunc(func(r *http.Request) (*http.Response, error) {
					gotEncoding = r.Header.Get("Content-Encoding")
					b, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					gotBody = b
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader("data: [DONE]\n\n")),
					}, nil
				})},
			}
			c.UpstreamGzip.Store(tc.enable)

			rc, status, _, err := c.ChatStreamContext(context.Background(), tc.acct, tc.body, "", ChatMeta{})
			if err != nil || status != http.StatusOK {
				t.Fatalf("ChatStreamContext status=%d err=%v", status, err)
			}
			_ = rc.Close()

			if tc.wantGzip {
				if gotEncoding != "gzip" {
					t.Fatalf("Content-Encoding=%q want gzip", gotEncoding)
				}
				zr, err := gzip.NewReader(bytes.NewReader(gotBody))
				if err != nil {
					t.Fatalf("解压出站 body 失败: %v", err)
				}
				plain, err := io.ReadAll(zr)
				if err != nil {
					t.Fatalf("读取解压 body 失败: %v", err)
				}
				if !bytes.Contains(plain, []byte(`"model":"glm-5.2"`)) {
					t.Fatalf("解压后缺少原消息内容: %s", string(plain))
				}
			} else {
				if gotEncoding != "" {
					t.Fatalf("不应设置 Content-Encoding，实际=%q", gotEncoding)
				}
				if len(gotBody) == 0 {
					t.Fatalf("出站明文 body 不应为空")
				}
			}
		})
	}
}

// TestChatStreamContextGzipPlaintextFallback 验证上游明确拒收 gzip（415 或 400+11101 '\x1f'）时
// 自动回退明文重试一次；普通业务 400（非 gzip 拒收）绝不重复发送。
func TestChatStreamContextGzipPlaintextFallback(t *testing.T) {
	cnAcct := &auth.Auth{UID: "u-cn-fb", AccessToken: "at-cn"}
	reqBody := []byte(`{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}]}`)

	cases := []struct {
		name       string
		firstCode  int
		firstBody  string
		wantRetry  bool
		wantStatus int
	}{
		{
			name:       "HTTP 415 拒收 gzip 自动回退明文成功",
			firstCode:  http.StatusUnsupportedMediaType,
			firstBody:  `{"code":415,"msg":"unsupported content-encoding"}`,
			wantRetry:  true,
			wantStatus: http.StatusOK,
		},
		{
			name:       "HTTP 400 11101 invalid character x1f 自动回退明文成功",
			firstCode:  http.StatusBadRequest,
			firstBody:  `{"code":11101,"msg":"Unmarshal chat params failed: invalid character '\\x1f' looking for beginning of value"}`,
			wantRetry:  true,
			wantStatus: http.StatusOK,
		},
		{
			name:       "普通参数错误 11101 不误触发明文重试",
			firstCode:  http.StatusBadRequest,
			firstBody:  `{"code":11101,"msg":"Unmarshal chat params failed: invalid character 'x'"}`,
			wantRetry:  false,
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			var encodings []string
			c := &Client{
				ChatBaseCN:    cnProductEndpoint,
				BillingBaseCN: cnProductEndpoint,
				HTTP: &http.Client{Transport: gzipRTFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					encodings = append(encodings, r.Header.Get("Content-Encoding"))
					raw, _ := io.ReadAll(r.Body)
					if calls == 1 {
						if r.Header.Get("Content-Encoding") != "gzip" || len(raw) < 2 || raw[0] != 0x1f || raw[1] != 0x8b {
							t.Fatalf("首轮应发标准 gzip 魔数正文，got enc=%q len=%d", r.Header.Get("Content-Encoding"), len(raw))
						}
						return &http.Response{
							StatusCode: tc.firstCode,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(tc.firstBody)),
						}, nil
					}
					if r.Header.Get("Content-Encoding") != "" || !bytes.Contains(raw, []byte(`"model":"glm-5.2"`)) {
						t.Fatalf("回退重发应为明文 JSON，got enc=%q body=%q", r.Header.Get("Content-Encoding"), string(raw))
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader("data: [DONE]\n\n")),
					}, nil
				})},
			}
			c.UpstreamGzip.Store(true)

			rc, status, _, err := c.ChatStreamContext(context.Background(), cnAcct, reqBody, "", ChatMeta{})
			if rc != nil {
				_ = rc.Close()
			}
			if status != tc.wantStatus {
				t.Fatalf("status=%d want %d (err=%v)", status, tc.wantStatus, err)
			}
			if tc.wantRetry {
				if err != nil || calls != 2 || encodings[0] != "gzip" || encodings[1] != "" {
					t.Fatalf("回退重发异常: err=%v calls=%d encodings=%v", err, calls, encodings)
				}
			} else {
				if err == nil || calls != 1 {
					t.Fatalf("不应触发明文重发: err=%v calls=%d", err, calls)
				}
			}
		})
	}
}
