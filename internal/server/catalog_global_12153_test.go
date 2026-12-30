// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

// TestFetchGlobalModelCatalogSingleProbe /v1/models 的 global 名单与详情复用同一次探测：
// 成功时一次探测拿回 names+infos；直接 401+12153 时也识别 ErrSessionDead 并禁用该号，只探测一次。
func TestFetchGlobalModelCatalogSingleProbe(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })

	newHandler := func(t *testing.T, body string, status int) (*Handler, *pool.Pool, *atomic.Int32) {
		t.Helper()
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/v3/config") {
				calls.Add(1)
				w.WriteHeader(status)
				_, _ = io.WriteString(w, body)
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)
		g := &auth.Auth{UID: "g1", AccessToken: "at-1", RefreshToken: "rt-1", ExpiresAt: time.Now().Add(time.Hour).Unix()}
		if _, err := auth.BackfillRealmFor(g, "global"); err != nil {
			t.Fatal(err)
		}
		p := pool.New("")
		p.Add(g)
		up := &upstream.Client{HTTP: srv.Client(), ChatBaseGlobal: srv.URL, GlobalEnabled: true}
		h := NewHandler(Config{Pool: p, Upstream: up, GlobalEnabled: true})
		return h, p, &calls
	}

	t.Run("成功一次探测拿到 names+infos", func(t *testing.T) {
		h, _, calls := newHandler(t, `{"code":0,"data":{"models":[{"id":"gpt-5.5"}],"agents":[{"name":"cli","models":["gpt-5.5"]}]}}`, 200)
		names, infos := h.fetchGlobalModelCatalog()
		if len(names) != 1 || names[0] != "gpt-5.5" || len(infos) != 1 || infos[0].ID != "gpt-5.5" {
			t.Fatalf("names=%v infos=%v", names, infos)
		}
		if calls.Load() != 1 {
			t.Fatalf("calls = %d, want 1", calls.Load())
		}
	})

	t.Run("直接 401+12153 识别并禁用、只探测一次", func(t *testing.T) {
		h, p, calls := newHandler(t, `{"code":12153,"msg":"12153:refresh token revoked"}`, 401)
		names, infos := h.fetchGlobalModelCatalog()
		if len(names) != 0 || len(infos) != 0 {
			t.Fatalf("names=%v infos=%v", names, infos)
		}
		if calls.Load() != 1 {
			t.Fatalf("calls = %d, want 1", calls.Load())
		}
		if st, _ := p.Status("g1"); !st.Disabled || st.DisabledReason != "refresh session dead" {
			t.Fatalf("g1 应被禁用: %+v", st)
		}
	})
}

// TestFetchDynamicModelsSessionDeadSkipsNegativeCache 12153 已禁用该号时不能写 5min 共享负缓存，
// 否则下一次 /v1/models 不会换下一个可用号（自检发现，与 global 的共享负缓存同型问题）。
func TestFetchDynamicModelsSessionDeadSkipsNegativeCache(t *testing.T) {
	dynamicModelsCache.Lock()
	savedIDs, savedFetched, savedFail := dynamicModelsCache.ids, dynamicModelsCache.fetched, dynamicModelsCache.lastFail
	dynamicModelsCache.ids, dynamicModelsCache.fetched, dynamicModelsCache.lastFail = nil, time.Time{}, time.Time{}
	dynamicModelsCache.Unlock()
	t.Cleanup(func() {
		dynamicModelsCache.Lock()
		dynamicModelsCache.ids, dynamicModelsCache.fetched, dynamicModelsCache.lastFail = savedIDs, savedFetched, savedFail
		dynamicModelsCache.Unlock()
	})

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/v3/config") {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		if r.Header.Get("Authorization") == "Bearer at-1" {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"code":12153,"msg":"12153:refresh token revoked"}`)
			return
		}
		_, _ = io.WriteString(w, `{"code":0,"data":{"models":[{"id":"glm-5.2"}],"agents":[{"name":"cli","models":["glm-5.2"]}]}}`)
	}))
	defer srv.Close()

	p := pool.New("")
	p.Add(&auth.Auth{UID: "cn1", AccessToken: "at-1", RefreshToken: "rt-1", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"})
	p.Add(&auth.Auth{UID: "cn2", AccessToken: "at-2", RefreshToken: "rt-2", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"})
	up := &upstream.Client{HTTP: srv.Client(), ChatBaseCN: srv.URL, BillingBaseCN: srv.URL}
	h := NewHandler(Config{Pool: p, Upstream: up})

	if infos := h.fetchDynamicModels(); len(infos) != 0 {
		t.Fatalf("first call should fail: %v", infos)
	}
	if st, _ := p.Status("cn1"); !st.Disabled || st.DisabledReason != "refresh session dead" {
		t.Fatalf("cn1 应被禁用: %+v", st)
	}
	dynamicModelsCache.RLock()
	lastFail := dynamicModelsCache.lastFail
	dynamicModelsCache.RUnlock()
	if !lastFail.IsZero() {
		t.Fatal("session dead must not set dynamicModelsCache.lastFail")
	}
	if infos := h.fetchDynamicModels(); len(infos) != 1 || infos[0].ID != "glm-5.2" {
		t.Fatalf("second call should switch to cn2: %v", infos)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("v3/config calls = %d, want 2", got)
	}
}
