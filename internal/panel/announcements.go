// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package panel

// 官方公告：后台定时从 GitHub Raw / jsDelivr 镜像读取 main 分支上的 docs/announcements.json，
// 由网关代为请求，前端仅读取本服务接口（受 CSP 限制）。每次只发普通 GET，不携带版本或本机信息；
// 按源地址独立缓存 ETag，主源失败时自动回退备用源。开关是 panel.announcements（经 livecfg 热生效）。

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/announcement"
)

var defaultAnnouncementURLs = []string{
	"https://raw.githubusercontent.com/yreidev/workbuddy2api-panel/main/docs/announcements.json",
	"https://cdn.jsdelivr.net/gh/yreidev/workbuddy2api-panel@main/docs/announcements.json",
}

const (
	announcementInterval    = 15 * time.Minute
	announcementMaxBytes    = 256 << 10
	announcementManualGap   = 15 * time.Second
	maxSeenAnnouncementKeys = 500
	maxAnnouncementETagLen  = 512
	announcementDrainBytes  = 16 << 10
)

var (
	// announcementTimeout 单次拉取单个公告源的超时（测试可调短以验证超时回退）。
	announcementTimeout = 10 * time.Second
	// announcementClient 专用公告拉取客户端：保留默认 Transport 的代理与 DNS 配置，禁止 HTTPS 降级重定向。
	announcementClient = newAnnouncementHTTPClient()

	errAnnouncementTooLarge          = errors.New("公告文件超过 256 KiB")
	errAnnouncementInvalidFormat     = errors.New("公告格式无效")
	errAnnouncementRedirectLimit     = errors.New("重定向次数过多")
	errAnnouncementRedirectDowngrade = errors.New("拒绝从 HTTPS 重定向到非 HTTPS")
)

type announcementHTTPError struct {
	status int
}

func (e announcementHTTPError) Error() string {
	return fmt.Sprintf("HTTP %d", e.status)
}

func newAnnouncementHTTPClient() *http.Client {
	var transport http.RoundTripper
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		// 克隆默认 Transport：保留 ProxyFromEnvironment 与 net.DefaultResolver（兼容 dns_servers 与代理环境变量）。
		transport = dt.Clone()
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errAnnouncementRedirectLimit
			}
			if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
				return errAnnouncementRedirectDowngrade
			}
			return nil
		},
	}
}

// cachedAnnouncement 某个公告源最近一次成功拉取时对应的 ETag 与公告列表。
// 按 URL 独立绑定：主源失败回退备源命中 304 时，恢复的是备源 ETag 对应的那份内容，
// 不会把主源先前写入的条目误当成备源 304 的响应。
type cachedAnnouncement struct {
	etag  string
	items []announcement.Item
}

// announcementState 最近一次公告拉取的状态与缓存。
type announcementState struct {
	mu          sync.Mutex
	inFlight    bool
	seq         uint64
	items       []announcement.Item
	source      string
	cachedByURL map[string]cachedAnnouncement // 按源地址独立保存 ETag 与对应条目
	checkedAt   time.Time                     // 最近一次成功（含 304 命中）
	attempted   time.Time                     // 最近一次尝试（成功或失败）
	err         string                        // 最近一次尝试失败的脱敏分类原因；成功后清空
	failing     bool                          // 日志去重：仅在 ok->failing 时记警告，恢复时记一次提示
	seenKeys    map[string]struct{}
	seenOrder   []string // FIFO 淘汰顺序，限制 seenKeys 不超过 maxSeenAnnouncementKeys
}

// announcementsEnabled 当前是否开启接收官方公告（没有 Live 的测试面板视为关闭）。
func (p *Panel) announcementsEnabled() bool {
	return p.cfg.Live != nil && p.cfg.Live.Load().Announcements
}

// announcementURLs 返回按主备顺序排列的公告源地址。
func (p *Panel) announcementURLs() []string {
	if len(p.cfg.AnnouncementURLs) > 0 {
		return p.cfg.AnnouncementURLs
	}
	return defaultAnnouncementURLs
}

// announcementSourceName 将公告源 URL 映射为简短来源名。
func announcementSourceName(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "custom"
	}
	switch host := strings.ToLower(u.Hostname()); host {
	case "raw.githubusercontent.com":
		return "github"
	case "cdn.jsdelivr.net":
		return "jsdelivr"
	case "":
		return "custom"
	default:
		return host
	}
}

// StartAnnouncementCheck 启动后台公告拉取协程，ctx 结束时退出。
// 若启动时开关已开启则立即拉取一次，之后每分钟检查是否达到 15 分钟周期。
func (p *Panel) StartAnnouncementCheck(ctx context.Context) {
	go p.runAnnouncementCheck(ctx, time.Minute, true)
}

func (p *Panel) runAnnouncementCheck(ctx context.Context, interval time.Duration, immediate bool) {
	if ctx.Err() != nil {
		return
	}
	if immediate && p.announcementsEnabled() {
		p.checkAnnouncements(ctx)
	}
	if ctx.Err() != nil {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		p.ann.mu.Lock()
		due := time.Since(p.ann.attempted) >= announcementInterval
		p.ann.mu.Unlock()
		if due && p.announcementsEnabled() {
			p.checkAnnouncements(ctx)
		}
	}
}

// checkAnnouncements 按主备顺序拉取公告，网络 I/O 期间不持有锁；已有在途请求时直接跳过。
func (p *Panel) checkAnnouncements(ctx context.Context) {
	p.ann.mu.Lock()
	if p.ann.inFlight {
		p.ann.mu.Unlock()
		return
	}
	p.ann.inFlight = true
	p.ann.seq++
	mySeq := p.ann.seq
	prevAttempted := p.ann.attempted
	p.ann.attempted = time.Now()
	p.ann.mu.Unlock()

	p.runAnnouncementFetch(ctx, mySeq, prevAttempted)
}

// runAnnouncementFetch 在已占有 inFlight 与代号 mySeq 的前提下执行拉取；提交前校验代号防止陈旧响应覆盖新状态。
func (p *Panel) runAnnouncementFetch(ctx context.Context, mySeq uint64, prevAttempted time.Time) {
	defer func() {
		p.ann.mu.Lock()
		if p.ann.seq == mySeq {
			p.ann.inFlight = false
		}
		p.ann.mu.Unlock()
	}()

	restoreAttempted := func() {
		p.ann.mu.Lock()
		if p.ann.seq == mySeq {
			p.ann.attempted = prevAttempted
		}
		p.ann.mu.Unlock()
	}

	if ctx.Err() != nil {
		restoreAttempted()
		return
	}

	urls := p.announcementURLs()
	p.ann.mu.Lock()
	cached := make(map[string]cachedAnnouncement, len(p.ann.cachedByURL))
	for k, v := range p.ann.cachedByURL {
		cached[k] = v
	}
	p.ann.mu.Unlock()

	var (
		apiErrs []string
		logErrs []string
	)
	for _, rawURL := range urls {
		if ctx.Err() != nil {
			restoreAttempted()
			return
		}
		if !p.announcementsEnabled() {
			return
		}
		src := announcementSourceName(rawURL)
		prev, hasSourceCache := cached[rawURL]
		items, newETag, notModified, err := fetchAnnouncement(ctx, rawURL, prev.etag, hasSourceCache)
		if err != nil {
			if ctx.Err() != nil {
				restoreAttempted()
				return
			}
			apiErrs = append(apiErrs, fmt.Sprintf("%s: %s", src, classifyAnnouncementError(err)))
			logErrs = append(logErrs, fmt.Sprintf("%s: %v", src, err))
			continue
		}

		if notModified {
			p.ann.mu.Lock()
			if p.ann.seq != mySeq {
				p.ann.mu.Unlock()
				return
			}
			p.ann.items = prev.items
			p.ann.source = src
			p.ann.checkedAt = time.Now()
			p.ann.err = ""
			recovered := p.ann.failing
			p.ann.failing = false
			if newETag != "" && newETag != prev.etag {
				if p.ann.cachedByURL == nil {
					p.ann.cachedByURL = make(map[string]cachedAnnouncement)
				}
				p.ann.cachedByURL[rawURL] = cachedAnnouncement{etag: newETag, items: prev.items}
			}
			p.ann.mu.Unlock()
			if recovered {
				log.Printf("[announcement] 公告拉取已恢复（来源：%s）", src)
			}
			return
		}

		p.ann.mu.Lock()
		if p.ann.seq != mySeq {
			p.ann.mu.Unlock()
			return
		}
		p.ann.items = items
		p.ann.source = src
		p.ann.checkedAt = time.Now()
		p.ann.err = ""
		recovered := p.ann.failing
		p.ann.failing = false
		if p.ann.cachedByURL == nil {
			p.ann.cachedByURL = make(map[string]cachedAnnouncement)
		}
		if newETag != "" {
			p.ann.cachedByURL[rawURL] = cachedAnnouncement{etag: newETag, items: items}
		} else {
			delete(p.ann.cachedByURL, rawURL)
		}
		var newKeys []string
		if len(items) > 0 {
			if p.ann.seenKeys == nil {
				p.ann.seenKeys = make(map[string]struct{}, len(items))
			}
			for _, it := range items {
				k := it.Key()
				if _, ok := p.ann.seenKeys[k]; ok {
					continue
				}
				if len(p.ann.seenOrder) >= maxSeenAnnouncementKeys {
					delete(p.ann.seenKeys, p.ann.seenOrder[0])
					copy(p.ann.seenOrder, p.ann.seenOrder[1:])
					p.ann.seenOrder[len(p.ann.seenOrder)-1] = k
				} else {
					p.ann.seenOrder = append(p.ann.seenOrder, k)
				}
				p.ann.seenKeys[k] = struct{}{}
				newKeys = append(newKeys, k)
			}
		}
		p.ann.mu.Unlock()

		if recovered {
			log.Printf("[announcement] 公告拉取已恢复（来源：%s）", src)
		}
		if len(newKeys) > 0 {
			log.Printf("[announcement] 收到 %d 条新公告：%s", len(newKeys), summarizeAnnouncementKeys(newKeys))
		}
		return
	}

	if ctx.Err() != nil {
		restoreAttempted()
		return
	}
	if !p.announcementsEnabled() {
		return
	}
	errMsg := strings.Join(apiErrs, "；")
	if errMsg == "" {
		errMsg = "未配置公告源"
	}
	logMsg := strings.Join(logErrs, "；")
	if logMsg == "" {
		logMsg = errMsg
	}
	p.ann.mu.Lock()
	if p.ann.seq != mySeq {
		p.ann.mu.Unlock()
		return
	}
	p.ann.err = errMsg
	shouldLog := !p.ann.failing
	p.ann.failing = true
	p.ann.mu.Unlock()

	if shouldLog {
		log.Printf("[announcement] 拉取公告失败：%s（%d 分钟后再试）", logMsg, int(announcementInterval/time.Minute))
	}
}

// sanitizeETag 校验并清理 ETag：去除首尾空白，丢弃超长或含非可打印 ASCII 字符的值。
func sanitizeETag(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > maxAnnouncementETagLen {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return ""
		}
	}
	return s
}

// classifyAnnouncementError 将底层拉取错误收敛为粗粒度类别，避免在 API 响应里泄露代理、DNS 或重定向细节。
func classifyAnnouncementError(err error) string {
	var httpErr announcementHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Error()
	}
	if errors.Is(err, errAnnouncementTooLarge) {
		return errAnnouncementTooLarge.Error()
	}
	if errors.Is(err, errAnnouncementInvalidFormat) {
		return errAnnouncementInvalidFormat.Error()
	}
	if errors.Is(err, errAnnouncementRedirectLimit) || errors.Is(err, errAnnouncementRedirectDowngrade) {
		return "重定向被拒绝"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "请求超时"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "请求超时"
	}
	var (
		certUnknown x509.UnknownAuthorityError
		certInvalid x509.CertificateInvalidError
		hostErr     x509.HostnameError
		sysRootsErr x509.SystemRootsError
		recordErr   tls.RecordHeaderError
	)
	if errors.As(err, &certUnknown) || errors.As(err, &certInvalid) || errors.As(err, &hostErr) ||
		errors.As(err, &sysRootsErr) || errors.As(err, &recordErr) {
		return "TLS 握手失败"
	}
	low := strings.ToLower(err.Error())
	if strings.Contains(low, "tls:") || strings.Contains(low, "x509:") {
		return "TLS 握手失败"
	}
	var (
		dnsErr *net.DNSError
		opErr  *net.OpError
	)
	if errors.As(err, &dnsErr) || errors.As(err, &opErr) {
		return "DNS 或连接失败"
	}
	return "请求失败"
}

// fetchAnnouncement GET 单个公告源地址，不携带版本或任何本机信息。
func fetchAnnouncement(ctx context.Context, rawURL, etag string, hasCached bool) ([]announcement.Item, string, bool, error) {
	reqCtx, cancel := context.WithTimeout(ctx, announcementTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", false, err
	}
	if hasCached && etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := announcementClient.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		if hasCached {
			return nil, sanitizeETag(resp.Header.Get("ETag")), true, nil
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, announcementDrainBytes))
		return nil, "", false, announcementHTTPError{status: resp.StatusCode}
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, announcementDrainBytes))
		return nil, "", false, announcementHTTPError{status: resp.StatusCode}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, announcementMaxBytes+1))
	if err != nil {
		return nil, "", false, err
	}
	if len(body) > announcementMaxBytes {
		return nil, "", false, errAnnouncementTooLarge
	}
	items, err := announcement.Parse(body)
	if err != nil {
		return nil, "", false, fmt.Errorf("%w: %v", errAnnouncementInvalidFormat, err)
	}
	return items, sanitizeETag(resp.Header.Get("ETag")), false, nil
}

// summarizeAnnouncementKeys 截断过长的公告键列表，避免日志刷屏。
func summarizeAnnouncementKeys(keys []string) string {
	const maxShow = 5
	if len(keys) <= maxShow {
		return strings.Join(keys, ", ")
	}
	return strings.Join(keys[:maxShow], ", ") + fmt.Sprintf(" 等 %d 条", len(keys))
}

// announcementsResp GET /panel/api/announcements 的返回。
type announcementsResp struct {
	Enabled    bool                `json:"enabled"`
	Items      []announcement.Item `json:"items"`
	Source     string              `json:"source,omitempty"`
	CheckedAt  *time.Time          `json:"checked_at,omitempty"`
	CheckError string              `json:"check_error,omitempty"`
}

// announcements 返回当前对本机版本与更新通道生效的官方公告列表。
func (p *Panel) announcements(w http.ResponseWriter, _ *http.Request) {
	if !p.announcementsEnabled() {
		writeJSON(w, http.StatusOK, announcementsResp{
			Enabled: false,
			Items:   []announcement.Item{},
		})
		return
	}

	p.ann.mu.Lock()
	raw := p.ann.items
	source := p.ann.source
	checkedAt := p.ann.checkedAt
	checkErr := p.ann.err
	p.ann.mu.Unlock()

	filtered := announcement.Filter(raw, time.Now(), p.cfg.Version, p.updateChannel())
	items := make([]announcement.Item, len(filtered))
	for i, it := range filtered {
		// 剥离内部投放条件，避免在接口响应中暴露 target 元数据。
		it.Target = nil
		items[i] = it
	}
	out := announcementsResp{
		Enabled:    true,
		Items:      items,
		Source:     source,
		CheckError: checkErr,
	}
	if !checkedAt.IsZero() {
		out.CheckedAt = &checkedAt
	}
	writeJSON(w, http.StatusOK, out)
}

// announcementsCheck 面板「立即刷新」公告：节流 15 秒或已有在途拉取时直接返回当前缓存结果。
func (p *Panel) announcementsCheck(w http.ResponseWriter, r *http.Request) {
	if !p.announcementsEnabled() {
		writeErr(w, http.StatusBadRequest, "官方公告已关闭，请先在配置页打开「接收官方公告」")
		return
	}
	p.ann.mu.Lock()
	recent := !p.ann.attempted.IsZero() && time.Since(p.ann.attempted) < announcementManualGap
	busy := p.ann.inFlight
	var (
		mySeq         uint64
		prevAttempted time.Time
		shouldFetch   bool
	)
	if !recent && !busy {
		p.ann.inFlight = true
		p.ann.seq++
		mySeq = p.ann.seq
		prevAttempted = p.ann.attempted
		p.ann.attempted = time.Now()
		shouldFetch = true
	}
	p.ann.mu.Unlock()
	if shouldFetch {
		p.runAnnouncementFetch(r.Context(), mySeq, prevAttempted)
	}
	p.announcements(w, r)
}
