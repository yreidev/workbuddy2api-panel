// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package proxies

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/logfmt"
)

// tickInterval 检查循环多久醒一次（到点的代理才真去测）。
const tickInterval = 30 * time.Second

// checkConcurrency 一轮最多同时测几个代理；testTimeout 测一个代理（连通加出口 IP）最多等多久。
const (
	checkConcurrency = 8
	testTimeout      = 30 * time.Second
)

// Run 检查循环：到点测连通、查出口 IP，处理到期、长时间不通的改绑、等代理的补位，直到 ctx 结束。
// 命令行工具不跑它。
func (r *Registry) Run(ctx context.Context) {
	for {
		r.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(tickInterval):
		case <-r.kick:
		}
	}
}

// TestAll 下一轮把所有代理都重测一遍（连通和出口 IP），马上开始。
func (r *Registry) TestAll() int {
	r.mu.Lock()
	for _, px := range r.proxies {
		r.due[px.ID] = true
	}
	n := len(r.proxies)
	r.mu.Unlock()
	r.wake()
	return n
}

// job 一个要测的代理：测哪些官方入口，查不查出口 IP。
type job struct {
	id, url string
	hosts   []string
	exit    bool
	// results
	latency time.Duration
	err     error
	tested  bool
	exitRes *Exit
}

// SetProviderHosts 接入平台账号显式绑定的推理入口。
func (r *Registry) SetProviderHosts(snapshot func() map[string][]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providerHosts = snapshot
}

// 查询平台账号时不持有代理锁，避免和平台选路的加锁顺序相反。
func (r *Registry) boundProviderHosts() map[string][]string {
	r.mu.Lock()
	snapshot := r.providerHosts
	r.mu.Unlock()
	if snapshot == nil {
		return nil
	}
	return snapshot()
}

// tick 查一轮：挑出到点的代理（锁外测），再把结果、到期、改绑、补位一次写进去。
func (r *Registry) tick(ctx context.Context) {
	now := r.now()
	platform := r.boundProviderHosts()
	r.mu.Lock()
	s, tester, urls, defProxy := r.settings, r.tester, slices.Clone(r.settings.ExitIPURLs), r.defaultProxy
	var jobs []*job
	for _, px := range r.proxies {
		if expired(px, now) {
			continue // 到期的不测，续费改了日期再测
		}
		due := r.due[px.ID]
		j := &job{id: px.ID, url: px.URL, hosts: r.hostsLocked(px, platform[px.ID])}
		testDue := due || now.Sub(px.Health.CheckedAt) >= time.Duration(s.HealthMinutes)*time.Minute
		j.exit = due || px.Health.Exit == nil || now.Sub(px.Health.Exit.CheckedAt) >= time.Duration(s.ExitMinutes)*time.Minute
		if (testDue && tester != nil) || j.exit {
			j.tested = testDue && tester != nil
			jobs = append(jobs, j)
		}
	}
	clear(r.due)
	defDue := len(r.proxies) > 0 && (r.defaultExit == nil ||
		now.Sub(r.defaultExit.CheckedAt) >= time.Duration(s.ExitMinutes)*time.Minute)
	r.mu.Unlock()

	r.runJobs(ctx, jobs, tester, urls)
	var defExit *Exit
	if defDue {
		defExit = r.probe(ctx, defProxy, urls)
	}
	if ctx.Err() != nil {
		// 停机打断了检查：测到一半的结果不算，不然代理会被记成不通写进文件，重启后绑在上面的号要等
		// 下一轮检查才放开。
		return
	}
	r.enrichExits(ctx, jobs, defExit, urls, defProxy)
	if ctx.Err() != nil {
		return
	}

	_ = r.change(func(t *tx) error {
		now := r.now()
		for _, j := range jobs {
			px := r.proxyLocked(j.id)
			if px == nil || px.URL != j.url {
				continue // 测的时候被删了或改了地址，结果作废
			}
			if j.tested {
				r.applyTestLocked(px, j.latency, j.err, now)
			}
			if j.exitRes != nil {
				r.applyExitLocked(px, j.exitRes, now)
			}
			t.saveFile = true
		}
		if defExit != nil {
			r.defaultExit = mergeExit(r.defaultExit, defExit, now)
			t.saveFile = true
		}
		for k, h := range r.logins {
			if !now.Before(h.until) {
				delete(r.logins, k) // 先清过期的登录占位，空出来的位子下面就补给等代理的号
			}
		}
		r.rebindLocked(t, now)
		r.fillWaitingLocked(t)
		return nil
	})
}

// runJobs 并发测（最多 checkConcurrency 个），结果写回 job。
func (r *Registry) runJobs(ctx context.Context, jobs []*job, tester Tester, urls []string) {
	sem := make(chan struct{}, checkConcurrency)
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			cctx, cancel := context.WithTimeout(ctx, testTimeout)
			defer cancel()
			if j.tested {
				j.latency, j.err = testHosts(cctx, tester, j.url, j.hosts)
			}
			if j.exit {
				j.exitRes = r.probe(cctx, j.url, urls)
			}
		}()
	}
	wg.Wait()
}

// testHosts 依次测各个官方入口，有一个不通就算不通；返回第一个入口用的时间。
func testHosts(ctx context.Context, tester Tester, url string, hosts []string) (time.Duration, error) {
	var first time.Duration
	for i, h := range hosts {
		d, err := tester(ctx, url, h)
		if err != nil {
			return 0, fmt.Errorf("连 %s：%w", h, err)
		}
		if i == 0 {
			first = d
		}
	}
	return first, nil
}

// hostsLocked 测这个代理要连哪些官方入口：绑在上面的号是哪个域就测哪个，没有号按池的默认域，再没有
// 测国内版。
func (r *Registry) hostsLocked(px *Proxy, bound []string) []string {
	var realms []string
	for _, acc := range r.accounts {
		if acc.b.ID == px.ID && !slices.Contains(realms, acc.realm) {
			realms = append(realms, acc.realm)
		}
	}
	if len(realms) == 0 && len(bound) == 0 {
		if pl := r.poolLocked(px.Pool); pl != nil {
			realms = slices.Clone(pl.DefaultFor)
		}
	}
	if len(realms) == 0 && len(bound) == 0 {
		realms = []string{"cn"}
	}
	slices.Sort(realms)
	hosts := slices.Clone(bound)
	slices.Sort(hosts)
	for _, realm := range realms {
		h := r.hosts[realm]
		if h == "" {
			h = map[string]string{"cn": "www.workbuddy.cn", "global": "www.workbuddy.ai"}[realm]
		}
		if h != "" && !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// TestNow 马上测一个代理（面板里点「测试」），等测完再返回。
func (r *Registry) TestNow(ctx context.Context, id string) error {
	platform := r.boundProviderHosts()
	r.mu.Lock()
	px := r.proxyLocked(id)
	if px == nil {
		r.mu.Unlock()
		return fmt.Errorf("代理 %s %w", id, ErrNotFound)
	}
	j := &job{id: id, url: px.URL, hosts: r.hostsLocked(px, platform[px.ID]), exit: true, tested: r.tester != nil}
	tester, urls, defProxy := r.tester, slices.Clone(r.settings.ExitIPURLs), r.defaultProxy
	r.mu.Unlock()
	r.runJobs(ctx, []*job{j}, tester, urls)
	if err := ctx.Err(); err != nil {
		return err // 被打断了：结果不算（同 tick）
	}
	r.enrichExits(ctx, []*job{j}, nil, urls, defProxy)
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.change(func(t *tx) error {
		now := r.now()
		px := r.proxyLocked(id)
		if px == nil || px.URL != j.url {
			return nil
		}
		if j.tested {
			r.applyTestLocked(px, j.latency, j.err, now)
		}
		r.applyExitLocked(px, j.exitRes, now)
		r.fillWaitingLocked(t)
		t.saveFile = true
		return nil
	})
}

// ReportProxy 真实请求经代理的结果：err 是连代理这一步的错误（连不上代理、代理认证失败、代理拒绝
// 转发），nil 是连上了。连不上就马上标不可用，绑在上面的号暂停选号；连上了就标可用。
func (r *Registry) ReportProxy(id string, err error) {
	r.mu.Lock()
	px := r.proxyLocked(id)
	same := px == nil || (err == nil && px.Health.State == "ok") || (err != nil && px.Health.State == "down")
	r.mu.Unlock()
	if same {
		return
	}
	_ = r.change(func(t *tx) error {
		// 两次加锁之间代理可能被删了。
		if px := r.proxyLocked(id); px != nil {
			lat := time.Duration(px.Health.LatencyMs) * time.Millisecond
			r.applyTestLocked(px, lat, err, r.now())
			if err == nil {
				r.fillWaitingLocked(t)
			}
			t.saveFile = true
		}
		return nil
	})
}

// applyTestLocked 记一次连通结果；通不通变了记日志。
func (r *Registry) applyTestLocked(px *Proxy, lat time.Duration, err error, now time.Time) {
	h := &px.Health
	h.CheckedAt = now
	n := len(r.boundLocked(px.ID))
	if err == nil {
		if h.State == "down" {
			logf("proxy 代理「%s」恢复了，绑在上面的 %d 个号重新接请求", px.Name, n)
		}
		h.State, h.LatencyMs, h.Error, h.DownSince = "ok", lat.Milliseconds(), "", time.Time{}
		return
	}
	if h.State != "down" {
		h.DownSince = now
		logf("proxy WARN 代理「%s」连不上，绑在上面的 %d 个号暂停选号：%s", px.Name, n, describe(err))
	}
	h.State, h.LatencyMs, h.Error = "down", 0, describe(err)
}

// applyExitLocked 记一次出口 IP；IP 变了记日志（动态 IP 的代理会让号的出口一直变；日志不写 IP，面板上看）。
func (r *Registry) applyExitLocked(px *Proxy, e *Exit, now time.Time) {
	old := px.Health.Exit
	if old != nil && old.IP != "" && e.IP != "" && old.IP != e.IP {
		px.Health.PrevExitIP, px.Health.ExitChangedAt = old.IP, now
		logf("proxy WARN 代理「%s」的出口 IP 变了（动态 IP 的代理会让绑在上面的号换 IP）", px.Name)
	}
	px.Health.Exit = mergeExit(old, e, now)
}

// enrichExits 为「拿到公网 IP 但未带归属地」的结果按需补查地区与运营商：
// 1. 先吸收本批已拿到归属地的结果写入内存缓存；
// 2. 优先复用同代理未变 IP 的旧归属地与 24h 进程内缓存（零外呼）；
// 3. 仍缺失的公网 IP 去重后经默认线路（不经目标代理）按单条 /json/<ip> 或批量 /batch 补查；
// 4. 遇到 429 进入短冷却，任何补查失败都静默保留已拿到的 IP。
func (r *Registry) enrichExits(ctx context.Context, jobs []*job, defExit *Exit, urls []string, defProxy string) {
	type targetExit struct {
		exit        *Exit
		old         *Exit
		allowLookup bool
	}
	now := r.now()
	skipDefLookup := urlsIncludeHost(urls, "ip-api.com")

	r.mu.Lock()
	var targets []targetExit
	for _, j := range jobs {
		if j.exitRes == nil || j.exitRes.IP == "" {
			continue
		}
		var old *Exit
		if px := r.proxyLocked(j.id); px != nil {
			old = px.Health.Exit
		}
		targets = append(targets, targetExit{exit: j.exitRes, old: old, allowLookup: true})
	}
	if defExit != nil && defExit.IP != "" {
		targets = append(targets, targetExit{exit: defExit, old: r.defaultExit, allowLookup: !skipDefLookup})
	}
	// 先把本批经代理已拿到归属地的结果写进缓存，同出口 IP 的其他代理可直接零请求复用。
	for _, t := range targets {
		if t.exit.Geo() != "" {
			if ip, ok := isPublicIP(t.exit.IP); ok {
				r.putGeoCacheLocked(ip, t.exit, now)
			}
		}
	}
	pending := map[string][]*Exit{}
	var needIPs []string
	for _, t := range targets {
		if t.exit.Geo() != "" {
			continue
		}
		// 同代理 IP 未变且上次已有归属地，直接复用。
		if t.old != nil && t.old.IP == t.exit.IP && t.old.Geo() != "" {
			copyGeo(t.exit, t.old)
			continue
		}
		ip, ok := isPublicIP(t.exit.IP)
		if !ok {
			continue
		}
		if entry, hit := r.getGeoCacheLocked(ip, now); hit {
			t.exit.Country, t.exit.Region, t.exit.City, t.exit.ISP = entry.country, entry.region, entry.city, entry.isp
			continue
		}
		if !t.allowLookup {
			continue
		}
		if _, exists := pending[ip]; !exists {
			needIPs = append(needIPs, ip)
		}
		pending[ip] = append(pending[ip], t.exit)
	}
	lookup := r.geoLookup
	cooling := now.Before(r.geoCoolUntil)
	r.mu.Unlock()

	if len(needIPs) == 0 || lookup == nil || cooling {
		return
	}
	geoCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fetched, rateLimited := lookup(geoCtx, defProxy, needIPs)

	r.mu.Lock()
	defer r.mu.Unlock()
	now = r.now()
	if rateLimited {
		r.geoCoolUntil = now.Add(geoRateCooldown)
	}
	for ip, geo := range fetched {
		if geo.Geo() == "" {
			continue
		}
		r.putGeoCacheLocked(ip, &geo, now)
		for _, dst := range pending[ip] {
			copyGeo(dst, &geo)
		}
	}
}

func copyGeo(dst, src *Exit) {
	dst.Country, dst.Region, dst.City, dst.ISP = src.Country, src.Region, src.City, src.ISP
}

func (r *Registry) getGeoCacheLocked(ip string, now time.Time) (geoCacheEntry, bool) {
	if r.geoCache == nil {
		return geoCacheEntry{}, false
	}
	entry, ok := r.geoCache[ip]
	if !ok {
		return geoCacheEntry{}, false
	}
	if now.Sub(entry.at) >= geoCacheTTL {
		delete(r.geoCache, ip)
		return geoCacheEntry{}, false
	}
	return entry, true
}

func (r *Registry) putGeoCacheLocked(ip string, e *Exit, now time.Time) {
	if r.geoCache == nil {
		r.geoCache = map[string]geoCacheEntry{}
	}
	r.geoCache[ip] = geoCacheEntry{
		country: e.Country,
		region:  e.Region,
		city:    e.City,
		isp:     e.ISP,
		at:      now,
	}
	if len(r.geoCache) <= geoCacheMax {
		return
	}
	// 先清过期项，仍超上限时删掉最旧条目。
	var oldestKey string
	var oldestAt time.Time
	for k, v := range r.geoCache {
		if now.Sub(v.at) >= geoCacheTTL {
			delete(r.geoCache, k)
			continue
		}
		if oldestKey == "" || v.at.Before(oldestAt) {
			oldestKey, oldestAt = k, v.at
		}
	}
	if len(r.geoCache) > geoCacheMax && oldestKey != "" {
		delete(r.geoCache, oldestKey)
	}
}

// mergeExit 这次没查到就保留上次的 IP 和地区，只更新时间和原因；IP 未变但这次缺地区时保留上次地区。
func mergeExit(old, e *Exit, now time.Time) *Exit {
	out := *e
	out.CheckedAt = now
	if old != nil {
		if out.IP == "" {
			out.IP, out.Country, out.Region, out.City, out.ISP, out.Source = old.IP, old.Country, old.Region, old.City, old.ISP, old.Source
		} else if out.IP == old.IP && out.Geo() == "" && old.Geo() != "" {
			copyGeo(&out, old)
		}
	}
	return &out
}

// boundLocked 绑在代理 id 上的号，按 UID 排好。
func (r *Registry) boundLocked(id string) []string {
	var out []string
	for _, acc := range r.accounts {
		if acc.b.ID == id {
			out = append(out, acc.uid)
		}
	}
	slices.Sort(out)
	return out
}

// rebindLocked 连续不可用（不通或到期）超过 RebindMinutes 的代理，把绑在上面的号改绑到同池可用的、
// 绑号最少的代理；同池没有空位就继续等。
func (r *Registry) rebindLocked(t *tx, now time.Time) {
	after := time.Duration(r.settings.RebindMinutes) * time.Minute
	for _, px := range r.proxies {
		since := unavailableSince(px, now)
		if since.IsZero() || now.Sub(since) < after {
			continue
		}
		moved := map[string][]string{}
		for _, acc := range r.sortedAccountsLocked() {
			if acc.b.ID != px.ID {
				continue
			}
			np := r.pickLocked(px.Pool, now)
			if np == nil {
				break
			}
			t.bind(acc, auth.ProxyBinding{Pool: np.Pool, ID: np.ID})
			moved[np.Name] = append(moved[np.Name], acc.uid)
		}
		for _, name := range sortedKeys(moved) {
			logf("proxy 代理「%s」连续不可用超过 %d 分钟，号 %s 改绑到「%s」", px.Name, r.settings.RebindMinutes, shortList(moved[name]), name)
		}
	}
}

func sortedKeys(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// describe 把错误压成一行（多行的上游错误只留第一行），IP 遮掉（logfmt.MaskIPs）：会进日志。
func describe(err error) string {
	s := err.Error()
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if strings.Contains(s, "unexpected protocol version 72") && !strings.Contains(s, "对端返回了 HTTP 响应") {
		s += "（对端返回了 HTTP 响应，请检查该端口是否为 http:// 代理而非 socks5）"
	}
	return logfmt.MaskIPs(s)
}
