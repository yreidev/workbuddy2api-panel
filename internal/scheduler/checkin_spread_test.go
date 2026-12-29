// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package scheduler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
)

func spreadScheduler(n int, hours ...int) *Scheduler {
	p := pool.New("")
	for i := range n {
		p.Add(&auth.Auth{UID: fmt.Sprintf("u%d", i), RefreshToken: "rt"})
	}
	s := New(Config{Pool: p, CheckinHours: hours, CheckinSpread: true, TaskPacing: TaskPacing{Configured: true}})
	s.SetRandomSource(func(n int64) int64 { return n - 1 })
	return s
}

func TestTaskAccountOrder(t *testing.T) {
	s := spreadScheduler(3)
	s.SetRandomSource(func(int64) int64 { return -1 })
	s.SetTaskPacing(TaskPacing{})
	if got := s.taskAccounts(); got[0].UID != "u0" || got[2].UID != "u2" {
		t.Fatal("未配置节流时应保留原序")
	}
	s.SetTaskPacing(TaskPacing{Configured: true})
	if got := s.taskAccounts(); got[0].UID != "u1" || got[2].UID != "u0" {
		t.Fatal("未按注入的随机源洗牌")
	}
	if s.cfg.Pool.List()[0].UID != "u0" {
		t.Fatal("洗牌改变了账号池顺序")
	}
	s.SetRandomSource(func(n int64) int64 { return n })
	if s.taskAccounts()[0].UID != "u0" {
		t.Fatal("越界值应截断到最后一个下标")
	}
}

func TestSpreadCheckinDistribution(t *testing.T) {
	for _, n := range []int{0, 1, 3, 4, 10} {
		s := spreadScheduler(n, 12, 9, 10, 10, 11)
		s.SetRandomSource(func(int64) int64 { return 0 })
		var sizes []int
		seen := map[string]bool{}
		for h := 9; h <= 12; h++ {
			at := time.Date(2026, 1, 1, h, 0, 0, 0, time.Local)
			got, _, last, spread := s.spreadCheckin(s.taskAccounts(), at, at, false)
			if !spread || last != (h == 12) {
				t.Fatalf("时点 %d 收尾标记错误", h)
			}
			sizes = append(sizes, len(got))
			for _, st := range got {
				if seen[st.UID] {
					t.Fatalf("重复签到 %s", st.UID)
				}
				seen[st.UID] = true
				s.cfg.Pool.NoteCheckinDone(st.UID)
			}
		}
		if len(seen) != n || slices.Max(sizes)-slices.Min(sizes) > 1 {
			t.Fatalf("%d 个账号分配不均或漏签: %v", n, sizes)
		}
		if n == 3 && sizes[0] != 0 {
			t.Fatal("按注入的随机源应空出第一个时点")
		}
	}
}

func TestSpreadCheckinReplans(t *testing.T) {
	s := spreadScheduler(3, 9, 10, 11, 12)
	s.cfg.Pool.NoteCheckinDone("u0") // 重启前已签
	at := time.Date(2026, 1, 1, 9, 0, 0, 0, time.Local)
	got, _, _, _ := s.spreadCheckin(s.taskAccounts(), at, at, false)
	if len(got) != 1 || got[0].UID != "u1" {
		t.Fatalf("首个时点分配错误: %v", got)
	}
	// u1 签到失败，不标已签。跳过 10 点，盘中再添加一个号。
	s.cfg.Pool.Add(&auth.Auth{UID: "u3", RefreshToken: "rt"})
	got, _, _, _ = s.spreadCheckin(s.taskAccounts(), at.Add(2*time.Hour), at.Add(2*time.Hour), false)
	if len(got) != 2 || got[0].UID != "u1" || got[1].UID != "u3" {
		t.Fatalf("未回收失败和新增账号: %v", got)
	}
	s.Reconfigure([]int{13, 14}, nil, nil, nil, nil, nil, false, false, false, false, false, false)
	if s.checkinPlan.hour != nil {
		t.Fatal("修改签到时点后应清空排期")
	}
	s.spreadCheckin(s.taskAccounts(), at.Add(4*time.Hour), at.Add(4*time.Hour), false)
	s.SetCheckinSpread(false)
	if s.CheckinSpreadEnabled() || s.checkinPlan.hour != nil {
		t.Fatal("关闭分散签到应清空排期")
	}
	if spreadScheduler(1, 9, 9).CheckinSpreadEnabled() {
		t.Fatal("相同小时不能开启分散模式")
	}
}

func TestSpreadCheckinLog(t *testing.T) {
	logs := captureSchedLog(t)
	s := spreadScheduler(2, 9, 10, 11, 12)
	s.SetRandomSource(func(int64) int64 { return 0 })
	at := time.Date(2026, 1, 1, 9, 0, 0, 0, time.Local)
	s.spreadCheckin(s.taskAccounts(), at, at, false)
	s.SetCheckinSpread(true) // 保存其他配置不应重排
	s.spreadCheckin(s.taskAccounts(), at.Add(time.Hour), at.Add(time.Hour), false)
	got := logs.String()
	if strings.Count(got, "分散签到") != 1 || !strings.Contains(got, "待签 2 个账号，时点 [10 11]") || strings.Contains(got, "u0") {
		t.Fatalf("排期日志应仅记录一次账号数和时点: %s", got)
	}
}

func TestSpreadCheckinNewDayAndIdleSlot(t *testing.T) {
	s := spreadScheduler(1, 9, 10)
	s.SetRandomSource(func(int64) int64 { return 0 }) // 第一天抽中 10 点
	growth := 0
	s.SetGrowthHook(func() { growth++ })
	at := time.Date(2026, 1, 1, 9, 0, 0, 0, time.Local)
	s.runBatchAt(t.Context(), at, at, []taskKind{taskCheckin, taskGrowth})
	if growth != 1 || s.checkinPlan.hour["u0"] != 10 {
		t.Fatal("空闲时点应保留排期，不影响同槽其他任务")
	}
	s.SetRandomSource(func(n int64) int64 { return n - 1 })
	got, _, _, _ := s.spreadCheckin(s.taskAccounts(), at.AddDate(0, 0, 1), at.AddDate(0, 0, 1), false)
	if len(got) != 1 {
		t.Fatal("次日仍沿用昨天的排期")
	}
}

func TestSpreadCheckinRunsSharedTasks(t *testing.T) {
	withGlobalSwitch(t)
	s, r := enterpriseTestScheduler(t, false)
	s.cfg.Upstream.GlobalEnabled = true
	s.cfg.Upstream.BillingBaseGlobal = s.cfg.Upstream.BillingBaseCN
	s.cfg.Upstream.ChatBaseGlobal = s.cfg.Upstream.ChatBaseCN
	s.cfg.Pool.Add(globalAccount(t, "g1"))
	s.cfg.Pool.Add(&auth.Auth{UID: "u2", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	s.cfg.Pool.Add(&auth.Auth{UID: "ent", EnterpriseID: "ent", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	s.SetTaskPacing(TaskPacing{Configured: true})
	s.SetRandomSource(func(n int64) int64 { return n - 1 })
	s.SetCheckinSpread(true)
	s.Reconfigure([]int{9, 10, 11, 12}, nil, nil, nil, nil, nil, false, false, false, false, false, false)
	providers := 0
	s.SetProviderCheckin(func(context.Context, bool) { providers++ })
	at := time.Date(2026, 1, 1, 9, 0, 0, 0, time.Local)
	count := func(path string) int { return strings.Count(strings.Join(r.snapshot(), "\n"), path) }
	// 9 点国际号，10、11 点各一个国内号，12 点只剩企业号和多平台回调。
	for i, uid := range []string{"g1", "u1", "u2"} {
		before := count("/activity/growth/streak")
		s.runBatchAt(t.Context(), at.Add(time.Duration(i)*time.Hour), at.Add(time.Duration(i)*time.Hour), []taskKind{taskCheckin})
		if st, _ := s.cfg.Pool.Status(uid); !st.CheckinDone {
			t.Fatalf("%s 未签到: %v", uid, r.snapshot())
		}
		if count("compensation-status") != i || (count("/activity/growth/streak") > before) != (i > 0) {
			t.Fatalf("%s 的连登或补偿时点错误: %v", uid, r.snapshot())
		}
	}
	if providers != 0 || r.has("get-enterprise-user-usage") {
		t.Fatal("最后一个时点前不应执行收尾任务")
	}
	streaks := count("/activity/growth/streak")
	s.runBatchAt(t.Context(), at.Add(3*time.Hour), at.Add(3*time.Hour), []taskKind{taskCheckin})
	if providers != 1 || !r.has("get-enterprise-user-usage") || count("compensation-status") != 2 || count("/activity/growth/streak") != streaks {
		t.Fatalf("末尾时点应只查企业号额度并执行多平台签到: %v", r.snapshot())
	}
	s.RunCheckinNow()
	if providers != 2 || count("/daily-checkin") != 6 || count("compensation-status") != 4 {
		t.Fatalf("手动全部签到应再次覆盖个人号、连登管家和多平台账号: %v", r.snapshot())
	}
}

func TestSpreadCheckinLateCatchUp(t *testing.T) {
	at9 := time.Date(2026, 1, 1, 9, 0, 0, 0, time.Local)

	// 场景 1：配 [9, 10]，迟到至 11:00 才补跑 9 点，10 点已过去，两号应全部纳入本次补跑并触发收尾。
	s := spreadScheduler(2, 9, 10)
	got, _, last, spread := s.spreadCheckin(s.taskAccounts(), at9, at9.Add(2*time.Hour), false)
	if !spread || !last || len(got) != 2 {
		t.Fatalf("迟到越过全部时点时应一次性补跑并收尾: got=%d last=%v spread=%v", len(got), last, spread)
	}

	// 场景 2：配 [9, 10, 14]，迟到至 11:00 补跑 9 点，跳过已过的 10 点，只按 [9, 14] 分配。
	s2 := spreadScheduler(3, 9, 10, 14)
	got, _, last, spread = s2.spreadCheckin(s2.taskAccounts(), at9, at9.Add(2*time.Hour), false)
	if !spread || last || len(got) == 0 || len(got) == 3 {
		t.Fatalf("迟到但仍有未来时点时应按有效时点分配: got=%d last=%v spread=%v", len(got), last, spread)
	}
	for uid, h := range s2.checkinPlan.hour {
		if h != 14 {
			t.Fatalf("账号 %s 被分到已过时点 %d", uid, h)
		}
	}
	for _, st := range got {
		s2.cfg.Pool.NoteCheckinDone(st.UID)
	}
	at14 := time.Date(2026, 1, 1, 14, 0, 0, 0, time.Local)
	got2, _, last2, spread2 := s2.spreadCheckin(s2.taskAccounts(), at14, at14, false)
	if !spread2 || !last2 || len(got)+len(got2) != 3 {
		t.Fatalf("未来 14 点应签完剩余账号并收尾: got2=%d last2=%v", len(got2), last2)
	}

	// 场景 3：9 点准点已排好 [9, 10, 14]，但 10 点迟到至 15:00 补跑，原本分到 14 点的账号应回收一并补跑。
	s3 := spreadScheduler(3, 9, 10, 14)
	got, _, last, _ = s3.spreadCheckin(s3.taskAccounts(), at9, at9, false)
	if last || len(got) != 1 {
		t.Fatalf("9 点准点应签 1 个账号: got=%d last=%v", len(got), last)
	}
	s3.cfg.Pool.NoteCheckinDone(got[0].UID)
	at10 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.Local)
	at15 := time.Date(2026, 1, 1, 15, 0, 0, 0, time.Local)
	got, _, last, spread = s3.spreadCheckin(s3.taskAccounts(), at10, at15, false)
	if !spread || !last || len(got) != 2 {
		t.Fatalf("已有排期中落在已过时点的账号未回收: got=%d last=%v spread=%v", len(got), last, spread)
	}
}

func TestSpreadCheckinDisableFallback(t *testing.T) {
	s, r := enterpriseTestScheduler(t, false)
	s.cfg.Pool.Add(&auth.Auth{UID: "u2", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	s.cfg.Pool.Add(&auth.Auth{UID: "ent", EnterpriseID: "ent", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	s.SetTaskPacing(TaskPacing{Configured: true})
	s.SetCheckinSpread(true)
	s.Reconfigure([]int{9, 10}, nil, nil, nil, nil, nil, false, false, false, false, false, false)
	providers := 0
	s.SetProviderCheckin(func(context.Context, bool) { providers++ })

	// 热更新关闭分散签到后，正在启动的定时批次应回退全量路径，不丢弃个人签到、企业额度与多平台回调。
	s.SetCheckinSpread(false)
	at10 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.Local)
	s.runBatchAt(t.Context(), at10, at10, []taskKind{taskCheckin})
	for _, uid := range []string{"u1", "u2"} {
		if st, _ := s.cfg.Pool.Status(uid); !st.CheckinDone {
			t.Fatalf("关闭分散签到后回退全量路径，%s 未签到: %v", uid, r.snapshot())
		}
	}
	if providers != 1 || !r.has("get-enterprise-user-usage") || !r.has("compensation-status") {
		t.Fatalf("关闭分散签到后未完整执行收尾和连登补偿: providers=%d reqs=%v", providers, r.snapshot())
	}
}

func TestSpreadCheckinStreakRetry(t *testing.T) {
	s, r := enterpriseTestScheduler(t, false)
	s.cfg.Pool.Add(&auth.Auth{UID: "u2", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	s.SetTaskPacing(TaskPacing{Configured: true})
	s.SetRandomSource(func(n int64) int64 { return n - 1 })
	s.SetCheckinSpread(true)
	s.Reconfigure([]int{9, 10, 11}, nil, nil, nil, nil, nil, false, false, false, false, false, false)

	var mu sync.Mutex
	failComp := true
	baseRT := s.cfg.Upstream.HTTP.Transport
	if baseRT == nil {
		baseRT = http.DefaultTransport
	}
	s.cfg.Upstream.HTTP = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		shouldFail := failComp && strings.Contains(req.URL.Path, "compensation-status")
		mu.Unlock()
		if shouldFail {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Body:       io.NopCloser(strings.NewReader("boom")),
				Header:     make(http.Header),
			}, nil
		}
		return baseRT.RoundTrip(req)
	})}

	count := func(path string) int { return strings.Count(strings.Join(r.snapshot(), "\n"), path) }
	at9 := time.Date(2026, 1, 1, 9, 0, 0, 0, time.Local)
	s.runBatchAt(t.Context(), at9, at9, []taskKind{taskCheckin})
	if st, _ := s.cfg.Pool.Status("u1"); !st.CheckinDone {
		t.Fatalf("9 点 u1 应已完成签到: %v", r.snapshot())
	}
	mu.Lock()
	failComp = false
	mu.Unlock()

	checkinsBefore := count("/daily-checkin")
	compBefore := count("compensation-status")

	// 10 点应签 u2，并仅重试 u1 的连登补偿（不重复签到 u1）。
	at10 := at9.Add(time.Hour)
	s.runBatchAt(t.Context(), at10, at10, []taskKind{taskCheckin})
	if count("/daily-checkin") != checkinsBefore+1 {
		t.Fatalf("10 点不应重复签到 u1: before=%d after=%d reqs=%v", checkinsBefore, count("/daily-checkin"), r.snapshot())
	}
	if count("compensation-status") != compBefore+2 {
		t.Fatalf("10 点应为 u2 正常跑连登并为 u1 重试连登: before=%d after=%d reqs=%v", compBefore, count("compensation-status"), r.snapshot())
	}
	// 重试成功后应移出集合，11 点不再重复触发连登补偿。
	compAfter10 := count("compensation-status")
	at11 := at9.Add(2 * time.Hour)
	s.runBatchAt(t.Context(), at11, at11, []taskKind{taskCheckin})
	if count("compensation-status") != compAfter10 {
		t.Fatalf("重试成功后 11 点不应再次触发连登补偿: before=%d after=%d", compAfter10, count("compensation-status"))
	}
}

func TestSpreadCheckinLateCrossesNextSlot(t *testing.T) {
	origNow := schedNow
	origGrace := wakeupGraceDelay
	origDelay := checkinAccountDelay
	origStagger := batchKindStagger
	t.Cleanup(func() {
		schedNow = origNow
		wakeupGraceDelay = origGrace
		checkinAccountDelay = origDelay
		batchKindStagger = origStagger
	})
	wakeupGraceDelay = 0
	checkinAccountDelay = 0
	batchKindStagger = 0

	s, r := enterpriseTestScheduler(t, false)
	s.cfg.Pool.Add(&auth.Auth{UID: "u2", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	s.cfg.Pool.Add(&auth.Auth{UID: "ent", EnterpriseID: "ent", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	s.SetTaskPacing(TaskPacing{Configured: true})
	s.SetRandomSource(func(n int64) int64 { return n - 1 })
	s.SetCheckinSpread(true)
	s.Reconfigure([]int{9, 10}, nil, nil, nil, nil, nil, false, false, false, false, false, false)

	// 08:59 启动 → 睡到 09:59 迟到唤醒 09:00 → 批次跑完时已 10:01（跨过 10:00）→ 应顺延补跑 10:00。
	base := time.Date(2026, 1, 1, 8, 59, 0, 0, time.Local)
	var step int
	var mu sync.Mutex
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	providers := 0
	s.SetProviderCheckin(func(context.Context, bool) {
		providers++
		cancel()
	})
	schedNow = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		switch step {
		case 0:
			step++
			return base // cursor = 08:59, next = 09:00
		case 1:
			step++
			return base.Add(time.Hour) // waitSlot 唤醒：09:59（迟到）
		case 2:
			step++
			return base.Add(time.Hour) // firedAt = 09:59
		case 3:
			step++
			return base.Add(time.Hour) // cutoff = 09:59（保留 10:00）
		default:
			return base.Add(time.Hour + 2*time.Minute) // doneAt = 10:01（已跨过 10:00）
		}
	}

	done := make(chan struct{})
	go func() {
		s.Run(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("等待迟到顺延补跑 10:00 超时")
	}
	for _, uid := range []string{"u1", "u2"} {
		if st, _ := s.cfg.Pool.Status(uid); !st.CheckinDone {
			t.Fatalf("迟到批次跨过 10:00 后 %s 漏签: %v", uid, r.snapshot())
		}
	}
	if providers != 1 || !r.has("get-enterprise-user-usage") {
		t.Fatalf("顺延补跑 10:00 未完成收尾任务: providers=%d reqs=%v", providers, r.snapshot())
	}
}
