// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/apikeys"
)

const mediaBody = `{"model":"sample","prompt":"云朵"}`

func mediaRequest(t *testing.T, h http.Handler, method, path, key, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	r.Header.Set("Cookie", "private=test")
	r.Header.Set("X-Api-Key", "private")
	r.Header.Set("X-Forwarded-For", "private")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want || w.Header().Get("Location") != "" || w.Header().Get("Set-Cookie") != "" || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("%s %s: 状态 %d，期望 %d，响应头或正文异常", method, path, w.Code, want)
	}
	return w
}

func mediaEnv(t *testing.T, prefix, origin, ids string) {
	t.Helper()
	for k, v := range map[string]string{"ENABLED": "1", "ORIGIN": origin, "CLIENT_IDS": ids, "MODELS": "sample", "API_KEY": "test-" + prefix} {
		t.Setenv(prefix+k, v)
	}
}

func TestMediaConfig(t *testing.T) {
	t.Setenv("WB2A_IMAGE_ENABLED", "")
	t.Setenv("WB2A_VIDEO_ENABLED", "")
	g, err := MediaFromEnv()
	if err != nil || g != nil {
		t.Fatal("默认必须关闭")
	}
	h := NewHandler(Config{})
	for _, path := range []string{imagePath, videoPath} {
		mediaRequest(t, h, "POST", path, "", mediaBody, 404)
	}
	for _, origin := range []string{"http://example.invalid", "https://example.invalid/v1", "https://user@example.invalid", "https://example.invalid?private", "https://example.invalid#private", ""} {
		mediaEnv(t, "WB2A_IMAGE_", origin, "k11111111")
		if _, err := MediaFromEnv(); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("应拒绝无效地址且不泄露配置")
		}
	}
	for _, key := range []string{"API_KEY", "CLIENT_IDS", "MODELS", "ENABLED"} {
		mediaEnv(t, "WB2A_IMAGE_", "https://example.invalid", "k11111111")
		t.Setenv("WB2A_IMAGE_"+key, map[string]string{"CLIENT_IDS": "*", "MODELS": "*", "ENABLED": "yes"}[key])
		if _, err := MediaFromEnv(); err == nil {
			t.Fatal(key)
		}
	}
}

func mediaRig(t *testing.T, prefix string, fn http.HandlerFunc) (*Handler, apikeys.Key, apikeys.Key) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-"+prefix || r.Header.Get("Cookie") != "" || r.Header.Get("X-Api-Key") != "" || r.Header.Get("X-Forwarded-For") != "" || r.URL.RawQuery != "" {
			t.Error("出站凭据或头不正确")
		}
		w.Header().Set("Set-Cookie", "private=test")
		w.Header().Set("Content-Type", "application/json")
		fn(w, r)
	}))
	t.Cleanup(up.Close)
	keys, err := apikeys.Open("")
	if err != nil {
		t.Fatal(err)
	}
	a := createKey(t, keys, apikeys.Input{Name: "甲", Enabled: true})
	b := createKey(t, keys, apikeys.Input{Name: "乙", Enabled: true})
	t.Setenv("WB2A_IMAGE_ENABLED", "")
	t.Setenv("WB2A_VIDEO_ENABLED", "")
	mediaEnv(t, prefix, up.URL, a.ID+","+b.ID)
	g, err := MediaFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	return NewHandler(Config{Media: g, Keys: keys, APIKey: "admin-test"}), a, b
}

func TestMediaNeverOpen(t *testing.T) {
	h, a, b := mediaRig(t, "WB2A_IMAGE_", func(w http.ResponseWriter, r *http.Request) { t.Error("未授权请求不应到达后端") })
	// 全局未开启鉴权也不能匿名调用。
	open := NewHandler(Config{Media: h.cfg.Media})
	mediaRequest(t, open, "POST", imagePath, "", mediaBody, 403)
	// 管理员误把另一客户端密钥设为后端凭据时也拒绝。
	h.cfg.Media.image.secret = b.Secret
	mediaRequest(t, h, "POST", imagePath, a.Secret, mediaBody, 403)
}

func TestMediaVideoExpiry(t *testing.T) {
	h, a, _ := mediaRig(t, "WB2A_VIDEO_", func(w http.ResponseWriter, r *http.Request) { t.Error("无效编号不应到达后端") })
	b := h.cfg.Media.video
	b.jobs["old"] = videoJob{a.ID, "sample", "expired", time.Now().Add(-time.Second)}
	mediaRequest(t, h, "GET", videoPath+"/old/content", a.Secret, "", 404)
	id := b.remember(a.ID, "sample", "duplicate")
	if b.remember(a.ID, "sample", "duplicate") != "" {
		t.Fatal("重复任务编号应失效")
	}
	mediaRequest(t, h, "GET", videoPath+"/"+id, a.Secret, "", 404)
}

func TestMediaImage(t *testing.T) {
	var calls atomic.Int32
	h, a, _ := mediaRig(t, "WB2A_IMAGE_", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var in mediaInput
		if r.Method != "POST" || r.URL.Path != imagePath || json.NewDecoder(r.Body).Decode(&in) != nil || in.Prompt != "云朵" || in.ResponseFormat != "b64_json" || in.Model != "sample" {
			t.Error("文生图参数不对")
		}
		io.WriteString(w, `{"created":1,"data":[{"b64_json":"YQ==","url":"private"}],"debug":"private"}`)
	})
	c := createKey(t, h.cfg.Keys, apikeys.Input{Name: "丙", Enabled: true})
	for key, status := range map[string]int{"": 401, "bad": 401, "admin-test": 403, c.Secret: 403} {
		mediaRequest(t, h, "POST", imagePath, key, mediaBody, status)
	}
	mediaRequest(t, h, "POST", videoPath, a.Secret, mediaBody, 404)
	mediaRequest(t, h, "POST", imagePath+"?url=private", a.Secret, mediaBody, 400)
	for body, status := range map[string]int{`{}`: 400, mediaBody + `{}`: 400, `{"model":"other","prompt":"x"}`: 403, `{"model":"sample","prompt":"x","url":"private"}`: 400, `{"model":"sample","prompt":"x","n":2}`: 400, strings.Repeat("a", 65537): 413} {
		mediaRequest(t, h, "POST", imagePath, a.Secret, body, status)
	}
	for _, in := range []apikeys.Input{{Models: []string{"other"}}, {Groups: []string{"test"}}, {DailyLimit: apikeys.Limits{Credits: 1}}, {TotalLimit: apikeys.Limits{Tokens: 1}}, {TotalLimit: apikeys.Limits{Requests: 1}}} {
		in.Name = "甲"
		in.Enabled = true
		if _, err := h.cfg.Keys.Update(a.ID, in); err != nil {
			t.Fatal(err)
		}
		if in.TotalLimit.Requests == 0 {
			mediaRequest(t, h, "POST", imagePath, a.Secret, mediaBody, 403)
		}
	}
	w := mediaRequest(t, h, "POST", imagePath, a.Secret, mediaBody, 200)
	if !strings.Contains(w.Body.String(), "YQ==") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("缺图或允许缓存")
	}
	mediaRequest(t, h, "POST", imagePath, a.Secret, mediaBody, 429)
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}

func TestMediaVideo(t *testing.T) {
	var calls atomic.Int32
	h, a, b := mediaRig(t, "WB2A_VIDEO_", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/videos":
			if r.ParseMultipartForm(65536) != nil || r.FormValue("model") != "sample" || r.FormValue("prompt") != "云朵" || r.FormValue("seconds") != "4" {
				t.Error("视频表单不对")
			}
			w.WriteHeader(202)
			io.WriteString(w, `{"id":"private-job","status":"queued"}`)
		case "GET /v1/videos/private-job":
			io.WriteString(w, `{"id":"private-job","status":"completed","url":"private"}`)
		case "GET /v1/videos/private-job/content":
			w.Header().Set("Content-Type", "video/mp4")
			io.WriteString(w, "video")
		default:
			t.Error("意外请求")
		}
	})
	post := mediaRequest(t, h, "POST", videoPath, a.Secret, `{"model":"sample","prompt":"云朵","seconds":"4"}`, 202)
	var job struct{ ID string }
	if json.Unmarshal(post.Body.Bytes(), &job) != nil || !strings.HasPrefix(job.ID, "video_") {
		t.Fatal("没有本地任务编号")
	}
	path := videoPath + "/" + job.ID
	for _, suffix := range []string{"", "/content"} {
		mediaRequest(t, h, "GET", path+suffix, b.Secret, "", 404)
		mediaRequest(t, h, "GET", videoPath+"/private-job"+suffix, a.Secret, "", 404)
		mediaRequest(t, h, "GET", path+suffix+"?url=private", a.Secret, "", 400)
	}
	mediaRequest(t, h, "GET", path+"%2Fcontent", a.Secret, "", 400)
	if !strings.Contains(mediaRequest(t, h, "GET", path, a.Secret, "", 200).Body.String(), "completed") {
		t.Fatal("状态不对")
	}
	if mediaRequest(t, h, "GET", path+"/content", a.Secret, "", 200).Body.String() != "video" {
		t.Fatal("内容不对")
	}
	if _, err := h.cfg.Keys.Update(a.ID, apikeys.Input{Name: "甲"}); err != nil {
		t.Fatal(err)
	}
	mediaRequest(t, h, "GET", path, a.Secret, "", 401)
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}

func TestMediaUpstreamFailure(t *testing.T) {
	var calls atomic.Int32
	h, a, _ := mediaRig(t, "WB2A_VIDEO_", func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			http.Redirect(w, r, "/private", 307)
		case 2:
			w.WriteHeader(429)
			io.WriteString(w, "private")
		case 3:
			io.WriteString(w, `{"id":"../private","status":"queued"}`)
		case 4:
			io.WriteString(w, strings.Repeat("x", (256<<10)+1))
		case 5:
			w.WriteHeader(401)
		case 6:
			time.Sleep(100 * time.Millisecond)
		}
	})
	for _, status := range []int{502, 429, 502, 502, 502, 504} {
		if status == 504 {
			h.cfg.Media.video.http.Timeout = 20 * time.Millisecond
		}
		mediaRequest(t, h, "POST", videoPath, a.Secret, mediaBody, status)
	}
	k, _ := h.cfg.Keys.Get(a.ID, time.Now())
	if k.Used.Requests != 0 || calls.Load() != 6 {
		t.Error("未退还失败次数或跟随重定向")
	}
}
