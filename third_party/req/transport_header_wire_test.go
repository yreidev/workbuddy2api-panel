// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package req

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/imroc/req/v3/internal/header"
)

func TestSortKeyValuesStrictWeakOrder(t *testing.T) {
	// 既有实现在未列出的头下标与有序表下标碰撞时会打乱顺序；这里验证有序项永远排前、
	// 未列出项排后且按小写键确定性排序，重复声明以首次位置为准。
	kvs := []header.KeyValues{
		{Key: "X-Zeta", Values: []string{"1"}},
		{Key: "X-Alpha", Values: []string{"2"}},
		{Key: "Connection", Values: []string{"keep-alive"}},
		{Key: "Host", Values: []string{"example.com"}},
		{Key: "Accept", Values: []string{"application/json"}},
		{Key: "X-Middle", Values: []string{"3"}},
	}
	header.SortKeyValues(kvs, []string{"accept", "host", "connection", "accept"})
	got := make([]string, len(kvs))
	for i, kv := range kvs {
		got[i] = kv.Key
	}
	want := []string{"Accept", "Host", "Connection", "X-Alpha", "X-Middle", "X-Zeta"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SortKeyValues = %v, want %v", got, want)
	}
}

func TestHTTP1HeaderCaseKeyAndCaseInsensitiveLookup(t *testing.T) {
	capture := func(t *testing.T, build func(url string) *http.Request) []string {
		t.Helper()
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		linesCh := make(chan []string, 1)
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				linesCh <- nil
				return
			}
			defer conn.Close()
			br := bufio.NewReader(conn)
			_, _ = br.ReadString('\n')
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
			linesCh <- lines
			_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}")
		}()
		tr := NewTransport().DisableAutoDecode().EnableForceHTTP1()
		req := build("http://" + ln.Addr().String() + "/test")
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		tr.CloseIdleConnections()
		return <-linesCh
	}

	t.Run("undici 全小写系统头不重复注入 Accept-Encoding 或 req UA", func(t *testing.T) {
		lines := capture(t, func(u string) *http.Request {
			r, _ := http.NewRequest(http.MethodPost, u, bytes.NewReader([]byte(`{"q":"a"}`)))
			r.Header = http.Header{
				"connection":      []string{"keep-alive"},
				"Accept":          []string{"application/json"},
				"user-agent":      []string{"node"},
				"accept-encoding": []string{"br, gzip, deflate"},
				HeaderOderKey:     []string{"host", "connection", "accept", "user-agent", "accept-encoding", "content-length"},
				HeaderCaseKey:     []string{"host", "content-length", "connection"},
			}
			return r
		})
		var names []string
		for _, line := range lines {
			name, _, _ := strings.Cut(line, ":")
			names = append(names, name)
		}
		want := []string{"host", "connection", "Accept", "user-agent", "accept-encoding", "content-length"}
		if !reflect.DeepEqual(names, want) {
			t.Fatalf("线序/大小写不匹配：\ngot:  %v\nwant: %v\nraw:  %v", names, want, lines)
		}
	})

	t.Run("r.Close=true 搭配 HeaderCaseKey 小写 connection 与空 User-Agent 不泄漏默认 UA", func(t *testing.T) {
		lines := capture(t, func(u string) *http.Request {
			r, _ := http.NewRequest(http.MethodGet, u, nil)
			r.Close = true
			r.Header = http.Header{
				"Accept":          []string{"*/*"},
				"User-Agent":      []string{""},
				"Accept-Encoding": []string{"gzip, compress, deflate, br"},
				HeaderOderKey:     []string{"accept", "accept-encoding", "host", "connection"},
			}
			return r
		})
		var names []string
		for _, line := range lines {
			name, _, _ := strings.Cut(line, ":")
			names = append(names, name)
		}
		want := []string{"Accept", "Accept-Encoding", "Host", "Connection"}
		if !reflect.DeepEqual(names, want) {
			t.Fatalf("线序/大小写不匹配：\ngot:  %v\nwant: %v\nraw:  %v", names, want, lines)
		}
		if lines[3] != "Connection: close" {
			t.Fatalf("期望 Connection: close，实际 %q", lines[3])
		}
	})
}
