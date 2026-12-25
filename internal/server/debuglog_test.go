// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/debuglog"
)

// TestDebugModeChatLogs 调试模式打开时 chat 路径输出 DEBUG: 诊断行（start / 选号 / dispatch /
// stream end / end）；关闭时一行 DEBUG 都不输出。
func TestDebugModeChatLogs(t *testing.T) {
	var buf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() {
		log.SetOutput(oldOut)
		debuglog.Set(false)
	})

	up := newFakeUpstream(t, func(string) (int, string, bool) { return 200, sseOK, true })
	h := NewHandler(Config{
		Pool:     testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999}),
		Upstream: up,
	})
	const reqBody = `{"model":"glm-5.2","stream":true,"messages":[]}`

	debuglog.Set(false)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(buf.String(), "DEBUG:") {
		t.Fatalf("调试模式关闭时不应输出 DEBUG 日志：%q", buf.String())
	}

	buf.Reset()
	debuglog.Set(true)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	out := buf.String()
	for _, want := range []string{"DEBUG: [chat]", " start model=", " try=1 acct=", " dispatch acct=", "stream end acct=", " end model="} {
		if !strings.Contains(out, want) {
			t.Fatalf("调试输出缺少 %q：\n%s", want, out)
		}
	}
}
