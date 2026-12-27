// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

// MediaGateway 只接独立的公共媒体协议，不参与账号池、模型路由和聊天重试。
type MediaGateway struct {
	image, video *mediaBackend
}

type mediaBackend struct {
	origin, secret  string
	models, clients []string
	http            *http.Client
	slots           chan struct{}
	mu              sync.Mutex
	jobs            map[string]videoJob
}

type videoJob struct {
	owner, model, upstream string
	expires                time.Time
}

var mediaID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// MediaFromEnv 在启动时读取。显式开启却配置不全时不启动，错误不包含配置值。
func MediaFromEnv() (*MediaGateway, error) {
	image, err := loadMedia("WB2A_IMAGE_")
	if err != nil {
		return nil, err
	}
	video, err := loadMedia("WB2A_VIDEO_")
	if err != nil {
		return nil, err
	}
	if image == nil && video == nil {
		return nil, nil
	}
	return &MediaGateway{image, video}, nil
}

func loadMedia(prefix string) (*mediaBackend, error) {
	get := func(name string) string { return os.Getenv(prefix + name) }
	invalid := fmt.Errorf("%s 媒体服务配置无效，请检查开关、地址、专用密钥、模型和客户端 ID", prefix)
	switch get("ENABLED") {
	case "", "0":
		return nil, nil
	case "1":
	default:
		return nil, invalid
	}
	u, err := url.Parse(get("ORIGIN"))
	if err != nil || u.Hostname() == "" || u.User != nil || get("ORIGIN") != u.Scheme+"://"+u.Host ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, invalid
	}
	b := &mediaBackend{
		origin: get("ORIGIN"), secret: get("API_KEY"),
		models: strings.Split(get("MODELS"), ","), clients: strings.Split(get("CLIENT_IDS"), ","),
		slots: make(chan struct{}, 4), jobs: make(map[string]videoJob),
	}
	if len(b.secret) > 4096 || !regexp.MustCompile(`^[!-~]+$`).MatchString(b.secret) {
		return nil, invalid
	}
	for _, list := range []struct {
		items   []string
		pattern string
	}{{b.clients, `^k[0-9a-f]{8}$`}, {b.models, `^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`}} {
		re := regexp.MustCompile(list.pattern)
		for _, item := range list.items {
			if !re.MatchString(item) {
				return nil, invalid
			}
		}
	}
	// 不继承环境代理、登录状态或重定向目标。
	b.http = &http.Client{
		Timeout:       3 * time.Minute,
		Transport:     &http.Transport{DisableCompression: true, MaxResponseHeaderBytes: 32 << 10, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return b, nil
}

const imagePath = "/v1/images/generations"
const videoPath = "/v1/videos"

func (g *MediaGateway) register(h *Handler) {
	mount := func(pattern string, b *mediaBackend) {
		h.mux.HandleFunc(pattern, h.withKeyAuth(sdktranslator.FormatOpenAI, false, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			k := principalFrom(r.Context()).key
			_, reused := h.cfg.Keys.Lookup(b.secret)
			if k == nil || !slices.Contains(b.clients, k.ID) || reused || h.loadLive().APIKey == b.secret {
				writeOpenAIError(w, 403, "media_forbidden", "仅允许指定客户端使用独立媒体服务")
				return
			}
			b.serve(h, w, r, k.ID)
		}))
	}
	if g.image != nil {
		mount("POST "+imagePath, g.image)
	}
	if g.video != nil {
		mount("POST "+videoPath, g.video)
		mount("GET "+videoPath+"/{id}", g.video)
		mount("GET "+videoPath+"/{id}/content", g.video)
	}
}

type mediaInput struct {
	Model          string `json:"model"`
	Prompt         string `json:"prompt"`
	Size           string `json:"size,omitempty"`
	Seconds        string `json:"seconds,omitempty"`
	N              int    `json:"n,omitempty"`
	ResponseFormat string `json:"response_format,omitempty"`
}

var mediaSize = regexp.MustCompile(`^[1-9][0-9]{1,3}x[1-9][0-9]{1,3}$`)

// 只从校验后的字段重建请求，视频按标准表单发送，不支持文件、引用和回调。
func (b *mediaBackend) input(w http.ResponseWriter, r *http.Request) (string, []byte, string, int) {
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/json" || r.Header.Get("Content-Encoding") != "" {
		return "", nil, "", 415
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if errors.As(err, new(*http.MaxBytesError)) {
		return "", nil, "", 413
	}
	var in mediaInput
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err != nil || !json.Valid(raw) || dec.Decode(&in) != nil || strings.TrimSpace(in.Prompt) == "" || in.Model == "" || (in.Size != "" && !mediaSize.MatchString(in.Size)) {
		return "", nil, "", 400
	}
	if !slices.Contains(b.models, in.Model) {
		return "", nil, "", 403
	}
	if r.URL.Path == imagePath {
		if in.Seconds != "" || (in.N != 0 && in.N != 1) || (in.ResponseFormat != "" && in.ResponseFormat != "b64_json") {
			return "", nil, "", 400
		}
		in.ResponseFormat = "b64_json"
		body, _ := json.Marshal(in)
		return in.Model, body, "application/json", 0
	}
	if in.N != 0 || in.ResponseFormat != "" || !slices.Contains([]string{"", "4", "8", "12"}, in.Seconds) {
		return "", nil, "", 400
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for k, v := range map[string]string{"model": in.Model, "prompt": in.Prompt, "size": in.Size, "seconds": in.Seconds} {
		if v != "" {
			_ = form.WriteField(k, v)
		}
	}
	_ = form.Close()
	return in.Model, body.Bytes(), form.FormDataContentType(), 0
}

func (b *mediaBackend) serve(h *Handler, w http.ResponseWriter, r *http.Request, owner string) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" || r.URL.IsAbs() || r.Method == http.MethodHead {
		writeOpenAIError(w, 400, "invalid_request", "不支持该媒体路径或参数")
		return
	}
	select {
	case b.slots <- struct{}{}:
		defer func() { <-b.slots }()
	default:
		writeOpenAIError(w, 429, "media_busy", "媒体服务繁忙")
		return
	}
	// 并发槽覆盖客户端读写；慢下载不能永久占用槽位。
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Minute))
	path := r.URL.Path
	if path == videoPath && !b.hasRoom() {
		writeOpenAIError(w, 503, "media_busy", "视频任务已满")
		return
	}
	id := r.PathValue("id")
	content := strings.HasSuffix(path, "/content")
	var model, typ string
	var body []byte
	if r.Method == http.MethodPost {
		_ = controller.SetReadDeadline(time.Now().Add(30 * time.Second))
		var status int
		model, body, typ, status = b.input(w, r)
		if status != 0 {
			writeOpenAIError(w, status, "invalid_request", "不支持该媒体请求或模型")
			return
		}
	} else {
		b.mu.Lock()
		job, ok := b.jobs[id]
		b.mu.Unlock()
		if !ok || job.owner != owner || !time.Now().Before(job.expires) {
			writeOpenAIError(w, 404, "not_found", "视频任务不存在")
			return
		}
		model = job.model
		path = videoPath + "/" + job.upstream
		if content {
			path += "/content"
		}
	}
	now := time.Now()
	if d := h.cfg.Keys.AdmitMedia(owner, model, now); d != nil {
		denialHeaders(w, d)
		writeOpenAIError(w, d.Status, d.Code, d.Message)
		return
	}
	data, status := b.call(r.Context(), r.Method, path, typ, body, owner, model, id, content)
	if status >= 400 {
		h.cfg.Keys.Refund(owner, now)
		w.Header().Set("X-Should-Retry", "false")
		writeOpenAIError(w, status, "media_error", "媒体服务请求失败")
		return
	}
	if content {
		w.Header().Set("Content-Type", "video/mp4")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// call 不转发入站头，也不透传响应头、上游错误正文或下载链接。
func (b *mediaBackend) call(ctx context.Context, method, path, typ string, body []byte, owner, model, id string, content bool) ([]byte, int) {
	req, err := http.NewRequestWithContext(ctx, method, b.origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, 502
	}
	req.Header.Set("Authorization", "Bearer "+b.secret)
	if typ != "" {
		req.Header.Set("Content-Type", typ)
	}
	resp, err := b.http.Do(req)
	if err != nil {
		return nil, mediaFailure(err)
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	if status >= 400 && status <= 599 && status != 401 && status != 403 {
		return nil, status
	}
	if status != 200 && !(path == videoPath && (status == 201 || status == 202)) {
		return nil, 502
	}
	mimeType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	limit := int64(256 << 10)
	if content {
		limit = 64 << 20
	} else if path == imagePath {
		limit = 16 << 20
	}
	if resp.ContentLength > limit || (content && mimeType != "video/mp4") || (!content && mimeType != "application/json") {
		return nil, 502
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, mediaFailure(err)
	}
	if len(raw) == 0 || int64(len(raw)) > limit {
		return nil, 502
	}
	if content {
		return raw, status
	}
	if path == imagePath {
		var image struct {
			Created int64 `json:"created"`
			Data    []struct {
				Base64 string `json:"b64_json"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &image) != nil || len(image.Data) != 1 || image.Data[0].Base64 == "" {
			return nil, 502
		}
		if _, err := base64.StdEncoding.DecodeString(image.Data[0].Base64); err != nil {
			return nil, 502
		}
		data, _ := json.Marshal(image)
		return data, status
	}
	var video struct {
		ID       string `json:"id"`
		Status   string `json:"status"`
		Progress int    `json:"progress"`
		Model    string `json:"model"`
		Object   string `json:"object"`
		Created  int64  `json:"created_at"`
	}
	if json.Unmarshal(raw, &video) != nil || !mediaID.MatchString(video.ID) || (video.Model != "" && video.Model != model) || !slices.Contains([]string{"queued", "in_progress", "completed", "failed"}, video.Status) {
		return nil, 502
	}
	if id == "" {
		id = b.remember(owner, model, video.ID)
		if id == "" {
			return nil, 503
		}
	} else if path != videoPath+"/"+video.ID {
		return nil, 502
	}
	video.ID, video.Model, video.Object = id, model, "video"
	data, _ := json.Marshal(video)
	return data, status
}

func mediaFailure(err error) int {
	if errors.Is(err, context.DeadlineExceeded) {
		return 504
	}
	return 502
}

// 发起生成前留足并发槽对应的空间，避免后端已接单才发现登记不下。
func (b *mediaBackend) hasRoom() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	for id, j := range b.jobs {
		if !now.Before(j.expires) {
			delete(b.jobs, id)
		}
	}
	return len(b.jobs)+cap(b.slots) <= 4096
}

// 只把本进程签发的随机编号交给客户端。后端重复使用编号时，旧映射也不再可信。
func (b *mediaBackend) remember(owner, model, upstream string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	for id, j := range b.jobs {
		if j.upstream == upstream {
			delete(b.jobs, id)
			return ""
		}
	}
	id := "video_" + rand.Text()
	b.jobs[id] = videoJob{owner, model, upstream, now.Add(24 * time.Hour)}
	return id
}
