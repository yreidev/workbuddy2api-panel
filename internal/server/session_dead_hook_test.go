// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

func TestChatRefreshSessionDeadTriggersOnSessionDeadHook(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/chat/completions":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<html><head><title>401 Authorization Required</title></head></html>`))
		case "/v2/plugin/auth/token/refresh":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":12153,"msg":"invalid_grant: refresh token revoked"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := pool.New("")
	acct := &auth.Auth{
		UID:          "u-dead-hook",
		AccessToken:  "at-1",
		RefreshToken: "rt-1",
		ExpiresAt:    time.Now().Add(24 * time.Hour).Unix(),
		Domain:       "www.workbuddy.cn",
	}
	p.Add(acct)

	var hooked atomic.Int32
	var hookedUID atomic.Value
	h := NewHandler(Config{
		Pool:     p,
		Upstream: &upstream.Client{HTTP: srv.Client(), ChatBaseCN: srv.URL, BillingBaseCN: srv.URL},
		OnSessionDead: func(a *auth.Auth) {
			hooked.Add(1)
			hookedUID.Store(a.UID)
		},
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if hooked.Load() != 1 {
		t.Fatalf("OnSessionDead calls = %d, want 1 (status=%d body=%s)", hooked.Load(), rec.Code, rec.Body.String())
	}
	if got, _ := hookedUID.Load().(string); got != "u-dead-hook" {
		t.Fatalf("hooked uid = %q, want u-dead-hook", got)
	}
	st, ok := p.Status("u-dead-hook")
	if !ok || !st.Disabled || st.DisabledReason != "refresh session dead" {
		t.Fatalf("unexpected account status: %+v", st)
	}
}
