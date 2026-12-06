// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/proxies"
)

func TestTraeCheckinOfficialProtocol(t *testing.T) {
	var statusCalls, claimCalls atomic.Int32
	checkedIn := false
	enable := true
	claimBody := `{"code":0}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		if r.Method != "POST" || req["req_source"] != float64(1) {
			t.Errorf("请求方法或 req_source 与官方桌面端 Trae CN 3.4.28 不一致: %s %+v", r.Method, req)
		}
		if r.Header.Get("Authorization") != "Cloud-IDE-JWT fixture-token" ||
			!strings.Contains(r.UserAgent(), "TraeCN/1.107.1") ||
			r.Header.Get("X-Device-Id") != "7483920192837465" ||
			r.Header.Get("X-Device-Type") != "linux" ||
			r.Header.Get("X-Os-Version") != "Linux" ||
			r.Header.Get("X-App-Version") != traeVersion ||
			r.Header.Get("X-Rust-Request-Timeout") != "30000" ||
			r.Header.Get("X-Cloudide-Token") != "" ||
			r.Header.Get("Origin") != "" ||
			r.Header.Get("Referer") != "" ||
			r.Header.Get("X-Machine-Id") != "" ||
			r.Header.Get("X-Trae-Client-Type") != "" {
			t.Errorf("Trae 签到请求头与官方桌面端主进程不一致: %+v", r.Header)
		}
		switch r.URL.Path {
		case "/trae/api/v2/ug/checkin_credits/status":
			statusCalls.Add(1)
			if !enable {
				_, _ = w.Write([]byte(`{"enable":false,"checked_in":false}`))
				return
			}
			if checkedIn {
				_, _ = w.Write([]byte(`{"enable":true,"checked_in":true,"did_checked_in":true,"credits":100,"extra_credits":50}`))
				return
			}
			_, _ = w.Write([]byte(`{"enable":true,"checked_in":false,"credits":100,"extra_credits":50}`))
		case "/trae/api/v2/ug/checkin_credits/claim":
			claimCalls.Add(1)
			_, _ = w.Write([]byte(claimBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	trae := &Trae{HTTP: srv.Client(), PayBase: srv.URL}
	cred := Credential{AccessToken: "fixture-token", MachineID: "m1", DeviceID: "7483920192837465"}

	// 1. 首次未签到 -> status + claim
	res, err := trae.Checkin(context.Background(), "traework:cn", cred, "")
	if err != nil {
		t.Fatalf("首次签到失败: %v", err)
	}
	if res.Status != CheckinClaimed || res.Credits == nil || *res.Credits != 100 || res.ExtraCredits == nil || *res.ExtraCredits != 50 || statusCalls.Load() != 1 || claimCalls.Load() != 1 {
		t.Fatalf("首次签到结果不符合预期: %+v statusCalls=%d claimCalls=%d", res, statusCalls.Load(), claimCalls.Load())
	}

	// 2. 已签到 -> 仅调 status，不再调 claim
	checkedIn = true
	res, err = trae.Checkin(context.Background(), "traecode:cn", cred, "")
	if err != nil || res.Status != CheckinAlready || claimCalls.Load() != 1 {
		t.Fatalf("已签账号不应重复 claim: res=%+v err=%v claimCalls=%d", res, err, claimCalls.Load())
	}

	// 3. 官方关闭签到 -> unavailable
	enable = false
	res, err = trae.Checkin(context.Background(), "traework:cn", cred, "")
	if err != nil || res.Status != CheckinUnavailable || claimCalls.Load() != 1 {
		t.Fatalf("未开放签到处理错误: res=%+v err=%v", res, err)
	}

	// 4. claim 空响应体在 HTTP 200 下也按官方视为成功
	enable = true
	checkedIn = false
	claimBody = ""
	res, err = trae.Checkin(context.Background(), "traework:cn", cred, "")
	if err != nil || res.Status != CheckinClaimed {
		t.Fatalf("空 claim 正文应兼容成功: res=%+v err=%v", res, err)
	}

	// 5. claim 返回非 0 业务码报错并透出 message
	claimBody = `{"code":4014,"message":"not able to authenticate you"}`
	if _, err := trae.Checkin(context.Background(), "traework:cn", cred, ""); err == nil || !strings.Contains(err.Error(), "4014") || !strings.Contains(err.Error(), "not able to authenticate you") {
		t.Fatalf("非 0 业务码未报错或丢失详情: %v", err)
	}
}

func TestTraeCheckinRejectsMalformedPayloads(t *testing.T) {
	for name, tc := range map[string]struct {
		statusBody string
		claimBody  string
	}{
		"status 非 JSON":        {statusBody: `not-json`},
		"status 缺少 checked_in": {statusBody: `{"enable":true}`},
		"status enable 非布尔":    {statusBody: `{"enable":1,"checked_in":false}`},
		"status code 非整数":      {statusBody: `{"code":"0","enable":true,"checked_in":false}`},
		"status 业务码非零带布尔零值":    {statusBody: `{"code":4014,"enable":false,"checked_in":false,"message":"auth failed from 198.51.100.9\nextra"}`},
		"claim code 非整数":       {statusBody: `{"enable":true,"checked_in":false}`, claimBody: `{"code":"0"}`},
		"claim 非 JSON 对象":      {statusBody: `{"enable":true,"checked_in":false}`, claimBody: `[]`},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/status") {
					_, _ = w.Write([]byte(tc.statusBody))
					return
				}
				_, _ = w.Write([]byte(tc.claimBody))
			}))
			defer srv.Close()
			trae := &Trae{HTTP: srv.Client(), PayBase: srv.URL}
			if _, err := trae.Checkin(context.Background(), "traework:cn", Credential{AccessToken: "tok"}, ""); err == nil {
				t.Fatalf("非法响应未被拦截: %+v", tc)
			}
		})
	}
}

func TestManagerCheckinPersistenceQuotaSyncAndScheduleRules(t *testing.T) {
	origDelay := ProviderCheckinDelay
	origNow := checkinNow
	ProviderCheckinDelay = 0
	fixedNow := time.Date(2026, 12, 3, 9, 30, 0, 0, checkinCST)
	checkinNow = func() time.Time { return fixedNow }
	t.Cleanup(func() {
		ProviderCheckinDelay = origDelay
		checkinNow = origNow
	})

	var statusCalls, claimCalls, quotaCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/trae/api/v2/ug/checkin_credits/status":
			statusCalls.Add(1)
			_, _ = w.Write([]byte(`{"enable":true,"checked_in":false,"credits":100}`))
		case "/trae/api/v2/ug/checkin_credits/claim":
			claimCalls.Add(1)
			_, _ = w.Write([]byte(`{"code":0}`))
		case "/trae/api/v2/pay/web_user_ent_usage":
			quotaCalls.Add(1)
			_, _ = w.Write([]byte(`{"is_credits_billing":true,"is_dollar_usage_billing":false,"total_balance":260,"usage_summary":{"consumed_amount":40,"total_amount":300}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "providers.json")
	m, err := Open(path, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	trae := &Trae{HTTP: srv.Client(), PayBase: srv.URL}
	m.adapters["traework"] = trae
	m.adapters["traecode"] = trae

	// 同一 Trae 账号导入两个通道，只应生成 1 条账号记录且单轮只签到 1 次。
	traeID, err := m.Import(context.Background(), AccountInput{
		Target:     "traework:cn",
		Name:       "Trae主力号",
		Credential: Credential{UID: "trae-u1", AccessToken: "tok-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if id2, err := m.Import(context.Background(), AccountInput{
		Target:     "traecode:cn",
		Credential: Credential{UID: "trae-u1", AccessToken: "tok-1"},
	}); err != nil || id2 != traeID {
		t.Fatalf("双通道合并异常: id2=%s err=%v", id2, err)
	}
	disabledID, err := m.Import(context.Background(), AccountInput{
		Target:     "traecode:cn",
		Name:       "停用号",
		Disabled:   true,
		Credential: Credential{UID: "trae-disabled", AccessToken: "tok-2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	qoderID, err := m.Import(context.Background(), AccountInput{
		Target:     "qoder:cn",
		Name:       "Qoder号",
		Credential: Credential{UID: "qoder-u1", AccessToken: "qtok", UserType: "pro"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Qoder 手动签到应明确返回不支持。
	if _, err := m.Checkin(context.Background(), qoderID); !errors.Is(err, ErrCheckinUnsupported) {
		t.Fatalf("Qoder 账号应返回不支持签到: %v", err)
	}

	// 给 Trae 主力号注入临时冷却，签到领分成功后应自动解除冷却并刷新官方额度。
	m.running[traeID].coolUntil = fixedNow.Add(10 * time.Minute)
	m.RunCheckin(context.Background(), false)
	if statusCalls.Load() != 1 || claimCalls.Load() != 1 || quotaCalls.Load() != 1 {
		t.Fatalf("首轮自动签到请求次数不对: status=%d claim=%d quota=%d", statusCalls.Load(), claimCalls.Load(), quotaCalls.Load())
	}

	// 同日第二趟排程（如 21:00）应跳过今日已签账号，不再发起网络请求。
	m.RunCheckin(context.Background(), false)
	if statusCalls.Load() != 1 || claimCalls.Load() != 1 || quotaCalls.Load() != 1 {
		t.Fatalf("同日重复排程不应重打上游: status=%d claim=%d quota=%d", statusCalls.Load(), claimCalls.Load(), quotaCalls.Load())
	}

	// 开启 includeDisabled 后，停用账号参与签到保号，但仍保持人工停用不参与选号。
	m.RunCheckin(context.Background(), true)
	if statusCalls.Load() != 2 || claimCalls.Load() != 2 || quotaCalls.Load() != 2 {
		t.Fatalf("开启 includeDisabled 后停用号未签到: status=%d claim=%d quota=%d", statusCalls.Load(), claimCalls.Load(), quotaCalls.Load())
	}

	// 重新打开磁盘文件，确认签到快照与联动刷新的额度快照均已持久化。
	reopened, err := Open(path, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	views := reopened.List()
	foundMain, foundDisabled := false, false
	for _, v := range views {
		switch v.ID {
		case traeID:
			foundMain = true
			if v.LastCheckin == nil || v.LastCheckin.Status != CheckinClaimed || v.LastCheckin.Day != "2026-12-03" || v.Quota == nil || v.Quota.Snapshot == nil || *v.Quota.Snapshot.Balance != 260 {
				t.Fatalf("主力号持久化状态不完整: %+v quota=%+v", v.LastCheckin, v.Quota)
			}
			if !m.List()[0].CoolUntil.IsZero() {
				t.Fatalf("签到成功后未解除临时冷却: %v", m.List()[0].CoolUntil)
			}
		case disabledID:
			foundDisabled = true
			if !v.Disabled || v.LastCheckin == nil || v.LastCheckin.Status != CheckinClaimed {
				t.Fatalf("停用号签到后状态异常: disabled=%v checkin=%+v", v.Disabled, v.LastCheckin)
			}
		}
	}
	if !foundMain || !foundDisabled {
		t.Fatal("重开后缺少预期账号")
	}

	// 严格代理模式下未绑定代理账号不得绕过代理直连签到。
	reg, err := proxies.Open(filepath.Join(t.TempDir(), "proxies.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.UpdateSettings(proxies.Settings{RequireBound: true}); err != nil {
		t.Fatal(err)
	}
	m.SetProxies(reg)
	fixedNow = fixedNow.Add(24 * time.Hour)
	if _, err := m.Checkin(context.Background(), traeID); err == nil {
		t.Fatal("严格代理模式下未绑代理账号不应直连成功")
	}
	if statusCalls.Load() != 2 {
		t.Fatalf("代理阻断仍发出了上游请求: statusCalls=%d", statusCalls.Load())
	}
}

func TestManagerCheckinSingleflightWaitsForQuotaAndMasksIP(t *testing.T) {
	quotaEntered := make(chan struct{})
	releaseQuota := make(chan struct{})
	var statusCalls, claimCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/trae/api/v2/ug/checkin_credits/status":
			statusCalls.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"enable":true,"checked_in":false,"credits":100}`))
		case "/trae/api/v2/ug/checkin_credits/claim":
			claimCalls.Add(1)
			_, _ = w.Write([]byte(`{"code":0}`))
		case "/trae/api/v2/pay/web_user_ent_usage":
			close(quotaEntered)
			<-releaseQuota
			w.WriteHeader(502)
			_, _ = w.Write([]byte(`{"code":"upstream_502"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	m, err := Open(filepath.Join(t.TempDir(), "providers.json"), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	trae := &Trae{HTTP: srv.Client(), PayBase: srv.URL}
	m.adapters["traework"] = trae
	id, err := m.Import(context.Background(), AccountInput{
		Target:     "traework:cn",
		Name:       "并发单飞号",
		Credential: Credential{UID: "sf-u1", AccessToken: "sf-tok"},
	})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	var out1, out2 CheckinStatus
	var err1, err2 error
	waiterDone := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		out1, err1 = m.Checkin(context.Background(), id)
	}()
	<-quotaEntered
	go func() {
		defer wg.Done()
		defer close(waiterDone)
		out2, err2 = m.Checkin(context.Background(), id)
	}()
	select {
	case <-waiterDone:
		t.Fatal("并发等待方在联动刷新额度完成前就已提前返回")
	case <-time.After(30 * time.Millisecond):
	}
	close(releaseQuota)
	wg.Wait()

	if err1 != nil || err2 != nil || statusCalls.Load() != 1 || claimCalls.Load() != 1 {
		t.Fatalf("单飞合并异常: err1=%v err2=%v status=%d claim=%d", err1, err2, statusCalls.Load(), claimCalls.Load())
	}
	if out1.QuotaError == "" || out2.QuotaError != out1.QuotaError {
		t.Fatalf("等待方未拿到一致的 QuotaError: out1=%+v out2=%+v", out1, out2)
	}

	// 验证签到失败消息中的裸 IP 会被脱敏且压缩为单行。
	traeErr := &Trae{HTTP: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp 198.51.100.9:443: i/o timeout\nsecond line")
	})}, PayBase: "https://api.trae.cn"}
	m.adapters["traework"] = traeErr
	_, failErr := m.Checkin(context.Background(), id)
	if failErr == nil || strings.Contains(failErr.Error(), "198.51.100.9") || strings.Contains(failErr.Error(), "\n") || !strings.Contains(failErr.Error(), "<IP>") {
		t.Fatalf("签到错误未脱敏裸 IP 或未截断多行: %v", failErr)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestParseTraeDeviceIDAndCheckinDeviceIsolation(t *testing.T) {
	// 1. ParseTraeDeviceID 覆盖纯数字、键名、整份 storage.json 与异常拒绝
	for name, tc := range map[string]struct {
		in      string
		want    string
		wantErr bool
	}{
		"空输入":            {in: "   ", want: ""},
		"15位正整数":         {in: "123456789012345", want: "123456789012345"},
		"16位正整数":         {in: " 7483920192837465 ", want: "7483920192837465"},
		"storage键名":      {in: `"iCubeAuthInfo://icube-dc:7483920192837465"`, want: "7483920192837465"},
		"storage行片段":     {in: `"iCubeAuthInfo://icube-dc:7483920192837465": "encrypted=="`, want: "7483920192837465"},
		"完整storage.json": {in: `{"iCubeAuthInfo://icube.cloudide":"enc","iCubeAuthInfo://icube-dc:7483920192837465":"keypair"}`, want: "7483920192837465"},
		"多did冲突":         {in: `{"iCubeAuthInfo://icube-dc:7483920192837465":"a","iCubeAuthInfo://icube-dc:8483920192837466":"b"}`, wantErr: true},
		"UUIDv4拒绝":       {in: "550e8400-e29b-41d4-a716-446655440000", wantErr: true},
		"前导零拒绝":          {in: "0123456789012345", wantErr: true},
		"位数过短拒绝":         {in: "12345678901234", wantErr: true},
		"溢出int64拒绝":      {in: "9999999999999999999", wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ParseTraeDeviceID(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("预期报错但返回了 %q", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ParseTraeDeviceID(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
			}
		})
	}

	// 2. 存量 UUIDv4 账号确定性派生 16 位数字、9074 提示、补填 did 不改写原 Credential.DeviceID，以及 did_checked_in / 9095 处理
	var gotDeviceID string
	var claimCalls atomic.Int32
	didCheckedIn := false
	claimResp := `{"code":9074,"message":"当前参与用户太多，请稍后再试"}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotDeviceID = r.Header.Get("X-Device-Id")
		switch r.URL.Path {
		case "/trae/api/v2/ug/checkin_credits/status":
			if didCheckedIn {
				_, _ = w.Write([]byte(`{"code":0,"enable":true,"checked_in":false,"did_checked_in":true,"credits":100}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"enable":true,"checked_in":false,"did_checked_in":false,"credits":100}`))
		case "/trae/api/v2/ug/checkin_credits/claim":
			claimCalls.Add(1)
			_, _ = w.Write([]byte(claimResp))
		case "/trae/api/v2/pay/web_user_ent_usage":
			_, _ = w.Write([]byte(`{"is_credits_billing":true,"is_dollar_usage_billing":false,"total_balance":100}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	m, err := Open(filepath.Join(t.TempDir(), "providers.json"), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	trae := &Trae{HTTP: srv.Client(), PayBase: srv.URL}
	m.adapters["traework"] = trae
	m.adapters["traecode"] = trae

	legacyUUID := "550e8400-e29b-41d4-a716-446655440000"
	id, err := m.Import(context.Background(), AccountInput{
		Target:     "traework:cn",
		Name:       "存量UUID号",
		Credential: Credential{UID: "legacy-u1", AccessToken: "tok", RefreshToken: "rt", DeviceID: legacyUUID},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 未绑定客户端 did 时：发出固定 16 位数字，且 9074 错误附带 storage.json 指引。
	_, err = m.Checkin(context.Background(), id)
	if err == nil || !strings.Contains(err.Error(), "9074") || !strings.Contains(err.Error(), "storage.json") {
		t.Fatalf("未绑 did 的 9074 缺少绑定提示: %v", err)
	}
	firstDerived := gotDeviceID
	if !isTraeNumericDeviceID(firstDerived) || len(firstDerived) != 16 {
		t.Fatalf("存量 UUID 账号未派生 16 位正整数 did: %q", firstDerived)
	}
	_, _ = m.Checkin(context.Background(), id)
	if gotDeviceID != firstDerived {
		t.Fatalf("存量账号派生 did 发生了轮换: %q vs %q", gotDeviceID, firstDerived)
	}

	// 通过 Update 粘贴 storage.json 绑定客户端真实 did：签到使用真实 did，原 Credential.DeviceID 保持原 UUID 不变。
	if err := m.Update(id, AccountInput{
		Name:            "存量UUID号",
		CheckinDeviceID: `{"iCubeAuthInfo://icube-dc:7483920192837465":"encrypted"}`,
	}, false); err != nil {
		t.Fatalf("Update 绑定 did 失败: %v", err)
	}
	if m.data.Accounts[0].Credential.DeviceID != legacyUUID {
		t.Fatalf("补填签到 did 篡改了存量刷新绑定的 Credential.DeviceID: %q", m.data.Accounts[0].Credential.DeviceID)
	}
	if m.List()[0].CheckinDeviceID != "7483920192837465" {
		t.Fatalf("账号视图未回显提取后的 did: %q", m.List()[0].CheckinDeviceID)
	}

	// status 返回 did_checked_in=true 时预检直接拦截，不再发 claim。
	beforeClaims := claimCalls.Load()
	didCheckedIn = true
	if _, err := m.Checkin(context.Background(), id); err == nil || !strings.Contains(err.Error(), "每日限签 1 个号") || claimCalls.Load() != beforeClaims {
		t.Fatalf("did_checked_in=true 未在预检拦截: err=%v claims=%d", err, claimCalls.Load())
	}

	// claim 返回 9095 时同样给出同设备限签说明。
	didCheckedIn = false
	claimResp = `{"code":9095,"message":"device already checked in"}`
	if _, err := m.Checkin(context.Background(), id); err == nil || !strings.Contains(err.Error(), "9095") || !strings.Contains(err.Error(), "每日限签 1 个号") {
		t.Fatalf("9095 报错说明不符: %v", err)
	}
	if gotDeviceID != "7483920192837465" {
		t.Fatalf("签到未使用显式绑定的客户端 did: %q", gotDeviceID)
	}

	// Export 保留 CheckinDeviceID，StartLogin 默认生成 16 位数字且支持显式传入客户端 did。
	exported, err := m.Export([]string{id})
	if err != nil || len(exported) != 1 || exported[0].CheckinDeviceID != "7483920192837465" {
		t.Fatalf("导出丢失 CheckinDeviceID: %+v %v", exported, err)
	}
	autoLogin, err := m.StartLogin("traecode:cn", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if !isTraeNumericDeviceID(m.logins[autoLogin.State].credential.DeviceID) {
		t.Fatalf("新发起 Trae 登录默认未生成十进制数字 did: %q", m.logins[autoLogin.State].credential.DeviceID)
	}
	explicitLogin, err := m.StartLoginWithDevice("traework:cn", "", "iCubeAuthInfo://icube-dc:8483920192837466")
	if err != nil {
		t.Fatal(err)
	}
	if m.logins[explicitLogin.State].credential.DeviceID != "8483920192837466" || m.logins[explicitLogin.State].checkinDeviceID != "8483920192837466" {
		t.Fatalf("显式指定客户端 did 登录未生效: %+v", m.logins[explicitLogin.State])
	}
}
