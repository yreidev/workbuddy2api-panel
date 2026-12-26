// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package panel

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/announcement"
	"github.com/yreidev/workbuddy2api-panel/internal/livecfg"
)

const testAnnouncementsFeedV1 = `{
  "schema_version": 1,
  "announcements": [
    {
      "id": "ann-v1",
      "revision": 1,
      "title": "稳定公告",
      "level": "info",
      "summary": "所有人可见"
    }
  ]
}`

const testAnnouncementsFeedV2 = `{
  "schema_version": 1,
  "announcements": [
    {
      "id": "ann-v1",
      "revision": 2,
      "title": "稳定公告修订",
      "level": "warning",
      "summary": "修订版"
    },
    {
      "id": "ann-new",
      "revision": 1,
      "title": "新公告",
      "level": "info"
    }
  ]
}`

const testAnnouncementsFeedFiltered = `{
  "schema_version": 1,
  "announcements": [
    {
      "id": "stable-only",
      "revision": 1,
      "title": "正式版提示",
      "level": "info",
      "target": {
        "min_version": "1.0.0",
        "max_version": "1.5.0",
        "channels": ["stable"]
      }
    },
    {
      "id": "pre-only",
      "revision": 1,
      "title": "预发布提示",
      "level": "warning",
      "target": {
        "min_version": "1.2.0",
        "channels": ["prerelease"]
      }
    },
    {
      "id": "future-ver",
      "revision": 1,
      "title": "仅高版本",
      "level": "info",
      "target": {
        "min_version": "2.0.0"
      }
    }
  ]
}`

func getAnnouncements(t *testing.T, p *Panel) (announcementsResp, string) {
	t.Helper()
	rr := httptest.NewRecorder()
	p.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/panel/api/announcements", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("announcements status=%d body=%s", rr.Code, rr.Body.String())
	}
	var out announcementsResp
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode announcements: %v", err)
	}
	return out, rr.Body.String()
}

func TestAnnouncementSourceName(t *testing.T) {
	cases := []struct {
		rawURL string
		want   string
	}{
		{"https://raw.githubusercontent.com/yreidev/workbuddy2api-panel/main/docs/announcements.json", "github"},
		{"https://cdn.jsdelivr.net/gh/yreidev/workbuddy2api-panel@main/docs/announcements.json", "jsdelivr"},
		{"http://127.0.0.1:8080/announcements.json", "127.0.0.1"},
		{"://bad-url", "custom"},
		{"/relative/path.json", "custom"},
	}
	for _, c := range cases {
		if got := announcementSourceName(c.rawURL); got != c.want {
			t.Errorf("announcementSourceName(%q)=%q want %q", c.rawURL, got, c.want)
		}
	}
}

func TestAnnouncementsPrimaryETagAndNotModified(t *testing.T) {
	var hits atomic.Int32
	var lastIfNoneMatch atomic.Value
	var lastQuery atomic.Value
	var mode atomic.Int32 // 0=200 v1 with etag, 1=304, 2=200 v2 without etag
	mode.Store(0)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		lastIfNoneMatch.Store(r.Header.Get("If-None-Match"))
		lastQuery.Store(r.URL.RawQuery)
		switch mode.Load() {
		case 0:
			w.Header().Set("ETag", `"etag-v1"`)
			_, _ = w.Write([]byte(testAnnouncementsFeedV1))
		case 1:
			if r.Header.Get("If-None-Match") == `"etag-v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		case 2:
			_, _ = w.Write([]byte(testAnnouncementsFeedV2))
		}
	}))
	defer srv.Close()

	live := livecfg.New(livecfg.Snapshot{Announcements: true})
	p := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             live,
	})

	// 首次拉取：不带 If-None-Match 或查询参数
	p.checkAnnouncements(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("hits=%d want 1", hits.Load())
	}
	if inm := lastIfNoneMatch.Load().(string); inm != "" {
		t.Fatalf("first request If-None-Match=%q want empty", inm)
	}
	if q := lastQuery.Load().(string); q != "" {
		t.Fatalf("query=%q want empty", q)
	}
	got, _ := getAnnouncements(t, p)
	if !got.Enabled || len(got.Items) != 1 || got.Items[0].ID != "ann-v1" || got.Source != "127.0.0.1" || got.CheckedAt == nil || got.CheckError != "" {
		t.Fatalf("after first fetch = %+v", got)
	}
	firstChecked := *got.CheckedAt

	// 第二次拉取：携带 ETag 命中 304，保留缓存条目并刷新 checked_at
	time.Sleep(10 * time.Millisecond)
	mode.Store(1)
	p.checkAnnouncements(context.Background())
	if hits.Load() != 2 {
		t.Fatalf("hits=%d want 2", hits.Load())
	}
	got, _ = getAnnouncements(t, p)
	if len(got.Items) != 1 || got.Items[0].ID != "ann-v1" || got.CheckError != "" || got.CheckedAt == nil {
		t.Fatalf("after 304 = %+v", got)
	}
	if !got.CheckedAt.After(firstChecked) {
		t.Fatalf("checked_at did not advance: first=%v after=%v", firstChecked, *got.CheckedAt)
	}

	// 第三次拉取：返回 200 且无 ETag，应更新内容并清除旧 ETag
	mode.Store(2)
	p.checkAnnouncements(context.Background())
	got, _ = getAnnouncements(t, p)
	if len(got.Items) != 2 || got.Items[0].Revision != 2 {
		t.Fatalf("after v2 without etag = %+v", got)
	}
	p.checkAnnouncements(context.Background())
	if inm := lastIfNoneMatch.Load().(string); inm != "" {
		t.Fatalf("after etag cleared, next If-None-Match=%q want empty", inm)
	}
}

func TestAnnouncementsFallbackOnErrors(t *testing.T) {
	oldTimeout := announcementTimeout
	announcementTimeout = 60 * time.Millisecond
	t.Cleanup(func() { announcementTimeout = oldTimeout })

	var mode atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0: // 500
			w.WriteHeader(http.StatusInternalServerError)
		case 1: // 超时
			select {
			case <-time.After(300 * time.Millisecond):
			case <-r.Context().Done():
			}
		case 2: // 非法 JSON
			_, _ = w.Write([]byte("{not json"))
		case 3: // 超过 256 KiB
			_, _ = w.Write([]byte(strings.Repeat("x", announcementMaxBytes+1)))
		case 4: // 尚无缓存时返回意外 304
			w.WriteHeader(http.StatusNotModified)
		}
	}))
	defer primary.Close()

	var secHits atomic.Int32
	secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secHits.Add(1)
		w.Header().Set("ETag", `"sec-etag"`)
		_, _ = w.Write([]byte(testAnnouncementsFeedV1))
	}))
	defer secondary.Close()

	for _, tc := range []struct {
		name string
		mode int32
	}{
		{"primary_500", 0},
		{"primary_timeout", 1},
		{"primary_invalid_json", 2},
		{"primary_oversize", 3},
		{"primary_unexpected_304", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode.Store(tc.mode)
			before := secHits.Load()
			p := New(Config{
				Version:          "1.2.0",
				AnnouncementURLs: []string{primary.URL, secondary.URL},
				Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
			})
			p.checkAnnouncements(context.Background())
			if secHits.Load() != before+1 {
				t.Fatalf("expected fallback hit: before=%d after=%d", before, secHits.Load())
			}
			got, _ := getAnnouncements(t, p)
			if len(got.Items) != 1 || got.Items[0].ID != "ann-v1" || got.CheckError != "" || got.CheckedAt == nil {
				t.Fatalf("fallback result = %+v", got)
			}
		})
	}
}

func TestAnnouncementsIndependentETagPerSource(t *testing.T) {
	var priMode atomic.Int32 // 0=500, 1=200 with pri-etag, 2=500
	var priSeenETag atomic.Value
	priSeenETag.Store("")
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		priSeenETag.Store(r.Header.Get("If-None-Match"))
		switch priMode.Load() {
		case 1:
			w.Header().Set("ETag", `"pri-etag"`)
			_, _ = w.Write([]byte(testAnnouncementsFeedV2))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer primary.Close()

	var secSeenETag atomic.Value
	secSeenETag.Store("")
	var secReturn304 atomic.Bool
	secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secSeenETag.Store(r.Header.Get("If-None-Match"))
		if secReturn304.Load() {
			if r.Header.Get("If-None-Match") == `"sec-etag"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("ETag", `"sec-etag"`)
		_, _ = w.Write([]byte(testAnnouncementsFeedV1))
	}))
	defer secondary.Close()

	p := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{primary.URL, secondary.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})

	// 1) 主源 500，备源返回 200 并种下 sec-etag
	priMode.Store(0)
	p.checkAnnouncements(context.Background())
	if got, _ := getAnnouncements(t, p); len(got.Items) != 1 || got.Items[0].ID != "ann-v1" {
		t.Fatalf("step1 = %+v", got)
	}

	// 2) 主源恢复 200：不能携带备源的 sec-etag
	priMode.Store(1)
	p.checkAnnouncements(context.Background())
	if got := priSeenETag.Load().(string); got != "" {
		t.Fatalf("primary received secondary etag %q", got)
	}
	if got, _ := getAnnouncements(t, p); len(got.Items) != 2 {
		t.Fatalf("step2 = %+v", got)
	}

	// 3) 主源再次失败（收到自己的 pri-etag），回退备源时应只带 sec-etag 并命中 304
	priMode.Store(2)
	secReturn304.Store(true)
	p.checkAnnouncements(context.Background())
	if got := priSeenETag.Load().(string); got != `"pri-etag"` {
		t.Fatalf("primary If-None-Match=%q want %q", got, `"pri-etag"`)
	}
	if got := secSeenETag.Load().(string); got != `"sec-etag"` {
		t.Fatalf("secondary If-None-Match=%q want %q", got, `"sec-etag"`)
	}
	if got, _ := getAnnouncements(t, p); got.CheckError != "" || len(got.Items) != 1 || got.Items[0].ID != "ann-v1" || got.Items[0].Revision != 1 {
		t.Fatalf("step3 should restore secondary cached feed for sec-etag, got %+v", got)
	}
}

func TestAnnouncementsAllFailKeepsCacheAndDedupLogs(t *testing.T) {
	var logBuf bytes.Buffer
	oldWriter := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(oldWriter) })

	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(testAnnouncementsFeedV1))
	}))
	defer srv.Close()

	p := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})

	// 首次成功，记录一次新公告日志
	p.checkAnnouncements(context.Background())
	// 连续两次失败：保留缓存，只记一次失败日志
	fail.Store(true)
	p.checkAnnouncements(context.Background())
	p.checkAnnouncements(context.Background())
	got, _ := getAnnouncements(t, p)
	if len(got.Items) != 1 || got.Items[0].ID != "ann-v1" || got.CheckError == "" || !strings.Contains(got.CheckError, "HTTP 502") {
		t.Fatalf("after failures = %+v", got)
	}
	// 恢复成功：记录恢复日志，且同一 id@revision 不重复记录新公告
	fail.Store(false)
	p.checkAnnouncements(context.Background())
	got, _ = getAnnouncements(t, p)
	if got.CheckError != "" || len(got.Items) != 1 {
		t.Fatalf("after recovery = %+v", got)
	}

	logs := logBuf.String()
	if gotCount := strings.Count(logs, "拉取公告失败"); gotCount != 1 {
		t.Fatalf("failure log count=%d want 1; logs:\n%s", gotCount, logs)
	}
	if gotCount := strings.Count(logs, "公告拉取已恢复"); gotCount != 1 {
		t.Fatalf("recovery log count=%d want 1; logs:\n%s", gotCount, logs)
	}
	if gotCount := strings.Count(logs, "收到 1 条新公告：ann-v1@1"); gotCount != 1 {
		t.Fatalf("new announcement log count=%d want 1; logs:\n%s", gotCount, logs)
	}
}

func TestAnnouncementsDisabledAndManualThrottle(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(testAnnouncementsFeedV1))
	}))
	defer srv.Close()

	live := livecfg.New(livecfg.Snapshot{Announcements: false})
	p := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             live,
	})

	// 关闭时返回 enabled=false 且 items=[]（非 null）
	got, raw := getAnnouncements(t, p)
	if got.Enabled || got.Items == nil || len(got.Items) != 0 || !strings.Contains(raw, `"items":[]`) {
		t.Fatalf("disabled resp = %s", raw)
	}
	// 关闭时手动刷新返回 400 且不请求远端
	if rr := postJSON(t, p, "/panel/api/announcements/check", ""); rr.Code != http.StatusBadRequest {
		t.Fatalf("disabled check status=%d want 400", rr.Code)
	}
	if hits.Load() != 0 {
		t.Fatalf("hits=%d want 0 while disabled", hits.Load())
	}

	// 开启后手动刷新：15 秒内连续两次只打上游一次
	live.Store(livecfg.Snapshot{Announcements: true})
	rr1 := postJSON(t, p, "/panel/api/announcements/check", "")
	if rr1.Code != http.StatusOK {
		t.Fatalf("first check status=%d body=%s", rr1.Code, rr1.Body.String())
	}
	rr2 := postJSON(t, p, "/panel/api/announcements/check", "")
	if rr2.Code != http.StatusOK {
		t.Fatalf("second check status=%d body=%s", rr2.Code, rr2.Body.String())
	}
	if hits.Load() != 1 {
		t.Fatalf("manual throttle hits=%d want 1", hits.Load())
	}
}

func TestAnnouncementsFilterByVersionAndChannel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(testAnnouncementsFeedFiltered))
	}))
	defer srv.Close()

	live := livecfg.New(livecfg.Snapshot{Announcements: true, UpdateChannel: livecfg.UpdateChannelStable})
	p := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             live,
	})
	p.checkAnnouncements(context.Background())

	got, raw := getAnnouncements(t, p)
	if len(got.Items) != 1 || got.Items[0].ID != "stable-only" || got.Items[0].Target != nil || strings.Contains(raw, `"target"`) {
		t.Fatalf("stable 1.2.0 items=%+v raw=%s", got.Items, raw)
	}

	// 热切到 prerelease 通道立即生效，无需重拉远端（证明内部缓存未被剥离 target）
	live.Store(livecfg.Snapshot{Announcements: true, UpdateChannel: livecfg.UpdateChannelPrerelease})
	got, raw = getAnnouncements(t, p)
	if len(got.Items) != 1 || got.Items[0].ID != "pre-only" || got.Items[0].Target != nil || strings.Contains(raw, `"target"`) {
		t.Fatalf("prerelease 1.2.0 items=%+v raw=%s", got.Items, raw)
	}
}

func TestAnnouncementsEmptyFeedCachedAnd304(t *testing.T) {
	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode.Load() == 0 {
			w.Header().Set("ETag", `"empty-v1"`)
			_, _ = w.Write([]byte(`{"schema_version":1,"announcements":[]}`))
			return
		}
		if r.Header.Get("If-None-Match") == `"empty-v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	p := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})
	p.checkAnnouncements(context.Background())
	got, raw := getAnnouncements(t, p)
	if !got.Enabled || got.Items == nil || len(got.Items) != 0 || !strings.Contains(raw, `"items":[]`) || got.CheckedAt == nil {
		t.Fatalf("empty feed = %s", raw)
	}
	mode.Store(1)
	p.checkAnnouncements(context.Background())
	got, _ = getAnnouncements(t, p)
	if got.CheckError != "" || got.CheckedAt == nil || len(got.Items) != 0 {
		t.Fatalf("empty feed after 304 = %+v", got)
	}
}

func TestRunAnnouncementCheckImmediateAndCancel(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(testAnnouncementsFeedV1))
	}))
	defer srv.Close()

	// 1) 关闭时不拉取，ctx 取消后迅速退出
	disabled := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: false}),
	})
	ctx1, cancel1 := context.WithCancel(context.Background())
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		disabled.runAnnouncementCheck(ctx1, 10*time.Millisecond, true)
	}()
	time.Sleep(40 * time.Millisecond)
	cancel1()
	select {
	case <-done1:
	case <-time.After(time.Second):
		t.Fatal("disabled runAnnouncementCheck did not exit after cancel")
	}
	if hits.Load() != 0 {
		t.Fatalf("disabled ticker hits=%d want 0", hits.Load())
	}

	// 2) 开启时立即拉取一次，并在 ctx 取消后退出
	enabled := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		enabled.runAnnouncementCheck(ctx2, 20*time.Millisecond, true)
	}()
	deadline := time.Now().Add(time.Second)
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel2()
	select {
	case <-done2:
	case <-time.After(time.Second):
		t.Fatal("enabled runAnnouncementCheck did not exit after cancel")
	}
	if hits.Load() != 1 {
		t.Fatalf("enabled immediate hits=%d want 1", hits.Load())
	}
}

func TestAnnouncementsConcurrentInFlightAndGenerationGuard(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			close(started)
			<-release
		}
		_, _ = w.Write([]byte(testAnnouncementsFeedV1))
	}))
	defer srv.Close()

	p := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})

	// 1) 慢拉取在途时，并发手动刷新与后台拉取均应直接跳过，只发一次上游请求。
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		rr := httptest.NewRecorder()
		p.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/panel/api/announcements/check", nil))
		if rr.Code != http.StatusOK {
			t.Errorf("first check status=%d body=%s", rr.Code, rr.Body.String())
		}
	}()
	<-started

	// 在途期间模拟一次并发手动刷新与后台拉取
	rrConcurrent := postJSON(t, p, "/panel/api/announcements/check", "")
	if rrConcurrent.Code != http.StatusOK {
		t.Fatalf("concurrent check status=%d body=%s", rrConcurrent.Code, rrConcurrent.Body.String())
	}
	p.checkAnnouncements(context.Background())

	if got := hits.Load(); got != 1 {
		t.Fatalf("in-flight overlap hits=%d want 1", got)
	}

	// 2) 模拟代号推进并写入新状态，随后放行陈旧拉取，确认其不能覆盖新状态或误清 inFlight。
	newer := []announcement.Item{{ID: "newer", Revision: 1, Title: "新状态", Level: announcement.LevelInfo}}
	p.ann.mu.Lock()
	p.ann.seq++
	p.ann.items = newer
	p.ann.source = "newer"
	p.ann.inFlight = true
	p.ann.mu.Unlock()

	close(release)
	wg.Wait()

	p.ann.mu.Lock()
	stillInFlight := p.ann.inFlight
	curSource := p.ann.source
	curItems := append([]announcement.Item(nil), p.ann.items...)
	p.ann.inFlight = false
	p.ann.mu.Unlock()

	if !stillInFlight {
		t.Fatal("stale fetch cleared newer generation inFlight flag")
	}
	if curSource != "newer" || len(curItems) != 1 || curItems[0].ID != "newer" {
		t.Fatalf("stale fetch overwrote newer state: source=%q items=%+v", curSource, curItems)
	}
}

func TestAnnouncementsManualCancelRestoresAttempted(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(testAnnouncementsFeedV1))
	}))
	defer srv.Close()

	p := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/panel/api/announcements/check", nil).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		rr := httptest.NewRecorder()
		p.ServeHTTP(rr, req)
	}()

	deadline := time.Now().Add(time.Second)
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("canceled manual check did not return")
	}

	p.ann.mu.Lock()
	restored := p.ann.attempted.IsZero()
	busy := p.ann.inFlight
	p.ann.mu.Unlock()
	if !restored || busy {
		t.Fatalf("after cancel: attempted.IsZero()=%v inFlight=%v want true/false", restored, busy)
	}

	// 取消回退 attempted 后，立即重试应能正常命中上游。
	rr2 := postJSON(t, p, "/panel/api/announcements/check", "")
	if rr2.Code != http.StatusOK {
		t.Fatalf("retry status=%d body=%s", rr2.Code, rr2.Body.String())
	}
	if hits.Load() != 2 {
		t.Fatalf("retry hits=%d want 2", hits.Load())
	}
}

func TestAnnouncementRedirectPolicyAndErrorClassification(t *testing.T) {
	httpsReq := httptest.NewRequest(http.MethodGet, "https://example.com/a.json", nil)
	httpReq := httptest.NewRequest(http.MethodGet, "http://example.com/a.json", nil)
	httpsNext := httptest.NewRequest(http.MethodGet, "https://cdn.example.com/a.json", nil)
	httpNext := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/b.json", nil)

	if err := announcementClient.CheckRedirect(httpReq, []*http.Request{httpsReq}); !errors.Is(err, errAnnouncementRedirectDowngrade) {
		t.Fatalf("https->http err=%v want downgrade error", err)
	}
	if err := announcementClient.CheckRedirect(httpsNext, []*http.Request{httpsReq}); err != nil {
		t.Fatalf("https->https unexpected err=%v", err)
	}
	if err := announcementClient.CheckRedirect(httpNext, []*http.Request{httpReq}); err != nil {
		t.Fatalf("http->http unexpected err=%v", err)
	}
	via10 := make([]*http.Request, 10)
	for i := range via10 {
		via10[i] = httpsReq
	}
	if err := announcementClient.CheckRedirect(httpsNext, via10); !errors.Is(err, errAnnouncementRedirectLimit) {
		t.Fatalf("len(via)=10 err=%v want limit error", err)
	}

	cases := []struct {
		err  error
		want string
	}{
		{announcementHTTPError{status: 502}, "HTTP 502"},
		{errAnnouncementTooLarge, "公告文件超过 256 KiB"},
		{fmt.Errorf("%w: bad schema", errAnnouncementInvalidFormat), "公告格式无效"},
		{errAnnouncementRedirectDowngrade, "重定向被拒绝"},
		{errAnnouncementRedirectLimit, "重定向被拒绝"},
		{context.DeadlineExceeded, "请求超时"},
		{x509.UnknownAuthorityError{}, "TLS 握手失败"},
		{&net.DNSError{Err: "secret-internal-dns", Name: "internal.corp"}, "DNS 或连接失败"},
		{errors.New("proxy http://user:pass@10.0.0.1:8080 failed"), "请求失败"},
	}
	for _, tc := range cases {
		if got := classifyAnnouncementError(tc.err); got != tc.want {
			t.Errorf("classifyAnnouncementError(%v)=%q want %q", tc.err, got, tc.want)
		}
	}

	if got := sanitizeETag(`  "abc-123"  `); got != `"abc-123"` {
		t.Fatalf("sanitizeETag valid=%q", got)
	}
	if got := sanitizeETag(strings.Repeat("a", maxAnnouncementETagLen+1)); got != "" {
		t.Fatalf("sanitizeETag oversize=%q want empty", got)
	}
	if got := sanitizeETag("\"bad\r\nheader\""); got != "" {
		t.Fatalf("sanitizeETag ctrl=%q want empty", got)
	}
	if got := sanitizeETag("\"非ASCII\""); got != "" {
		t.Fatalf("sanitizeETag non-ascii=%q want empty", got)
	}
}

func TestAnnouncementsSeenKeysEvictionSummarizeAndRevisionLog(t *testing.T) {
	var logBuf bytes.Buffer
	oldWriter := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(oldWriter) })

	var mode atomic.Int32
	var batchIdx atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0:
			// 单份公告源受 MaxAnnouncements=100 限制，分批投递累计 501 条唯一公告以触发 500 上限淘汰。
			start := int(batchIdx.Load()) * announcement.MaxAnnouncements
			count := announcement.MaxAnnouncements
			if start >= maxSeenAnnouncementKeys {
				count = 1
			}
			items := make([]announcement.Item, 0, count)
			for i := 0; i < count; i++ {
				items = append(items, announcement.Item{
					ID:       fmt.Sprintf("ann-%03d", start+i),
					Revision: 1,
					Title:    "测试公告",
					Level:    announcement.LevelInfo,
				})
			}
			b, _ := json.Marshal(announcement.Feed{SchemaVersion: 1, Announcements: items})
			_, _ = w.Write(b)
		case 1:
			_, _ = w.Write([]byte(testAnnouncementsFeedV1))
		case 2:
			_, _ = w.Write([]byte(testAnnouncementsFeedV2))
		}
	}))
	defer srv.Close()

	p := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})

	// 1) 分批写入 501 条唯一公告：seenKeys 与 seenOrder 应限制在 500 条并按 FIFO 淘汰最旧键。
	for b := 0; b <= maxSeenAnnouncementKeys/announcement.MaxAnnouncements; b++ {
		batchIdx.Store(int32(b))
		p.checkAnnouncements(context.Background())
	}
	p.ann.mu.Lock()
	gotLen := len(p.ann.seenKeys)
	gotOrderLen := len(p.ann.seenOrder)
	_, hasOldest := p.ann.seenKeys["ann-000@1"]
	_, hasNewest := p.ann.seenKeys[fmt.Sprintf("ann-%03d@1", maxSeenAnnouncementKeys)]
	p.ann.mu.Unlock()
	if gotLen != maxSeenAnnouncementKeys || gotOrderLen != maxSeenAnnouncementKeys || hasOldest || !hasNewest {
		t.Fatalf("seenKeys eviction wrong: len=%d orderLen=%d hasOldest=%v hasNewest=%v", gotLen, gotOrderLen, hasOldest, hasNewest)
	}

	// 2) summarizeAnnouncementKeys 截断超过 5 条的列表。
	if got := summarizeAnnouncementKeys([]string{"a", "b", "c", "d", "e"}); got != "a, b, c, d, e" {
		t.Fatalf("summarize 5 = %q", got)
	}
	if got := summarizeAnnouncementKeys([]string{"a", "b", "c", "d", "e", "f"}); got != "a, b, c, d, e 等 6 条" {
		t.Fatalf("summarize 6 = %q", got)
	}

	// 3) 同一公告修订号提升（ann-v1@1 -> ann-v1@2）应再次记录新公告日志。
	mode.Store(1)
	p.checkAnnouncements(context.Background())
	mode.Store(2)
	p.checkAnnouncements(context.Background())

	logs := logBuf.String()
	if !strings.Contains(logs, "收到 1 条新公告：ann-v1@1") {
		t.Fatalf("missing ann-v1@1 log:\n%s", logs)
	}
	if !strings.Contains(logs, "ann-v1@2") {
		t.Fatalf("missing ann-v1@2 revision bump log:\n%s", logs)
	}
}

func TestAnnouncements304RecoveryAndETagRotation(t *testing.T) {
	var logBuf bytes.Buffer
	oldWriter := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(oldWriter) })

	var mode atomic.Int32
	var lastIfNoneMatch atomic.Value
	lastIfNoneMatch.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastIfNoneMatch.Store(r.Header.Get("If-None-Match"))
		switch mode.Load() {
		case 0:
			w.Header().Set("ETag", `"etag-1"`)
			_, _ = w.Write([]byte(testAnnouncementsFeedV1))
		case 1:
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("bad gateway body"))
		case 2:
			if r.Header.Get("If-None-Match") == `"etag-1"` {
				w.Header().Set("ETag", `"etag-2"`)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		case 3:
			if r.Header.Get("If-None-Match") == `"etag-2"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	p := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})

	p.checkAnnouncements(context.Background())
	mode.Store(1)
	p.checkAnnouncements(context.Background())
	if got, _ := getAnnouncements(t, p); got.CheckError == "" {
		t.Fatalf("expected failure error after 502, got %+v", got)
	}

	// 304 恢复并轮换 ETag 为 etag-2
	mode.Store(2)
	p.checkAnnouncements(context.Background())
	if got, _ := getAnnouncements(t, p); got.CheckError != "" || len(got.Items) != 1 || got.Items[0].ID != "ann-v1" {
		t.Fatalf("expected recovery via 304, got %+v", got)
	}
	if !strings.Contains(logBuf.String(), "公告拉取已恢复") {
		t.Fatalf("missing recovery log:\n%s", logBuf.String())
	}

	// 下一次请求应携带轮换后的 etag-2
	mode.Store(3)
	p.checkAnnouncements(context.Background())
	if got := lastIfNoneMatch.Load().(string); got != `"etag-2"` {
		t.Fatalf("next If-None-Match=%q want %q", got, `"etag-2"`)
	}
}

func TestAnnouncementsSchemaMismatchAndExactSizeLimit(t *testing.T) {
	// 1) schema_version 不匹配时主源失败并回退备源；单独请求主源时返回粗粒度错误「公告格式无效」。
	badSchema := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schema_version":99,"announcements":[]}`))
	}))
	defer badSchema.Close()

	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(testAnnouncementsFeedV1))
	}))
	defer good.Close()

	pFallback := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{badSchema.URL, good.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})
	pFallback.checkAnnouncements(context.Background())
	if got, _ := getAnnouncements(t, pFallback); got.CheckError != "" || len(got.Items) != 1 {
		t.Fatalf("schema mismatch should fallback, got %+v", got)
	}

	pOnlyBad := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{badSchema.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})
	pOnlyBad.checkAnnouncements(context.Background())
	if got, _ := getAnnouncements(t, pOnlyBad); !strings.Contains(got.CheckError, "公告格式无效") {
		t.Fatalf("schema mismatch api error=%q want 公告格式无效", got.CheckError)
	}

	// 2) 恰好 256 KiB 应接受，256 KiB + 1 应拒绝。
	var padCount atomic.Int32
	sizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := []byte(testAnnouncementsFeedV1)
		target := announcementMaxBytes + int(padCount.Load())
		payload := append(base, bytes.Repeat([]byte(" "), target-len(base))...)
		_, _ = w.Write(payload)
	}))
	defer sizeSrv.Close()

	pExact := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{sizeSrv.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})
	padCount.Store(0)
	pExact.checkAnnouncements(context.Background())
	if got, _ := getAnnouncements(t, pExact); got.CheckError != "" || len(got.Items) != 1 {
		t.Fatalf("exact 256 KiB should pass, got %+v", got)
	}

	pOver := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{sizeSrv.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})
	padCount.Store(1)
	pOver.checkAnnouncements(context.Background())
	if got, _ := getAnnouncements(t, pOver); !strings.Contains(got.CheckError, "公告文件超过 256 KiB") {
		t.Fatalf("256 KiB + 1 error=%q want oversize error", got.CheckError)
	}
}

func TestAnnouncementsNilLive(t *testing.T) {
	p := New(Config{Version: "1.2.0"})
	got, raw := getAnnouncements(t, p)
	if got.Enabled || got.Items == nil || len(got.Items) != 0 || !strings.Contains(raw, `"items":[]`) {
		t.Fatalf("nil Live GET resp=%s", raw)
	}
	if rr := postJSON(t, p, "/panel/api/announcements/check", ""); rr.Code != http.StatusBadRequest {
		t.Fatalf("nil Live POST check status=%d want 400", rr.Code)
	}
}

func TestRunAnnouncementCheckTickerDueSkipAndMidFlightCancel(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(testAnnouncementsFeedV1))
	}))
	defer srv.Close()

	// 1) 未到周期时跳过；到期后拉取一次，随后再次进入未到期状态不再重复拉取。
	p := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{srv.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})
	p.ann.mu.Lock()
	p.ann.attempted = time.Now()
	p.ann.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.runAnnouncementCheck(ctx, 10*time.Millisecond, false)
	}()
	time.Sleep(45 * time.Millisecond)
	if hits.Load() != 0 {
		cancel()
		<-done
		t.Fatalf("not-due ticker hits=%d want 0", hits.Load())
	}

	p.ann.mu.Lock()
	p.ann.attempted = time.Now().Add(-announcementInterval - time.Second)
	p.ann.mu.Unlock()

	deadline := time.Now().Add(time.Second)
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(35 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ticker loop did not exit after cancel")
	}
	if hits.Load() != 1 {
		t.Fatalf("due ticker hits=%d want 1", hits.Load())
	}

	// 2) 拉取在途时取消 ctx，应及时中止并退出循环。
	entered := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-r.Context().Done()
	}))
	defer slow.Close()

	pSlow := New(Config{
		Version:          "1.2.0",
		AnnouncementURLs: []string{slow.URL},
		Live:             livecfg.New(livecfg.Snapshot{Announcements: true}),
	})
	ctxSlow, cancelSlow := context.WithCancel(context.Background())
	doneSlow := make(chan struct{})
	go func() {
		defer close(doneSlow)
		pSlow.runAnnouncementCheck(ctxSlow, 20*time.Millisecond, true)
	}()
	<-entered
	cancelSlow()
	select {
	case <-doneSlow:
	case <-time.After(time.Second):
		t.Fatal("mid-flight canceled runAnnouncementCheck did not exit")
	}
}
