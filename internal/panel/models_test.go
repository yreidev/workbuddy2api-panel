// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package panel

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

// TestPanelModelsEnterpriseOnly 模型页：域目录用个人号拉；企业号目录里多出来的模型列在后面，
// 标 enterprise_only、不标默认。
func TestPanelModelsEnterpriseOnly(t *testing.T) {
	var mu sync.Mutex
	var tokens []string
	up := &upstream.Client{
		HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			isV3 := strings.HasSuffix(r.URL.Path, "/v3/config")
			if !isV3 && !strings.HasSuffix(r.URL.Path, "/console/enterprises/ent-1/config/models") {
				return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			}
			enterprise := r.Header.Get("X-User-Id") != "" && r.Header.Get("X-Enterprise-Id") != ""
			if !isV3 {
				// 企业模型目录：data 直接是模型数组，只收 tags 含 chat 的。
				models := `{"id":"shared","tags":["chat"]}`
				if enterprise {
					models += `,{"id":"claude-x","tags":["chat"]}`
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}},
					Body: io.NopCloser(strings.NewReader(`{"code":0,"data":[` + models + `]}`))}, nil
			}
			mu.Lock()
			tokens = append(tokens, r.Header.Get("Authorization"))
			mu.Unlock()
			models, ids := `{"id":"shared","isDefault":true}`, `"shared"`
			if enterprise {
				models, ids = `{"id":"shared"},{"id":"claude-x","isDefault":true}`, `"shared","claude-x"`
			}
			body := `{"code":0,"data":{"models":[` + models + `],"agents":[{"name":"cli","models":[` + ids + `]}]}}`
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})},
		ChatBaseCN:    "https://cn.fake",
		BillingBaseCN: "https://cn.fake",
	}
	p := pool.New("")
	ent := &auth.Auth{UID: "a-ent", EnterpriseID: "ent-1", AccessToken: "at-ent", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}
	p.Add(ent)
	p.Add(&auth.Auth{UID: "b-per", AccessToken: "at-per", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"})
	if _, err := up.FetchAccountCatalog(ent); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	tokens = nil
	mu.Unlock()
	pn := New(Config{Version: "test", Pool: p, Upstream: up, AuthDir: t.TempDir()})

	rec := httptest.NewRecorder()
	pn.ServeHTTP(rec, httptest.NewRequest("GET", "/panel/api/models", nil))
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	var resp struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	got := map[string]map[string]any{}
	for _, m := range resp.Models {
		got[m["id"].(string)] = m
	}
	if m := got["cn:claude-x"]; m == nil || m["enterprise_only"] != true || m["is_default"] != false {
		t.Errorf("企业专属模型应列出、标 enterprise_only、不标默认: %v", m)
	}
	if m := got["cn:shared"]; m == nil || m["enterprise_only"] != nil {
		t.Errorf("普通模型不标 enterprise_only: %v", m)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(tokens) == 0 || tokens[0] != "Bearer at-per" {
		t.Errorf("域目录应用个人号拉，got %v", tokens)
	}
}

// TestPanelModelsSessionDeadDisablesAndRotates 面板 /panel/api/models 遇到首号 12153 时，
// 立即隔离失效账号并切换其他正常账号返回模型列表。
func TestPanelModelsSessionDeadDisablesAndRotates(t *testing.T) {
	up := &upstream.Client{
		HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/v2/plugin/auth/token/refresh":
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"code":12153,"msg":"invalid_grant: refresh token revoked"}`)),
				}, nil
			case "/v3/config":
				if r.Header.Get("Authorization") == "Bearer at-dead" {
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Header:     http.Header{"Content-Type": []string{"text/html"}},
						Body:       io.NopCloser(strings.NewReader(`<html>401 Authorization Required</html>`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"models":[{"id":"glm-5.2"}],"agents":[{"name":"cli","models":["glm-5.2"]}]}}`)),
				}, nil
			default:
				return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			}
		})},
		ChatBaseCN:    "https://cn.fake",
		BillingBaseCN: "https://cn.fake",
	}
	p := pool.New("")
	p.Add(&auth.Auth{UID: "a1-dead", AccessToken: "at-dead", RefreshToken: "rt-dead", ExpiresAt: 9999999999, Domain: "www.workbuddy.cn"})
	p.Add(&auth.Auth{UID: "a2-ok", AccessToken: "at-ok", RefreshToken: "rt-ok", ExpiresAt: 9999999999, Domain: "www.workbuddy.cn"})
	pn := New(Config{Version: "test", Pool: p, Upstream: up, AuthDir: t.TempDir()})

	rec := httptest.NewRecorder()
	pn.ServeHTTP(rec, httptest.NewRequest("GET", "/panel/api/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"cn:glm-5.2"`) {
		t.Fatalf("应切到 a2-ok 返回模型目录，got %s", rec.Body.String())
	}
	st, ok := p.Status("a1-dead")
	if !ok || !st.Disabled || st.DisabledReason != "refresh session dead" {
		t.Fatalf("a1-dead 应被 refresh session dead 禁用，got %+v", st)
	}
}
