// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"math/rand/v2"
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

// TestChatStreamContextUpstreamGzip 验证出站 gzip 触发边界：官方入口大包压缩、自定义中转跳过、
// 小包跳过、压缩后未变小时回退明文、开关关闭不压。
func TestChatStreamContextUpstreamGzip(t *testing.T) {
	largeBody := []byte(`{"model":"glm-5.2","messages":[{"role":"user","content":"` + strings.Repeat("长上下文文本<tag>&ok ", 5000) + `"}]}`)
	smallBody := []byte(`{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}]}`)
	// 非 JSON 伪随机字节（>= 64KB）：prepareChatBody 原样透传，gzip BestSpeed 必然膨胀。
	rng := rand.New(rand.NewPCG(1, 2))
	incompressible := make([]byte, upGzipMinBytes+4096)
	for i := range incompressible {
		incompressible[i] = byte(rng.UintN(256))
	}
	incompressible[0] = 'X' // 明确非 JSON 对象，避免偶发首字节为 '{'

	cnAcct := &auth.Auth{UID: "u-cn", AccessToken: "at-cn"}
	globalAcct := &auth.Auth{UID: "u-gl", AccessToken: "at-gl", Domain: "www.workbuddy.ai"}

	cases := []struct {
		name       string
		enable     bool
		baseCN     string
		baseGlobal string
		globalOn   bool
		acct       *auth.Auth
		body       []byte
		wantGzip   bool
	}{
		{"官方国内入口大包启用gzip", true, cnProductEndpoint, "", false, cnAcct, largeBody, true},
		{"官方国际入口大包启用gzip", true, cnProductEndpoint, "", true, globalAcct, largeBody, true},
		{"自定义国内中转跳过gzip", true, "https://relay.example.com", "", false, cnAcct, largeBody, false},
		{"自定义国际中转跳过gzip", true, cnProductEndpoint, "https://relay-gl.example.com", true, globalAcct, largeBody, false},
		{"小于64KB跳过gzip", true, cnProductEndpoint, "", false, cnAcct, smallBody, false},
		{"不可压缩数据回退明文", true, cnProductEndpoint, "", false, cnAcct, incompressible, false},
		{"默认关闭不压", false, cnProductEndpoint, "", false, cnAcct, largeBody, false},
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
				if len(gotBody) >= len(plain) {
					t.Fatalf("启用 gzip 时出站大小应小于明文: gz=%d plain=%d", len(gotBody), len(plain))
				}
				if !bytes.Contains(plain, []byte("长上下文文本<tag>&ok")) {
					t.Fatalf("解压后缺少原消息内容")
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
