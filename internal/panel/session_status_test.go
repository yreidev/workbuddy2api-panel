// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

func TestPanelAccountSessionStatusEndpoint(t *testing.T) {
	revokedMode := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/plugin/auth/sessions/status" || r.Method != http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if revokedMode {
			_, _ = w.Write([]byte(`{"code":0,"data":{"reason":"session_revoked","title":"已吊销","content":"请在客户端重新登录","revokedAt":"2026-12-27T12:00:00Z"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"revoked":false}}`))
	}))
	defer srv.Close()

	p := pool.New("")
	p.Add(&auth.Auth{UID: "u-status", AccessToken: "at-1", Domain: "www.workbuddy.cn"})
	up := &upstream.Client{HTTP: srv.Client(), ChatBaseCN: srv.URL}
	pn := New(Config{Pool: p, Upstream: up})

	// 1) 探测到吊销：响应带 session_revoked，且同步写入 pool 状态。
	req := httptest.NewRequest(http.MethodPost, "/panel/api/accounts/u-status/session_status", nil)
	rec := httptest.NewRecorder()
	pn.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		OK     bool `json:"ok"`
		Status struct {
			Revoked bool   `json:"revoked"`
			Reason  string `json:"reason"`
			Title   string `json:"title"`
		} `json:"status"`
		SessionRevoked *pool.SessionRevokedInfo `json:"session_revoked"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !body.OK || !body.Status.Revoked || body.SessionRevoked == nil || body.SessionRevoked.Title != "已吊销" {
		t.Fatalf("unexpected body: %+v", body)
	}
	if st, _ := p.Status("u-status"); st.SessionRevoked == nil || st.SessionRevoked.Reason != "session_revoked" {
		t.Fatalf("pool did not record SessionRevoked: %+v", st)
	}

	// 2) 探测恢复正常：清除 pool 中的 SessionRevoked。
	revokedMode = false
	rec2 := httptest.NewRecorder()
	pn.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/panel/api/accounts/u-status/session_status", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("status2=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if st, _ := p.Status("u-status"); st.SessionRevoked != nil {
		t.Fatalf("expected SessionRevoked cleared, got %+v", st.SessionRevoked)
	}

	// 3) 不存在的账号返回 404。
	rec3 := httptest.NewRecorder()
	pn.ServeHTTP(rec3, httptest.NewRequest(http.MethodPost, "/panel/api/accounts/no-such-uid/session_status", nil))
	if rec3.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec3.Code)
	}
}
