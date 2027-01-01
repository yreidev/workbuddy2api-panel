// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/apikeys"
	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/livecfg"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

func newFreeQuotaTestServer(t *testing.T, accounts []*auth.Auth, fallbackEnabled bool, maxRotate int,
	onChat func(uid, model string, n int) (int, string),
	onProgress func(uid string, models []string) (int, string),
	onAuthorize func(uid, model string) (int, string),
) (*Handler, *pool.Pool, *atomic.Int32, *atomic.Int32) {
	t.Helper()

	var progressCalls, authorizeCalls atomic.Int32
	var mu sync.Mutex
	chatCounts := map[string]int{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid := r.Header.Get("X-User-Id")
		switch r.URL.Path {
		case "/v2/chat/completions":
			var req struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			chatCounts[uid]++
			n := chatCounts[uid]
			mu.Unlock()
			status, body := onChat(uid, req.Model, n)
			if status == http.StatusOK {
				w.Header().Set("Content-Type", "text/event-stream")
			} else {
				w.Header().Set("Content-Type", "application/json")
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		case "/v2/chat/rate-limit/progress":
			progressCalls.Add(1)
			var req struct {
				Models []string `json:"models"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			status, body := http.StatusOK, `{"code":0,"msg":"OK","data":{"models":[]}}`
			if onProgress != nil {
				status, body = onProgress(uid, req.Models)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		case "/v2/chat/rate-limit/authorize":
			authorizeCalls.Add(1)
			var req struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			status, body := http.StatusOK, `{"code":0,"msg":"OK","data":{"quota":{"model":"`+req.Model+`","status":"authorized","percent":100,"reset_at":`+jsonUnix(time.Now().Add(2*time.Hour))+`}}}`
			if onAuthorize != nil {
				status, body = onAuthorize(uid, req.Model)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	p := pool.New("")
	p.SetRandomSource(func(int64) int64 { return 0 })
	for _, a := range accounts {
		p.Add(a)
	}
	up := &upstream.Client{
		HTTP:           srv.Client(),
		ChatHTTP:       srv.Client(),
		ChatBaseCN:     srv.URL,
		ChatBaseGlobal: srv.URL,
		GlobalEnabled:  true,
	}
	live := livecfg.New(livecfg.Snapshot{
		SoftCooldown:            10 * time.Minute,
		FreeQuotaCreditFallback: fallbackEnabled,
	})
	h := NewHandler(Config{
		Pool:          p,
		Upstream:      up,
		Live:          live,
		MaxRotate:     maxRotate,
		GlobalEnabled: true,
	})
	return h, p, &progressCalls, &authorizeCalls
}

func disableRotateBackoff(t *testing.T) {
	t.Helper()
	old := rotateBackoffBase
	rotateBackoffBase = 0
	t.Cleanup(func() { rotateBackoffBase = old })
}

func jsonUnix(t time.Time) string {
	b, _ := json.Marshal(t.Unix())
	return string(b)
}

const okSSEBody = "data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15,\"credit\":0.11}}\n\ndata: [DONE]\n\n"

func TestChat6023ModelCooldownDefaultFallbackOff(t *testing.T) {
	disableRotateBackoff(t)
	a1 := &auth.Auth{UID: "cn1", Domain: "www.codebuddy.cn", AccessToken: "at1", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	a2 := &auth.Auth{UID: "cn2", Domain: "www.codebuddy.cn", AccessToken: "at2", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	resetUnix := time.Now().Add(3 * time.Hour).Unix()

	h, p, progCalls, authCalls := newFreeQuotaTestServer(t, []*auth.Auth{a1, a2}, false, 3,
		func(uid, model string, n int) (int, string) {
			if uid == "cn1" {
				return http.StatusTooManyRequests, `{"code":6023,"msg":"free limit reached","display_type":"LIMIT_AUTHORIZE","actions":["authorizeContinue"],"quota":{"model":"` + model + `","status":"pending_auth","percent":100,"reset_at":` + jsonUnix(time.Unix(resetUnix, 0)) + `}}`
			}
			return http.StatusOK, okSSEBody
		}, nil, nil)
	p.SetCredits("cn1", 500, 1000)
	p.SetCredits("cn2", 500, 1000)

	rec := post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	// 默认关闭兜底：零 /progress、零 /authorize 调用
	if progCalls.Load() != 0 || authCalls.Load() != 0 {
		t.Fatalf("fallback off must not call rate-limit APIs: progress=%d authorize=%d", progCalls.Load(), authCalls.Load())
	}
	// cn1 只进入模型级冷却，不进入账号级冷却
	st, ok := p.Status("cn1")
	if !ok {
		t.Fatal("missing cn1 status")
	}
	if st.Cooling {
		t.Fatalf("6023 with reset_at must not set account-level cooling: %+v", st)
	}
	if len(st.RateLimitedModels) != 1 || st.RateLimitedModels[0].Model != "deepseek-v4.1-flash" || st.RateLimitedModels[0].Reason != "6023 model rate limit" {
		t.Fatalf("cn1 rate limited models = %+v", st.RateLimitedModels)
	}
	// cn1 换其他模型仍可选
	if got := p.PickExcludingForModel(nil, "glm-5.2"); got == nil {
		t.Fatalf("cn1 should still serve other models")
	}
}

func TestFreeQuotaFallbackPrefersRemainingFreeAccountFirst(t *testing.T) {
	disableRotateBackoff(t)
	a1 := &auth.Auth{UID: "cn1", Domain: "www.codebuddy.cn", AccessToken: "at1", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	a2 := &auth.Auth{UID: "cn2", Domain: "www.codebuddy.cn", AccessToken: "at2", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	resetUnix := jsonUnix(time.Now().Add(2 * time.Hour))

	h, p, progCalls, authCalls := newFreeQuotaTestServer(t, []*auth.Auth{a1, a2}, true, 3,
		func(uid, model string, n int) (int, string) {
			if uid == "cn1" {
				return http.StatusTooManyRequests, `{"code":6004,"display_type":"LIMIT_AUTHORIZE","actions":["authorizeContinue"],"quota":{"model":"` + model + `","status":"pending_auth","percent":100,"reset_at":` + resetUnix + `}}`
			}
			return http.StatusOK, okSSEBody
		}, nil, nil)
	p.SetCredits("cn1", 1000, 1000)
	p.SetCredits("cn2", 500, 1000)

	rec := post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	// 池内仍有免费号 cn2：必须先轮换 cn2，绝不提前烧 cn1 积分
	if progCalls.Load() != 0 || authCalls.Load() != 0 {
		t.Fatalf("should use free account cn2 before authorizing credits: progress=%d authorize=%d", progCalls.Load(), authCalls.Load())
	}
}

func TestFreeQuotaFallbackAuthorizesOnExplicitSignalAndReusesSubsequentRequests(t *testing.T) {
	disableRotateBackoff(t)
	a1 := &auth.Auth{UID: "cn1", Domain: "www.codebuddy.cn", AccessToken: "at1", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	resetUnix := jsonUnix(time.Now().Add(2 * time.Hour))

	var authorized atomic.Bool
	// 故意把 MaxRotate 设为 1，验证单号池满轮后也能多给 1 跳完成授权重试
	h, p, progCalls, authCalls := newFreeQuotaTestServer(t, []*auth.Auth{a1}, true, 1,
		func(uid, model string, n int) (int, string) {
			if !authorized.Load() {
				return http.StatusTooManyRequests, `{"code":6004,"display_type":"LIMIT_AUTHORIZE","actions":["switchModel","authorizeContinue"],"quota":{"model":"` + model + `","status":"pending_auth","percent":100,"reset_at":` + resetUnix + `}}`
			}
			return http.StatusOK, okSSEBody
		},
		nil,
		func(uid, model string) (int, string) {
			authorized.Store(true)
			return http.StatusOK, `{"code":0,"msg":"OK","data":{"quota":{"model":"` + model + `","status":"authorized","percent":100,"reset_at":` + resetUnix + `}}}`
		})
	p.SetCredits("cn1", 500, 1000)

	// 第 1 次请求：6004 + LIMIT_AUTHORIZE → 直接 /authorize（不额外打 /progress）→ 重试 200
	rec1 := post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	if rec1.Code != http.StatusOK {
		t.Fatalf("req1 status = %d body=%s", rec1.Code, rec1.Body.String())
	}
	if progCalls.Load() != 0 {
		t.Fatalf("explicit LIMIT_AUTHORIZE should skip /progress, got %d", progCalls.Load())
	}
	if authCalls.Load() != 1 {
		t.Fatalf("authorize calls = %d, want 1", authCalls.Load())
	}

	// 第 2 次请求：冷却已清，直接 200，不再重复打 /progress 或 /authorize
	rec2 := post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi again"}]}`)
	if rec2.Code != http.StatusOK {
		t.Fatalf("req2 status = %d body=%s", rec2.Code, rec2.Body.String())
	}
	if progCalls.Load() != 0 || authCalls.Load() != 1 {
		t.Fatalf("req2 should not re-call rate-limit APIs: progress=%d authorize=%d", progCalls.Load(), authCalls.Load())
	}
}

func TestFreeQuotaFallbackPreCooledProgressAndCreditFloor(t *testing.T) {
	disableRotateBackoff(t)
	low := &auth.Auth{UID: "cn-low", Domain: "www.codebuddy.cn", AccessToken: "at-low", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	high := &auth.Auth{UID: "cn-high", Domain: "www.codebuddy.cn", AccessToken: "at-high", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	resetAt := time.Now().Add(2 * time.Hour)
	resetUnix := jsonUnix(resetAt)

	var authUID string
	h, p, progCalls, authCalls := newFreeQuotaTestServer(t, []*auth.Auth{low, high}, true, 3,
		func(uid, model string, n int) (int, string) {
			if uid == "cn-high" {
				return http.StatusOK, okSSEBody
			}
			return http.StatusTooManyRequests, `{"code":6004}`
		},
		func(uid string, models []string) (int, string) {
			return http.StatusOK, `{"code":0,"msg":"OK","data":{"models":[{"model":"deepseek-v4.1-flash","status":"pending_auth","percent":100,"reset_at":` + resetUnix + `}]}}`
		},
		func(uid, model string) (int, string) {
			authUID = uid
			return http.StatusOK, `{"code":0,"msg":"OK","data":{"quota":{"model":"` + model + `","status":"authorized","percent":100,"reset_at":` + resetUnix + `}}}`
		})
	p.SetCreditFloor(100)
	p.SetCredits("cn-low", 50, 1000)   // 低于保底 100，不得被授权扣积分
	p.SetCredits("cn-high", 500, 1000) // 高于保底 100，应被选中授权
	// 两个号在请求到来前均已处于 6004 模型冷却中
	p.CooldownSoftForModel("cn-low", 10*time.Minute, resetAt, "deepseek-v4.1-flash", "6004 model rate limit")
	p.CooldownSoftForModel("cn-high", 10*time.Minute, resetAt, "deepseek-v4.1-flash", "6004 model rate limit")

	rec := post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if authUID != "cn-high" {
		t.Fatalf("authorized uid = %q, want cn-high (cn-low below credit_floor)", authUID)
	}
	if progCalls.Load() != 1 || authCalls.Load() != 1 {
		t.Fatalf("progress=%d authorize=%d, want 1 and 1", progCalls.Load(), authCalls.Load())
	}
}

func TestFreeQuotaFallbackExhaustedNegativeCacheAndPostAuthLoopGuard(t *testing.T) {
	disableRotateBackoff(t)
	// 1. /progress 返回 exhausted → 写负缓存，第二次请求不再重复探测
	a1 := &auth.Auth{UID: "cn1", Domain: "www.codebuddy.cn", AccessToken: "at1", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	resetAt := time.Now().Add(2 * time.Hour)
	resetUnix := jsonUnix(resetAt)
	h1, p1, prog1, auth1 := newFreeQuotaTestServer(t, []*auth.Auth{a1}, true, 3,
		func(uid, model string, n int) (int, string) {
			return http.StatusTooManyRequests, `{"code":6004}`
		},
		func(uid string, models []string) (int, string) {
			return http.StatusOK, `{"code":0,"msg":"OK","data":{"models":[{"model":"deepseek-v4.1-flash","status":"exhausted","percent":100,"reset_at":` + resetUnix + `}]}}`
		}, nil)
	p1.SetCredits("cn1", 500, 1000)
	p1.CooldownSoftForModel("cn1", 10*time.Minute, resetAt, "deepseek-v4.1-flash", "6004 model rate limit")

	r1 := post(h1, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	r2 := post(h1, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	if r1.Code == http.StatusOK || r2.Code == http.StatusOK {
		t.Fatalf("exhausted should fail: r1=%d r2=%d", r1.Code, r2.Code)
	}
	if prog1.Load() != 1 || auth1.Load() != 0 {
		t.Fatalf("exhausted negative cache broken: progress=%d authorize=%d, want 1 and 0", prog1.Load(), auth1.Load())
	}

	// 2. /authorize 成功后重试仍撞 6004 → 终止循环并记负缓存，第二次请求不再空刷 /authorize
	a2 := &auth.Auth{UID: "cn2", Domain: "www.codebuddy.cn", AccessToken: "at2", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	h2, p2, _, auth2 := newFreeQuotaTestServer(t, []*auth.Auth{a2}, true, 3,
		func(uid, model string, n int) (int, string) {
			return http.StatusTooManyRequests, `{"code":6004,"display_type":"LIMIT_AUTHORIZE","actions":["authorizeContinue"],"quota":{"model":"` + model + `","status":"pending_auth","percent":100,"reset_at":` + resetUnix + `}}`
		}, nil, nil)
	p2.SetCredits("cn2", 500, 1000)

	r3 := post(h2, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	r4 := post(h2, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	if r3.Code != http.StatusBadRequest || !strings.Contains(r3.Body.String(), "model_unavailable") {
		t.Fatalf("r3 status = %d body=%s, want 400 model_unavailable", r3.Code, r3.Body.String())
	}
	if r4.Code != http.StatusBadRequest || !strings.Contains(r4.Body.String(), "model_unavailable") {
		t.Fatalf("r4 status = %d body=%s, want 400 model_unavailable", r4.Code, r4.Body.String())
	}
	if auth2.Load() != 1 {
		t.Fatalf("post-auth 6004 loop guard broken: authorize=%d, want 1", auth2.Load())
	}

	// 3. 国际版显式请求绝不调用国内版 /v2/chat/rate-limit/*
	g := &auth.Auth{UID: "gl1", Domain: "www.workbuddy.ai", AccessToken: "at-g", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	h3, p3, prog3, auth3 := newFreeQuotaTestServer(t, []*auth.Auth{g}, true, 3,
		func(uid, model string, n int) (int, string) {
			return http.StatusTooManyRequests, `{"code":6004,"msg":"reset at 2099-01-01 00:00:00 UTC+8"}`
		}, nil, nil)
	p3.SetCredits("gl1", 500, 1000)
	r5 := post(h3, "/v1/chat/completions", `{"model":"global:deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	if r5.Code != http.StatusBadRequest || !strings.Contains(r5.Body.String(), "model_unavailable") || !strings.Contains(r5.Body.String(), "6004") {
		t.Fatalf("global 6004 status=%d body=%s", r5.Code, r5.Body.String())
	}
	if prog3.Load() != 0 || auth3.Load() != 0 {
		t.Fatalf("global request must never call CN rate-limit APIs: progress=%d authorize=%d", prog3.Load(), auth3.Load())
	}
}

func TestFreeQuotaFallbackReviewFixes(t *testing.T) {
	disableRotateBackoff(t)

	t.Run("P1-1: 瞬时 6006 不触发兜底且不被误清冷却；刚撞 6004 若 progress 回 normal 不空转重试", func(t *testing.T) {
		a := &auth.Auth{UID: "cn-rpm", Domain: "www.codebuddy.cn", AccessToken: "at", ExpiresAt: time.Now().Add(time.Hour).Unix()}
		h, p, progCalls, authCalls := newFreeQuotaTestServer(t, []*auth.Auth{a}, true, 2,
			func(uid, model string, n int) (int, string) {
				return http.StatusTooManyRequests, `{"code":6006,"msg":"rpm limit"}`
			},
			func(uid string, models []string) (int, string) {
				return http.StatusOK, `{"code":0,"data":{"models":[{"model":"deepseek-v4.1-flash","status":"normal","percent":10}]}}`
			}, nil)
		p.SetCredits("cn-rpm", 500, 1000)

		rec := post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
		if rec.Code == http.StatusOK {
			t.Fatalf("transient 6006 should fail, got 200")
		}
		if progCalls.Load() != 0 || authCalls.Load() != 0 {
			t.Fatalf("transient 6006 must not call rate-limit APIs: progress=%d authorize=%d", progCalls.Load(), authCalls.Load())
		}
		st, _ := p.Status("cn-rpm")
		if len(st.RateLimitedModels) != 1 || st.RateLimitedModels[0].Reason != "6006 model rate limit" {
			t.Fatalf("6006 cooldown should remain intact, got %+v", st.RateLimitedModels)
		}

		// 刚撞 6004（无显式 LIMIT_AUTHORIZE）且 /progress 仍返回 normal：不清冷却重打
		a2 := &auth.Auth{UID: "cn-lag", Domain: "www.codebuddy.cn", AccessToken: "at", ExpiresAt: time.Now().Add(time.Hour).Unix()}
		var chatHits atomic.Int32
		resetUnix := jsonUnix(time.Now().Add(2 * time.Hour))
		h2, p2, prog2, auth2 := newFreeQuotaTestServer(t, []*auth.Auth{a2}, true, 2,
			func(uid, model string, n int) (int, string) {
				chatHits.Add(1)
				return http.StatusTooManyRequests, `{"code":6004,"reset_at":` + resetUnix + `}`
			},
			func(uid string, models []string) (int, string) {
				return http.StatusOK, `{"code":0,"data":{"models":[{"model":"deepseek-v4.1-flash","status":"normal","percent":50}]}}`
			}, nil)
		p2.SetCredits("cn-lag", 500, 1000)
		rec2 := post(h2, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
		if rec2.Code == http.StatusOK {
			t.Fatalf("lagging normal after fresh 6004 should not succeed")
		}
		if chatHits.Load() != 1 || prog2.Load() != 1 || auth2.Load() != 0 {
			t.Fatalf("fresh 6004 + lagging normal should not clear cooldown and retry: chat=%d progress=%d authorize=%d",
				chatHits.Load(), prog2.Load(), auth2.Load())
		}
	})

	t.Run("P1-2: 客户端密钥禁止 workbuddy:cn 时绝不触发国内版 /authorize 扣费副作用", func(t *testing.T) {
		cn := &auth.Auth{UID: "cn-1", Domain: "www.codebuddy.cn", AccessToken: "at-cn", ExpiresAt: time.Now().Add(time.Hour).Unix()}
		gl := &auth.Auth{UID: "gl-1", Domain: "www.workbuddy.ai", AccessToken: "at-gl", ExpiresAt: time.Now().Add(time.Hour).Unix()}
		resetAt := time.Now().Add(2 * time.Hour)
		resetUnix := jsonUnix(resetAt)

		h, p, progCalls, authCalls := newFreeQuotaTestServer(t, []*auth.Auth{cn, gl}, true, 3,
			func(uid, model string, n int) (int, string) {
				return http.StatusTooManyRequests, `{"code":6004,"reset_at":` + resetUnix + `}`
			},
			func(uid string, models []string) (int, string) {
				return http.StatusOK, `{"code":0,"data":{"models":[{"model":"deepseek-v4.1-flash","status":"pending_auth","percent":100,"reset_at":` + resetUnix + `}]}}`
			}, nil)
		h.cfg.Live.Store(livecfg.Snapshot{
			APIKey:                  "sk-admin",
			SoftCooldown:            10 * time.Minute,
			CrossRealm:              livecfg.CrossRealmMerge,
			FreeQuotaCreditFallback: true,
		})
		store, err := apikeys.Open("")
		if err != nil {
			t.Fatal(err)
		}
		k, err := store.Create(apikeys.Input{
			Name:           "global-only-key",
			Enabled:        true,
			AllowedTargets: []string{"workbuddy:global"},
		}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		h.cfg.Keys = store
		p.SetCredits("cn-1", 500, 1000)
		p.SetCredits("gl-1", 500, 1000)
		p.CooldownSoftForModel("cn-1", 10*time.Minute, resetAt, "deepseek-v4.1-flash", "6004 model rate limit")
		p.CooldownSoftForModel("gl-1", 10*time.Minute, resetAt, "deepseek-v4.1-flash", "6004 model rate limit")

		rec := post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`,
			"Authorization", "Bearer "+k.Secret)
		if rec.Code == http.StatusOK {
			t.Fatalf("disallowed key should not succeed via CN credit fallback, got 200")
		}
		if progCalls.Load() != 0 || authCalls.Load() != 0 {
			t.Fatalf("disallowed API key must NEVER call CN /progress or /authorize: progress=%d authorize=%d",
				progCalls.Load(), authCalls.Load())
		}
	})

	t.Run("P1-3: 预冷却账号令牌过期时先单飞刷新再调 /progress 与 /authorize", func(t *testing.T) {
		var refreshCalls, progCalls, authCalls atomic.Int32
		resetAt := time.Now().Add(2 * time.Hour)
		resetUnix := jsonUnix(resetAt)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v2/plugin/auth/token/refresh":
				refreshCalls.Add(1)
				_, _ = w.Write([]byte(`{"code":0,"data":{"accessToken":"fresh-at","refreshToken":"rt-2","expiresIn":3600}}`))
			case "/v2/plugin/account":
				_, _ = w.Write([]byte(`{"code":0,"data":{"uid":"cn-exp","nickname":"过期号"}}`))
			case "/v2/chat/rate-limit/progress":
				progCalls.Add(1)
				if r.Header.Get("Authorization") != "Bearer fresh-at" {
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"code":401,"msg":"expired token"}`))
					return
				}
				_, _ = w.Write([]byte(`{"code":0,"data":{"models":[{"model":"deepseek-v4.1-flash","status":"pending_auth","percent":100,"reset_at":` + resetUnix + `}]}}`))
			case "/v2/chat/rate-limit/authorize":
				authCalls.Add(1)
				if r.Header.Get("Authorization") != "Bearer fresh-at" {
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"code":401,"msg":"expired token"}`))
					return
				}
				_, _ = w.Write([]byte(`{"code":0,"data":{"quota":{"model":"deepseek-v4.1-flash","status":"authorized","percent":100,"reset_at":` + resetUnix + `}}}`))
			case "/v2/chat/completions":
				if r.Header.Get("Authorization") != "Bearer fresh-at" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(okSSEBody))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		fp := filepath.Join(t.TempDir(), "workbuddy-cn-exp.json")
		acct := &auth.Auth{
			UID:          "cn-exp",
			Nickname:     "过期号",
			Domain:       "www.codebuddy.cn",
			AccessToken:  "expired-at",
			RefreshToken: "rt-1",
			ExpiresAt:    time.Now().Add(-5 * time.Minute).Unix(),
			FilePath:     fp,
		}
		if err := acct.SaveAtomic(); err != nil {
			t.Fatal(err)
		}
		p := pool.New("")
		p.Add(acct)
		p.SetCredits("cn-exp", 500, 1000)
		p.CooldownSoftForModel("cn-exp", 10*time.Minute, resetAt, "deepseek-v4.1-flash", "6004 model rate limit")
		up := &upstream.Client{
			HTTP:          srv.Client(),
			ChatHTTP:      srv.Client(),
			ChatBaseCN:    srv.URL,
			BillingBaseCN: srv.URL,
		}
		h := NewHandler(Config{
			Pool:        p,
			Upstream:    up,
			Live:        livecfg.New(livecfg.Snapshot{SoftCooldown: 10 * time.Minute, FreeQuotaCreditFallback: true}),
			MaxRotate:   2,
			RefreshSkew: 5 * time.Minute,
		})

		rec := post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		if refreshCalls.Load() != 1 || progCalls.Load() != 1 || authCalls.Load() != 1 {
			t.Fatalf("calls refresh=%d progress=%d authorize=%d, want 1/1/1", refreshCalls.Load(), progCalls.Load(), authCalls.Load())
		}
		if acct.AccessTokenValue() != "fresh-at" || acct.RefreshTokenValue() != "rt-2" {
			t.Fatalf("refreshed tokens not applied: at=%q rt=%q", acct.AccessTokenValue(), acct.RefreshTokenValue())
		}
	})

	t.Run("P1-4: 池内存在 WAF/熔断冷却号时，健康 6004 号积分兜底优先于全冷却故障号试探", func(t *testing.T) {
		wafAcct := &auth.Auth{UID: "cn-waf", Domain: "www.codebuddy.cn", AccessToken: "at-waf", ExpiresAt: time.Now().Add(time.Hour).Unix()}
		okAcct := &auth.Auth{UID: "cn-ok", Domain: "www.codebuddy.cn", AccessToken: "at-ok", ExpiresAt: time.Now().Add(time.Hour).Unix()}
		resetAt := time.Now().Add(2 * time.Hour)
		resetUnix := jsonUnix(resetAt)

		var wafChatHits atomic.Int32
		h, p, progCalls, authCalls := newFreeQuotaTestServer(t, []*auth.Auth{wafAcct, okAcct}, true, 1,
			func(uid, model string, n int) (int, string) {
				if uid == "cn-waf" {
					wafChatHits.Add(1)
					return http.StatusForbidden, `<html>waf blocked</html>`
				}
				return http.StatusOK, okSSEBody
			},
			func(uid string, models []string) (int, string) {
				return http.StatusOK, `{"code":0,"data":{"models":[{"model":"deepseek-v4.1-flash","status":"pending_auth","percent":100,"reset_at":` + resetUnix + `}]}}`
			}, nil)
		p.SetCredits("cn-waf", 900, 1000)
		p.SetCredits("cn-ok", 500, 1000)
		p.Cooldown("cn-waf", pool.CoolSoft, 10*time.Minute, "waf 403 block")
		p.CooldownSoftForModel("cn-ok", 10*time.Minute, resetAt, "deepseek-v4.1-flash", "6004 model rate limit")

		rec := post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		if wafChatHits.Load() != 0 {
			t.Fatalf("WAF-cooled account should NOT be probed before healthy 6004 credit fallback, got %d hits", wafChatHits.Load())
		}
		if progCalls.Load() != 1 || authCalls.Load() != 1 {
			t.Fatalf("progress=%d authorize=%d, want 1/1", progCalls.Load(), authCalls.Load())
		}
	})

	t.Run("P2-6: 授权后 200 SSE error 帧撞 6004 时写入负缓存防止下次重复 /authorize", func(t *testing.T) {
		a := &auth.Auth{UID: "cn-sse", Domain: "www.codebuddy.cn", AccessToken: "at-sse", ExpiresAt: time.Now().Add(time.Hour).Unix()}
		resetAt := time.Now().Add(2 * time.Hour)
		resetUnix := jsonUnix(resetAt)
		sse6004 := "data: {\"error\":{\"code\":6004,\"message\":\"model limit\",\"reset_at\":" + resetUnix + "}}\n\ndata: [DONE]\n\n"

		h, p, progCalls, authCalls := newFreeQuotaTestServer(t, []*auth.Auth{a}, true, 2,
			func(uid, model string, n int) (int, string) {
				return http.StatusOK, sse6004
			},
			func(uid string, models []string) (int, string) {
				return http.StatusOK, `{"code":0,"data":{"models":[{"model":"deepseek-v4.1-flash","status":"pending_auth","percent":100,"reset_at":` + resetUnix + `}]}}`
			}, nil)
		p.SetCredits("cn-sse", 500, 1000)
		p.CooldownSoftForModel("cn-sse", 10*time.Minute, resetAt, "deepseek-v4.1-flash", "6004 model rate limit")

		// 第 1 次请求：授权放行 → 流式 200 但 SSE error 帧返回 6004 → 再次冷却并写入负缓存
		_ = post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		// 第 2 次请求：负缓存拦截，不再重复打 /progress 或 /authorize
		r2 := post(h, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		if r2.Code == http.StatusOK {
			t.Fatalf("req2 should fail due to negative cache")
		}
		if progCalls.Load() != 1 || authCalls.Load() != 1 {
			t.Fatalf("SSE 6004 after auth should write negative cache: progress=%d authorize=%d, want 1/1",
				progCalls.Load(), authCalls.Load())
		}
	})
}
