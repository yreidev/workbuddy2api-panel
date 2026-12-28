// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// session_presence_test.go 覆盖桌面端 5.13.x / 5.14.1 会话生命周期三个接口：
// ReportSession、HeartbeatSession、CheckSessionStatus，以及 LoginAuthStateWithDevice 设备复用。
package upstream

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

func TestReportSessionHeadersAndEmptyBody(t *testing.T) {
	f := newUpFake(t)
	f.on(http.MethodPost, sessionReportPath, 200, ``)

	c := &Client{HTTP: f.client(), ChatBaseCN: "https://www.workbuddy.cn", DeviceToken: "v3:test-token"}
	a := &auth.Auth{
		UID:         "uid-report-1",
		AccessToken: "at-report-1",
		Domain:      "www.workbuddy.cn",
		DeviceID:    "11111111-2222-4333-8444-555555555555",
	}
	if err := c.ReportSession(context.Background(), a); err != nil {
		t.Fatalf("ReportSession failed: %v", err)
	}
	reqs := f.seen()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 request, got %d", len(reqs))
	}
	r := reqs[0]
	if r.method != http.MethodPost || r.url != "https://www.workbuddy.cn"+sessionReportPath {
		t.Fatalf("unexpected request %s %s", r.method, r.url)
	}
	if len(r.body) != 0 {
		t.Fatalf("expected empty body, got %q", string(r.body))
	}
	loginWantHeader(t, r.header, "Authorization", "Bearer at-report-1")
	loginWantHeader(t, r.header, "X-Domain", "www.workbuddy.cn")
	loginWantHeader(t, r.header, "User-Agent", axiosUserAgent)
	loginWantHeader(t, r.header, "X-Client-Version", defaultClientVersionCN)
	loginWantHeader(t, r.header, "X-Client-Platform", "macos")
	loginWantHeader(t, r.header, "X-Client-Product", "WorkBuddy")
	loginWantHeader(t, r.header, "X-Device-Token", "v3:test-token")
	wantProf := accountDeviceProfile(a)
	loginWantHeader(t, r.header, "X-Device-Id", "11111111-2222-4333-8444-555555555555")
	loginWantHeader(t, r.header, "X-Channel-Device-Id", "11111111-2222-4333-8444-555555555555")
	loginWantHeader(t, r.header, "X-Device-Name", encodeDeviceNameHeader(wantProf.DeviceName))
	loginWantHeader(t, r.header, "X-Client-Platform-Version", wantProf.platformVersion())
	if id := r.header.Get("X-Request-ID"); len(id) != 32 {
		t.Errorf("X-Request-ID = %q, want 32 hex", id)
	}
}

func TestReportSessionFallbackDeviceIDAndSaaSMode(t *testing.T) {
	t.Run("fallback_uid_derived_uuid", func(t *testing.T) {
		f := newUpFake(t)
		f.on(http.MethodPost, sessionReportPath, 200, `{"code":0}`)
		c := &Client{HTTP: f.client(), ChatBaseCN: "https://www.workbuddy.cn"}
		a := &auth.Auth{UID: "uid-fallback-1", AccessToken: "at-1", Domain: "www.workbuddy.cn"}
		if err := c.ReportSession(context.Background(), a); err != nil {
			t.Fatalf("ReportSession failed: %v", err)
		}
		h := f.seen()[0].header
		want := strings.ToLower(desktopMachineID(a))
		loginWantHeader(t, h, "X-Device-Id", want)
		loginWantHeader(t, h, "X-Channel-Device-Id", want)
		loginWantHeaderAbsent(t, h, "X-Device-Token")
	})

	t.Run("saas_omits_desktop_headers", func(t *testing.T) {
		f := newUpFake(t)
		f.on(http.MethodPost, sessionReportPath, 200, `{"code":0}`)
		c := &Client{HTTP: f.client(), ChatBaseCN: "https://www.workbuddy.cn", ClientName: "SaaS"}
		a := &auth.Auth{UID: "uid-saas", AccessToken: "at-1", Domain: "www.workbuddy.cn"}
		if err := c.ReportSession(context.Background(), a); err != nil {
			t.Fatalf("ReportSession failed: %v", err)
		}
		h := f.seen()[0].header
		loginWantHeaderAbsent(t, h, "X-Device-Id", "X-Channel-Device-Id", "X-Device-Name",
			"X-Client-Platform-Version", "X-Client-Version", "X-Client-Platform", "X-Client-Product")
	})
}

func TestHeartbeatSessionClampingAndHeaders(t *testing.T) {
	cases := []struct {
		name         string
		body         string
		wantSeconds  int
		wantInterval time.Duration
	}{
		{"flat_snake", `{"next_heartbeat_seconds":1800}`, 1800, 30 * time.Minute},
		{"envelope_camel", `{"code":0,"data":{"nextHeartbeatSeconds":2400}}`, 2400, 40 * time.Minute},
		{"clamp_min", `{"next_heartbeat_seconds":3}`, 3, 10 * time.Second},
		{"clamp_max", `{"next_heartbeat_seconds":7200}`, 7200, 3600 * time.Second},
		{"empty_body", ``, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFake(t)
			f.on(http.MethodPost, sessionHeartbeatPath, 200, tc.body)
			c := &Client{HTTP: f.client(), ChatBaseCN: "https://www.workbuddy.cn"}
			a := &auth.Auth{UID: "uid-hb", AccessToken: "at-hb", Domain: "www.workbuddy.cn"}
			res, err := c.HeartbeatSession(context.Background(), a)
			if err != nil {
				t.Fatalf("HeartbeatSession error: %v", err)
			}
			if res.NextHeartbeatSeconds != tc.wantSeconds || res.NextInterval != tc.wantInterval {
				t.Fatalf("got %+v, want seconds=%d interval=%v", res, tc.wantSeconds, tc.wantInterval)
			}
			r := f.seen()[0]
			if len(r.body) != 0 {
				t.Errorf("heartbeat body = %q, want empty", string(r.body))
			}
			// 心跳绝不发 device-report 四头。
			loginWantHeaderAbsent(t, r.header, "X-Device-Id", "X-Channel-Device-Id", "X-Device-Name", "X-Client-Platform-Version")
			loginWantHeader(t, r.header, "Authorization", "Bearer at-hb")
		})
	}
}

func TestHeartbeatSessionDoesNotRefreshOn401(t *testing.T) {
	f := newUpFake(t)
	f.on(http.MethodPost, sessionHeartbeatPath, 401, `{"code":12153,"msg":"invalid_grant: refresh token revoked"}`)
	f.on(http.MethodPost, "/v2/plugin/auth/token/refresh", 200, `{"code":0,"data":{"accessToken":"should-not-happen"}}`)
	c := &Client{HTTP: f.client(), ChatBaseCN: "https://www.workbuddy.cn"}
	a := &auth.Auth{UID: "uid-401", AccessToken: "at-1", RefreshToken: "rt-1", Domain: "www.workbuddy.cn"}
	_, err := c.HeartbeatSession(context.Background(), a)
	var ue *Error
	if !errors.As(err, &ue) || ue.Kind != ErrSessionDead {
		t.Fatalf("expected ErrSessionDead, got %v", err)
	}
	if len(f.seen()) != 1 {
		t.Fatalf("expected only 1 request (no refresh), got %d", len(f.seen()))
	}
}

func TestCheckSessionStatusParsing(t *testing.T) {
	t.Run("revoked_envelope_200", func(t *testing.T) {
		f := newUpFake(t)
		f.on(http.MethodGet, sessionStatusPath, 200,
			`{"code":0,"data":{"reason":"session_revoked","title":"会话已失效\n","content":"您的登录态已被服务端撤销\t请重新登录","revokedAt":"2026-12-27T10:00:00Z"}}`)
		c := &Client{HTTP: f.client(), ChatBaseCN: "https://www.workbuddy.cn"}
		a := &auth.Auth{UID: "uid-st", AccessToken: "at-st", Domain: "www.workbuddy.cn"}
		res, err := c.CheckSessionStatus(context.Background(), a)
		if err != nil {
			t.Fatalf("CheckSessionStatus error: %v", err)
		}
		if !res.Revoked || res.Reason != "session_revoked" || res.Title != "会话已失效" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if !strings.Contains(res.Content, "请重新登录") || strings.ContainsAny(res.Content, "\n\t") {
			t.Fatalf("content not sanitized: %q", res.Content)
		}
		if res.RevokedAt.Format(time.RFC3339) != "2026-12-27T10:00:00Z" {
			t.Fatalf("revokedAt = %v", res.RevokedAt)
		}
		loginWantHeaderAbsent(t, f.seen()[0].header, "X-Device-Id", "X-Channel-Device-Id", "X-Device-Name", "X-Client-Platform-Version")
	})

	t.Run("revoked_flat_401_millis", func(t *testing.T) {
		f := newUpFake(t)
		f.on(http.MethodGet, sessionStatusPath, 401,
			`{"reason":"session_revoked","title":"下线通知","content":"账号已登出","revoked_at":1798365600000}`)
		c := &Client{HTTP: f.client(), ChatBaseCN: "https://www.workbuddy.cn"}
		a := &auth.Auth{UID: "uid-st2", AccessToken: "at-st", Domain: "www.workbuddy.cn"}
		res, err := c.CheckSessionStatus(context.Background(), a)
		if err != nil {
			t.Fatalf("401 structured revoked should succeed: %v", err)
		}
		if !res.Revoked || res.HTTPStatus != 401 || res.RevokedAt.Unix() != 1798365600 {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("html_401_returns_error", func(t *testing.T) {
		f := newUpFake(t)
		f.on(http.MethodGet, sessionStatusPath, 401, `<html><head><title>401 Authorization Required</title></head></html>`)
		c := &Client{HTTP: f.client(), ChatBaseCN: "https://www.workbuddy.cn"}
		a := &auth.Auth{UID: "uid-st3", AccessToken: "at-st", Domain: "www.workbuddy.cn"}
		res, err := c.CheckSessionStatus(context.Background(), a)
		if err == nil || res.HTTPStatus != 401 {
			t.Fatalf("expected error + HTTP 401, got res=%+v err=%v", res, err)
		}
	})
}

func TestLoginAuthStateWithDeviceReusesID(t *testing.T) {
	f := newUpFake(t)
	f.on(http.MethodPost, loginTestStatePathCN, 200, loginTestStateBody)
	c := loginTestClient(f)
	wantID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	st, err := c.LoginAuthStateWithDevice("cn", "", wantID)
	if err != nil {
		t.Fatalf("LoginAuthStateWithDevice failed: %v", err)
	}
	if got := LoginDeviceID(st.Trace); got != wantID {
		t.Fatalf("LoginDeviceID = %q, want %q", got, wantID)
	}
	h := f.seen()[0].header
	wantProf := deviceProfileForSeed(wantID)
	loginWantHeader(t, h, "X-Device-Id", wantID)
	loginWantHeader(t, h, "X-Channel-Device-Id", wantID)
	loginWantHeader(t, h, "X-Device-Name", encodeDeviceNameHeader(wantProf.DeviceName))
	loginWantHeader(t, h, "X-Client-Platform-Version", wantProf.platformVersion())
}
