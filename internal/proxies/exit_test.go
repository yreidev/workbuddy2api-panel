// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package proxies

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// TestParseExit 认 ip-api、ipify、别的带 ip 字段的 JSON，Cloudflare trace 那样的 key=value，纯文本 IP。
func TestParseExit(t *testing.T) {
	for _, c := range []struct {
		body string
		want Exit
		err  string
	}{
		{`{"status":"success","query":"1.2.3.4","country":"中国","regionName":"香港","city":"香港","isp":"某运营商"}`,
			Exit{IP: "1.2.3.4", Country: "中国", Region: "香港", City: "香港", ISP: "某运营商"}, ""},
		{` {"ip":"2001:db8::1"} `, Exit{IP: "2001:db8::1"}, ""},
		{`{"ip":"5.6.7.8","region":"东京","org":"某公司"}`, Exit{IP: "5.6.7.8", Region: "东京", ISP: "某公司"}, ""},
		{`{"status":"fail","message":"private range"}`, Exit{}, "查询失败：private range"},
		{`{bad`, Exit{}, "不是合法的 JSON"},
		{`{"country":"中国"}`, Exit{}, "没有 IP"},
		{"fl=1\nip=9.9.9.9\nloc=HK\n", Exit{IP: "9.9.9.9", Country: "HK"}, ""},
		{"ip=not-ip", Exit{}, "没有 IP"},
		{"1.1.1.1\n", Exit{IP: "1.1.1.1"}, ""},
		{"<html>", Exit{}, "没有 IP"},
	} {
		e, err := parseExit([]byte(c.body))
		switch {
		case c.err != "":
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("parseExit(%q) 错误 = %v，应含 %q", c.body, err, c.err)
			}
		case err != nil || *e != c.want:
			t.Errorf("parseExit(%q) = %+v %v，应为 %+v", c.body, e, err, c.want)
		}
	}
}

// TestProbeExit 按顺序问，第一个查到的为准；都没查到记下每个地址的原因；经代理问；没配地址用内置的。
func TestProbeExit(t *testing.T) {
	ctx := context.Background()
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"query":"7.7.7.7","country":"日本"}`))
	}))
	defer ok.Close()
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "busy", http.StatusTooManyRequests)
	}))
	defer fail.Close()
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("{"))
	}))
	defer cut.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	e := probeExit(ctx, "", []string{"http://[::1", fail.URL, ok.URL})
	if e.IP != "7.7.7.7" || e.Country != "日本" || e.Source != ok.URL || e.Error != "" {
		t.Fatalf("前面的失败了应接着问: %+v", e)
	}
	e = probeExit(ctx, "", []string{fail.URL, cut.URL, closed.URL})
	if e.IP != "" || !strings.Contains(e.Error, hostOf(fail.URL)+"：HTTP 429") ||
		!strings.Contains(e.Error, hostOf(cut.URL)+"：unexpected EOF") || !strings.Contains(e.Error, hostOf(closed.URL)+"：") ||
		strings.Count(e.Error, "；") != 2 {
		t.Fatalf("都没查到应记下每个的原因: %q", e.Error)
	}
	if e := probeExit(ctx, "::bad", nil); e.Error != "代理地址不对" {
		t.Fatalf("坏的代理地址: %+v", e)
	}

	// 假的 HTTP 代理：收到的是完整地址的请求，替目标回答。
	var mu sync.Mutex
	var seen []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.String())
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ip":"8.8.4.4"}`))
	}))
	defer proxy.Close()
	if e := probeExit(ctx, proxy.URL, []string{"http://exit.example/json"}); e.IP != "8.8.4.4" {
		t.Fatalf("经代理: %+v", e)
	}
	old := builtinExitURLs
	builtinExitURLs = []string{"http://builtin.example/"}
	t.Cleanup(func() { builtinExitURLs = old })
	if e := probeExit(ctx, proxy.URL, nil); e.Source != "http://builtin.example/" {
		t.Fatalf("没配地址用内置的: %+v", e)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(seen, " ") != "http://exit.example/json http://builtin.example/" {
		t.Fatalf("代理收到 %v", seen)
	}
	if hostOf("::bad") != "::bad" || hostOf("no-host") != "no-host" {
		t.Fatal("hostOf 解析不了原样返回")
	}
}

// TestProbeExitSOCKS5 查出口 IP 走 socks5:// 时本地解析（IPv4 优先），socks5h:// 交给代理解析，
// 端口实际是 HTTP 代理时给出排查提示。
func TestProbeExitSOCKS5(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ip":"198.51.100.88"}`))
	}))
	defer backend.Close()
	backendAddr := strings.TrimPrefix(backend.URL, "http://")

	startFakeSOCKS5 := func(t *testing.T) (string, func() ([]string, []byte)) {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		var mu sync.Mutex
		var targets []string
		var atyps []byte
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					br := bufio.NewReader(c)
					readN := func(n int) []byte {
						b := make([]byte, n)
						if _, err := io.ReadFull(br, b); err != nil {
							return nil
						}
						return b
					}
					hello := readN(2)
					if hello == nil || readN(int(hello[1])) == nil {
						return
					}
					_, _ = c.Write([]byte{5, 0})
					head := readN(4)
					if head == nil {
						return
					}
					var host string
					switch head[3] {
					case 1:
						b := readN(4)
						if b == nil {
							return
						}
						host = net.IP(b).String()
					case 3:
						n := readN(1)
						if n == nil {
							return
						}
						b := readN(int(n[0]))
						if b == nil {
							return
						}
						host = string(b)
					case 4:
						b := readN(16)
						if b == nil {
							return
						}
						host = net.IP(b).String()
					default:
						return
					}
					port := readN(2)
					if port == nil {
						return
					}
					mu.Lock()
					targets = append(targets, net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port)))))
					atyps = append(atyps, head[3])
					mu.Unlock()
					up, err := net.Dial("tcp", backendAddr)
					if err != nil {
						return
					}
					defer up.Close()
					_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
					go func() { _, _ = io.Copy(up, br); _ = up.Close() }()
					_, _ = io.Copy(c, up)
				}(c)
			}
		}()
		return ln.Addr().String(), func() ([]string, []byte) {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), targets...), append([]byte(nil), atyps...)
		}
	}

	t.Run("socks5 本地解析 IPv4 优先", func(t *testing.T) {
		old := exitLookupIP
		exitLookupIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
			if host != "exit.example" {
				t.Fatalf("意外的解析域名 %s", host)
			}
			return []net.IPAddr{{IP: net.ParseIP("2001:db8::9")}, {IP: net.ParseIP("203.0.113.5")}}, nil
		}
		t.Cleanup(func() { exitLookupIP = old })
		addr, seen := startFakeSOCKS5(t)
		e := probeExit(context.Background(), "socks5://"+addr, []string{"http://exit.example/json"})
		if e.IP != "198.51.100.88" || e.Error != "" {
			t.Fatalf("socks5 探测出口失败: %+v", e)
		}
		targets, atyps := seen()
		if !reflect.DeepEqual(targets, []string{"203.0.113.5:80"}) || !reflect.DeepEqual(atyps, []byte{1}) {
			t.Fatalf("socks5 应发 IPv4: targets=%v atyps=%v", targets, atyps)
		}
	})

	t.Run("socks5h 交给代理解析", func(t *testing.T) {
		old := exitLookupIP
		exitLookupIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
			t.Fatalf("socks5h 不应本地解析 %s", host)
			return nil, nil
		}
		t.Cleanup(func() { exitLookupIP = old })
		addr, seen := startFakeSOCKS5(t)
		e := probeExit(context.Background(), "socks5h://"+addr, []string{"http://exit.example/json"})
		if e.IP != "198.51.100.88" || e.Error != "" {
			t.Fatalf("socks5h 探测出口失败: %+v", e)
		}
		targets, atyps := seen()
		if !reflect.DeepEqual(targets, []string{"exit.example:80"}) || !reflect.DeepEqual(atyps, []byte{3}) {
			t.Fatalf("socks5h 应发 FQDN: targets=%v atyps=%v", targets, atyps)
		}
	})

	t.Run("HTTP 代理误配为 socks5 时附中文提示", func(t *testing.T) {
		old := exitLookupIP
		exitLookupIP = func(_ context.Context, _ string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("203.0.113.5")}}, nil
		}
		t.Cleanup(func() { exitLookupIP = old })
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					_, _ = c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
				}(c)
			}
		}()
		e := probeExit(context.Background(), "socks5://"+ln.Addr().String(), []string{"http://exit.example/json"})
		if !strings.Contains(e.Error, "unexpected protocol version 72") || !strings.Contains(e.Error, "对端返回了 HTTP 响应") {
			t.Fatalf("错误应带 HTTP 提示: %+v", e)
		}
	})
}

func TestIsPublicIP(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"1.2.3.4", "1.2.3.4", true},
		{" 203.0.113.5 ", "203.0.113.5", true},
		{"::ffff:8.8.8.8", "8.8.8.8", true},
		{"2001:db8::1", "2001:db8::1", true},
		{"10.0.0.1", "", false},
		{"172.16.0.1", "", false},
		{"192.168.1.1", "", false},
		{"127.0.0.1", "", false},
		{"100.64.0.1", "", false},
		{"169.254.1.1", "", false},
		{"0.0.0.0", "", false},
		{"::1", "", false},
		{"fc00::1", "", false},
		{"fe80::1", "", false},
		{"not-an-ip", "", false},
	} {
		got, ok := isPublicIP(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("isPublicIP(%q) = (%q, %v)，期望 (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestLookupExitGeoSingleBatchAndRateLimit(t *testing.T) {
	var singleCalls, batchCalls atomic.Int32
	var force429 atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if force429.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if r.URL.Query().Get("lang") != "zh-CN" {
			t.Errorf("缺少 lang=zh-CN: %s", r.URL.RawQuery)
		}
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/json/"):
			singleCalls.Add(1)
			ip := strings.TrimPrefix(r.URL.Path, "/json/")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":     "success",
				"query":      ip,
				"country":    "日本",
				"regionName": "东京都",
				"city":       "东京",
				"isp":        "NTT",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/batch":
			batchCalls.Add(1)
			var ips []string
			if err := json.NewDecoder(r.Body).Decode(&ips); err != nil {
				t.Errorf("解析 batch 请求体失败: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(ips) > geoBatchLimit {
				t.Errorf("单批超过 %d 条: %d", geoBatchLimit, len(ips))
			}
			resp := make([]map[string]any, 0, len(ips))
			for _, ip := range ips {
				resp = append(resp, map[string]any{
					"status":  "success",
					"query":   ip,
					"country": "新加坡",
					"city":    "新加坡",
					"isp":     "ISP-" + ip,
				})
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	old := builtinGeoBase
	builtinGeoBase = srv.URL
	t.Cleanup(func() { builtinGeoBase = old })

	// 1. 私网与非法 IP 不应发起任何网络请求。
	got, rl := lookupExitGeo(t.Context(), "", []string{"10.0.0.1", "192.168.1.2", "127.0.0.1", "bad"})
	if len(got) != 0 || rl || singleCalls.Load() != 0 || batchCalls.Load() != 0 {
		t.Fatalf("私网 IP 不应发起查询: got=%v rl=%v single=%d batch=%d", got, rl, singleCalls.Load(), batchCalls.Load())
	}

	// 2. 单个公网 IP（含重复和 IPv6）走 GET /json/<ip>?lang=zh-CN。
	got, rl = lookupExitGeo(t.Context(), "", []string{"2001:db8::1", "2001:db8::1", "192.168.0.1"})
	v6 := got["2001:db8::1"]
	if rl || singleCalls.Load() != 1 || batchCalls.Load() != 0 || v6.Geo() != "日本 东京都 东京 · NTT" {
		t.Fatalf("单 IP 补查异常: got=%+v rl=%v single=%d batch=%d", got, rl, singleCalls.Load(), batchCalls.Load())
	}

	// 3. 105 个公网 IP 应分 2 批走 POST /batch?lang=zh-CN（100 + 5）。
	many := make([]string, 0, 105)
	for i := 1; i <= 105; i++ {
		many = append(many, fmt.Sprintf("198.51.100.%d", i))
	}
	got, rl = lookupExitGeo(t.Context(), "", many)
	if rl || batchCalls.Load() != 2 || len(got) != 105 || got["198.51.100.1"].Country != "新加坡" || got["198.51.100.105"].ISP != "ISP-198.51.100.105" {
		t.Fatalf("批量补查异常: len=%d rl=%v batch=%d", len(got), rl, batchCalls.Load())
	}

	// 4. 上游 HTTP 429 返回 rateLimited=true。
	force429.Store(true)
	got, rl = lookupExitGeo(t.Context(), "", []string{"1.2.3.4"})
	if !rl || len(got) != 0 {
		t.Fatalf("429 应返回 rateLimited=true: got=%v rl=%v", got, rl)
	}
}
