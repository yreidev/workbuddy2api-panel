// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

// Trae CN 原生识图（Agent V5）适配，对照 MIT 开源实现 jiunianyyds/traework2api-android 0.4.86+：
// - 仅接受 data:image/(png|jpeg|jpg|webp|gif);base64,...，单张不超过 8MB，单次请求最多 4 张；
// - 按官方三步流程上传（get_resource_upload_url → PUT + Content-CRC32 → commit_resource_upload_result）；
// - 同账号（非空 UID）同图按 sha256 缓存 resource id（带 30 分钟 TTL），历史旧图在 transcript 中以 [图片] 占位，只附当前轮图片。
const (
	traeV5ImageMaxCount    = 4
	traeV5ImageMaxBytes    = 8 << 20
	traeV5ImageMaxB64Len   = ((traeV5ImageMaxBytes + 2) / 3) * 4
	traeV5ImageCacheSize   = 64
	traeV5ImageCacheTTL    = 30 * time.Minute
	traeV5UploadURLPath    = "/api/ide/v1/get_resource_upload_url"
	traeV5CommitUploadPath = "/api/ide/v1/commit_resource_upload_result"

	v5ImageErrRemote   = "image_remote"
	v5ImageErrInvalid  = "image_invalid"
	v5ImageErrTooLarge = "image_too_large"
	v5ImageErrTooMany  = "image_too_many"
	v5ImageErrUpload   = "image_upload"
)

var v5ImageNow = time.Now

type v5ImageData struct {
	Mime   string
	Ext    string
	Bytes  []byte
	Width  int
	Height int
}

func v5ImageError(code string) error {
	switch code {
	case v5ImageErrRemote:
		return &Error{Status: http.StatusBadRequest, Code: code, Retry: false, Message: "Trae Code 通道不支持 http(s) 远程图片链接，请改为上传图片（base64）后重试"}
	case v5ImageErrInvalid:
		return &Error{Status: http.StatusBadRequest, Code: code, Retry: false, Message: "图片格式不支持（支持 png/jpg/jpeg/webp/gif 的 base64 图片）"}
	case v5ImageErrTooLarge:
		return &Error{Status: http.StatusBadRequest, Code: code, Retry: false, Message: "单张图片超过 8MB 上限，请压缩后重试"}
	case v5ImageErrTooMany:
		return &Error{Status: http.StatusBadRequest, Code: code, Retry: false, Message: "单次请求图片数量超过 4 张上限，请减少图片后重试"}
	default:
		return &Error{Status: http.StatusBadGateway, Code: v5ImageErrUpload, Retry: true, Message: "图片上传到 Trae 上游失败，请稍后重试"}
	}
}

// v5ParseCurrentTurnImages 在发起任何上游上传前一次性解析并校验当前轮全部图片，
// 避免多图请求先上传前几张后才在后一张报 400；远程链接、格式非法、超张数、超大小均明确报错。
func v5ParseCurrentTurnImages(urls []string) ([]*v5ImageData, error) {
	if len(urls) == 0 {
		return nil, nil
	}
	if len(urls) > traeV5ImageMaxCount {
		return nil, v5ImageError(v5ImageErrTooMany)
	}
	out := make([]*v5ImageData, 0, len(urls))
	for _, u := range urls {
		img, code := v5ParseDataImage(u)
		if code != "" {
			return nil, v5ImageError(code)
		}
		out = append(out, img)
	}
	return out, nil
}

// v5ParseDataImage 解析 data:image/(png|jpeg|jpg|webp|gif);base64,... 图片；
// 远程 http(s) 链接明确返回 image_remote，不静默丢图。
func v5ParseDataImage(rawURL string) (*v5ImageData, string) {
	u := strings.TrimSpace(rawURL)
	lower := strings.ToLower(u)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return nil, v5ImageErrRemote
	}
	if !strings.HasPrefix(lower, "data:image/") {
		return nil, v5ImageErrInvalid
	}
	comma := strings.IndexByte(u, ',')
	if comma < 0 {
		return nil, v5ImageErrInvalid
	}
	header := strings.ToLower(u[5:comma])
	parts := strings.Split(header, ";")
	mime := parts[0]
	hasBase64 := false
	for _, p := range parts[1:] {
		if strings.TrimSpace(p) == "base64" {
			hasBase64 = true
		}
	}
	if !hasBase64 {
		return nil, v5ImageErrInvalid
	}
	ext := ""
	switch mime {
	case "image/png":
		ext = "png"
	case "image/jpeg", "image/jpg":
		ext = "jpeg"
	case "image/webp":
		ext = "webp"
	case "image/gif":
		ext = "gif"
	default:
		return nil, v5ImageErrInvalid
	}
	payload := strings.TrimSpace(u[comma+1:])
	if payload == "" {
		return nil, v5ImageErrInvalid
	}
	payload = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		}
		return r
	}, payload)
	if payload == "" {
		return nil, v5ImageErrInvalid
	}
	// 解码前按 Base64 长度预检上限，防止超大载荷在校验失败前触发几十 MB 的无谓内存分配。
	if len(payload) > traeV5ImageMaxB64Len {
		return nil, v5ImageErrTooLarge
	}
	rawBytes, err := base64.StdEncoding.DecodeString(payload)
	if err != nil || len(rawBytes) == 0 {
		return nil, v5ImageErrInvalid
	}
	if len(rawBytes) > traeV5ImageMaxBytes {
		return nil, v5ImageErrTooLarge
	}
	w, h := v5ImageDimensions(rawBytes)
	return &v5ImageData{Mime: mime, Ext: ext, Bytes: rawBytes, Width: w, Height: h}, ""
}

func v5ImageDimensions(data []byte) (int, int) {
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
		return cfg.Width, cfg.Height
	}
	if w, h := v5WebPDimensions(data); w > 0 && h > 0 {
		return w, h
	}
	return 64, 64
}

func v5WebPDimensions(data []byte) (int, int) {
	if len(data) < 30 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0
	}
	switch string(data[12:16]) {
	case "VP8 ":
		if data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0
		}
		w := int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
		return w, h
	case "VP8L":
		if len(data) < 25 || data[20] != 0x2f {
			return 0, 0
		}
		bits := binary.LittleEndian.Uint32(data[21:25])
		w := int(bits&0x3fff) + 1
		h := int((bits>>14)&0x3fff) + 1
		return w, h
	case "VP8X":
		w := int(uint32(data[24])|uint32(data[25])<<8|uint32(data[26])<<16) + 1
		h := int(uint32(data[27])|uint32(data[28])<<8|uint32(data[29])<<16) + 1
		return w, h
	}
	return 0, 0
}

// v5MessageImageURLs 从 OpenAI 消息 content 数组提取图片 URL（兼容 Responses 的 input_image）。
func v5MessageImageURLs(content any) []string {
	parts, ok := content.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, item := range parts {
		p := object(item)
		if p == nil {
			continue
		}
		kind := text(p["type"])
		if kind != "image_url" && kind != "image" && kind != "input_image" {
			continue
		}
		switch iu := p["image_url"].(type) {
		case map[string]any:
			if u := strings.TrimSpace(text(iu["url"])); u != "" {
				out = append(out, u)
			}
		case string:
			if u := strings.TrimSpace(iu); u != "" {
				out = append(out, u)
			}
		}
	}
	return out
}

// v5CurrentTurnImageURLs 取最后一轮 user 消息（含连续 user 消息块）的图片；
// 更早的历史图片在 transcript 中只以 [图片] 占位，不重复上传。
func v5CurrentTurnImageURLs(src map[string]any) []string {
	messages, _ := src["messages"].([]any)
	lastUser := -1
	for i, raw := range messages {
		if strings.EqualFold(strings.TrimSpace(text(object(raw)["role"])), "user") {
			lastUser = i
		}
	}
	if lastUser < 0 {
		return nil
	}
	// 对齐 traework 的「最后一轮 user 消息」：包含连续 user 消息块（客户端可能把多张图拆成多条 user）。
	start := lastUser
	for start > 0 {
		prev := object(messages[start-1])
		if prev == nil || !strings.EqualFold(strings.TrimSpace(text(prev["role"])), "user") {
			break
		}
		start--
	}
	var out []string
	for i := start; i < len(messages); i++ {
		msg := object(messages[i])
		if msg == nil || !strings.EqualFold(strings.TrimSpace(text(msg["role"])), "user") {
			break
		}
		out = append(out, v5MessageImageURLs(msg["content"])...)
	}
	return out
}

type v5ImageCacheEntry struct {
	id        string
	expiresAt time.Time
}

var v5ImageCache = struct {
	mu      sync.Mutex
	entries map[string]v5ImageCacheEntry
	order   []string
}{entries: map[string]v5ImageCacheEntry{}}

// v5ImageCacheKey 按非空账号 UID 与图片 SHA-256 构造缓存键；缺少 UID 时返回空串跳过缓存，避免跨账号串用资源 ID。
func v5ImageCacheKey(uid string, data []byte) string {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return ""
	}
	sum := sha256.Sum256(data)
	return uid + ":" + hex.EncodeToString(sum[:])
}

func v5ImageCacheGet(key string) string {
	if key == "" {
		return ""
	}
	now := v5ImageNow()
	v5ImageCache.mu.Lock()
	defer v5ImageCache.mu.Unlock()
	ent, ok := v5ImageCache.entries[key]
	if !ok {
		return ""
	}
	if !now.Before(ent.expiresAt) {
		delete(v5ImageCache.entries, key)
		return ""
	}
	return ent.id
}

func v5ImageCachePut(key, id string) {
	if key == "" || id == "" {
		return
	}
	now := v5ImageNow()
	v5ImageCache.mu.Lock()
	defer v5ImageCache.mu.Unlock()
	// 优先清理已过期项，控制顺序表不堆积。
	if len(v5ImageCache.order) > 0 {
		kept := v5ImageCache.order[:0]
		for _, k := range v5ImageCache.order {
			if ent, ok := v5ImageCache.entries[k]; ok && now.Before(ent.expiresAt) {
				kept = append(kept, k)
			} else {
				delete(v5ImageCache.entries, k)
			}
		}
		v5ImageCache.order = kept
	}
	if _, ok := v5ImageCache.entries[key]; !ok {
		v5ImageCache.order = append(v5ImageCache.order, key)
	}
	v5ImageCache.entries[key] = v5ImageCacheEntry{
		id:        id,
		expiresAt: now.Add(traeV5ImageCacheTTL),
	}
	for len(v5ImageCache.order) > traeV5ImageCacheSize {
		oldest := v5ImageCache.order[0]
		v5ImageCache.order = v5ImageCache.order[1:]
		delete(v5ImageCache.entries, oldest)
	}
}

func v5HasControlOrSpace(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// v5BuildUploadPUTURL 校验上游返回的 upload_host 与 store_uri 并构造合法 HTTPS PUT 地址，
// 拒绝非 HTTPS 协议、userinfo@、路径/查询注入与 `..` 穿越段。
func v5BuildUploadPUTURL(rawHost, rawStoreURI string) (string, error) {
	if v5HasControlOrSpace(rawHost) || v5HasControlOrSpace(rawStoreURI) {
		return "", errors.New("malformed upload target")
	}
	host := strings.TrimSpace(rawHost)
	storeURI := strings.TrimSpace(rawStoreURI)
	if host == "" || storeURI == "" {
		return "", errors.New("empty upload target")
	}
	lowerHost := strings.ToLower(host)
	if strings.HasPrefix(lowerHost, "https://") {
		host = host[len("https://"):]
	} else if strings.Contains(host, "://") {
		return "", errors.New("unsupported upload scheme")
	}
	host = strings.TrimRight(host, "/")
	if host == "" || strings.ContainsAny(host, "/?#@") {
		return "", errors.New("invalid upload host")
	}
	parsed, err := url.Parse("https://" + host)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Hostname() == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("invalid upload host URL")
	}
	if strings.ContainsAny(storeURI, "?#\\") {
		return "", errors.New("invalid store_uri")
	}
	cleanStore := strings.TrimLeft(storeURI, "/")
	if cleanStore == "" {
		return "", errors.New("empty store_uri")
	}
	for _, seg := range strings.Split(cleanStore, "/") {
		if seg == ".." {
			return "", errors.New("store_uri traversal rejected")
		}
	}
	return "https://" + parsed.Host + "/" + cleanStore, nil
}

func v5UploadHeaders(c Credential) http.Header {
	h := traeHeaders(c, false)
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json")
	if strings.TrimSpace(c.UID) == "" {
		h.Del("X-Uid")
	}
	h.Set("App-Version", traeVersion)
	h.Set("X-App-Version", traeVersion)
	h.Set("X-Ide-Version", traeVersion)
	h.Set("X-Ide-Version-Code", traeV5VersionCode)
	h.Set("X-App-Version-Code", traeV5VersionCode)
	h.Set("X-Ide-Function", "chat_v3")
	h.Set("X-Request-Id", uuid.NewString())
	h.Set("X-Trae-Request-Id", uuid.NewString())
	return h
}

func v5PropagateUploadErr(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || upstream.IsRouteError(err) {
		return err
	}
	var pe *Error
	if errors.As(err, &pe) {
		return err
	}
	return v5ImageError(v5ImageErrUpload)
}

func (t *Trae) v5UploadImage(ctx context.Context, c Credential, img *v5ImageData) (string, error) {
	if err := checkV5Dispatch(ctx); err != nil {
		return "", err
	}
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileTraeCode)
	target := strings.ReplaceAll(uuid.NewString(), "-", "") + fmt.Sprintf("_%dx%d.trae", img.Width, img.Height)
	upBody, err := json.Marshal(map[string]any{
		"targets":     []any{target},
		"biz_type":    "image",
		"scale_param": map[string]any{"width": img.Width, "height": img.Height},
	})
	if err != nil {
		return "", err
	}
	resp, _, err := requestRaw(ctx, t.HTTP, http.MethodPost, t.v5Base()+traeV5UploadURLPath, upBody, v5UploadHeaders(c))
	if err != nil {
		return "", v5PropagateUploadErr(err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", &Error{
			Status:  resp.StatusCode,
			Code:    http.StatusText(resp.StatusCode),
			Retry:   false,
			Message: "Trae 图片上传鉴权被拒绝，请检查账号凭证状态",
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", v5ImageError(v5ImageErrUpload)
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return "", v5PropagateUploadErr(readErr)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return "", v5ImageError(v5ImageErrUpload)
	}
	storeInfos, _ := root["store_infos"].([]any)
	uploadHosts, _ := root["upload_hosts"].([]any)
	if len(storeInfos) == 0 || len(uploadHosts) == 0 {
		if data := object(root["data"]); data != nil {
			storeInfos, _ = data["store_infos"].([]any)
			uploadHosts, _ = data["upload_hosts"].([]any)
			if text(root["session_key"]) == "" {
				root["session_key"] = data["session_key"]
			}
		}
	}
	if len(storeInfos) == 0 || len(uploadHosts) == 0 {
		return "", v5ImageError(v5ImageErrUpload)
	}
	info := object(storeInfos[0])
	if info == nil {
		return "", v5ImageError(v5ImageErrUpload)
	}
	storeURI := strings.TrimSpace(text(info["store_uri"]))
	putURL, urlErr := v5BuildUploadPUTURL(text(uploadHosts[0]), storeURI)
	if urlErr != nil {
		return "", v5ImageError(v5ImageErrUpload)
	}
	if err := checkV5Dispatch(ctx); err != nil {
		return "", err
	}
	putHeaders := http.Header{}
	putHeaders.Set("Content-Type", img.Mime)
	if auth := text(info["auth"]); auth != "" {
		putHeaders.Set("Authorization", auth)
	}
	putHeaders.Set("Content-CRC32", fmt.Sprintf("%08x", crc32.ChecksumIEEE(img.Bytes)))
	putResp, _, err := requestRaw(ctx, t.HTTP, http.MethodPut, putURL, img.Bytes, putHeaders)
	if err != nil {
		return "", v5PropagateUploadErr(err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(putResp.Body, 64<<10))
	_ = putResp.Body.Close()
	if putResp.StatusCode < 200 || putResp.StatusCode >= 300 {
		return "", v5ImageError(v5ImageErrUpload)
	}
	if sessionKey := strings.TrimSpace(text(root["session_key"])); sessionKey != "" {
		commitBody, _ := json.Marshal(map[string]any{
			"oids":         []any{storeURI},
			"success_oids": []any{storeURI},
			"session_key":  sessionKey,
			"biz_type":     "image",
		})
		if commitResp, _, cerr := requestRaw(ctx, t.HTTP, http.MethodPost, t.v5Base()+traeV5CommitUploadPath, commitBody, v5UploadHeaders(c)); cerr == nil && commitResp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(commitResp.Body, 64<<10))
			_ = commitResp.Body.Close()
		}
	}
	id := strings.TrimSpace(text(info["override_resource_id"]))
	if id == "" {
		id = strings.TrimSpace(text(root["override_resource_id"]))
	}
	if id == "" {
		id = storeURI
	}
	return id, nil
}

func (t *Trae) v5ResolveImageIDs(ctx context.Context, c Credential, urls []string) ([]string, error) {
	imgs, err := v5ParseCurrentTurnImages(urls)
	if err != nil || len(imgs) == 0 {
		return nil, err
	}
	ids := make([]string, 0, len(imgs))
	for _, img := range imgs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := v5ImageCacheKey(c.UID, img.Bytes)
		if id := v5ImageCacheGet(key); id != "" {
			ids = append(ids, id)
			continue
		}
		id, err := t.v5UploadImage(ctx, c, img)
		if err != nil {
			return nil, v5PropagateUploadErr(err)
		}
		v5ImageCachePut(key, id)
		ids = append(ids, id)
	}
	return ids, nil
}
