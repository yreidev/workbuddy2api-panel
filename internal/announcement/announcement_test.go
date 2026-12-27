// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package announcement

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRepoAnnouncementsJSON(t *testing.T) {
	raw, err := os.ReadFile("../../docs/announcements.json")
	if err != nil {
		t.Fatalf("读取 docs/announcements.json 失败: %v", err)
	}
	items, warnings, err := ParseWithWarnings(raw)
	if err != nil {
		t.Fatalf("解析 docs/announcements.json 失败: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("docs/announcements.json 存在告警: %v", warnings)
	}
	if items == nil {
		t.Fatalf("期望返回非 nil 切片")
	}
}

func TestParseTopLevelErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"非法 JSON", `{invalid`},
		{"数组根节点", `[]`},
		{"null 根节点", `null`},
		{"缺少 schema_version", `{"announcements":[]}`},
		{"不支持的 schema_version", `{"schema_version":2,"announcements":[]}`},
		{"缺少 announcements", `{"schema_version":1}`},
		{"announcements 拼写错误", `{"schema_version":1,"announcement":[]}`},
		{"announcements 为 null", `{"schema_version":1,"announcements":null}`},
		{"announcements 带空白 null", `{"schema_version":1,"announcements":  null }`},
		{"announcements 非数组", `{"schema_version":1,"announcements":{}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.raw)); err == nil {
				t.Fatalf("期望返回错误，但成功了")
			}
		})
	}
}

func TestParseEmptyAndDefaults(t *testing.T) {
	raw := `{
		"schema_version": 1,
		"announcements": [
			{
				"id": "  hello-1  ",
				"revision": 0,
				"title": "  欢迎使用  ",
				"level": "   ",
				"summary": "  简介  ",
				"body": "  第一行\n\n- 列表项  ",
				"target": {
					"channels": ["stable", "stable"]
				}
			}
		]
	}`
	items, warnings, err := ParseWithWarnings([]byte(raw))
	if err != nil {
		t.Fatalf("意外错误: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("意外告警: %v", warnings)
	}
	if len(items) != 1 {
		t.Fatalf("期望 1 条公告，得到 %d", len(items))
	}
	got := items[0]
	if got.ID != "hello-1" || got.Revision != 1 || got.Key() != "hello-1@1" {
		t.Fatalf("id/revision 不符: %+v", got)
	}
	if got.Title != "欢迎使用" || got.Level != LevelInfo {
		t.Fatalf("title/level 默认值不符: %+v", got)
	}
	if got.Summary != "简介" || got.Body != "第一行\n\n- 列表项" {
		t.Fatalf("summary/body 不符: %q / %q", got.Summary, got.Body)
	}
	if got.Target == nil || !reflect.DeepEqual(got.Target.Channels, []string{"stable"}) {
		t.Fatalf("target.channels 未去重: %+v", got.Target)
	}
}

func TestParseToleranceAndValidation(t *testing.T) {
	longID := strings.Repeat("a", 129)
	longTitle := strings.Repeat("中", 201)
	raw := `{
		"schema_version": 1,
		"announcements": [
			"not-an-object",
			{"id": "", "title": "空 id"},
			{"id": "has space", "title": "id 含空白"},
			{"id": "bad\nid", "title": "id 含控制字符"},
			{"id": "` + longID + `", "title": "id 过长"},
			{"id": "bad-title", "title": "   "},
			{"id": "long-title", "title": "` + longTitle + `"},
			{"id": "bad-level", "title": "级别非法", "level": "notice"},
			{"id": "bad-window", "title": "时间倒置", "starts_at": "2026-12-02T00:00:00Z", "expires_at": "2026-12-02T00:00:00Z"},
			{"id": "bad-min", "title": "最小版本非法", "target": {"min_version": "v1.2.3"}},
			{"id": "bad-max", "title": "最大版本非法", "target": {"max_version": "1.2"}},
			{"id": "bad-range", "title": "版本倒置", "target": {"min_version": "2.0.0", "max_version": "1.9.9"}},
			{"id": "bad-chan", "title": "通道非法", "target": {"channels": ["nightly"]}},
			{"id": "valid-1", "revision": 2, "title": "有效公告", "level": "warning", "target": {}},
			{"id": "valid-1", "revision": 2, "title": "重复公告", "level": "danger"},
			{"id": "valid-1", "revision": 3, "title": "新修订版", "level": "danger"}
		]
	}`
	items, warnings, err := ParseWithWarnings([]byte(raw))
	if err != nil {
		t.Fatalf("单条非法不应导致整体失败: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("期望保留 2 条有效公告，得到 %d: %+v", len(items), items)
	}
	if items[0].Key() != "valid-1@2" || items[0].Title != "有效公告" || items[0].Target != nil {
		t.Fatalf("第一条有效公告不符: %+v", items[0])
	}
	if items[1].Key() != "valid-1@3" {
		t.Fatalf("第二条有效公告不符: %+v", items[1])
	}
	if len(warnings) != 14 {
		t.Fatalf("期望 14 条告警，得到 %d: %v", len(warnings), warnings)
	}
}

func TestParseDuplicateAfterInvalidFirst(t *testing.T) {
	raw := `{
		"schema_version": 1,
		"announcements": [
			{"id": "same", "revision": 1, "title": "无效", "level": "bad"},
			{"id": "same", "revision": 1, "title": "有效", "level": "info"}
		]
	}`
	items, warnings, err := ParseWithWarnings([]byte(raw))
	if err != nil {
		t.Fatalf("意外错误: %v", err)
	}
	if len(items) != 1 || items[0].Title != "有效" {
		t.Fatalf("期望保留后续有效项: %+v", items)
	}
	if len(warnings) != 1 {
		t.Fatalf("期望 1 条告警，得到 %d: %v", len(warnings), warnings)
	}
}

func TestParseActionsSanitizationAndCap(t *testing.T) {
	raw := `{
		"schema_version": 1,
		"announcements": [
			{
				"id": "act-test",
				"title": "操作测试",
				"actions": [
					{"label": "  ", "kind": "open_update"},
					{"label": "HTTP", "kind": "url", "target": "http://example.com"},
					{"label": "JS", "kind": "url", "target": "javascript:alert(1)"},
					{"label": "缺Host", "kind": "url", "target": "https:///path"},
					{"label": "双斜杠", "kind": "route", "target": "//evil.com"},
					{"label": "无前导斜杠", "kind": "route", "target": "accounts"},
					{"label": "含反斜杠", "kind": "route", "target": "/accounts\\x"},
					{"label": "含空白", "kind": "route", "target": "/accounts?a=1 2"},
					{"label": "未知路由", "kind": "route", "target": "/unknown"},
					{"label": "非法tab", "kind": "route", "target": "/config?tab=secret"},
					{"label": "空tab", "kind": "route", "target": "/config?tab="},
					{"label": "未知类型", "kind": "exec", "target": "rm"},
					{"label": "文档", "kind": "url", "target": "https://example.com/docs", "primary": true},
					{"label": "配置池", "kind": "route", "target": "/config?tab=pool"},
					{"label": "去更新", "kind": "open_update", "target": "should-be-cleared"},
					{"label": "被截断", "kind": "route", "target": "/logs"}
				]
			}
		]
	}`
	items, warnings, err := ParseWithWarnings([]byte(raw))
	if err != nil {
		t.Fatalf("意外错误: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("期望 1 条公告，得到 %d", len(items))
	}
	want := []Action{
		{Label: "文档", Kind: ActionURL, Target: "https://example.com/docs", Primary: true},
		{Label: "配置池", Kind: ActionRoute, Target: "/config?tab=pool"},
		{Label: "去更新", Kind: ActionOpenUpdate, Target: ""},
	}
	if !reflect.DeepEqual(items[0].Actions, want) {
		t.Fatalf("actions 不符:\n得到: %+v\n期望: %+v", items[0].Actions, want)
	}
	if len(warnings) != 13 {
		t.Fatalf("期望 12 条非法操作告警 + 1 条截断告警（共 13），得到 %d: %v", len(warnings), warnings)
	}
}

func TestParseValidRoutesAndNoActions(t *testing.T) {
	raw := `{
		"schema_version": 1,
		"announcements": [
			{
				"id": "routes-ok",
				"title": "所有允许路由",
				"actions": [
					{"label": "账号", "kind": "route", "target": "/accounts"},
					{"label": "配置日志", "kind": "route", "target": "/config?tab=logs"},
					{"label": "配置默认", "kind": "route", "target": "/config"}
				]
			},
			{
				"id": "all-bad-actions",
				"title": "全部非法",
				"actions": [
					{"label": "坏", "kind": "url", "target": "ftp://example.com"}
				]
			}
		]
	}`
	items, warnings, err := ParseWithWarnings([]byte(raw))
	if err != nil {
		t.Fatalf("意外错误: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("期望 2 条公告，得到 %d", len(items))
	}
	if len(items[0].Actions) != 3 {
		t.Fatalf("期望 3 个有效操作，得到 %+v", items[0].Actions)
	}
	if items[1].Actions != nil {
		t.Fatalf("全部非法操作应置空，得到 %+v", items[1].Actions)
	}
	if len(warnings) != 1 {
		t.Fatalf("期望 1 条告警，得到 %v", warnings)
	}
}

func TestParseMaxAnnouncementsTruncation(t *testing.T) {
	buildFeed := func(entries []string) []byte {
		return []byte(`{"schema_version":1,"announcements":[` + strings.Join(entries, ",") + `]}`)
	}
	makeValid := func(n int) []string {
		entries := make([]string, n)
		for i := range n {
			entries[i] = fmt.Sprintf(`{"id":"item-%03d","title":"标题 %d"}`, i, i)
		}
		return entries
	}

	// 105 条有效公告：仅保留前 100 条并输出 1 条截断告警。
	items, warnings, err := ParseWithWarnings(buildFeed(makeValid(MaxAnnouncements + 5)))
	if err != nil {
		t.Fatalf("意外错误: %v", err)
	}
	if len(items) != MaxAnnouncements {
		t.Fatalf("期望保留 %d 条公告，得到 %d", MaxAnnouncements, len(items))
	}
	if items[0].ID != "item-000" || items[MaxAnnouncements-1].ID != fmt.Sprintf("item-%03d", MaxAnnouncements-1) {
		t.Fatalf("保留区间不符: 首=%s 尾=%s", items[0].ID, items[MaxAnnouncements-1].ID)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "截断") {
		t.Fatalf("期望 1 条截断告警，得到 %v", warnings)
	}

	// 100 条有效 + 1 条无效：不应触发截断告警。
	withInvalid := append(makeValid(MaxAnnouncements), `{"id":"","title":"无效"}`)
	items, warnings, err = ParseWithWarnings(buildFeed(withInvalid))
	if err != nil || len(items) != MaxAnnouncements {
		t.Fatalf("意外结果: err=%v len=%d", err, len(items))
	}
	if len(warnings) != 1 || strings.Contains(warnings[0], "截断") {
		t.Fatalf("期望仅 1 条非截断告警，得到 %v", warnings)
	}

	// 100 条有效 + 1 条重复：不应触发截断告警。
	withDup := append(makeValid(MaxAnnouncements), `{"id":"item-000","title":"重复"}`)
	items, warnings, err = ParseWithWarnings(buildFeed(withDup))
	if err != nil || len(items) != MaxAnnouncements {
		t.Fatalf("意外结果: err=%v len=%d", err, len(items))
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "重复") {
		t.Fatalf("期望仅 1 条重复告警，得到 %v", warnings)
	}
}

func TestParseRevisionAndCharacterValidation(t *testing.T) {
	raw := fmt.Sprintf(`{
		"schema_version": 1,
		"announcements": [
			{"id": "rev-neg", "revision": -1, "title": "负修订号"},
			{"id": "rev-over", "revision": %d, "title": "超出 JS 安全整数"},
			{"id": "bad@id", "title": "id 含 @"},
			{"id": "zwsp\u200bid", "title": "id 含零宽空格"},
			{"id": "title-ctrl", "title": "含\n换行"},
			{"id": "title-nul", "title": "含\u0000空字符"},
			{"id": "title-bidi", "title": "含\u202e控制符"},
			{"id": "rev-max", "revision": %d, "title": "边界修订号"}
		]
	}`, int64(MaxRevision)+1, MaxRevision)
	items, warnings, err := ParseWithWarnings([]byte(raw))
	if err != nil {
		t.Fatalf("意外错误: %v", err)
	}
	if len(items) != 1 || items[0].ID != "rev-max" || items[0].Revision != MaxRevision {
		t.Fatalf("期望仅保留 rev-max@%d，得到 %+v", MaxRevision, items)
	}
	if len(warnings) != 7 {
		t.Fatalf("期望 7 条告警，得到 %d: %v", len(warnings), warnings)
	}
}

func TestParseFieldCaps(t *testing.T) {
	okSummary := strings.Repeat("中", MaxSummaryRunes)
	tooLongSummary := strings.Repeat("中", MaxSummaryRunes+1)
	okBody := strings.Repeat("a", MaxBodyBytes)
	tooLongBody := strings.Repeat("a", MaxBodyBytes+1)
	okLabel := strings.Repeat("中", MaxActionLabelRunes)
	tooLongLabel := strings.Repeat("中", MaxActionLabelRunes+1)
	urlPrefix := "https://example.com/"
	okTarget := urlPrefix + strings.Repeat("a", MaxActionTargetLen-len(urlPrefix))
	tooLongTarget := okTarget + "a"

	raw := fmt.Sprintf(`{
		"schema_version": 1,
		"announcements": [
			{"id": "sum-over", "title": "summary 超限", "summary": %q},
			{"id": "body-over", "title": "body 超限", "body": %q},
			{
				"id": "caps-ok",
				"title": "边界通过",
				"summary": %q,
				"body": %q,
				"actions": [
					{"label": %q, "kind": "open_update"},
					{"label": "label-ctrl\u200b", "kind": "open_update"},
					{"label": "target-over", "kind": "url", "target": %q},
					{"label": %q, "kind": "url", "target": %q}
				]
			}
		]
	}`, tooLongSummary, tooLongBody, okSummary, okBody, tooLongLabel, tooLongTarget, okLabel, okTarget)
	items, warnings, err := ParseWithWarnings([]byte(raw))
	if err != nil {
		t.Fatalf("意外错误: %v", err)
	}
	if len(items) != 1 || items[0].ID != "caps-ok" {
		t.Fatalf("期望仅保留 caps-ok，得到 %+v", items)
	}
	if len(items[0].Actions) != 1 || items[0].Actions[0].Label != okLabel || items[0].Actions[0].Target != okTarget {
		t.Fatalf("边界 action 不符: %+v", items[0].Actions)
	}
	if len(warnings) != 5 {
		t.Fatalf("期望 5 条告警（summary、body、label 超限、label 格式字符、target 超限），得到 %d: %v", len(warnings), warnings)
	}
}

func TestParseURLAndRouteHardening(t *testing.T) {
	raw := `{
		"schema_version": 1,
		"announcements": [
			{
				"id": "hardening",
				"title": "URL 与路由加固",
				"actions": [
					{"label": "空主机名带端口", "kind": "url", "target": "https://:443/path"},
					{"label": "userinfo钓鱼", "kind": "url", "target": "https://github.com@evil.com"},
					{"label": "URL含反斜杠", "kind": "url", "target": "https://example.com\\evil"},
					{"label": "URL含控制符", "kind": "url", "target": "https://example.com/a\nb"},
					{"label": "非tab查询含井号", "kind": "route", "target": "/accounts?a=1#frag"},
					{"label": "非config非法转义", "kind": "route", "target": "/accounts?a=%zz"},
					{"label": "config重复tab", "kind": "route", "target": "/config?tab=pool&tab=logs"},
					{"label": "合法URL", "kind": "url", "target": "https://example.com:8443/path?x=1"},
					{"label": "合法accounts查询", "kind": "route", "target": "/accounts?status=active"}
				]
			}
		]
	}`
	items, warnings, err := ParseWithWarnings([]byte(raw))
	if err != nil {
		t.Fatalf("意外错误: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("期望 1 条公告，得到 %d", len(items))
	}
	want := []Action{
		{Label: "合法URL", Kind: ActionURL, Target: "https://example.com:8443/path?x=1"},
		{Label: "合法accounts查询", Kind: ActionRoute, Target: "/accounts?status=active"},
	}
	if !reflect.DeepEqual(items[0].Actions, want) {
		t.Fatalf("actions 不符:\n得到: %+v\n期望: %+v", items[0].Actions, want)
	}
	if len(warnings) != 7 {
		t.Fatalf("期望 7 条告警，得到 %d: %v", len(warnings), warnings)
	}
}

func TestFilterChannelNormalizationAndExactBounds(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	items := []Item{
		{ID: "exact-ver", Revision: 1, Title: "精确版本", Level: LevelInfo, Target: &Target{MinVersion: "1.16.2", MaxVersion: "1.16.2"}},
		{ID: "both-channels", Revision: 1, Title: "双通道", Level: LevelInfo, Target: &Target{Channels: []string{"stable", "prerelease"}}},
		{ID: "pre-only", Revision: 1, Title: "仅预发布", Level: LevelInfo, Target: &Target{Channels: []string{"prerelease"}}},
		{ID: "stable-only", Revision: 1, Title: "仅正式", Level: LevelInfo, Target: &Target{Channels: []string{"stable"}}},
	}

	assertIDs(t, "大小写与空白 prerelease", Filter(items, now, "1.16.2", "  PreRelease \t"), []string{
		"both-channels", "exact-ver", "pre-only",
	})
	assertIDs(t, "低于精确版本", Filter(items, now, "1.16.1", "stable"), []string{
		"both-channels", "stable-only",
	})
	assertIDs(t, "高于精确版本", Filter(items, now, "1.16.3", "stable"), []string{
		"both-channels", "stable-only",
	})
	assertIDs(t, "未知通道归入 stable", Filter(items, now, "1.16.2", "  OTHER "), []string{
		"both-channels", "exact-ver", "stable-only",
	})
}

func TestFilterWindowAndTarget(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	before := now.Add(-time.Second)
	after := now.Add(time.Second)

	items := []Item{
		{ID: "starts-eq-now", Revision: 1, Title: "开始边界", Level: LevelInfo, StartsAt: &now},
		{ID: "starts-future", Revision: 1, Title: "未开始", Level: LevelInfo, StartsAt: &after},
		{ID: "expires-eq-now", Revision: 1, Title: "过期边界", Level: LevelInfo, ExpiresAt: &now},
		{ID: "expires-future", Revision: 1, Title: "未过期", Level: LevelInfo, ExpiresAt: &after},
		{ID: "active-window", Revision: 1, Title: "窗口内", Level: LevelInfo, StartsAt: &before, ExpiresAt: &after},
		{ID: "beta-range", Revision: 1, Title: "预发布范围", Level: LevelInfo, Target: &Target{MinVersion: "1.16.2-beta.1", MaxVersion: "1.16.2-beta.4", Channels: []string{"prerelease"}}},
		{ID: "beta-above", Revision: 1, Title: "预发布下限", Level: LevelInfo, Target: &Target{MinVersion: "1.16.2-beta.5"}},
		{ID: "stable-only", Revision: 1, Title: "仅正式通道", Level: LevelInfo, Target: &Target{Channels: []string{"stable"}}},
		{ID: "ver-only", Revision: 1, Title: "仅版本", Level: LevelInfo, Target: &Target{MinVersion: "1.16.0", MaxVersion: "1.16.2"}},
	}

	gotBeta := Filter(items, now, "1.16.2-beta.4", "prerelease")
	assertIDs(t, "prerelease 1.16.2-beta.4", gotBeta, []string{
		"active-window", "beta-range", "expires-future", "starts-eq-now", "ver-only",
	})

	// 通道非 "prerelease" 时按 "stable" 处理
	gotStable := Filter(items, now, "1.16.2", "unknown")
	assertIDs(t, "stable 1.16.2", gotStable, []string{
		"active-window", "beta-above", "expires-future", "stable-only", "starts-eq-now", "ver-only",
	})

	// 非语义化版本号应排除所有带版本限制的公告，但保留无版本限制的公告
	gotDev := Filter(items, now, "dev", "stable")
	assertIDs(t, "dev build", gotDev, []string{
		"active-window", "expires-future", "stable-only", "starts-eq-now",
	})

	// 带 SemVer +build 构建元数据的本机版本：比较时忽略 +build，正常匹配对应版本区间
	gotBetaBuild := Filter(items, now, "1.16.2-beta.4+my-patch", "prerelease")
	assertIDs(t, "prerelease 1.16.2-beta.4+my-patch", gotBetaBuild, []string{
		"active-window", "beta-range", "expires-future", "starts-eq-now", "ver-only",
	})
	gotStableBuild := Filter(items, now, "1.16.2+patch4", "stable")
	assertIDs(t, "stable 1.16.2+patch4", gotStableBuild, []string{
		"active-window", "beta-above", "expires-future", "stable-only", "starts-eq-now", "ver-only",
	})
	// 简写版本或非法 +build 仍排除带版本限制的公告
	for _, bad := range []string{"1.16+patch4", "1.16.2+"} {
		assertIDs(t, "invalid build "+bad, Filter(items, now, bad, "stable"), []string{
			"active-window", "expires-future", "stable-only", "starts-eq-now",
		})
	}

	// 空结果应返回非 nil 切片
	empty := Filter(nil, now, "1.0.0", "stable")
	if empty == nil || len(empty) != 0 {
		t.Fatalf("期望返回非 nil 空切片，得到 %#v", empty)
	}
}

func TestFilterSortingAndImmutability(t *testing.T) {
	t1 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	t2CST := t2.In(time.FixedZone("CST", 8*3600))

	input := []Item{
		{ID: "b", Revision: 1, Title: "rev1", Level: LevelInfo, PublishedAt: &t2},
		{ID: "b", Revision: 2, Title: "rev2", Level: LevelInfo, PublishedAt: &t2CST},
		{ID: "a", Revision: 1, Title: "a-t2", Level: LevelInfo, PublishedAt: &t2},
		{ID: "old", Revision: 1, Title: "old", Level: LevelInfo, PublishedAt: &t1},
		{ID: "no-pub", Revision: 1, Title: "no-pub", Level: LevelInfo},
		{ID: "warn", Revision: 1, Title: "warn", Level: LevelWarning, PublishedAt: &t1},
		{ID: "danger", Revision: 1, Title: "danger", Level: LevelDanger},
		{ID: "pinned", Revision: 1, Title: "pinned", Level: LevelInfo, Pinned: true},
		{ID: "urgent", Revision: 1, Title: "urgent", Level: LevelInfo, Urgent: true},
		{ID: "urgent-pinned", Revision: 1, Title: "urgent-pinned", Level: LevelInfo, Urgent: true, Pinned: true},
	}
	snapshot := make([]Item, len(input))
	copy(snapshot, input)

	got := Filter(input, time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), "1.0.0", "stable")
	wantKeys := []string{
		"urgent-pinned@1",
		"urgent@1",
		"pinned@1",
		"danger@1",
		"warn@1",
		"a@1",
		"b@2",
		"b@1",
		"old@1",
		"no-pub@1",
	}
	gotKeys := make([]string, len(got))
	for i, it := range got {
		gotKeys[i] = it.Key()
	}
	if !reflect.DeepEqual(gotKeys, wantKeys) {
		t.Fatalf("排序结果不符:\n得到: %v\n期望: %v", gotKeys, wantKeys)
	}
	if !reflect.DeepEqual(input, snapshot) {
		t.Fatalf("Filter 不得修改入参切片")
	}
}

func assertIDs(t *testing.T, label string, got []Item, want []string) {
	t.Helper()
	ids := make([]string, len(got))
	for i, it := range got {
		ids[i] = it.ID
	}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("[%s] 筛选结果不符:\n得到: %v\n期望: %v", label, ids, want)
	}
}
