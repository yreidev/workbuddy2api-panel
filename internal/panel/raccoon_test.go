// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package panel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/providers"
)

func makePanelTestJWT(exp int64) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	body, _ := json.Marshal(map[string]any{"exp": exp})
	return hdr + "." + base64.RawURLEncoding.EncodeToString(body) + ".sig"
}

func TestPanelRaccoonLoginAndMobileReward(t *testing.T) {
	failGrant := false
	grantCalls := 0
	var gotMobileHeader string
	var gotRequestedWith string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/web/auth/v1/user_info":
			_, _ = w.Write([]byte(`{"code":0,"data":{"id":"rac-u-panel-1","name":"小浣熊测试号","trusted_device":{"needs_bind":false}}}`))
		case "/api/web/mobile/v1/login/points/grant":
			grantCalls++
			gotMobileHeader = r.Header.Get("X-Client-Platform")
			gotRequestedWith = r.Header.Get("X-Requested-With")
			if r.Header.Get("Authorization") != "Bearer "+makePanelTestJWT(time.Now().Add(time.Hour).Unix()) {
				w.WriteHeader(401)
				return
			}
			if failGrant {
				w.WriteHeader(503)
				_, _ = w.Write([]byte(`{"code":503,"message":"grant busy"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"granted":true,"popup":{"points":3000,"source":"mobile_login","expire_at":"2027-01-01T00:00:00Z"}}}`))
		case "/api/web/points/v1/balance":
			_, _ = w.Write([]byte(`{"code":0,"data":{"available_points":6000,"daily_points":0,"monthly_points":0,"reward_points":6000,"topup_points":0,"enterprise_topup_points":0}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	endpoint, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "xiaohuanxiong.com" {
			t.Errorf("unexpected host: %s", r.URL.Host)
		}
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = endpoint.Scheme, endpoint.Host
		return srv.Client().Transport.RoundTrip(r)
	})}
	manager, err := providers.Open("", client)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()

	p, _ := newPanelFor(t, Config{Providers: manager})

	// 1) targets 列表包含 raccoon:cn
	listResp := get(p, http.MethodGet, "/panel/api/providers")
	autoWantCode(t, listResp, 200)
	if !strings.Contains(listResp.Body.String(), `"raccoon:cn"`) {
		t.Fatalf("targets 缺少 raccoon:cn: %s", listResp.Body.String())
	}

	// 2) 登录模式：loopback、qr、非法 mode
	loopResp := postJSON(t, p, "/panel/api/providers/login", `{"target":"raccoon:cn","mode":"loopback"}`)
	autoWantCode(t, loopResp, 200)
	loopBody := autoDecode(t, loopResp)
	if loopBody["mode"] != "loopback" || !strings.Contains(loopBody["url"].(string), "desktop_callback=loopback") {
		t.Fatalf("loopback 登录返回异常: %+v", loopBody)
	}

	qrResp := postJSON(t, p, "/panel/api/providers/login", `{"target":"raccoon:cn","mode":"qr"}`)
	autoWantCode(t, qrResp, 200)
	qrBody := autoDecode(t, qrResp)
	qrURL, _ := qrBody["url"].(string)
	if qrBody["mode"] != "qr" || !strings.Contains(qrURL, "/login/mp?") || !strings.Contains(qrURL, "code=") {
		t.Fatalf("qr 登录返回异常: %+v", qrBody)
	}

	autoWantCode(t, postJSON(t, p, "/panel/api/providers/login", `{"target":"raccoon:cn","mode":"sms"}`), 400)

	// 3) 导入小浣熊账号与一个非小浣熊账号
	tok := makePanelTestJWT(time.Now().Add(time.Hour).Unix())
	racID, err := manager.Import(context.Background(), providers.AccountInput{
		Target: "raccoon:cn",
		Credential: providers.Credential{
			UID:          "rac-u-panel-1",
			AccessToken:  tok,
			RefreshToken: "rac-refresh-secret-token",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	qoderID, err := manager.Import(context.Background(), providers.AccountInput{
		Target:     "qoder:cn",
		Credential: providers.Credential{UID: "q-u-1", AccessToken: "q-tok", UserType: "teams"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 4) 移动端奖励接口错误分支：404 缺号、422 非小浣熊账号
	autoWantCode(t, postJSON(t, p, "/panel/api/providers/accounts/missing/raccoon/mobile-reward", `{}`), 404)
	autoWantCode(t, postJSON(t, p, "/panel/api/providers/accounts/"+qoderID+"/raccoon/mobile-reward", `{}`), 422)

	// 5) 移动端奖励接口上游失败回 502
	failGrant = true
	autoWantCode(t, postJSON(t, p, "/panel/api/providers/accounts/"+racID+"/raccoon/mobile-reward", `{}`), 502)

	// 6) 移动端奖励接口成功：返回 reward 且不泄露凭证，头部带 android 客户端标识
	failGrant = false
	okResp := postJSON(t, p, "/panel/api/providers/accounts/"+racID+"/raccoon/mobile-reward", `{}`)
	autoWantCode(t, okResp, 200)
	if gotMobileHeader != "app-android" || gotRequestedWith != "com.xiaohuanxiong.office" {
		t.Fatalf("移动端奖励未使用 Android 客户端头: platform=%q requestedWith=%q", gotMobileHeader, gotRequestedWith)
	}
	bodyText := okResp.Body.String()
	if !strings.Contains(bodyText, `"status":"granted"`) || !strings.Contains(bodyText, `"points":3000`) || strings.Contains(bodyText, tok) || strings.Contains(bodyText, "rac-refresh-secret-token") || okResp.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("移动端奖励响应异常或泄露凭证: %s", bodyText)
	}

	// 7) 列表接口返回 mobile_reward 状态且不泄露 token
	listResp = get(p, http.MethodGet, "/panel/api/providers")
	autoWantCode(t, listResp, 200)
	listText := listResp.Body.String()
	if !strings.Contains(listText, `"mobile_reward"`) || strings.Contains(listText, tok) || strings.Contains(listText, "rac-refresh-secret-token") {
		t.Fatalf("列表缺少 mobile_reward 或泄露凭证: %s", listText)
	}

	// 8) 管理员鉴权保护
	p.cfg.APIKey = "sk-admin"
	req := httptest.NewRequest(http.MethodPost, "/panel/api/providers/accounts/"+racID+"/raccoon/mobile-reward", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer sk-client")
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("移动端领分绕过管理员鉴权: %d", rec.Code)
	}
	if grantCalls != 2 {
		t.Fatalf("预期上游领分调用 2 次（1 失败 + 1 成功），实际 %d", grantCalls)
	}
}
