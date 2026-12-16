// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package socksdial

import (
	"context"
	"errors"
	"net"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestResolveSOCKS5IPs(t *testing.T) {
	sample := []net.IPAddr{
		{},
		{IP: net.ParseIP("2001:db8::2")},
		{IP: net.ParseIP("fe80::1"), Zone: "eth0"},
		{IP: net.ParseIP("203.0.113.10")},
		{IP: net.ParseIP("203.0.113.10")},
		{IP: net.ParseIP("2001:db8::2")},
	}
	lookup := func(context.Context, string) ([]net.IPAddr, error) { return sample, nil }

	for _, tc := range []struct {
		name, network string
		want          []string
	}{
		{"tcp IPv4 优先并去重与过滤 zone", "tcp", []string{"203.0.113.10", "2001:db8::2"}},
		{"tcp4 仅保留 IPv4", "tcp4", []string{"203.0.113.10"}},
		{"tcp6 仅保留无 zone IPv6", "tcp6", []string{"2001:db8::2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveSOCKS5IPs(context.Background(), tc.network, "example.com", lookup)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got=%v err=%v, want=%v", got, err, tc.want)
			}
		})
	}

	if _, err := resolveSOCKS5IPs(context.Background(), "tcp", "example.com", func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("fe80::1"), Zone: "eth0"}}, nil
	}); err == nil {
		t.Fatal("全部地址被过滤时应返回错误")
	}
	wantErr := errors.New("dns boom")
	if _, err := resolveSOCKS5IPs(context.Background(), "tcp", "example.com", func(context.Context, string) ([]net.IPAddr, error) {
		return nil, wantErr
	}); !errors.Is(err, wantErr) {
		t.Fatalf("应透传解析错误，got=%v", err)
	}
}

func TestDialEdgesAndGuards(t *testing.T) {
	// 无效 addr
	u, _ := url.Parse("socks5://127.0.0.1:1080")
	if _, err := Dial(context.Background(), nil, u, "tcp", "no-port", nil); err == nil {
		t.Fatal("缺少端口应报错")
	}

	// 已取消的 context 不应发起拨号
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Dial(ctx, nil, u, "tcp", "example.com:443", func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("203.0.113.10")}}, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消 context 应返回 Canceled，got=%v", err)
	}

	// 解析失败带中文前缀
	if _, err := Dial(context.Background(), nil, u, "tcp", "example.com:443", func(context.Context, string) ([]net.IPAddr, error) {
		return nil, errors.New("nxdomain")
	}); err == nil || !strings.Contains(err.Error(), "本地解析 example.com") {
		t.Fatalf("解析失败文案不对: %v", err)
	}

	// 代理端口本身不可达时，多个 IP 只应尝试一次，不重复拨号
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := ln.Addr().String()
	_ = ln.Close()
	deadURL, _ := url.Parse("socks5://" + deadAddr)
	if _, err := Dial(context.Background(), &net.Dialer{}, deadURL, "tcp", "example.com:443", func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{
			{IP: net.ParseIP("203.0.113.10")},
			{IP: net.ParseIP("203.0.113.11")},
		}, nil
	}); err == nil || !strings.Contains(err.Error(), "经代理 socks5://"+deadAddr+" 连 example.com:443") {
		t.Fatalf("代理不可达错误不对: %v", err)
	}
}
