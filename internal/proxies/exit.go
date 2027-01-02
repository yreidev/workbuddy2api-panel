// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package proxies

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/socksdial"
)

// builtinExitURLs 内置的查出口 IP 地址，照 sub2api（backend/internal/repository/proxy_probe_service.go）：
// 先 ip-api.com（带地区和运营商，中文），查不到再 ipify（只有 IP）。免费的 ip-api 只有 http，每分钟
// 限 45 次。官方没有回显客户端 IP 的接口，所以只能问第三方；地址可以在设置里换成自己的。
var builtinExitURLs = []string{
	"http://ip-api.com/json/?lang=zh-CN",
	"http://api64.ipify.org?format=json",
}

// builtinGeoBase 仅在经代理拿到公网 IP 但未带地区/运营商时，经默认线路按 IP 补查归属地：
// 单 IP 走 GET /json/<ip>?lang=zh-CN，多 IP 走 POST /batch?lang=zh-CN（单次最多 100 个 IP）。
var builtinGeoBase = "http://ip-api.com"

const (
	// exitBodyMax 单次出口 IP / 归属地回应最多读多少。
	exitBodyMax = 64 << 10
	// exitBatchBodyMax 批量归属地回应最多读多少（100 条 JSON）。
	exitBatchBodyMax = 512 << 10
	// geoBatchLimit ip-api.com /batch 单次上限。
	geoBatchLimit = 100
	// geoCacheTTL 进程内 IP -> 归属地缓存时长；geoCacheMax 缓存上限。
	geoCacheTTL = 24 * time.Hour
	geoCacheMax = 2048
	// geoRateCooldown 遇到 429 后暂停直连补查的冷却时长。
	geoRateCooldown = 5 * time.Minute
)

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

func newExitClient(rawURL string, timeout time.Duration) (*http.Client, func(), error) {
	tr := &http.Transport{DisableKeepAlives: true, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 10 * time.Second}
	if rawURL != "" {
		u, err := url.Parse(rawURL)
		if err != nil {
			return nil, nil, errors.New("代理地址不对")
		}
		if u.Scheme == "socks5" || u.Scheme == "socks5h" {
			base := &net.Dialer{Timeout: 10 * time.Second}
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				return socksdial.Dial(ctx, base, u, network, addr, exitLookupIP)
			}
		} else {
			// 保留标准库的 HTTP 正向代理，避免对 80 端口强制 CONNECT。
			tr.Proxy = http.ProxyURL(u)
		}
	}
	return &http.Client{Transport: tr, Timeout: timeout}, tr.CloseIdleConnections, nil
}

// probeExit 经代理 rawURL（为空就直连）按顺序请求查出口 IP 的地址，第一个查到的为准；都没查到时
// Exit.Error 记下每个地址的原因。这是发给第三方的请求，不用伪装官方的 TLS 指纹，直接用标准库。
func probeExit(ctx context.Context, rawURL string, urls []string) *Exit {
	if len(urls) == 0 {
		urls = builtinExitURLs
	}
	hc, cleanup, err := newExitClient(rawURL, 15*time.Second)
	if err != nil {
		return &Exit{Error: err.Error()}
	}
	defer cleanup()
	var errs []string
	for _, u := range urls {
		e, err := fetchExit(ctx, hc, u)
		if err == nil {
			e.Source = u
			return e
		}
		errs = append(errs, hostOf(u)+"："+describe(err))
	}
	return &Exit{Error: strings.Join(errs, "；")}
}

// isPublicIP 校验并规范化公网 IP（排除私网、回环、链路本地、组播、未指定与 CGNAT 保留段）。
func isPublicIP(raw string) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsPrivate() || addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() || addr.IsMulticast() ||
		addr.IsUnspecified() || cgnatPrefix.Contains(addr) {
		return "", false
	}
	return addr.String(), true
}

// urlsIncludeHost 判断实际用于查出口 IP 的列表是否已包含指定主机（忽略大小写）。
func urlsIncludeHost(urls []string, host string) bool {
	if len(urls) == 0 {
		urls = builtinExitURLs
	}
	for _, raw := range urls {
		if u, err := url.Parse(raw); err == nil && strings.EqualFold(u.Hostname(), host) {
			return true
		}
	}
	return false
}

// lookupExitGeo 经默认线路 rawURL（为空即服务器直连，不经目标代理）按公网 IP 补查归属地：
// 单 IP 走 GET /json/<ip>?lang=zh-CN，多 IP 按每批最多 100 条走 POST /batch?lang=zh-CN。
// 返回已查到的 IP -> Exit 映射，以及是否触发上游 HTTP 429 限频；补查失败静默忽略，不影响已拿到的 IP。
func lookupExitGeo(ctx context.Context, rawURL string, ips []string) (map[string]Exit, bool) {
	seen := make(map[string]struct{}, len(ips))
	unique := make([]string, 0, len(ips))
	for _, raw := range ips {
		ip, ok := isPublicIP(raw)
		if !ok {
			continue
		}
		if _, dup := seen[ip]; dup {
			continue
		}
		seen[ip] = struct{}{}
		unique = append(unique, ip)
	}
	if len(unique) == 0 {
		return nil, false
	}
	base := strings.TrimRight(strings.TrimSpace(builtinGeoBase), "/")
	if base == "" {
		return nil, false
	}
	hc, cleanup, err := newExitClient(rawURL, 10*time.Second)
	if err != nil {
		return nil, false
	}
	defer cleanup()

	out := make(map[string]Exit, len(unique))
	if len(unique) == 1 {
		ip := unique[0]
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/json/"+ip+"?lang=zh-CN", nil)
		if err != nil {
			return nil, false
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, false
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			return nil, true
		}
		if resp.StatusCode != http.StatusOK {
			return nil, false
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, exitBodyMax))
		if err != nil {
			return nil, false
		}
		if e, err := parseExit(body); err == nil && e.Geo() != "" {
			out[ip] = *e
		}
		return out, false
	}

	for start := 0; start < len(unique); start += geoBatchLimit {
		end := min(start+geoBatchLimit, len(unique))
		payload, err := json.Marshal(unique[start:end])
		if err != nil {
			break
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/batch?lang=zh-CN", bytes.NewReader(payload))
		if err != nil {
			break
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			break
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, exitBatchBodyMax))
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			return out, true
		}
		if readErr != nil || resp.StatusCode != http.StatusOK {
			break
		}
		var items []json.RawMessage
		if err := json.Unmarshal(body, &items); err != nil {
			break
		}
		for _, item := range items {
			e, err := parseExit(item)
			if err != nil || e.Geo() == "" {
				continue
			}
			key, ok := isPublicIP(e.IP)
			if !ok {
				key = e.IP
			}
			out[key] = *e
		}
	}
	return out, false
}

func fetchExit(ctx context.Context, hc *http.Client, u string) (*Exit, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, errors.New("地址不对")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, exitBodyMax))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return parseExit(body)
}

// parseExit 认三种回应：JSON（ip-api 的 query、country、regionName、city、isp，ipify 的 ip，别的带 ip
// 字段的也认）、Cloudflare trace 那样一行一个 key=value（ip=、loc=）、只有一个 IP 的纯文本。
func parseExit(body []byte) (*Exit, error) {
	body = bytes.TrimSpace(body)
	if bytes.HasPrefix(body, []byte("{")) {
		var v struct {
			Status     string `json:"status"`
			Message    string `json:"message"`
			Query      string `json:"query"`
			IP         string `json:"ip"`
			Country    string `json:"country"`
			RegionName string `json:"regionName"`
			Region     string `json:"region"`
			City       string `json:"city"`
			ISP        string `json:"isp"`
			Org        string `json:"org"`
		}
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, errors.New("回应不是合法的 JSON")
		}
		if v.Status == "fail" {
			return nil, fmt.Errorf("查询失败：%s", v.Message)
		}
		e := &Exit{IP: v.Query, Country: v.Country, Region: v.RegionName, City: v.City, ISP: v.ISP}
		if e.IP == "" {
			e.IP = v.IP
		}
		if e.Region == "" {
			e.Region = v.Region
		}
		if e.ISP == "" {
			e.ISP = v.Org
		}
		return checkIP(e)
	}
	if bytes.Contains(body, []byte("ip=")) {
		e := &Exit{}
		sc := bufio.NewScanner(bytes.NewReader(body))
		for sc.Scan() {
			k, v, _ := strings.Cut(sc.Text(), "=")
			switch k {
			case "ip":
				e.IP = v
			case "loc":
				e.Country = v
			}
		}
		return checkIP(e)
	}
	return checkIP(&Exit{IP: string(body)})
}

func checkIP(e *Exit) (*Exit, error) {
	e.IP = strings.TrimSpace(e.IP)
	if net.ParseIP(e.IP) == nil {
		return nil, errors.New("回应里没有 IP")
	}
	return e, nil
}

// exitLookupIP 查出口 IP 走 socks5:// 时本地解析目标域名；默认走系统解析器，测试可替换以免连外网。
var exitLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

// hostOf 地址里的主机名（错误信息用）。
func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return raw
}
