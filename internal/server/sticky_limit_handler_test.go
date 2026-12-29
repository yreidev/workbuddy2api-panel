// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/session"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

func TestChatStickySessionLimitEndToEnd(t *testing.T) {
	var upstreamHits atomic.Int32
	fakeUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\ndata: [DONE]\n\n"))
	}))
	defer fakeUp.Close()

	p := testPoolWith(&auth.Auth{UID: "a1", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	p.SetInFlightWait(0)
	up := upstream.New()
	up.ChatBaseCN = fakeUp.URL

	sess := session.New(session.Config{
		TTL:                80 * time.Millisecond,
		GCInterval:         time.Hour,
		Available:          p.AvailableUIDs,
		AvailableForModel:  p.WeightedAvailableUIDsForModelRealm,
		AssignableForModel: p.CheapestWeightedUIDsForModelRealm,
		MaxPerAccount:      1,
		AccountLimit:       p.AccountStickyLimit,
		HasAccountLimits:   p.HasStickyLimitOverrides,
	})
	h := NewHandler(Config{Pool: p, Upstream: up, Session: sess})

	send := func(convID string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		body := `{"model":"gpt-5","conversation_id":"` + convID + `","messages":[{"role":"user","content":"hi"}]}`
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. s1 占满 a1 的唯一粘性名额（200 OK）。
	if rec := send("sess-1"); rec.Code != http.StatusOK {
		t.Fatalf("sess-1 应成功: code=%d body=%s", rec.Code, rec.Body)
	}
	hitsAfterS1 := upstreamHits.Load()

	// 2. s2 为新会话：a1 已满且无其他号 → 绝不能借 PickExcludingForRealm 绕过，直接零上游请求回 503 + sticky_session_limit_reached。
	rec2 := send("sess-2")
	if rec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("满额时新会话 s2 应回 503: code=%d body=%s", rec2.Code, rec2.Body)
	}
	if !strings.Contains(rec2.Body.String(), "sticky_session_limit_reached") {
		t.Fatalf("503 响应应含 sticky_session_limit_reached: %s", rec2.Body)
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Fatal("503 响应应携带 Retry-After")
	}
	if upstreamHits.Load() != hitsAfterS1 {
		t.Fatalf("满额拒收不应发任何上游请求: before=%d after=%d", hitsAfterS1, upstreamHits.Load())
	}

	// 3. 老会话 s1 续聊仍可顺利通过。
	if rec := send("sess-1"); rec.Code != http.StatusOK {
		t.Fatalf("老会话 sess-1 续聊不应受限: code=%d body=%s", rec.Code, rec.Body)
	}

	// 4. 加入次优先级账号 a2 后，新会话 s2 自动落到 a2（200 OK）。
	p.Add(&auth.Auth{UID: "a2", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	p.SetPriority("a2", 5)
	if rec := send("sess-2"); rec.Code != http.StatusOK {
		t.Fatalf("有次优先级空闲号 a2 时 sess-2 应成功: code=%d body=%s", rec.Code, rec.Body)
	}

	// 5. 移除 a2 并等待 s1 TTL 过期后，新会话 s3 可立即接管 a1。
	p.Remove("a2")
	time.Sleep(100 * time.Millisecond)
	if rec := send("sess-3"); rec.Code != http.StatusOK {
		t.Fatalf("老会话 TTL 过期后新会话 sess-3 应成功: code=%d body=%s", rec.Code, rec.Body)
	}
}

func TestChatPerAccountCreditFloorEndToEnd(t *testing.T) {
	p := testPoolWith(&auth.Auth{UID: "a1", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	p.SetCreditFloor(0) // 全局保底关闭
	p.SetCredits("a1", 80, 0)
	p.NoteModelCost("a1", "paid-model", 2.0, 1000)
	floor := int64(100)
	p.SetAccountCreditFloor("a1", &floor) // 单号保底 100

	h := NewHandler(Config{Pool: p, Upstream: upstream.New()})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"paid-model","messages":[{"role":"user","content":"hi"}]}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("单号保底应拦住收费模型并返回 503: code=%d body=%s", rec.Code, rec.Body)
	}
	var errResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("响应应为 JSON: %v", err)
	}
}
