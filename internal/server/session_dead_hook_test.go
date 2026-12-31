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

func TestModelsEndpointSessionDeadDisablesAndRotates(t *testing.T) {
	// 清空并还原包级 dynamicModelsCache，避免与其他 /v1/models 测试相互污染。
	dynamicModelsCache.Lock()
	origIDs, origFetched, origLastFail := dynamicModelsCache.ids, dynamicModelsCache.fetched, dynamicModelsCache.lastFail
	dynamicModelsCache.ids = nil
	dynamicModelsCache.fetched = time.Time{}
	dynamicModelsCache.lastFail = time.Time{}
	dynamicModelsCache.Unlock()
	t.Cleanup(func() {
		dynamicModelsCache.Lock()
		dynamicModelsCache.ids = origIDs
		dynamicModelsCache.fetched = origFetched
		dynamicModelsCache.lastFail = origLastFail
		dynamicModelsCache.Unlock()
	})
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/plugin/auth/token/refresh":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":12153,"msg":"invalid_grant: refresh token revoked"}`))
		case "/v3/config":
			switch r.Header.Get("Authorization") {
			case "Bearer at-cn-dead", "Bearer at-gl-dead":
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`<html>401 Authorization Required</html>`))
			default:
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":0,"data":{"models":[{"id":"glm-5.2"}],"agents":[{"name":"cli","models":["glm-5.2"]}]}}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := pool.New("")
	p.Add(&auth.Auth{UID: "a1-cn-dead", AccessToken: "at-cn-dead", RefreshToken: "rt-cn-dead", ExpiresAt: time.Now().Add(time.Hour).Unix(), Domain: "www.workbuddy.cn"})
	p.Add(&auth.Auth{UID: "a2-cn-ok", AccessToken: "at-cn-ok", RefreshToken: "rt-cn-ok", ExpiresAt: time.Now().Add(time.Hour).Unix(), Domain: "www.workbuddy.cn"})
	p.Add(&auth.Auth{UID: "g1-gl-dead", AccessToken: "at-gl-dead", RefreshToken: "rt-gl-dead", ExpiresAt: time.Now().Add(time.Hour).Unix(), Domain: "www.workbuddy.ai"})
	p.Add(&auth.Auth{UID: "g2-gl-ok", AccessToken: "at-gl-ok", RefreshToken: "rt-gl-ok", ExpiresAt: time.Now().Add(time.Hour).Unix(), Domain: "www.workbuddy.ai"})

	var hooked atomic.Int32
	h := NewHandler(Config{
		Pool:          p,
		GlobalEnabled: true,
		Upstream: &upstream.Client{
			HTTP:              srv.Client(),
			ChatBaseCN:        srv.URL,
			BillingBaseCN:     srv.URL,
			ChatBaseGlobal:    srv.URL,
			BillingBaseGlobal: srv.URL,
			GlobalEnabled:     true,
		},
		OnSessionDead: func(*auth.Auth) { hooked.Add(1) },
	})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/models code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"cn:glm-5.2"`)) || !bytes.Contains(rec.Body.Bytes(), []byte(`"global:glm-5.2"`)) {
		t.Fatalf("GET /v1/models 应切到健康号列出双域模型，got %s", rec.Body.String())
	}
	for _, uid := range []string{"a1-cn-dead", "g1-gl-dead"} {
		st, ok := p.Status(uid)
		if !ok || !st.Disabled || st.DisabledReason != "refresh session dead" {
			t.Fatalf("%s 应被禁用，got %+v", uid, st)
		}
	}
	if hooked.Load() != 2 {
		t.Fatalf("OnSessionDead calls = %d, want 2", hooked.Load())
	}
}

// TestModelsEndpointAllSessionDeadDoesNotWriteNegativeCache 验证：
// 池内有 4 个 CN 号且前 3 个均因 12153 吊销时，第 1 次 /v1/models 达到每轮 3 次上限禁掉前 3 个后
// 绝不写入 5min 共享负缓存；紧接着第 2 次 /v1/models 立刻切到第 4 个健康号成功返回目录。
func TestModelsEndpointAllSessionDeadDoesNotWriteNegativeCache(t *testing.T) {
	dynamicModelsCache.Lock()
	origIDs, origFetched, origLastFail := dynamicModelsCache.ids, dynamicModelsCache.fetched, dynamicModelsCache.lastFail
	dynamicModelsCache.ids = nil
	dynamicModelsCache.fetched = time.Time{}
	dynamicModelsCache.lastFail = time.Time{}
	dynamicModelsCache.Unlock()
	t.Cleanup(func() {
		dynamicModelsCache.Lock()
		dynamicModelsCache.ids = origIDs
		dynamicModelsCache.fetched = origFetched
		dynamicModelsCache.lastFail = origLastFail
		dynamicModelsCache.Unlock()
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/plugin/auth/token/refresh":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":12153,"msg":"invalid_grant: refresh token revoked"}`))
		case "/v3/config":
			if r.Header.Get("Authorization") == "Bearer at-ok-4" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":0,"data":{"models":[{"id":"glm-5.2"}],"agents":[{"name":"cli","models":["glm-5.2"]}]}}`))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<html>401 Authorization Required</html>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := pool.New("")
	p.Add(&auth.Auth{UID: "a1-dead", AccessToken: "at-dead-1", RefreshToken: "rt-dead-1", ExpiresAt: time.Now().Add(time.Hour).Unix(), Domain: "www.workbuddy.cn"})
	p.Add(&auth.Auth{UID: "a2-dead", AccessToken: "at-dead-2", RefreshToken: "rt-dead-2", ExpiresAt: time.Now().Add(time.Hour).Unix(), Domain: "www.workbuddy.cn"})
	p.Add(&auth.Auth{UID: "a3-dead", AccessToken: "at-dead-3", RefreshToken: "rt-dead-3", ExpiresAt: time.Now().Add(time.Hour).Unix(), Domain: "www.workbuddy.cn"})
	p.Add(&auth.Auth{UID: "a4-ok", AccessToken: "at-ok-4", RefreshToken: "rt-ok-4", ExpiresAt: time.Now().Add(time.Hour).Unix(), Domain: "www.workbuddy.cn"})

	h := NewHandler(Config{
		Pool:     p,
		Upstream: &upstream.Client{HTTP: srv.Client(), ChatBaseCN: srv.URL, BillingBaseCN: srv.URL},
	})

	// 第 1 次请求：禁掉前 3 个死号，不写负缓存。
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("first GET /v1/models code=%d body=%s", rec1.Code, rec1.Body.String())
	}
	for _, uid := range []string{"a1-dead", "a2-dead", "a3-dead"} {
		if st, _ := p.Status(uid); !st.Disabled {
			t.Fatalf("%s 应已被禁用: %+v", uid, st)
		}
	}

	// 第 2 次请求：未被负缓存拦截，立刻用第 4 个健康号拉出目录。
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if rec2.Code != http.StatusOK || !bytes.Contains(rec2.Body.Bytes(), []byte(`"cn:glm-5.2"`)) {
		t.Fatalf("second GET /v1/models 应立刻命中 a4-ok 返回 cn:glm-5.2，got code=%d body=%s", rec2.Code, rec2.Body.String())
	}
}
