// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// workbuddy_wire.go 对齐官方 WorkBuddy 桌面端 5.13.x（Electron 37.10.3 / Node v22.21.1 /
// axios 1.16.1 / OpenAI Node SDK 7.39.0 / undici 6.25.0）的 HTTP/1.1 出站头线序、原始
// 大小写与显式 Connection: keep-alive。
//
// 依据：
//   - 2026-12-28 静态解包官方 macOS 5.13.2 安装包（cli/dist/codebuddy-lite-wb.mjs、
//     lazy-lite-wb/5911.58530abe.mjs、app.asar 内 main/axios.js、main/outbound-headers.js、
//     main/client-identity.js、main/connector-harness-marketplace.js、main/server.js）；
//   - 本机 Node HTTP/1.1 回环实测（Node http.request 与内置 fetch/undici 真实写出字节）。
//
// 关键事实（详见 docs/official-client.md）：
//   - axios 1.16.1 的 defaults.headers.common 预置 Accept 与 Content-Type（首见键名保真），
//     AxiosHeaders.normalize() 无参调用不改大小写；OpenAI SDK 7.39.0 返回 WHATWG Headers，
//     axiosToFetchAdapter 经 q.forEach 展开为小写字母序 x-stainless-*；
//   - axios http 适配器在送入 Node https.request 前按固定顺序补全：User-Agent（缺省时）→
//     Content-Length（非空体时）→ Accept-Encoding；
//   - Node 22 _http_client.js / _http_outgoing.js 将未显式写入的 Host 与 Connection: keep-alive
//     追加在头部末尾（空体 POST 时 Node 再于末尾补 Content-Length: 0）；
//   - 联网搜索与网页登录码走 Node 内置 fetch（undici），将小写 host、connection: keep-alive
//     放在首两行，业务头保留原拼写，undici 默认头与 content-length 以小写置尾；
//   - 官网网页、小程序、静态站点不套用 Node axios 线序，避免 Chrome/WebView UA 配 Node 尾置
//     Host 的自相矛盾指纹；SaaS 旧行为与第三方请求完全透传。
package upstream

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/imroc/req/v3"
)

// workbuddyWireKind 标识 WorkBuddy 链路内不同官方运行时的 HTTP/1.1 线序画像。
type workbuddyWireKind uint8

const (
	wbWireAuto        workbuddyWireKind = iota // 未显式标记时按路径与请求头保守推断
	wbWireChat                                 // 对话：OpenAI SDK 7.39.0 + axiosToFetchAdapter + axios 1.16.1 + Node http.request
	wbWireFramework                            // 请求框架（restOperations）：登录、刷新、目录、上报、外观、专家列表
	wbWireAxiosDirect                          // 后台独立/默认 axios：积分、签到、容量排队、会话上报/心跳/状态探测
	wbWireUndiciFetch                          // Node 内置 fetch（undici 6.25.0）：联网搜索、网页登录码
	wbWireBrowser                              // 官网网页 / 小程序 / 静态站点（Chrome / WebView HTTP/1.1）
	wbWirePassthrough                          // 第三方请求或 client_name="SaaS" 旧行为：不改写线序与大小写
)

type workbuddyWireKey struct{}

// withWorkBuddyWire 为请求上下文标注 WorkBuddy 出站线序画像。
func withWorkBuddyWire(ctx context.Context, kind workbuddyWireKind) context.Context {
	return context.WithValue(ctx, workbuddyWireKey{}, kind)
}

func workbuddyWireFromContext(ctx context.Context) workbuddyWireKind {
	if ctx == nil {
		return wbWireAuto
	}
	kind, _ := ctx.Value(workbuddyWireKey{}).(workbuddyWireKind)
	return kind
}

// desktopWireKind 默认桌面身份返回 kind；显式 client_name="SaaS" 旧行为返回透传。
func (c *Client) desktopWireKind(kind workbuddyWireKind) workbuddyWireKind {
	if c.attributionClientName() == "SaaS" {
		return wbWirePassthrough
	}
	return kind
}

// inferWorkBuddyWire 在调用方未显式标注时按路径与头特征保守推断画像；
// 不认识的第三方请求一律返回 wbWirePassthrough，不误套桌面端头序。
func inferWorkBuddyWire(r *http.Request) workbuddyWireKind {
	if r == nil || r.URL == nil {
		return wbWirePassthrough
	}
	path := r.URL.Path
	ua := r.Header.Get("User-Agent")
	if r.Header.Get("Sec-CH-UA") != "" || r.Header.Get("Sec-Fetch-Site") != "" ||
		r.Header.Get("Origin") != "" || r.Header.Get("Referer") != "" ||
		strings.HasPrefix(ua, "Mozilla/") {
		return wbWireBrowser
	}
	if path == searchPath || path == webDeviceAuthCodePath || strings.HasPrefix(path, "/v2/chat/rate-limit/") {
		return wbWireUndiciFetch
	}
	if path == chatCompletionsPath {
		if r.Header.Get("X-Stainless-Lang") != "" {
			return wbWireChat
		}
		return wbWirePassthrough
	}
	if strings.HasPrefix(path, "/billing/meter/") ||
		strings.HasPrefix(path, "/v2/billing/meter/") ||
		strings.HasPrefix(path, "/v2/chat/queue/") ||
		strings.HasPrefix(path, "/v2/plugin/auth/sessions/") {
		return wbWireAxiosDirect
	}
	if r.Header.Get("X-Requested-With") == "XMLHttpRequest" ||
		strings.HasPrefix(path, "/v2/plugin/") ||
		path == "/v3/config" ||
		path == desktopReportPath ||
		strings.HasPrefix(path, "/v2/user-asset/") ||
		strings.HasPrefix(path, "/v2/operation-platform/") ||
		strings.HasPrefix(path, "/portal/") ||
		strings.Contains(path, "/config/models") {
		return wbWireFramework
	}
	return wbWirePassthrough
}

// workbuddyAxiosSpellings 覆盖 WorkBuddy axios/框架与通用 HTTP 头在 Node 22 线上的原始拼写。
// Go net/http 的 CanonicalMIMEHeaderKey 会破坏缩写（ID/IDE/OS/IP）、驼峰（TraceId/SpanId）
// 与全小写 W3C/OTel 头（traceparent/b3/baggage），此处逐一还原。
var workbuddyAxiosSpellings = map[string]string{
	"accept":                    "Accept",
	"content-type":              "Content-Type",
	"content-encoding":          "Content-Encoding",
	"accept-encoding":           "Accept-Encoding",
	"accept-language":           "Accept-Language",
	"user-agent":                "User-Agent",
	"authorization":             "Authorization",
	"connection":                "Connection",
	"x-requested-with":          "X-Requested-With",
	"x-request-id":              "X-Request-ID",
	"x-root-request-id":         "X-Root-Request-ID",
	"x-trace-id":                "X-Trace-ID",
	"x-conversation-id":         "X-Conversation-ID",
	"x-conversation-request-id": "X-Conversation-Request-ID",
	"x-conversation-message-id": "X-Conversation-Message-ID",
	"x-parent-conversation-id":  "X-Parent-Conversation-ID",
	"x-ide-type":                "X-IDE-Type",
	"x-ide-name":                "X-IDE-Name",
	"x-ide-version":             "X-IDE-Version",
	"x-agent-intent":            "X-Agent-Intent",
	"x-agent-type":              "X-Agent-Type",
	"x-agent-runtime":           "X-Agent-Runtime",
	"x-agent-core":              "X-Agent-Core",
	"x-agent-purpose":           "X-Agent-Purpose",
	"x-feature-module":          "X-Feature-Module",
	"x-auth-method":             "X-Auth-Method",
	"x-userinfo":                "X-Userinfo",
	"x-private-data":            "X-Private-Data",
	"x-product":                 "X-Product",
	"x-product-version":         "X-Product-Version",
	"x-user-id":                 "X-User-Id",
	"x-enterprise-id":           "X-Enterprise-Id",
	"x-tenant-id":               "X-Tenant-Id",
	"x-department-info":         "X-Department-Info",
	"x-domain":                  "X-Domain",
	"x-client-version":          "X-Client-Version",
	"x-client-platform":         "X-Client-Platform",
	"x-client-platform-version": "X-Client-Platform-Version",
	"x-client-product":          "X-Client-Product",
	"x-device-token":            "X-Device-Token",
	"x-device-token-error":      "X-Device-Token-Error",
	"x-device-id":               "X-Device-Id",
	"x-channel-device-id":       "X-Channel-Device-Id",
	"x-device-name":             "X-Device-Name",
	"x-custom-channel-id":       "X-Custom-Channel-Id",
	"x-no-authorization":        "X-No-Authorization",
	"x-no-user-id":              "X-No-User-Id",
	"x-no-enterprise-id":        "X-No-Enterprise-Id",
	"x-no-department-info":      "X-No-Department-Info",
	"x-refresh-token":           "X-Refresh-Token",
	"x-auth-refresh-source":     "X-Auth-Refresh-Source",
	"x-expert-id":               "X-Expert-Id",
	"x-expert-team-task":        "X-Expert-Team-Task",
	"x-moderation-type":         "X-Moderation-Type",
	"x-language":                "X-Language",
	"x-b3-traceid":              "X-B3-TraceId",
	"x-b3-parentspanid":         "X-B3-ParentSpanId",
	"x-b3-spanid":               "X-B3-SpanId",
	"x-b3-sampled":              "X-B3-Sampled",
	"traceparent":               "traceparent",
	"b3":                        "b3",
	"baggage":                   "baggage",
	"x-forwarded-for":           "X-Forwarded-For",
	"x-real-ip":                 "X-Real-IP",
	"x-client-ip":               "X-Client-IP",
	// OpenAI Node SDK 7.39.0 buildHeaders 返回 WHATWG Headers，经 axiosToFetchAdapter 的
	// q.forEach 展开进 AxiosHeaders（未在 defaults 预置），线上均为全小写。
	"x-stainless-arch":            "x-stainless-arch",
	"x-stainless-lang":            "x-stainless-lang",
	"x-stainless-os":              "x-stainless-os",
	"x-stainless-package-version": "x-stainless-package-version",
	"x-stainless-retry-count":     "x-stainless-retry-count",
	"x-stainless-runtime":         "x-stainless-runtime",
	"x-stainless-runtime-version": "x-stainless-runtime-version",
	"x-stainless-timeout":         "x-stainless-timeout",
}

// workbuddyBrowserSpellings 官网网页 / 小程序请求头的原始大小写（还原 Sec-CH-UA* 与常见缩写）。
var workbuddyBrowserSpellings = map[string]string{
	"accept":             "Accept",
	"content-type":       "Content-Type",
	"accept-encoding":    "Accept-Encoding",
	"accept-language":    "Accept-Language",
	"user-agent":         "User-Agent",
	"authorization":      "Authorization",
	"connection":         "Connection",
	"origin":             "Origin",
	"referer":            "Referer",
	"cookie":             "Cookie",
	"sec-ch-ua":          "Sec-CH-UA",
	"sec-ch-ua-mobile":   "Sec-CH-UA-Mobile",
	"sec-ch-ua-platform": "Sec-CH-UA-Platform",
	"sec-fetch-site":     "Sec-Fetch-Site",
	"sec-fetch-mode":     "Sec-Fetch-Mode",
	"sec-fetch-dest":     "Sec-Fetch-Dest",
	"x-client-platform":  "X-Client-Platform",
	"x-client-product":   "X-Client-Product",
	"x-client-version":   "X-Client-Version",
	"x-platform":         "X-Platform",
	"x-user-id":          "X-User-Id",
	"x-enterprise-id":    "X-Enterprise-Id",
}

// wbChatOrder 对话请求在 axios 1.16.1 + OpenAI SDK 7.39.0 + axiosToFetchAdapter +
// restOperations 拦截器合并后的主体头序（不含尾部的 Content-Length / Accept-Encoding / Host / Connection）。
var wbChatOrder = []string{
	"accept",
	"content-type",
	"x-requested-with",
	"x-stainless-arch",
	"x-stainless-lang",
	"x-stainless-os",
	"x-stainless-package-version",
	"x-stainless-retry-count",
	"x-stainless-runtime",
	"x-stainless-runtime-version",
	"x-stainless-timeout",
	"x-conversation-id",
	"x-ide-type",
	"x-ide-name",
	"x-ide-version",
	"x-agent-intent",
	"x-agent-runtime",
	"x-client-version",
	"x-client-platform",
	"x-client-product",
	"x-private-data",
	"x-device-token",
	"x-expert-id",
	"x-expert-team-task",
	"x-moderation-type",
	"x-request-id",
	"x-conversation-message-id",
	"x-conversation-request-id",
	"x-root-request-id",
	"x-agent-type",
	"x-agent-core",
	"x-feature-module",
	"x-auth-method",
	"x-userinfo",
	"baggage",
	"x-agent-purpose",
	"content-encoding",
	"traceparent",
	"b3",
	"x-b3-traceid",
	"x-b3-parentspanid",
	"x-b3-spanid",
	"x-b3-sampled",
	"x-trace-id",
	"x-product",
	"user-agent",
	"authorization",
	"x-user-id",
	"x-enterprise-id",
	"x-department-info",
	"x-tenant-id",
	"x-domain",
	"x-forwarded-for",
	"x-real-ip",
	"x-client-ip",
}

// wbFrameworkOrder restOperations 请求框架（登录、刷新、目录、上报、外观、专家列表）主体头序。
var wbFrameworkOrder = []string{
	"accept",
	"content-type",
	"x-requested-with",
	"x-refresh-token",
	"x-auth-refresh-source",
	"x-custom-channel-id",
	"x-no-authorization",
	"x-no-user-id",
	"x-no-enterprise-id",
	"x-no-department-info",
	"x-language",
	"x-trace-id",
	"b3",
	"x-b3-traceid",
	"x-b3-parentspanid",
	"x-b3-spanid",
	"x-b3-sampled",
	"traceparent",
	"x-request-id",
	"x-product",
	"user-agent",
	"authorization",
	"x-user-id",
	"x-enterprise-id",
	"x-department-info",
	"x-tenant-id",
	"x-domain",
	"x-device-token",
	"x-client-version",
	"x-client-platform",
	"x-client-product",
	"x-device-id",
	"x-channel-device-id",
	"x-device-name",
	"x-client-platform-version",
}

// wbAxiosDirectOrder 后台独立/默认 axios（AuthService 积分签到、容量排队、会话报告/心跳/状态）主体头序。
// 注意：这组请求的 User-Agent（axios/1.16.1）由 axios http 适配器补在业务头之后、Content-Length 之前。
var wbAxiosDirectOrder = []string{
	"accept",
	"content-type",
	"authorization",
	"x-user-id",
	"x-enterprise-id",
	"x-tenant-id",
	"x-domain",
	"accept-language",
	"x-conversation-request-id",
	"x-conversation-id",
	"x-request-id",
	"x-device-token",
	"x-client-version",
	"x-client-platform",
	"x-client-product",
	"x-device-id",
	"x-channel-device-id",
	"x-device-name",
	"x-client-platform-version",
	"user-agent",
}

// wbUndiciSearchOrder Node 22 内置 fetch（undici 6.25.0）联网搜索（buildSearchRequest）业务头序。
var wbUndiciSearchOrder = []string{
	"accept",
	"content-type",
	"x-requested-with",
	"user-agent",
	"authorization",
	"x-agent-intent",
	"x-agent-runtime",
	"x-agent-core",
	"x-conversation-id",
	"x-conversation-request-id",
	"x-conversation-message-id",
	"x-request-id",
	"x-product",
	"x-ide-type",
	"x-ide-name",
	"x-ide-version",
	"x-user-id",
	"x-department-info",
	"x-client-version",
	"x-client-platform",
	"x-client-product",
	"x-device-token",
}

// wbUndiciDeviceCodeOrder Node 22 内置 fetch（undici 6.25.0）网页一次性登录码（device/auth/code）业务头序。
var wbUndiciDeviceCodeOrder = []string{
	"content-type",
	"x-user-id",
	"authorization",
	"x-enterprise-id",
	"x-tenant-id",
	"x-domain",
	"x-refresh-token",
	"x-device-token",
}

// wbUndiciRuntimeHTTPOrder Node 22 内置 fetch（undici 6.25.0）runtime-http2（/v2/chat/rate-limit/*）业务头序。
var wbUndiciRuntimeHTTPOrder = []string{
	"content-type",
	"accept",
	"authorization",
	"x-user-id",
	"x-enterprise-id",
	"x-tenant-id",
	"x-domain",
	"x-client-version",
	"x-client-platform",
	"x-client-product",
	"x-device-token",
}

// wbBrowserOrder 官网网页与小程序 HTTP/1.1 头序（Host 与 Connection 置顶，不混用 Node axios 尾置 Host）。
var wbBrowserOrder = []string{
	"host",
	"connection",
	"content-length",
	"transfer-encoding",
	"sec-ch-ua",
	"sec-ch-ua-mobile",
	"sec-ch-ua-platform",
	"user-agent",
	"accept",
	"content-type",
	"x-client-platform",
	"x-client-product",
	"x-client-version",
	"x-platform",
	"authorization",
	"x-user-id",
	"x-enterprise-id",
	"origin",
	"sec-fetch-site",
	"sec-fetch-mode",
	"sec-fetch-dest",
	"referer",
	"accept-encoding",
	"accept-language",
	"cookie",
}

// workbuddyHeaderOrder 在 profileHTTP2.RoundTrip 中为 ProfileWorkBuddy 请求应用
// 对应官方运行时的 HTTP/1.1 头线序、原始大小写与 Connection: keep-alive。
// 调用方已先 r.Clone，此处仅改写克隆后的 r.Header，不影响调用方原请求。
func workbuddyHeaderOrder(r *http.Request, disableKeepAlives bool) {
	if r == nil {
		return
	}
	if r.Header == nil {
		r.Header = make(http.Header)
	}
	kind := workbuddyWireFromContext(r.Context())
	if kind == wbWireAuto {
		kind = inferWorkBuddyWire(r)
	}
	if kind == wbWirePassthrough {
		// 透传路径（SaaS 旧行为或第三方站点）：不改写头序与大小写，但绝不泄漏 req/v3 默认 UA。
		ensureNoReqDefaultUA(r)
		return
	}

	switch kind {
	case wbWireChat:
		applyWorkBuddyAxiosWire(r, disableKeepAlives, wbChatOrder)
	case wbWireFramework:
		applyWorkBuddyAxiosWire(r, disableKeepAlives, wbFrameworkOrder)
	case wbWireAxiosDirect:
		applyWorkBuddyAxiosWire(r, disableKeepAlives, wbAxiosDirectOrder)
	case wbWireUndiciFetch:
		applyWorkBuddyUndiciWire(r, disableKeepAlives)
	case wbWireBrowser:
		applyWorkBuddyBrowserWire(r, disableKeepAlives)
	}
}

func hasHeaderCI(h http.Header, name string) bool {
	for k := range h {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

func isUpgradeHeader(h http.Header) bool {
	for k, vv := range h {
		if !strings.EqualFold(k, "connection") {
			continue
		}
		for _, v := range vv {
			for _, tok := range strings.Split(v, ",") {
				if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
					return true
				}
			}
		}
	}
	return false
}

// ensureNoReqDefaultUA 在调用方未设置 User-Agent 时补 Go 标准库默认 UA，避免 req/v3 泄漏
// "req/v3 (https://github.com/imroc/req)" 到线上。若调用方显式设了 ""（如不发 UA）则保留空值。
func ensureNoReqDefaultUA(r *http.Request) {
	if !hasHeaderCI(r.Header, "user-agent") {
		r.Header["User-Agent"] = []string{"Go-http-client/1.1"}
	}
}

func isEmptyPostLikeBody(r *http.Request) bool {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
	default:
		return false
	}
	return r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0
}

func applyWorkBuddyAxiosWire(r *http.Request, disableKeepAlives bool, bodyOrder []string) {
	ensureNoReqDefaultUA(r)
	headers := make(http.Header, len(r.Header)+4)
	for k, v := range r.Header {
		low := strings.ToLower(k)
		if low == req.HeaderOderKey || low == req.PseudoHeaderOderKey || low == req.HeaderCaseKey {
			continue
		}
		if spelling := workbuddyAxiosSpellings[low]; spelling != "" {
			k = spelling
		}
		headers[k] = v
	}
	if !r.Close && !disableKeepAlives && !hasHeaderCI(headers, "connection") && !isUpgradeHeader(headers) {
		headers["Connection"] = []string{"keep-alive"}
	}
	r.Header = headers

	// axios 1.16.1 http 适配器（main/axios.js）尾序：
	//   - 非空正文：Content-Length → Accept-Encoding → Host → Connection
	//   - 空体 POST（如 sessions/report、sessions/heartbeat）：axios 不设 Content-Length，
	//     由 Node 22 _http_outgoing.js 依次追加 Host → Connection → Content-Length: 0
	//   - GET/HEAD 等无体请求：Accept-Encoding → Host → Connection
	var tailOrder []string
	if isEmptyPostLikeBody(r) {
		tailOrder = []string{"accept-encoding", "host", "connection", "content-length", "transfer-encoding"}
	} else {
		tailOrder = []string{"content-length", "transfer-encoding", "accept-encoding", "host", "connection"}
	}
	r.Header[req.HeaderOderKey] = buildWireOrder(r.Header, nil, bodyOrder, tailOrder)
}

func applyWorkBuddyUndiciWire(r *http.Request, disableKeepAlives bool) {
	ensureNoReqDefaultUA(r)
	// 判断是否为 undici 默认补上的 Accept: */* 与 User-Agent: node（网页登录码场景）；
	// 这两项在 undici 中以全小写放在头部尾部，而联网搜索显式传入 Accept / User-Agent 则保留
	// 原始 Title-Case 并在业务头段内发送。
	defaultAccept := strings.TrimSpace(r.Header.Get("Accept")) == "*/*"
	defaultUA := strings.TrimSpace(r.Header.Get("User-Agent")) == "node"

	headers := make(http.Header, len(r.Header)+4)
	for k, v := range r.Header {
		low := strings.ToLower(k)
		if low == req.HeaderOderKey || low == req.PseudoHeaderOderKey || low == req.HeaderCaseKey {
			continue
		}
		switch low {
		case "connection", "accept-language", "sec-fetch-mode", "accept-encoding":
			k = low
		case "accept":
			if defaultAccept {
				k = "accept"
			} else {
				k = "Accept"
			}
		case "user-agent":
			if defaultUA {
				k = "user-agent"
			} else {
				k = "User-Agent"
			}
		default:
			if spelling := workbuddyAxiosSpellings[low]; spelling != "" {
				k = spelling
			}
		}
		headers[k] = v
	}
	if !r.Close && !disableKeepAlives && !hasHeaderCI(headers, "connection") && !isUpgradeHeader(headers) {
		headers["connection"] = []string{"keep-alive"}
	}
	r.Header = headers

	baseOrder := wbUndiciSearchOrder
	if r.URL != nil {
		switch {
		case r.URL.Path == webDeviceAuthCodePath:
			baseOrder = wbUndiciDeviceCodeOrder
		case strings.HasPrefix(r.URL.Path, "/v2/chat/rate-limit/"):
			baseOrder = wbUndiciRuntimeHTTPOrder
		}
	}
	bodyOrder := make([]string, 0, len(baseOrder))
	for _, k := range baseOrder {
		if k == "accept" && defaultAccept {
			continue
		}
		if k == "user-agent" && defaultUA {
			continue
		}
		bodyOrder = append(bodyOrder, k)
	}
	tailOrder := make([]string, 0, 7)
	if defaultAccept {
		tailOrder = append(tailOrder, "accept")
	}
	tailOrder = append(tailOrder, "accept-language", "sec-fetch-mode")
	if defaultUA {
		tailOrder = append(tailOrder, "user-agent")
	}
	tailOrder = append(tailOrder, "accept-encoding", "content-length", "transfer-encoding")

	r.Header[req.HeaderOderKey] = buildWireOrder(r.Header, []string{"host", "connection"}, bodyOrder, tailOrder)
	r.Header[req.HeaderCaseKey] = []string{"host", "connection", "content-length", "transfer-encoding"}
}

func applyWorkBuddyBrowserWire(r *http.Request, disableKeepAlives bool) {
	ensureNoReqDefaultUA(r)
	headers := make(http.Header, len(r.Header)+4)
	for k, v := range r.Header {
		low := strings.ToLower(k)
		if low == req.HeaderOderKey || low == req.PseudoHeaderOderKey || low == req.HeaderCaseKey {
			continue
		}
		if spelling := workbuddyBrowserSpellings[low]; spelling != "" {
			k = spelling
		} else if spelling := workbuddyAxiosSpellings[low]; spelling != "" {
			k = spelling
		}
		headers[k] = v
	}
	if !r.Close && !disableKeepAlives && !hasHeaderCI(headers, "connection") && !isUpgradeHeader(headers) {
		headers["Connection"] = []string{"keep-alive"}
	}
	r.Header = headers
	r.Header[req.HeaderOderKey] = buildWireOrder(r.Header, nil, wbBrowserOrder, nil)
}

// buildWireOrder 按 headOrder → bodyOrder → 未列出的动态头（小写字母序）→ tailOrder 构造
// 完整且确定性的 HeaderOderKey，确保未知/扩展头不会落到 Host / Connection 之后。
func buildWireOrder(h http.Header, headOrder, bodyOrder, tailOrder []string) []string {
	known := make(map[string]bool, len(headOrder)+len(bodyOrder)+len(tailOrder))
	out := make([]string, 0, len(headOrder)+len(bodyOrder)+len(tailOrder)+4)
	appendUnique := func(list []string) {
		for _, k := range list {
			low := strings.ToLower(k)
			if known[low] {
				continue
			}
			known[low] = true
			out = append(out, low)
		}
	}
	appendUnique(headOrder)
	appendUnique(bodyOrder)
	// 先占位标记 tailOrder，防止动态头把尾部协议头提前收走。
	tailSet := make(map[string]bool, len(tailOrder))
	for _, k := range tailOrder {
		tailSet[strings.ToLower(k)] = true
	}
	var extras []string
	for k := range h {
		low := strings.ToLower(k)
		if low == req.HeaderOderKey || low == req.PseudoHeaderOderKey || low == req.HeaderCaseKey {
			continue
		}
		if known[low] || tailSet[low] {
			continue
		}
		known[low] = true
		extras = append(extras, low)
	}
	slices.Sort(extras)
	out = append(out, extras...)
	appendUnique(tailOrder)
	return out
}
