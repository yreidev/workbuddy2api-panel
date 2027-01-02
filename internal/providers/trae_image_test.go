// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

func testPNGDataURL(t *testing.T, w, h int) (string, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), buf.Bytes()
}

func resetV5ImageCacheForTest() {
	v5ImageCache.mu.Lock()
	v5ImageCache.entries = map[string]v5ImageCacheEntry{}
	v5ImageCache.order = nil
	v5ImageCache.mu.Unlock()
}

func TestTraeV5ImageParseAndErrors(t *testing.T) {
	dataURL, raw := testPNGDataURL(t, 3, 2)
	img, code := v5ParseDataImage(dataURL)
	if code != "" || img == nil {
		t.Fatalf("合法 PNG 解析失败: code=%q img=%v", code, img)
	}
	if img.Mime != "image/png" || img.Ext != "png" || img.Width != 3 || img.Height != 2 || !bytes.Equal(img.Bytes, raw) {
		t.Fatalf("PNG 解析结果异常: mime=%s ext=%s %dx%d len=%d", img.Mime, img.Ext, img.Width, img.Height, len(img.Bytes))
	}
	if _, code := v5ParseDataImage("https://example.com/a.png"); code != v5ImageErrRemote {
		t.Fatalf("远程图片应返回 image_remote，got=%q", code)
	}
	for _, bad := range []string{
		"data:image/png;base64,",
		"data:image/png;base64,***",
		"data:image/bmp;base64,AAAA",
		"data:image/png,AAAA",
		"file:///tmp/a.png",
	} {
		if _, code := v5ParseDataImage(bad); code != v5ImageErrInvalid {
			t.Fatalf("非法图片 %q 应返回 image_invalid，got=%q", bad, code)
		}
	}
	big := base64.StdEncoding.EncodeToString(make([]byte, traeV5ImageMaxBytes+1))
	if _, code := v5ParseDataImage("data:image/png;base64," + big); code != v5ImageErrTooLarge {
		t.Fatalf("超 8MB 应返回 image_too_large，got=%q", code)
	}
	var pe *Error
	if _, err := v5ParseCurrentTurnImages([]string{dataURL, dataURL, dataURL, dataURL, dataURL}); !errors.As(err, &pe) || pe.Code != v5ImageErrTooMany {
		t.Fatalf("超 4 张应返回 image_too_many，got=%v", err)
	}
}

func TestTraeV5BuildUploadPUTURLValidation(t *testing.T) {
	got, err := v5BuildUploadPUTURL("tos-cn-beijing.example.com", "/bucket/a/b.trae")
	if err != nil || got != "https://tos-cn-beijing.example.com/bucket/a/b.trae" {
		t.Fatalf("合法上传地址构造失败: got=%q err=%v", got, err)
	}
	got, err = v5BuildUploadPUTURL("https://127.0.0.1:18443/", "bucket/x.trae")
	if err != nil || got != "https://127.0.0.1:18443/bucket/x.trae" {
		t.Fatalf("带 https:// 前缀的合法主机应规整: got=%q err=%v", got, err)
	}
	for _, tc := range []struct {
		host, uri string
	}{
		{"http://evil.example", "a.trae"},
		{"user:pass@evil.example", "a.trae"},
		{"evil.example/path", "a.trae"},
		{"evil.example?q=1", "a.trae"},
		{"evil.example\r\nX-Inject: 1", "a.trae"},
		{"tos.example", "../secret"},
		{"tos.example", "a/../../secret"},
		{"tos.example", "a.trae?sig=evil"},
		{"tos.example", "a.trae\n"},
		{"", "a.trae"},
		{"tos.example", ""},
	} {
		if u, err := v5BuildUploadPUTURL(tc.host, tc.uri); err == nil {
			t.Errorf("畸形上传目标 (%q, %q) 应被拒绝，却得到 %q", tc.host, tc.uri, u)
		}
	}
}

func TestTraeV5CurrentTurnImages(t *testing.T) {
	msg := func(role string, content any) map[string]any {
		return map[string]any{"role": role, "content": content}
	}
	imgPart := func(u string) map[string]any {
		return map[string]any{"type": "image_url", "image_url": map[string]any{"url": u}}
	}
	// 历史 user 图 + 最新 user 图：只取最后一轮。
	src := map[string]any{"messages": []any{
		msg("user", []any{map[string]any{"type": "text", "text": "旧问题"}, imgPart("data:image/png;base64,old")}),
		msg("assistant", "旧回答"),
		msg("user", []any{map[string]any{"type": "text", "text": "新问题"}, imgPart("data:image/png;base64,new")}),
	}}
	got := v5CurrentTurnImageURLs(src)
	if len(got) != 1 || got[0] != "data:image/png;base64,new" {
		t.Fatalf("应只取最后一轮 user 图片: %v", got)
	}
	// 连续 user 消息块：全部取。
	src["messages"] = []any{
		msg("user", []any{imgPart("data:image/png;base64,a")}),
		msg("user", []any{imgPart("data:image/png;base64,b")}),
	}
	if got := v5CurrentTurnImageURLs(src); len(got) != 2 {
		t.Fatalf("连续 user 消息图片应全部取到: %v", got)
	}
	// 工具闭环请求（最后一条是 tool）：仍取最后一条 user 的图片。
	src["messages"] = []any{
		msg("user", []any{map[string]any{"type": "text", "text": "看图"}, imgPart("data:image/png;base64,cur")}),
		msg("assistant", "调用工具"),
		msg("tool", "工具结果"),
	}
	if got := v5CurrentTurnImageURLs(src); len(got) != 1 || got[0] != "data:image/png;base64,cur" {
		t.Fatalf("工具闭环请求应保留最后一条 user 的图片: %v", got)
	}
}

func TestTraeV5PromptImagePlaceholder(t *testing.T) {
	src := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "看看这张图"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAA"}},
		}},
	}}
	_, prompt := buildV5Prompt(src, false)
	if !strings.Contains(prompt, "看看这张图[图片]") {
		t.Fatalf("transcript 应以 [图片] 占位: %q", prompt)
	}
}

func TestTraeV5FreshBodyWithImageIDs(t *testing.T) {
	body := buildV5FreshBody("doubao-seed-code", "prompt", []string{"res-1", "res-2"}, nil, "", "conv", "um", "ar")
	msgs, _ := object(object(body["input"])["user_message"])["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("应包含 1 个 text + 2 个 image 块: %v", msgs)
	}
	if text(object(msgs[0])["type"]) != "text" || text(object(msgs[1])["image_id"]) != "res-1" || text(object(msgs[2])["image_id"]) != "res-2" {
		t.Fatalf("图片块结构异常: %v", msgs)
	}
}

func TestTraeV5ImageUploadCacheTTLAndUIDIsolation(t *testing.T) {
	dataURL, raw := testPNGDataURL(t, 4, 3)
	var uploadCount, putCount, commitCount, genCount int32
	var mu sync.Mutex
	var seenGenBody map[string]any
	var seenPutHeader http.Header
	var seenPutBody []byte
	var seenUploadBody map[string]any
	var seenCommitBody map[string]any
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == traeV5UploadURLPath:
			atomic.AddInt32(&uploadCount, 1)
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			_ = json.Unmarshal(body, &seenUploadBody)
			mu.Unlock()
			if r.Header.Get("Authorization") != "Cloud-IDE-JWT fixture-tok" || r.Header.Get("X-Ide-Function") != "chat_v3" || r.Header.Get("X-Ide-Version-Code") != traeV5VersionCode {
				t.Errorf("上传请求头异常: %v", r.Header)
			}
			host := strings.TrimPrefix(srv.URL, "https://")
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"store_infos":[{"store_uri":"bucket/x.trae","auth":"up-auth","override_resource_id":"res-1"}],"upload_hosts":["%s"],"session_key":"sk-1"}`, host)
		case r.Method == http.MethodPut && r.URL.Path == "/bucket/x.trae":
			atomic.AddInt32(&putCount, 1)
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			seenPutHeader = r.Header.Clone()
			seenPutBody = b
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == traeV5CommitUploadPath:
			atomic.AddInt32(&commitCount, 1)
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			_ = json.Unmarshal(body, &seenCommitBody)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == traeV5GeneratePath:
			atomic.AddInt32(&genCount, 1)
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			seenGenBody = testUnsealV5(t, string(body), r.Header.Get("X-Request-Pin"), r.Header.Get("X-Requested-At"))
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: context_config\ndata: {\"context_id\":\"ctx-img\"}\n\n")
			fmt.Fprint(w, "event: output_text_delta\ndata: {\"delta\":\"看到了\"}\n\n")
			fmt.Fprint(w, "event: request_completion\ndata: {\"status\":\"completed\",\"finish_reason\":\"end_turn\"}\n\n")
		default:
			t.Errorf("意外请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	resetV5ImageCacheForTest()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	origNow := v5ImageNow
	v5ImageNow = func() time.Time { return now }
	defer func() {
		v5ImageNow = origNow
		resetV5ImageCacheForTest()
	}()

	tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL}
	cred := Credential{AccessToken: "fixture-tok", UID: "u-image-upload-test", DeviceID: "1234567890123456", MachineID: "m-1"}
	body := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "图里是什么"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL}},
		}},
	}}
	rawBody, _ := json.Marshal(body)

	runChat := func(c Credential) string {
		var out strings.Builder
		if err := tr.Chat(context.Background(), "traecode:cn", c, Model{ID: "doubao-seed-code"}, rawBody, "sess-img", func(frame map[string]any) error {
			if choices, ok := frame["choices"].([]any); ok && len(choices) > 0 {
				if d := object(object(choices[0])["delta"]); d != nil {
					out.WriteString(text(d["content"]))
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("带图 v5Chat 失败: %v", err)
		}
		return out.String()
	}

	// 1. 首次上传完整三步 + 携带 image_id。
	if got := runChat(cred); got != "看到了" {
		t.Fatalf("输出异常: %q", got)
	}
	if uploadCount != 1 || putCount != 1 || commitCount != 1 || genCount != 1 {
		t.Fatalf("上传/提交/generate 次数异常: upload=%d put=%d commit=%d gen=%d", uploadCount, putCount, commitCount, genCount)
	}
	mu.Lock()
	if text(object(seenUploadBody)["biz_type"]) != "image" {
		t.Fatalf("上传请求体异常: %v", seenUploadBody)
	}
	targets, _ := seenUploadBody["targets"].([]any)
	if len(targets) != 1 || !strings.HasSuffix(text(targets[0]), "_4x3.trae") {
		t.Fatalf("上传 target 应以 _4x3.trae 结尾: %v", targets)
	}
	if seenPutHeader.Get("Authorization") != "up-auth" || seenPutHeader.Get("Content-Type") != "image/png" || seenPutHeader.Get("Content-CRC32") != fmt.Sprintf("%08x", crc32.ChecksumIEEE(raw)) || !bytes.Equal(seenPutBody, raw) {
		t.Fatalf("PUT 请求异常: hdr=%v bodyLen=%d", seenPutHeader, len(seenPutBody))
	}
	if text(object(seenCommitBody)["session_key"]) != "sk-1" || text(object(seenCommitBody)["biz_type"]) != "image" {
		t.Fatalf("commit 请求体异常: %v", seenCommitBody)
	}
	msgs, _ := object(object(seenGenBody["input"])["user_message"])["messages"].([]any)
	if len(msgs) != 2 || text(object(msgs[0])["type"]) != "text" || text(object(msgs[1])["type"]) != "image" || text(object(msgs[1])["image_id"]) != "res-1" {
		t.Fatalf("generate 请求体缺少 image_id: %v", msgs)
	}
	mu.Unlock()

	// 2. TTL 内同账号同图命中缓存，不再上传。
	now = now.Add(10 * time.Minute)
	if got := runChat(cred); got != "看到了" {
		t.Fatalf("第二次输出异常: %q", got)
	}
	if uploadCount != 1 || putCount != 1 || genCount != 2 {
		t.Fatalf("缓存命中后不应重复上传: upload=%d put=%d gen=%d", uploadCount, putCount, genCount)
	}

	// 3. 超过 30 分钟 TTL 后缓存自动失效并重新上传。
	now = now.Add(25 * time.Minute)
	if got := runChat(cred); got != "看到了" {
		t.Fatalf("过期重传输出异常: %q", got)
	}
	if uploadCount != 2 || putCount != 2 || genCount != 3 {
		t.Fatalf("TTL 过期后应重新上传: upload=%d put=%d gen=%d", uploadCount, putCount, genCount)
	}

	// 4. 空 UID 凭证跳过缓存，绝不跨账号串用 resource_id。
	noUID := Credential{AccessToken: "fixture-tok", UID: ""}
	_ = runChat(noUID)
	_ = runChat(noUID)
	if uploadCount != 4 || putCount != 4 {
		t.Fatalf("空 UID 不应复用缓存（预期每次上传）: upload=%d put=%d", uploadCount, putCount)
	}
}

func TestTraeV5ImageErrorsAuthRouteAndPrevalidation(t *testing.T) {
	resetV5ImageCacheForTest()
	dataURL, _ := testPNGDataURL(t, 2, 2)

	t.Run("多图后一张非法时前置拦截零上传", func(t *testing.T) {
		var uploadCalls int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&uploadCalls, 1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL}
		cred := Credential{AccessToken: "fixture-tok", UID: "u-preval"}
		raw, _ := json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL}},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.com/remote.png"}},
		}}}})
		err := tr.Chat(context.Background(), "traecode:cn", cred, Model{ID: "doubao-seed-code"}, raw, "s", discardFrame)
		var pe *Error
		if !errors.As(err, &pe) || pe.Code != v5ImageErrRemote {
			t.Fatalf("应返回 image_remote，got=%v", err)
		}
		if atomic.LoadInt32(&uploadCalls) != 0 {
			t.Fatalf("第 2 张图非法时不应先上传第 1 张，uploadCalls=%d", uploadCalls)
		}
	})

	t.Run("上传接口401保留原状态且不重试", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()
		tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL}
		cred := Credential{AccessToken: "expired-tok", UID: "u-401"}
		raw, _ := json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL}},
		}}}})
		err := tr.Chat(context.Background(), "traecode:cn", cred, Model{ID: "doubao-seed-code"}, raw, "s", discardFrame)
		var pe *Error
		if !errors.As(err, &pe) || pe.Status != http.StatusUnauthorized || pe.Retry {
			t.Fatalf("上传 401 应透出 401 且 Retry=false，got=%+v (err=%v)", pe, err)
		}
	})

	t.Run("上传500返回502_image_upload且不调用generate", func(t *testing.T) {
		var genCount int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == traeV5GeneratePath {
				atomic.AddInt32(&genCount, 1)
			}
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL}
		cred := Credential{AccessToken: "fixture-tok", UID: "u-500"}
		raw, _ := json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL}},
		}}}})
		err := tr.Chat(context.Background(), "traecode:cn", cred, Model{ID: "doubao-seed-code"}, raw, "s", discardFrame)
		var pe *Error
		if !errors.As(err, &pe) || pe.Code != v5ImageErrUpload || pe.Status != http.StatusBadGateway {
			t.Fatalf("上传 500 应返回 502 image_upload: %v", err)
		}
		if atomic.LoadInt32(&genCount) != 0 {
			t.Fatalf("上传失败不应调用 generate")
		}
	})

	t.Run("代理RouteError在上传阶段原样透传不误冷却", func(t *testing.T) {
		routeErr := &upstream.RouteError{Proxy: "private-proxy", Err: io.ErrUnexpectedEOF}
		client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return nil, routeErr
		})}
		tr := &Trae{HTTP: client, CodeBase: "https://route-fixture.invalid"}
		cred := Credential{AccessToken: "fixture-tok", UID: "u-route"}
		raw, _ := json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL}},
		}}}})
		err := tr.Chat(context.Background(), "traecode:cn", cred, Model{ID: "doubao-seed-code"}, raw, "s", discardFrame)
		if !upstream.IsRouteError(err) {
			t.Fatalf("代理路由错误应原样透传 IsRouteError=true，got=%v", err)
		}
	})

	t.Run("上下文取消在上传阶段原样透传", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		tr := &Trae{HTTP: http.DefaultClient, CodeBase: "https://127.0.0.1:1"}
		cred := Credential{AccessToken: "fixture-tok", UID: "u-cancel"}
		raw, _ := json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL}},
		}}}})
		err := tr.Chat(ctx, "traecode:cn", cred, Model{ID: "doubao-seed-code"}, raw, "s", discardFrame)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("已取消上下文应返回 context.Canceled，got=%v", err)
		}
	})
}

func TestTraeV5HistoricalRemoteImageNotBlocked(t *testing.T) {
	var seen map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = testUnsealV5(t, string(body), r.Header.Get("X-Request-Pin"), r.Header.Get("X-Requested-At"))
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: output_text_delta\ndata: {\"delta\":\"ok\"}\n\n")
		fmt.Fprint(w, "event: request_completion\ndata: {\"status\":\"completed\",\"finish_reason\":\"end_turn\"}\n\n")
	}))
	defer srv.Close()
	tr := &Trae{HTTP: srv.Client(), CodeBase: srv.URL}
	cred := Credential{AccessToken: "fixture-tok", UID: "u-image-hist"}
	body := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "旧图"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.com/old.png"}},
		}},
		map[string]any{"role": "assistant", "content": "旧回答"},
		map[string]any{"role": "user", "content": "纯文本问题"},
	}}
	raw, _ := json.Marshal(body)
	// 历史远程图 + 当前纯文本轮：ValidateChat 与 Chat 均放行，不拦截当前轮。
	if err := ValidateChat("traecode:cn", raw); err != nil {
		t.Fatalf("ValidateChat 不应拦截历史轮远程图: %v", err)
	}
	if err := tr.Chat(context.Background(), "traecode:cn", cred, Model{ID: "doubao-seed-code"}, raw, "s", discardFrame); err != nil {
		t.Fatalf("历史远程图不应拦截当前纯文本轮: %v", err)
	}
	msgs, _ := object(object(seen["input"])["user_message"])["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("当前纯文本轮不应附带 image 块: %v", msgs)
	}
	prompt := text(object(msgs[0])["text_content"])
	if !strings.Contains(prompt, "旧图[图片]") {
		t.Fatalf("历史图应以 [图片] 占位: %q", prompt)
	}
}
