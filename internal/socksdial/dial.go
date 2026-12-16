// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// Package socksdial 让上游请求和出口查询共用 SOCKS5 解析、重试和错误处理。
package socksdial

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"golang.org/x/net/proxy"
)

// socksProxyDialer 记录连代理本身建出的 TCP 连接（供后续 TLS 写缓冲使用），并区分「连代理本身失败」
// 与「代理转发到目标 IP 失败」，避免代理本身不可达时对多个解析 IP 重复拨号。
type socksProxyDialer struct {
	*net.Dialer
	conn    net.Conn
	dialErr error
}

func (d *socksProxyDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := d.Dialer.DialContext(ctx, network, addr)
	d.conn, d.dialErr = conn, err
	return conn, err
}

// LookupIP 由调用方注入系统解析器，离线测试可替换。
type LookupIP func(context.Context, string) ([]net.IPAddr, error)

// Dial 只替换拨号目标，HTTP Host、TLS SNI 和证书校验仍使用原域名。
// socks5h 由代理解析，socks5 由本机解析。握手完成后返回底层 TCP 连接。
func Dial(ctx context.Context, d *net.Dialer, u *url.URL, network, addr string, lookup LookupIP) (net.Conn, error) {
	label := u.Scheme + "://" + u.Host
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, formatSOCKS5Error(label, addr, err)
	}
	if d == nil {
		d = &net.Dialer{}
	}
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	if d.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.Timeout)
		defer cancel()
	}
	targets := []string{addr}
	if u.Scheme == "socks5" && net.ParseIP(host) == nil {
		ips, err := resolveSOCKS5IPs(ctx, network, host, lookup)
		if err != nil {
			return nil, fmt.Errorf("经代理 %s 本地解析 %s：%w", label, host, err)
		}
		targets = ips
		for i, ip := range ips {
			targets[i] = net.JoinHostPort(ip, port)
		}
	}
	var lastErr error
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return nil, formatSOCKS5Error(label, addr, err)
		}
		forward := &socksProxyDialer{Dialer: d}
		sd, err := proxy.FromURL(u, forward)
		if err != nil {
			return nil, formatSOCKS5Error(label, addr, err)
		}
		cd, ok := sd.(proxy.ContextDialer)
		if !ok {
			return nil, formatSOCKS5Error(label, addr, errors.New("代理拨号器不支持 ContextDialer"))
		}
		_, err = cd.DialContext(ctx, network, target)
		if err == nil {
			return forward.conn, nil
		}
		lastErr = err
		if forward.dialErr != nil || isSOCKS5ProxyFatal(err) {
			break
		}
	}
	return nil, formatSOCKS5Error(label, addr, lastErr)
}

// resolveSOCKS5IPs 本地解析目标域名，去重后按 IPv4 优先、IPv6 兜底排序（大多数商用 SOCKS5 代理不
// 支持 IPv6，优先用 IPv4 避免双栈宿主机先撞 IPv6 失败）。RFC 1928 不承载 IPv6 zone ID，跳过带 zone 的地址。
func resolveSOCKS5IPs(ctx context.Context, network, host string, lookup LookupIP) ([]string, error) {
	addrs, err := lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	var v4, v6 []string
	seen := make(map[string]struct{}, len(addrs))
	for _, a := range addrs {
		if a.IP == nil {
			continue
		}
		if ip4 := a.IP.To4(); ip4 != nil {
			if network == "tcp6" {
				continue
			}
			s := ip4.String()
			if _, ok := seen[s]; !ok {
				seen[s] = struct{}{}
				v4 = append(v4, s)
			}
			continue
		}
		if network == "tcp4" || a.Zone != "" {
			continue
		}
		s := a.IP.String()
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			v6 = append(v6, s)
		}
	}
	out := append(v4, v6...)
	if len(out) == 0 {
		return nil, errors.New("没有可用的 IP 地址")
	}
	return out, nil
}

// isSOCKS5ProxyFatal 判断错误是否来自代理本身（协议不符、认证失败、不支持 CONNECT），换目标 IP 仍会失败。
func isSOCKS5ProxyFatal(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "unexpected protocol version") ||
		strings.Contains(msg, "no acceptable authentication methods") ||
		strings.Contains(msg, "username/password authentication failed") ||
		strings.Contains(msg, "invalid username/password") ||
		strings.Contains(msg, "unsupported authentication method") ||
		strings.Contains(msg, "command not supported")
}

// formatSOCKS5Error 包装 SOCKS5 建连错误；对端返回首字节 72（ASCII 'H'，即 HTTP/...）时附上排查提示。
func formatSOCKS5Error(proxyLabel, addr string, err error) error {
	if strings.Contains(err.Error(), "unexpected protocol version 72") {
		return fmt.Errorf("经代理 %s 连 %s：%w（对端返回了 HTTP 响应，请检查该端口是否为 http:// 代理而非 socks5）", proxyLabel, addr, err)
	}
	return fmt.Errorf("经代理 %s 连 %s：%w", proxyLabel, addr, err)
}
