// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package livecfg

import (
	"reflect"
	"sync"
	"testing"
	"time"
)

// TestNewAndLoad New 后 Load 拿到同一快照。
func TestNewAndLoad(t *testing.T) {
	want := Snapshot{
		APIKey:               "k1",
		SoftCooldown:         90 * time.Second,
		SanitizeFingerprints: true,
		RecordClientInfo:     true,
		CrossRealm:           CrossRealmMerge,
		UpdateCheck:          true,
		UpdateChannel:        UpdateChannelPrerelease,
		Announcements:        true,
		ModelRoutes:          []ModelRoute{{Match: "claude-*", Target: "glm-5.2"}},
	}
	h := New(want)
	if got := h.Load(); !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v，应为 %+v", got, want)
	}
}

// TestStoreReplacesSnapshot Store 后 Load 拿到新值，旧快照整体被替换。
func TestStoreReplacesSnapshot(t *testing.T) {
	h := New(Snapshot{APIKey: "old", SoftCooldown: time.Minute, UpdateChannel: UpdateChannelStable, Announcements: false})
	h.Store(Snapshot{APIKey: "new", CrossRealm: CrossRealmCNFirst, UpdateChannel: UpdateChannelPrerelease, Announcements: true})
	got := h.Load()
	if got.APIKey != "new" || got.CrossRealm != CrossRealmCNFirst || got.UpdateChannel != UpdateChannelPrerelease || !got.Announcements || got.SoftCooldown != 0 {
		t.Errorf("Store 后 = %+v", got)
	}
}

// TestNilAndZeroHolderLoad nil Holder 与未 Store 的零值 Holder 都返回零值快照，不 panic。
func TestNilAndZeroHolderLoad(t *testing.T) {
	var nilHolder *Holder
	if got := nilHolder.Load(); !reflect.DeepEqual(got, Snapshot{}) {
		t.Errorf("nil Holder = %+v，应为零值", got)
	}
	var zero Holder
	if got := zero.Load(); !reflect.DeepEqual(got, Snapshot{}) {
		t.Errorf("零值 Holder = %+v，应为零值", got)
	}
}

// TestConcurrentLoadStore 并发读写在 -race 下无数据竞争，读到的永远是完整快照。
func TestConcurrentLoadStore(t *testing.T) {
	h := New(Snapshot{APIKey: "v0"})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				h.Store(Snapshot{APIKey: "v", SoftCooldown: time.Duration(i*100 + j)})
			}
		}(i)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if s := h.Load(); s.APIKey != "v0" && s.APIKey != "v" {
					t.Errorf("读到不完整快照: %+v", s)
					return
				}
			}
		}()
	}
	wg.Wait()
	if got := h.Load(); got.APIKey != "v" {
		t.Errorf("最终快照 = %+v", got)
	}
}

// TestNormalizeHiddenModels 带 cn: / global: 前缀的只藏那个域，裸名两个域都藏；空白条目去掉；
// 别的冒号前缀当成名字的一部分。
func TestNormalizeHiddenModels(t *testing.T) {
	if got := NormalizeHiddenModels(nil); got != nil {
		t.Errorf("空列表应为 nil，got %v", got)
	}
	if got := NormalizeHiddenModels([]string{" ", ""}); got != nil {
		t.Errorf("只有空白条目应为 nil，got %v", got)
	}
	got := NormalizeHiddenModels([]string{" glm-5 ", "cn:deepseek-v4", "global:gpt-5", "vendor:x"})
	want := []string{"cn:glm-5", "global:glm-5", "cn:deepseek-v4", "global:gpt-5", "cn:vendor:x", "global:vendor:x"}
	if len(got) != len(want) {
		t.Fatalf("got %v，应为 %v", got, want)
	}
	for _, k := range want {
		if _, ok := got[k]; !ok {
			t.Errorf("缺 %s：%v", k, got)
		}
	}
	if _, ok := got["global:deepseek-v4"]; ok {
		t.Error("cn: 前缀的条目不应藏国际版")
	}
}

// TestNormalizeAndIsChannelBlocked 渠道级模型屏蔽：按已注册渠道前缀归组、转小写，支持 * 通配；无前缀或未知前缀忽略。
func TestNormalizeAndIsChannelBlocked(t *testing.T) {
	if got := NormalizeChannelBlocked(nil); got != nil {
		t.Fatalf("空列表应返回 nil，got %v", got)
	}
	var empty Snapshot
	if empty.IsChannelBlocked("workbuddy:cn", "glm-5.2") {
		t.Fatal("空快照不应命中屏蔽")
	}
	snap := Snapshot{
		ChannelBlocked: NormalizeChannelBlocked([]string{
			" cn:GLM-* ",
			"global:gpt-5.5",
			"traework:cn:claude-*",
			"bare-ignored",
			"unknown:x",
		}),
	}
	if !snap.IsChannelBlocked("workbuddy:cn", "GLM-5.2") || snap.IsChannelBlocked("workbuddy:global", "GLM-5.2") {
		t.Fatal("cn:glm-* 应只拦国内版 WorkBuddy")
	}
	if !snap.IsChannelBlocked("workbuddy:global", "gpt-5.5") || snap.IsChannelBlocked("workbuddy:global", "gpt-5.4") {
		t.Fatal("global:gpt-5.5 应精确匹配")
	}
	if !snap.IsChannelBlocked("traework:cn", "claude-sonnet-4-6") || snap.IsChannelBlocked("traecode:cn", "claude-sonnet-4-6") {
		t.Fatal("traework:cn:claude-* 不应误拦 traecode:cn")
	}
}

func TestNormalizeAndIsModelVisible(t *testing.T) {
	if got := NormalizeVisibleMode(""); got != ModelsVisibleAll {
		t.Fatalf("empty mode=%q want %q", got, ModelsVisibleAll)
	}
	if got := NormalizeVisibleMode(" WHITELIST "); got != ModelsVisibleWhitelist {
		t.Fatalf("whitelist mode=%q want %q", got, ModelsVisibleWhitelist)
	}
	if got := NormalizeVisibleModels(nil); got != nil {
		t.Fatalf("nil visible=%v want nil", got)
	}
	norm := NormalizeVisibleModels([]string{" my-gpt ", "workbuddy:cn:GLM-*", "CN:glm-*", "global:gpt-5.5", "traework:cn:", " "})
	if want := []string{"my-gpt", "cn:GLM-*", "global:gpt-5.5"}; !reflect.DeepEqual(norm, want) {
		t.Fatalf("NormalizeVisibleModels=%v want %v", norm, want)
	}

	// 默认模式全量可见。
	var defaultSnap Snapshot
	if !defaultSnap.IsModelVisible("cn:glm-5.2") || !defaultSnap.IsModelVisible("my-gpt") {
		t.Fatal("默认模式所有模型都应可见")
	}
	// 白名单模式空名单不展示任何模型。
	emptyWL := Snapshot{VisibleMode: ModelsVisibleWhitelist}
	if emptyWL.IsModelVisible("cn:glm-5.2") {
		t.Fatal("白名单模式空名单不应放行模型")
	}
	// 白名单模式按最终 id 匹配（支持精确路由别名、前缀、* 通配、大小写不敏感）。
	wl := Snapshot{VisibleMode: ModelsVisibleWhitelist, VisibleModels: norm}
	for _, id := range []string{"my-gpt", "MY-GPT", "cn:glm-5.2", "global:gpt-5.5"} {
		if !wl.IsModelVisible(id) {
			t.Errorf("白名单应放行 %q", id)
		}
	}
	for _, id := range []string{"glm-5.2", "global:glm-5.2", "cn:deepseek-v4.1-flash", ""} {
		if wl.IsModelVisible(id) {
			t.Errorf("白名单不应放行 %q", id)
		}
	}
}

func TestModelRouteEffectiveTargets(t *testing.T) {
	if got := (ModelRoute{}).EffectiveTargets(); got != nil {
		t.Fatalf("empty route EffectiveTargets=%v, want nil", got)
	}
	if got := (ModelRoute{Match: "a", Target: "b"}).EffectiveTargets(); !reflect.DeepEqual(got, []string{"b"}) {
		t.Fatalf("single target EffectiveTargets=%v", got)
	}
	if got := (ModelRoute{Match: "a", Targets: []string{"b", "c"}}).EffectiveTargets(); !reflect.DeepEqual(got, []string{"b", "c"}) {
		t.Fatalf("multi targets EffectiveTargets=%v", got)
	}
}
