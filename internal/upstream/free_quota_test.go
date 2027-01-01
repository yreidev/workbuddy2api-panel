// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

func TestBizCode6023ModelRateLimitAndStructuredReset(t *testing.T) {
	body := `{"code":6023,"msg":"free quota reached","display_type":"LIMIT_AUTHORIZE","actions":["switchModel","authorizeContinue"],"quota":{"model":"deepseek-v4.1-flash","status":"pending_auth","percent":100,"reset_at":1798819200}}`
	if got := BizCode(body); got != 6023 {
		t.Fatalf("BizCode = %d, want 6023", got)
	}
	if got := Classify(http.StatusTooManyRequests, body); got != ErrSoftRate {
		t.Fatalf("Classify = %v, want ErrSoftRate", got)
	}
	if got := Classify(http.StatusBadRequest, body); got != ErrSoftRate {
		t.Fatalf("Classify(400+6023) = %v, want ErrSoftRate", got)
	}
	if !IsModelRateLimit(body) {
		t.Fatalf("6023 应归为按模型限额")
	}
	if IsTransientRateLimit(body) {
		t.Fatalf("6023 不应归为瞬时限流")
	}
	if got := RateLimitReason(body); got != "6023 model rate limit" {
		t.Fatalf("RateLimitReason = %q, want %q", got, "6023 model rate limit")
	}
	if got := FrameKind(body); got != ErrSoftRate {
		t.Fatalf("FrameKind(6023) = %v, want ErrSoftRate", got)
	}
	if got := GatewayHint(ErrSoftRate, body, HintContext{}); got != "usage limit of this model reached at upstream; switch model or retry after reset" {
		t.Fatalf("GatewayHint(6023) = %q", got)
	}

	resetAt, ok := ParseRateReset(body)
	if !ok {
		t.Fatalf("ParseRateReset 应从结构化 quota.reset_at 解析出重置时刻")
	}
	want := time.Unix(1798819200, 0).In(SoftRateResetLoc())
	if !resetAt.Equal(want) {
		t.Fatalf("ParseRateReset = %v, want %v", resetAt, want)
	}

	// 毫秒级字符串 resetAt 也应正常解析
	msBody := `{"code":6023,"data":{"resetAt":"1798819200000"}}`
	resetMs, ok := ParseRateReset(msBody)
	if !ok || !resetMs.Equal(want) {
		t.Fatalf("ParseRateReset(ms) = (%v, %v), want (%v, true)", resetMs, ok, want)
	}

	// 文案时间仍优先于结构化字段，保持既有语义不变
	textBody := `{"code":6004,"msg":"将在 2027-01-03 08:00:00 UTC+8 重置","reset_at":1798819200}`
	resetText, ok := ParseRateReset(textBody)
	wantText, _ := time.ParseInLocation(softRateTimeLayout, "2027-01-03 08:00:00", SoftRateResetLoc())
	if !ok || !resetText.Equal(wantText) {
		t.Fatalf("文案时间应优先: got (%v, %v), want (%v, true)", resetText, ok, wantText)
	}
}

func TestParseFreeQuotaLimitSignal(t *testing.T) {
	cases := []struct {
		name           string
		body           string
		wantCanAuth    bool
		wantDenied     bool
		wantResetUnix  int64
		wantQuotaState string
	}{
		{
			name:           "LIMIT_AUTHORIZE+authorizeContinue+pending_auth",
			body:           `{"code":6004,"display_type":"LIMIT_AUTHORIZE","actions":["switchModel","authorizeContinue"],"quota":{"model":"deepseek-v4.1-flash","status":"pending_auth","percent":100,"reset_at":1798819200}}`,
			wantCanAuth:    true,
			wantResetUnix:  1798819200,
			wantQuotaState: FreeQuotaStatusPendingAuth,
		},
		{
			name:           "error.data 嵌套对象+对象形态 actions",
			body:           `{"error":{"code":6023,"data":{"displayType":"LIMIT_AUTHORIZE","actions":[{"type":"switchModel"},{"type":"authorizeContinue"}],"resetAt":1798819200}}}`,
			wantCanAuth:    true,
			wantResetUnix:  1798819200,
			wantQuotaState: "",
		},
		{
			name:           "quota.status=exhausted 明确不可授权",
			body:           `{"code":6004,"display_type":"LIMIT_AUTHORIZE","quota":{"model":"deepseek-v4.1-flash","status":"exhausted","percent":100,"reset_at":1798819200}}`,
			wantDenied:     true,
			wantResetUnix:  1798819200,
			wantQuotaState: FreeQuotaStatusExhausted,
		},
		{
			name:        "actions 非空但不含 authorizeContinue",
			body:        `{"code":6004,"display_type":"LIMIT_AUTHORIZE","actions":["switchModel"]}`,
			wantDenied:  true,
			wantCanAuth: false,
		},
		{
			name: "普通 6004 无授权信号",
			body: `{"code":6004,"msg":"usage exceeds frequency limit"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sig := ParseFreeQuotaLimitSignal(tc.body)
			if sig.CanAuthorize != tc.wantCanAuth || sig.ExplicitDenied != tc.wantDenied {
				t.Fatalf("sig = %+v, want CanAuthorize=%v ExplicitDenied=%v", sig, tc.wantCanAuth, tc.wantDenied)
			}
			if tc.wantResetUnix > 0 {
				if sig.ResetAt.Unix() != tc.wantResetUnix {
					t.Fatalf("ResetAt.Unix() = %d, want %d", sig.ResetAt.Unix(), tc.wantResetUnix)
				}
			}
			if tc.wantQuotaState != "" {
				if sig.Quota == nil || sig.Quota.Status != tc.wantQuotaState {
					t.Fatalf("Quota = %+v, want status=%s", sig.Quota, tc.wantQuotaState)
				}
			}
		})
	}
}

func TestFreeQuotaProgressBatchHeadersAndFiltering(t *testing.T) {
	var mu sync.Mutex
	var batches [][]string
	var seenHeaders http.Header

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != freeQuotaProgressPath || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req struct {
			Models []string `json:"models"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		batches = append(batches, req.Models)
		if seenHeaders == nil {
			seenHeaders = r.Header.Clone()
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if len(batches) == 1 {
			_, _ = w.Write([]byte(`{"code":0,"msg":"OK","data":{"models":[
				{"model":"m01","percent":100,"reset_at":1798819200,"status":"pending_auth"},
				{"model":"m02","percent":0,"reset_at":0,"status":"normal","shared_models":["m02-peer"]},
				{"model":"unrequested","percent":50,"reset_at":1798819200,"status":"normal"}
			]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"OK","data":{"models":[
			{"model":"m21","percent":100,"reset_at":1798819200,"status":"authorized"}
		]}}`))
	}))
	defer srv.Close()

	c := &Client{
		HTTP:          srv.Client(),
		ChatBaseCN:    srv.URL,
		GlobalEnabled: true,
		DeviceToken:   "v3:testtoken",
	}
	a := &auth.Auth{
		UID:          "u-ent",
		EnterpriseID: "ent-1",
		AccessToken:  "at-1",
		Domain:       "www.codebuddy.cn",
	}
	// 22 个去重后剩余 21 个，应拆成 [20, 1] 两批发送
	models := make([]string, 0, 22)
	for i := 1; i <= 21; i++ {
		models = append(models, "m"+twoDigits(i))
	}
	models = append(models, "m01", "  ")

	snaps, err := c.FreeQuotaProgress(context.Background(), a, models)
	if err != nil {
		t.Fatalf("FreeQuotaProgress error: %v", err)
	}
	if len(batches) != 2 || len(batches[0]) != 20 || len(batches[1]) != 1 {
		t.Fatalf("batches = %v, want 2 batches of 20 and 1", batches)
	}
	if len(snaps) != 3 {
		t.Fatalf("snaps len = %d (%+v), want 3 (unrequested filtered out)", len(snaps), snaps)
	}
	if snaps[0].Model != "m01" || snaps[0].Status != FreeQuotaStatusPendingAuth || snaps[0].Percent != 100 || snaps[0].ResetAt.Unix() != 1798819200 {
		t.Fatalf("snaps[0] = %+v", snaps[0])
	}
	if snaps[1].Model != "m02" || snaps[1].Status != FreeQuotaStatusNormal || len(snaps[1].SharedModels) != 1 || snaps[1].SharedModels[0] != "m02-peer" {
		t.Fatalf("snaps[1] = %+v", snaps[1])
	}
	if snaps[2].Model != "m21" || !snaps[2].Granted() {
		t.Fatalf("snaps[2] = %+v", snaps[2])
	}

	// 验证 runtime-http2.js + outbound-headers.js 头形态（走 undici fetch，不带 X-Requested-With）
	if got := seenHeaders.Get("Authorization"); got != "Bearer at-1" {
		t.Errorf("Authorization = %q", got)
	}
	if got := seenHeaders.Get("X-User-Id"); got != "u-ent" {
		t.Errorf("X-User-Id = %q", got)
	}
	if got := seenHeaders.Get("X-Enterprise-Id"); got != "ent-1" || seenHeaders.Get("X-Tenant-Id") != "ent-1" {
		t.Errorf("enterprise headers = (%q, %q)", seenHeaders.Get("X-Enterprise-Id"), seenHeaders.Get("X-Tenant-Id"))
	}
	if got := seenHeaders.Get("X-Domain"); got != "www.codebuddy.cn" {
		t.Errorf("X-Domain = %q", got)
	}
	if got := seenHeaders.Get("X-Device-Token"); got != "v3:testtoken" {
		t.Errorf("X-Device-Token = %q", got)
	}
	if got := seenHeaders.Get("X-Client-Product"); got != "WorkBuddy" {
		t.Errorf("X-Client-Product = %q", got)
	}
	if got := seenHeaders.Get("X-Requested-With"); got != "" {
		t.Errorf("undici runtime-http2 不应发送 X-Requested-With, got %q", got)
	}

	// 国际版账号直接拒绝，不发任何外网请求
	g := &auth.Auth{UID: "u-g", Domain: "www.workbuddy.ai", AccessToken: "at-g"}
	if _, err := c.FreeQuotaProgress(context.Background(), g, []string{"deepseek-v4.1-flash"}); err == nil {
		t.Fatalf("global account should be rejected by FreeQuotaProgress")
	}
}

func TestAuthorizeFreeQuotaCreditSingleflightAndErrors(t *testing.T) {
	var hits atomic.Int32
	gate := make(chan struct{})
	started := make(chan struct{}, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != freeQuotaAuthorizePath || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		hits.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-gate
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"OK","data":{"quota":{"status":"authorized","percent":100,"reset_at":1798819200}}}`))
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client(), ChatBaseCN: srv.URL, GlobalEnabled: true}
	a := &auth.Auth{UID: "u-cn", AccessToken: "at-cn", Domain: "www.codebuddy.cn"}

	// 1. 两个并发调用（其中一个中途取消）：领跑不被取消拖死，只发 1 次上游请求
	ctxCancel, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	var errCancel, errOK error
	var snapOK FreeQuotaSnapshot
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, errCancel = c.AuthorizeFreeQuotaCredit(ctxCancel, a, "deepseek-v4.1-flash")
	}()
	<-started
	go func() {
		defer wg.Done()
		snapOK, errOK = c.AuthorizeFreeQuotaCredit(context.Background(), a, "deepseek-v4.1-flash")
	}()
	time.Sleep(15 * time.Millisecond)
	cancel()
	close(gate)
	wg.Wait()

	if !errors.Is(errCancel, context.Canceled) {
		t.Fatalf("cancelled caller err = %v, want context.Canceled", errCancel)
	}
	if errOK != nil {
		t.Fatalf("leader/waiter err = %v", errOK)
	}
	if hits.Load() != 1 {
		t.Fatalf("singleflight hits = %d, want 1", hits.Load())
	}
	// 上游省略 quota.model 时应回填请求模型名
	if snapOK.Model != "deepseek-v4.1-flash" || !snapOK.Granted() || snapOK.Status != FreeQuotaStatusAuthorized {
		t.Fatalf("snapOK = %+v", snapOK)
	}

	// 2. 服务端返回 12153 时应归类为 ErrSessionDead
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":12153,"msg":"Offline user session not found"}`))
	}))
	defer deadSrv.Close()
	c.ChatBaseCN = deadSrv.URL
	_, err := c.AuthorizeFreeQuotaCredit(context.Background(), a, "deepseek-v4.1-flash")
	var ue *Error
	if !errors.As(err, &ue) || ue.Kind != ErrSessionDead {
		t.Fatalf("12153 err = %v, want ErrSessionDead", err)
	}

	// 3. HTTP 200 + 未知非零业务码应归类为 ErrClient（不得返回 ErrNone）
	bizErrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":10001,"msg":"not allowed"}`))
	}))
	defer bizErrSrv.Close()
	c.ChatBaseCN = bizErrSrv.URL
	_, err = c.FreeQuotaProgress(context.Background(), a, []string{"deepseek-v4.1-flash"})
	ue = nil
	if !errors.As(err, &ue) || ue.Kind != ErrClient || ue.Code != 10001 {
		t.Fatalf("progress 200+10001 err = %v, want ErrClient code=10001", err)
	}
	_, err = c.AuthorizeFreeQuotaCredit(context.Background(), a, "deepseek-v4.1-flash")
	ue = nil
	if !errors.As(err, &ue) || ue.Kind != ErrClient || ue.Code != 10001 {
		t.Fatalf("authorize 200+10001 err = %v, want ErrClient code=10001", err)
	}
}

func TestIsFreeQuotaRateLimitExcludesTransientAndPoolLimit(t *testing.T) {
	cases := map[int]bool{
		6000:  true,
		6001:  false, // TPS 瞬时限流
		6002:  false, // TPM 瞬时限流
		6003:  true,
		6004:  true,
		6005:  false, // RPS 瞬时限流
		6006:  false, // RPM 瞬时限流
		6007:  true,
		6008:  true,
		6023:  true,
		14003: false, // 模型繁忙
		14024: false, // 模型池限额
	}
	for code, want := range cases {
		body := `{"code":` + strconv.Itoa(code) + `}`
		if got := IsFreeQuotaRateLimit(body); got != want {
			t.Errorf("IsFreeQuotaRateLimit(%d) = %v, want %v", code, got, want)
		}
	}
}

func TestWorkBuddyWireFreeQuotaUndiciOrder(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/chat/rate-limit/authorize", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{DeviceToken: "v3:wiretest"}
	a := &auth.Auth{UID: "u1", AccessToken: "at1", Domain: "www.codebuddy.cn"}
	c.runtimeHTTPHeaders(req, a)

	if kind := inferWorkBuddyWire(req); kind != wbWireUndiciFetch {
		t.Fatalf("inferWorkBuddyWire = %v, want wbWireUndiciFetch", kind)
	}
	workbuddyHeaderOrder(req, false)
	rawHdr := map[string][]string(req.Header)
	if _, ok := rawHdr["Accept"]; !ok {
		t.Fatalf("explicit Accept: application/json should keep Title-Case: %v", req.Header)
	}
	if _, ok := rawHdr["user-agent"]; !ok {
		t.Fatalf("default User-Agent: node should be lowercased for undici: %v", req.Header)
	}
	if got := rawHdr["connection"]; len(got) != 1 || got[0] != "keep-alive" {
		t.Fatalf("undici connection header = %v", got)
	}
}

func twoDigits(n int) string {
	return string([]byte{byte('0' + n/10), byte('0' + n%10)})
}
