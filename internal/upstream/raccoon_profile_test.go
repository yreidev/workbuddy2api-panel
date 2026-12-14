// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestRaccoonOfficialClientHelloDigests(t *testing.T) {
	if got := ja3MD5(raccoonAgentClientHello); got != "657a105ca838d7171613c035060a5fed" {
		t.Fatalf("box-agent OpenSSL 1.1.1k 样本 JA3 异常：%s", got)
	}
	if got := ja3MD5(raccoonDesktopClientHello); got != "1a3153f314dc13e133dc71d113a81b16" {
		t.Fatalf("Electron 41 / Node 24 样本 JA3 异常：%s", got)
	}
}

func captureRawHTTP1Headers(t *testing.T, profile ClientProfile, setup func(*http.Request)) []string {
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
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}")
	}()

	tr := newProfileHTTP2(&http.Transport{DialContext: newDialer().DialContext}, profile)
	req, err := http.NewRequest("POST", "http://"+ln.Addr().String()+"/api/web/llm/v2/chat/completions", bytes.NewReader([]byte(`{"model":"m"}`)))
	if err != nil {
		t.Fatal(err)
	}
	setup(req)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	lines := <-captured
	if len(lines) == 0 {
		t.Fatal("未捕获到 HTTP/1.1 原始请求头")
	}
	return lines
}

func TestRaccoonAgentWireHeaderOrderAndCasing(t *testing.T) {
	lines := captureRawHTTP1Headers(t, ProfileRaccoonAgent, func(r *http.Request) {
		r.Header.Set("Accept-Encoding", "gzip, deflate")
		r.Header.Set("Connection", "keep-alive")
		r.Header.Set("Accept", "application/json")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("User-Agent", "AsyncOpenAI/Python 2.8.0")
		r.Header.Set("X-Stainless-Lang", "python")
		r.Header.Set("X-Stainless-Package-Version", "2.8.0")
		r.Header.Set("X-Stainless-OS", "Linux")
		r.Header.Set("X-Stainless-Arch", "x64")
		r.Header.Set("X-Stainless-Runtime", "CPython")
		r.Header.Set("X-Stainless-Runtime-Version", "3.12.16")
		r.Header.Set("Authorization", "Bearer fixture-token")
		r.Header.Set("X-Stainless-Async", "async:asyncio")
		r.Header.Set("X-RACCOON-Session-ID", "acp-v1-fixture")
		r.Header.Set("X-RACCOON-Turn-ID", "turn-fixture")
		r.Header.Set("X-RACCOON-Title", "Box-Agent")
		r.Header.Set("x-client-name", "@raccoon/office-desktop")
		r.Header.Set("x-client-platform", "desktop-linux-x64")
		r.Header.Set("x-client-version", "v1.3.2")
		r.Header.Set("x-client-os-version", "6.12.0")
		r.Header.Set("x-client-channel", "official")
		r.Header.Set("X-Stainless-Raw-Response", "true")
		r.Header.Set("x-stainless-retry-count", "0")
		r.Header.Set("x-stainless-read-timeout", "1200.0")
	})

	var names []string
	for _, line := range lines {
		name, _, ok := strings.Cut(line, ":")
		if !ok {
			t.Fatalf("无效请求头行：%q", line)
		}
		names = append(names, name)
	}
	want := []string{
		"Host",
		"Accept-Encoding",
		"Connection",
		"Accept",
		"Content-Type",
		"User-Agent",
		"X-Stainless-Lang",
		"X-Stainless-Package-Version",
		"X-Stainless-OS",
		"X-Stainless-Arch",
		"X-Stainless-Runtime",
		"X-Stainless-Runtime-Version",
		"Authorization",
		"X-Stainless-Async",
		"X-RACCOON-Session-ID",
		"X-RACCOON-Turn-ID",
		"X-RACCOON-Title",
		"x-client-name",
		"x-client-platform",
		"x-client-version",
		"x-client-os-version",
		"x-client-channel",
		"X-Stainless-Raw-Response",
		"x-stainless-retry-count",
		"x-stainless-read-timeout",
		"Content-Length",
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("box-agent 线序/大小写偏离官方实拍：\ngot:  %v\nwant: %v", names, want)
	}
}

func TestRaccoonDesktopWireHeaderOrderAndCasing(t *testing.T) {
	lines := captureRawHTTP1Headers(t, ProfileRaccoonDesktop, func(r *http.Request) {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer fixture-token")
		r.Header.Set("X-Client-Platform", "desktop-linux")
		r.Header.Set("X-Client-Device-ID", "00000000-0000-4000-8000-000000000001")
		r.Header.Set("X-Client-Version", "1.3.2")
		r.Header.Set("X-Request-Id", "00000000-0000-4000-8000-000000000002")
	})

	var names []string
	headers := map[string]string{}
	for _, line := range lines {
		name, val, ok := strings.Cut(line, ":")
		if !ok {
			t.Fatalf("无效请求头行：%q", line)
		}
		names = append(names, name)
		headers[name] = strings.TrimSpace(val)
	}
	want := []string{
		"Host",
		"connection",
		"Content-Type",
		"Authorization",
		"X-Client-Platform",
		"X-Client-Device-ID",
		"X-Client-Version",
		"X-Request-Id",
		"accept",
		"accept-language",
		"sec-fetch-mode",
		"User-Agent",
		"Accept-Encoding",
		"Content-Length",
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("Electron 41 / Node 24 线序/大小写偏离官方实拍：\ngot:  %v\nwant: %v", names, want)
	}
	if headers["User-Agent"] != "node" || headers["Accept-Encoding"] != "br, gzip, deflate" || headers["sec-fetch-mode"] != "cors" {
		t.Fatalf("Node 24 undici 默认头值异常：%v", headers)
	}
}
