// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

// TestChatHeadersOfficialShape chat 出站头对齐官方 CLI 的对话请求（10-19 生产逐项实测）：
// 该带的都带，官方对话请求里没有的一个都不带；企业号加 X-Enterprise-Id 与同值的 X-Tenant-Id；
// 两域（国内版 5.9.3、国际版 5.9.4，都内置 2.165.0）都带 X-Agent-Runtime: local-agent。
func TestChatHeadersOfficialShape(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	cnEnt := cnAuth()
	cnEnt.EnterpriseID = "corp-cn"
	glEnt := globalAuth()
	glEnt.EnterpriseID = "corp-g"
	cases := []struct {
		name           string
		a              *auth.Auth
		domain         string
		ent            string
		cliVer, cliPrd string
	}{
		{"国内版个人号", cnAuth(), "www.codebuddy.cn", "", "5.13.2", "WorkBuddy"},
		{"国内版企业号", cnEnt, "www.codebuddy.cn", "corp-cn", "5.13.2", "WorkBuddy"},
		{"国内版没有登录域", &auth.Auth{UID: "u-cn", AccessToken: "tok"}, "", "", "5.13.2", "WorkBuddy"},
		{"国际版个人号", globalAuth(), "www.workbuddy.ai", "", "5.13.4", "workbuddy-ai"},
		{"国际版企业号", glEnt, "www.workbuddy.ai", "corp-g", "5.13.4", "workbuddy-ai"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodPost, "https://x/v2/chat/completions", nil)
			(&Client{}).ChatHeaders(req, tc.a, "", ChatMeta{})
			want := map[string]string{
				"Content-Type":      "application/json",
				"Accept":            "application/json",
				"X-Requested-With":  "XMLHttpRequest",
				"Authorization":     "Bearer tok",
				"X-User-Id":         tc.a.UID,
				"X-Domain":          tc.domain,
				"X-Enterprise-Id":   tc.ent,
				"X-Tenant-Id":       tc.ent,
				"X-Agent-Intent":    "craft",
				"X-Agent-Type":      "main",
				"X-Agent-Runtime":   "local-agent",
				"X-Agent-Core":      "agent-cli",
				"X-Feature-Module":  "local-task",
				"X-Auth-Method":     "bearer",
				"X-Agent-Purpose":   "conversation",
				"X-Private-Data":    "true",
				"X-Product":         "SaaS",
				"X-Client-Version":  tc.cliVer,
				"X-Client-Platform": "macos",
				"X-Client-Product":  tc.cliPrd,
				// OpenAI SDK 的 8 个 X-Stainless-*（见 injectSDKHeaders）：两域内置 CLI 同为 7.39.0，
				// 设备指纹是 Mac arm64、Electron 内置 v22.21.1，取值与域无关。
				"X-Stainless-Retry-Count":     "0",
				"X-Stainless-Timeout":         "1200",
				"X-Stainless-Lang":            "js",
				"X-Stainless-Package-Version": "7.39.0",
				"X-Stainless-OS":              "MacOS",
				"X-Stainless-Arch":            "arm64",
				"X-Stainless-Runtime":         "node",
				"X-Stainless-Runtime-Version": "v22.21.1",
			}
			for k, v := range want {
				got, present := req.Header.Get(k), len(req.Header.Values(k)) > 0
				wantPresent := v != ""
				if got != v || present != wantPresent {
					t.Errorf("%s = %q（发了=%v），want %q（发了=%v）", k, got, present, v, wantPresent)
				}
			}
			if req.Header.Get("X-Userinfo") == "" {
				t.Error("X-Userinfo 必发")
			}
			for _, k := range []string{
				"Origin", "Referer", "Accept-Language", "X-CodeBuddy-Request", "X-Machine-ID", "X-Session-ID",
				"X-No-Enterprise-Id", "X-No-Department-Info", "X-No-User-Id", "X-No-Authorization",
				"X-Refresh-Token", "X-Expert-Id", "X-Device-Token", "X-Moderation-Type",
			} {
				if v := req.Header.Values(k); len(v) > 0 {
					t.Errorf("官方对话请求不带 %s，实际 %q", k, v)
				}
			}
			if req.Header.Get("User-Agent") == "" {
				t.Error("User-Agent 必发")
			}
			bag := req.Header.Get("baggage")
			convID := req.Header.Get("X-Conversation-ID")
			turnID := req.Header.Get("X-Conversation-Request-ID")
			if req.Header.Get("X-Root-Request-ID") != turnID {
				t.Errorf("X-Root-Request-ID = %q, want %q", req.Header.Get("X-Root-Request-ID"), turnID)
			}
			if !strings.HasPrefix(bag, "buddyId=,buddyName=,workbuddy.prompt_request_id="+turnID+",workbuddy.client_send_time=") ||
				!strings.HasSuffix(bag, ",codebuddy.session_id="+convID+",workbuddy.client_platform=pc,codebuddy.conversation_request_id="+turnID+",x-agent-intent=craft") {
				t.Errorf("baggage = %q，与会话/轮次头不匹配（conv=%q turn=%q）", bag, convID, turnID)
			}
		})
	}
}

// TestChatHeadersPrivateData X-Private-Data：默认一律 "true"（不允许做模型优化）；打开 model_optimization 后
// 个人版 "false"，企业版仍 "true"。企业版照官方 isEnterpriseEditionAccount：有企业 id，或账号类型是
// ultimate / exclusive。
func TestChatHeadersPrivateData(t *testing.T) {
	ent := cnAuth()
	ent.EnterpriseID = "corp-cn"
	typed := func(typ string) *auth.Auth {
		a := cnAuth()
		a.AccountType = &typ
		return a
	}
	for _, tc := range []struct {
		name string
		opt  bool
		a    *auth.Auth
		want string
	}{
		{"默认·个人号", false, cnAuth(), "true"},
		{"默认·企业号", false, ent, "true"},
		{"打开·个人号", true, cnAuth(), "false"},
		{"打开·企业号", true, ent, "true"},
		{"打开·ultimate", true, typed("ultimate"), "true"},
		{"打开·exclusive", true, typed("exclusive"), "true"},
		{"打开·其他类型的个人号", true, typed("personal"), "false"},
		{"默认·ultimate", false, typed("ultimate"), "true"},
	} {
		c := &Client{}
		c.ModelOptimization.Store(tc.opt)
		req, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
		c.ChatHeaders(req, tc.a, "", ChatMeta{})
		if got := req.Header.Get("X-Private-Data"); got != tc.want {
			t.Errorf("%s: X-Private-Data = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := (*Client)(nil).privateDataValue(cnAuth()); got != "true" {
		t.Errorf("nil Client 应按默认发 true: %q", got)
	}
}

// TestChatHeadersExpertID 专家对话由 ChatMeta.ExpertID 带 X-Expert-Id；普通对话（空）
// 不带这个头（官方专家插件只在激活时追加）。
func TestChatHeadersExpertID(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
	(&Client{}).ChatHeaders(req, cnAuth(), "", ChatMeta{ExpertID: "ex_1"})
	if got := req.Header.Get("X-Expert-Id"); got != "ex_1" {
		t.Errorf("X-Expert-Id = %q，应为 ex_1", got)
	}
	plain, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
	(&Client{}).ChatHeaders(plain, cnAuth(), "", ChatMeta{})
	if v := plain.Header.Values("X-Expert-Id"); len(v) > 0 {
		t.Errorf("ExpertID 为空时不应带 X-Expert-Id，实际 %q", v)
	}
	if v := req.Header.Values("X-Expert-Team-Task"); len(v) > 0 {
		t.Errorf("单个专家不应带 X-Expert-Team-Task，实际 %q", v)
	}
	// X-Expert-Team-Task 只和 X-Expert-Id 一起发。
	orphan, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
	(&Client{}).ChatHeaders(orphan, cnAuth(), "", ChatMeta{ExpertTeamTask: true})
	if v := orphan.Header.Values("X-Expert-Team-Task"); len(v) > 0 {
		t.Errorf("没有专家 id 时不应带 X-Expert-Team-Task，实际 %q", v)
	}
	// X-Moderation-Type 只在专家云端 / 付费（Protected）时发；上面 ChatMeta{ExpertID:"ex_1"} 的 req 不带。
	if v := req.Header.Values("X-Moderation-Type"); len(v) > 0 {
		t.Errorf("Protected 为假时不应带 X-Moderation-Type，实际 %q", v)
	}
	prot, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
	(&Client{}).ChatHeaders(prot, cnAuth(), "", ChatMeta{ExpertID: "ex_1", Protected: true})
	if got := prot.Header.Get("X-Moderation-Type"); got != `["protected"]` {
		t.Errorf("Protected 为真时 X-Moderation-Type = %q，应为 [\"protected\"]", got)
	}
}

// TestChatHeadersSDKHeaders OpenAI SDK 的 X-Stainless-* 与 Accept（injectSDKHeaders）：
//   - 国际版 Runtime-Version 与国内版一致（两域 Electron 同为 v22.21.1）；
//   - client_name="SaaS"（旧行为）不发 X-Stainless-*，Accept 回落 1.x 起的两值；
//   - stainlessOS / stainlessArch 复刻 SDK 的 normalizePlatform / normalizeArch。
func TestChatHeadersSDKHeaders(t *testing.T) {
	gl, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
	(&Client{}).ChatHeaders(gl, globalAuth(), "", ChatMeta{})
	if got := gl.Header.Get("X-Stainless-Runtime-Version"); got != "v22.21.1" {
		t.Errorf("国际版 X-Stainless-Runtime-Version = %q, want v22.21.1", got)
	}

	saas := &Client{ClientName: "SaaS"}
	req, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
	saas.ChatHeaders(req, cnAuth(), "", ChatMeta{})
	if got := req.Header.Get("Accept"); got != "application/json, text/event-stream" {
		t.Errorf("SaaS 旧行为 Accept = %q, want application/json, text/event-stream", got)
	}
	for _, k := range []string{
		"X-Stainless-Retry-Count", "X-Stainless-Timeout", "X-Stainless-Lang", "X-Stainless-Package-Version",
		"X-Stainless-OS", "X-Stainless-Arch", "X-Stainless-Runtime", "X-Stainless-Runtime-Version",
		"X-Client-Version", "X-Client-Platform", "X-Client-Product", "X-Feature-Module", "X-Auth-Method", "X-Userinfo", "X-Root-Request-ID", "baggage",
	} {
		if v := req.Header.Values(k); len(v) > 0 {
			t.Errorf("SaaS 旧行为不应发 %s，实际 %q", k, v)
		}
	}
	// injectClientIdentity 不覆盖调用方已设的 X-Client-* 头，clientPlatform 映射覆盖三大桌面平台。
	preserve, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
	preserve.Header.Set("X-Client-Platform", "mp-weixin")
	preserve.Header.Set("X-Client-Product", "workbuddy-mp")
	preserve.Header.Set("X-Client-Version", "2.4.0")
	(&Client{}).injectClientIdentity(preserve, cnAuth())
	if preserve.Header.Get("X-Client-Platform") != "mp-weixin" || preserve.Header.Get("X-Client-Product") != "workbuddy-mp" || preserve.Header.Get("X-Client-Version") != "2.4.0" {
		t.Errorf("injectClientIdentity 不应覆盖已有身份头: %v", preserve.Header)
	}
	for _, tc := range []struct{ in, want string }{
		{"darwin", "macos"}, {"macOS", "macos"}, {"win32", "windows"}, {"linux", "linux"}, {"freebsd", ""},
	} {
		if got := clientPlatform(tc.in); got != tc.want {
			t.Errorf("clientPlatform(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	for _, tc := range []struct{ in, os, arch string }{
		{"darwin", "MacOS", ""}, {"win32", "Windows", ""}, {"linux", "Linux", ""},
		{"freebsd", "FreeBSD", ""}, {"openbsd", "OpenBSD", ""}, {"", "Unknown", ""}, {"sunos", "Other:sunos", ""},
	} {
		if got := stainlessOS(tc.in); got != tc.os {
			t.Errorf("stainlessOS(%q) = %q, want %q", tc.in, got, tc.os)
		}
	}
	for _, tc := range []struct{ in, arch string }{
		{"arm64", "arm64"}, {"aarch64", "arm64"}, {"x64", "x64"}, {"x86_64", "x64"},
		{"x32", "x32"}, {"arm", "arm"}, {"", "unknown"}, {"mips", "other:mips"},
	} {
		if got := stainlessArch(tc.in); got != tc.arch {
			t.Errorf("stainlessArch(%q) = %q, want %q", tc.in, got, tc.arch)
		}
	}
}

// TestChatHeadersTraceContext 官方同发 W3C traceparent 与单行 b3，和 X-B3-* 用同一组 trace/span id；
// 16 位的 B3 TraceId 进 traceparent 时左补零到 32 位。
func TestChatHeadersTraceContext(t *testing.T) {
	traceparent := regexp.MustCompile(`^00-[0-9a-f]{32}-[0-9a-f]{16}-01$`)
	for _, tc := range []struct {
		name, turn, w3c string
	}{
		{"32 位轮次 id", "0123456789ABCDEF0123456789abcdef", "0123456789abcdef0123456789abcdef"},
		{"16 位轮次 id", "0123456789abcdef", "00000000000000000123456789abcdef"},
	} {
		req, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
		(&Client{}).ChatHeaders(req, cnAuth(), "", ChatMeta{ConversationRequestID: tc.turn})
		span := req.Header.Get("X-B3-SpanId")
		tp := req.Header.Get("traceparent")
		if !traceparent.MatchString(tp) || tp != "00-"+tc.w3c+"-"+span+"-01" {
			t.Errorf("%s: traceparent = %q（span %q）", tc.name, tp, span)
		}
		if got, want := req.Header.Get("b3"), tc.w3c[32-len(tc.turn):]+"-"+span+"-1"; got != want {
			t.Errorf("%s: b3 = %q, want %q", tc.name, got, want)
		}
		if req.Header.Get("X-B3-TraceId") != tc.turn {
			t.Errorf("%s: X-B3-TraceId = %q", tc.name, req.Header.Get("X-B3-TraceId"))
		}
	}
}

// TestChatHeadersBaggage 对话请求 W3C baggage 对齐官方桌面端 5.13.x（node.js + codebuddy-lite-wb.mjs）：
//   - 标准 32 位小写 hex 轮次 ID 时按官方顺序带 7 项（含 workbuddy.prompt_request_id）；
//   - 非 32 位小写 hex 轮次 ID 时按 toHarnessPromptMeta 省略 workbuddy.prompt_request_id，其余按
//     encodeURIComponent 编码；
//   - ClientSendTime<=0 自动取当前毫秒时间戳；超 8192 字节上限跳过。
func TestChatHeadersBaggage(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
	(&Client{}).ChatHeaders(req, cnAuth(), "", ChatMeta{
		ConversationID:        "01930000-0000-7000-8000-000000000001",
		ConversationRequestID: "0123456789abcdef0123456789abcdef",
		ClientSendTime:        1798263841234,
	})
	want := "buddyId=,buddyName=,workbuddy.prompt_request_id=0123456789abcdef0123456789abcdef,workbuddy.client_send_time=1798263841234,codebuddy.session_id=01930000-0000-7000-8000-000000000001,workbuddy.client_platform=pc,codebuddy.conversation_request_id=0123456789abcdef0123456789abcdef,x-agent-intent=craft"
	if got := req.Header.Get("baggage"); got != want {
		t.Fatalf("baggage =\n  %q\nwant:\n  %q", got, want)
	}

	// 非 32 位小写 hex（含大写或自定义串）与特殊字符编码（空格必须 %20，非 +）。
	req2, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
	(&Client{}).ChatHeaders(req2, globalAuth(), "", ChatMeta{
		ConversationID:        "conv 1,a=b;中",
		ConversationRequestID: "0123456789ABCDEF0123456789abcdef",
		ClientSendTime:        1798263841999,
	})
	want2 := "buddyId=,buddyName=,workbuddy.client_send_time=1798263841999,codebuddy.session_id=conv%201%2Ca%3Db%3B%E4%B8%AD,workbuddy.client_platform=pc,codebuddy.conversation_request_id=0123456789ABCDEF0123456789abcdef,x-agent-intent=craft"
	if got := req2.Header.Get("baggage"); got != want2 {
		t.Fatalf("特殊字符 baggage =\n  %q\nwant:\n  %q", got, want2)
	}

	// ClientSendTime<=0 自动填当前毫秒时间戳。
	before := time.Now().UnixMilli()
	req3, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
	(&Client{}).ChatHeaders(req3, cnAuth(), "", ChatMeta{})
	after := time.Now().UnixMilli()
	var ts int64
	for _, part := range strings.Split(req3.Header.Get("baggage"), ",") {
		if v, ok := strings.CutPrefix(part, "workbuddy.client_send_time="); ok {
			var err error
			ts, err = strconv.ParseInt(v, 10, 64)
			if err != nil {
				t.Fatalf("解析 workbuddy.client_send_time 失败: %q (%v)", v, err)
			}
		}
	}
	if ts < before || ts > after {
		t.Errorf("workbuddy.client_send_time = %d，应在 [%d, %d]", ts, before, after)
	}

	// 超过 W3C 8192 字节上限时跳过不发。
	if got := buildChatBaggage(strings.Repeat("a", maxBaggageBytes), "0123456789abcdef0123456789abcdef", 1); got != "" {
		t.Errorf("超长 baggage 应为空，实际 len=%d", len(got))
	}
}
