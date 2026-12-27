// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// Package announcement 解析、校验并筛选面板公告源（docs/announcements.json）。
package announcement

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yreidev/workbuddy2api-panel/internal/changelog"
)

const (
	// SchemaVersion 当前支持的公告源结构版本。
	SchemaVersion = 1
	// MaxAnnouncements 单份公告源最多保留的有效公告条数。
	MaxAnnouncements = 100
	// MaxRevision 允许的最大修订号（与 JS Number.MAX_SAFE_INTEGER 对齐）。
	MaxRevision = 9007199254740991
	// MaxSummaryRunes 单条公告 summary 允许的最大字符数（按 Unicode 码点计）。
	MaxSummaryRunes = 500
	// MaxBodyBytes 单条公告 body 允许的最大字节数。
	MaxBodyBytes = 64 << 10
	// MaxActionLabelRunes 单个操作按钮文案允许的最大字符数（按 Unicode 码点计）。
	MaxActionLabelRunes = 64
	// MaxActionTargetLen 单个操作目标允许的最大字节长度。
	MaxActionTargetLen = 2048
	// MaxActions 单条公告最多保留的有效操作按钮数。
	MaxActions = 3

	LevelInfo    = "info"
	LevelWarning = "warning"
	LevelDanger  = "danger"

	ActionURL        = "url"
	ActionRoute      = "route"
	ActionOpenUpdate = "open_update"

	maxIDLen    = 128
	maxTitleLen = 200
)

// Feed 公告源顶层结构。
type Feed struct {
	SchemaVersion int    `json:"schema_version"`
	Announcements []Item `json:"announcements"`
}

// Target 公告投放目标条件（版本区间与更新通道）。
type Target struct {
	MinVersion string   `json:"min_version,omitempty"`
	MaxVersion string   `json:"max_version,omitempty"`
	Channels   []string `json:"channels,omitempty"`
}

// Action 公告附带的交互操作。
type Action struct {
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	Target  string `json:"target,omitempty"`
	Primary bool   `json:"primary,omitempty"`
}

// Item 单条公告。
type Item struct {
	ID          string     `json:"id"`
	Revision    int        `json:"revision"`
	Title       string     `json:"title"`
	Level       string     `json:"level"`
	Urgent      bool       `json:"urgent,omitempty"`
	Pinned      bool       `json:"pinned,omitempty"`
	Summary     string     `json:"summary,omitempty"`
	Body        string     `json:"body,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	StartsAt    *time.Time `json:"starts_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	Target      *Target    `json:"target,omitempty"`
	Actions     []Action   `json:"actions,omitempty"`
}

// Key 返回公告的唯一版本键（id@revision）。
func (it Item) Key() string { return fmt.Sprintf("%s@%d", it.ID, it.Revision) }

var allowedRoutes = map[string]bool{
	"/accounts":    true,
	"/proxies":     true,
	"/models":      true,
	"/keys":        true,
	"/usage":       true,
	"/requests":    true,
	"/packages":    true,
	"/credits":     true,
	"/taskscenter": true,
	"/config":      true,
	"/logs":        true,
}

var allowedConfigTabs = map[string]bool{
	"service":  true,
	"schedule": true,
	"pool":     true,
	"upstream": true,
	"logs":     true,
}

// Parse 解析公告源 JSON，丢弃单条告警。
func Parse(raw []byte) ([]Item, error) {
	items, _, err := ParseWithWarnings(raw)
	return items, err
}

// ParseWithWarnings 解析并逐条校验公告源 JSON。
// 顶层 JSON 非法、schema_version 不匹配或 announcements 缺失/为 null 时返回错误；
// 单条公告或单个操作非法时跳过该条并记录中文告警。
func ParseWithWarnings(raw []byte) ([]Item, []string, error) {
	var env struct {
		SchemaVersion int             `json:"schema_version"`
		Announcements json.RawMessage `json:"announcements"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, nil, fmt.Errorf("解析公告源 JSON 失败: %w", err)
	}
	if env.SchemaVersion != SchemaVersion {
		return nil, nil, fmt.Errorf("不支持的公告源版本 schema_version=%d，期望 %d", env.SchemaVersion, SchemaVersion)
	}
	// 用 RawMessage 区分缺失/显式 null 与空数组，避免拼写错误被静默当成空公告源。
	rawAnnouncements := bytes.TrimSpace(env.Announcements)
	if len(rawAnnouncements) == 0 || bytes.Equal(rawAnnouncements, []byte("null")) {
		return nil, nil, fmt.Errorf("公告源缺少 announcements 数组字段")
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(rawAnnouncements, &rawItems); err != nil {
		return nil, nil, fmt.Errorf("解析公告源 announcements 字段失败: %w", err)
	}

	capHint := min(len(rawItems), MaxAnnouncements)
	items := make([]Item, 0, capHint)
	var warnings []string
	seen := make(map[string]struct{}, capHint)

	for i, rawItem := range rawItems {
		item, itemWarnings, err := parseItem(rawItem, i)
		if err != nil {
			warnings = append(warnings, err.Error())
			continue
		}
		key := item.Key()
		if _, dup := seen[key]; dup {
			warnings = append(warnings, fmt.Sprintf("公告[%d] (%s) 与前文重复，已跳过", i, key))
			continue
		}
		if len(items) >= MaxAnnouncements {
			warnings = append(warnings, fmt.Sprintf("有效公告超过 %d 条，多余公告已截断", MaxAnnouncements))
			break
		}
		warnings = append(warnings, itemWarnings...)
		seen[key] = struct{}{}
		items = append(items, item)
	}
	return items, warnings, nil
}

func parseItem(raw json.RawMessage, idx int) (Item, []string, error) {
	var it Item
	if err := json.Unmarshal(raw, &it); err != nil {
		return Item{}, nil, fmt.Errorf("公告[%d] JSON 无效，已跳过: %w", idx, err)
	}

	it.ID = strings.TrimSpace(it.ID)
	if !validID(it.ID) {
		return Item{}, nil, fmt.Errorf("公告[%d] id 非法（须非空、长度<=%d 且不含 @、空白、控制或格式字符），已跳过", idx, maxIDLen)
	}
	if it.Revision < 0 || int64(it.Revision) > MaxRevision {
		return Item{}, nil, fmt.Errorf("公告[%d] (%s) revision %d 非法（须在 0..%d 之间，0 表示默认 1），已跳过", idx, it.ID, it.Revision, MaxRevision)
	}
	if it.Revision == 0 {
		it.Revision = 1
	}

	it.Title = strings.TrimSpace(it.Title)
	if it.Title == "" || utf8.RuneCountInString(it.Title) > maxTitleLen || hasDisallowedTextChar(it.Title) {
		return Item{}, nil, fmt.Errorf("公告[%d] (%s) title 非法（须非空、字符数<=%d 且不含控制或格式字符），已跳过", idx, it.Key(), maxTitleLen)
	}

	it.Level = strings.TrimSpace(it.Level)
	if it.Level == "" {
		it.Level = LevelInfo
	}
	if !validLevel(it.Level) {
		return Item{}, nil, fmt.Errorf("公告[%d] (%s) level %q 非法，已跳过", idx, it.Key(), it.Level)
	}

	it.Summary = strings.TrimSpace(it.Summary)
	if utf8.RuneCountInString(it.Summary) > MaxSummaryRunes {
		return Item{}, nil, fmt.Errorf("公告[%d] (%s) summary 超过 %d 个字符，已跳过", idx, it.Key(), MaxSummaryRunes)
	}
	it.Body = strings.TrimSpace(it.Body)
	if len(it.Body) > MaxBodyBytes {
		return Item{}, nil, fmt.Errorf("公告[%d] (%s) body 超过 %d 字节，已跳过", idx, it.Key(), MaxBodyBytes)
	}

	if it.StartsAt != nil && it.ExpiresAt != nil && !it.ExpiresAt.After(*it.StartsAt) {
		return Item{}, nil, fmt.Errorf("公告[%d] (%s) expires_at 必须晚于 starts_at，已跳过", idx, it.Key())
	}

	target, err := sanitizeTarget(it.Target, idx, it.Key())
	if err != nil {
		return Item{}, nil, err
	}
	it.Target = target

	actions, actionWarnings := sanitizeActions(it.Actions, idx, it.Key())
	it.Actions = actions

	return it, actionWarnings, nil
}

func validID(id string) bool {
	if id == "" || len(id) > maxIDLen {
		return false
	}
	for _, r := range id {
		if r == '@' || unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

func hasDisallowedTextChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
}

func validLevel(level string) bool {
	switch level {
	case LevelInfo, LevelWarning, LevelDanger:
		return true
	default:
		return false
	}
}

func sanitizeTarget(t *Target, idx int, key string) (*Target, error) {
	if t == nil {
		return nil, nil
	}
	minVer := strings.TrimSpace(t.MinVersion)
	maxVer := strings.TrimSpace(t.MaxVersion)
	if minVer != "" && !changelog.Valid(minVer) {
		return nil, fmt.Errorf("公告[%d] (%s) target.min_version %q 非法，已跳过", idx, key, minVer)
	}
	if maxVer != "" && !changelog.Valid(maxVer) {
		return nil, fmt.Errorf("公告[%d] (%s) target.max_version %q 非法，已跳过", idx, key, maxVer)
	}
	if minVer != "" && maxVer != "" && changelog.Compare(minVer, maxVer) > 0 {
		return nil, fmt.Errorf("公告[%d] (%s) target.min_version (%s) 大于 max_version (%s)，已跳过", idx, key, minVer, maxVer)
	}

	var channels []string
	for _, ch := range t.Channels {
		ch = strings.TrimSpace(ch)
		if ch != "stable" && ch != "prerelease" {
			return nil, fmt.Errorf("公告[%d] (%s) target.channels 含非法通道 %q，已跳过", idx, key, ch)
		}
		if !slices.Contains(channels, ch) {
			channels = append(channels, ch)
		}
	}

	if minVer == "" && maxVer == "" && len(channels) == 0 {
		return nil, nil
	}
	return &Target{
		MinVersion: minVer,
		MaxVersion: maxVer,
		Channels:   channels,
	}, nil
}

func sanitizeActions(raw []Action, idx int, key string) ([]Action, []string) {
	if len(raw) == 0 {
		return nil, nil
	}
	var (
		out      []Action
		warnings []string
		capped   bool
	)
	for j, act := range raw {
		clean, err := sanitizeAction(act)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("公告[%d] (%s) actions[%d] %s，已跳过", idx, key, j, err.Error()))
			continue
		}
		if len(out) >= MaxActions {
			if !capped {
				warnings = append(warnings, fmt.Sprintf("公告[%d] (%s) 有效操作超过 %d 个，多余操作已截断", idx, key, MaxActions))
				capped = true
			}
			continue
		}
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil, warnings
	}
	return out, warnings
}

func sanitizeAction(act Action) (Action, error) {
	act.Label = strings.TrimSpace(act.Label)
	if act.Label == "" || utf8.RuneCountInString(act.Label) > MaxActionLabelRunes || hasDisallowedTextChar(act.Label) {
		return Action{}, fmt.Errorf("label 非法（须非空、字符数<=%d 且不含控制或格式字符）", MaxActionLabelRunes)
	}
	act.Kind = strings.TrimSpace(act.Kind)
	act.Target = strings.TrimSpace(act.Target)
	if len(act.Target) > MaxActionTargetLen {
		return Action{}, fmt.Errorf("target 长度超过 %d 字节", MaxActionTargetLen)
	}

	switch act.Kind {
	case ActionURL:
		// 在 url.Parse 前拦截控制字符与反斜杠，防止解析器与浏览器行为不一致。
		for _, r := range act.Target {
			if unicode.IsControl(r) || r == '\\' {
				return Action{}, fmt.Errorf("url 目标 %q 不得包含控制字符或反斜杠", act.Target)
			}
		}
		u, err := url.Parse(act.Target)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
			return Action{}, fmt.Errorf("url 目标 %q 必须为不含用户信息且带有效主机名的 https 地址", act.Target)
		}
	case ActionRoute:
		if err := validateRoute(act.Target); err != nil {
			return Action{}, err
		}
	case ActionOpenUpdate:
		act.Target = ""
	default:
		return Action{}, fmt.Errorf("kind %q 非法", act.Kind)
	}
	return act, nil
}

func validateRoute(target string) error {
	if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
		return fmt.Errorf("route 目标 %q 须以单个 / 开头", target)
	}
	for _, r := range target {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '\\' || r == '#' {
			return fmt.Errorf("route 目标 %q 不得包含空白、控制字符、反斜杠或 #", target)
		}
	}
	path, rawQuery, hasQuery := strings.Cut(target, "?")
	if !allowedRoutes[path] {
		return fmt.Errorf("route 路径 %q 不在允许列表内", path)
	}
	if hasQuery {
		vals, err := url.ParseQuery(rawQuery)
		if err != nil {
			return fmt.Errorf("route 查询参数 %q 非法", rawQuery)
		}
		if path == "/config" {
			if tabs, ok := vals["tab"]; ok {
				if len(tabs) > 1 {
					return fmt.Errorf("route /config 不允许重复的 tab 参数")
				}
				if !allowedConfigTabs[tabs[0]] {
					return fmt.Errorf("route /config tab %q 不在允许列表内", tabs[0])
				}
			}
		}
	}
	return nil
}

// Filter 按当前时间、版本号与更新通道筛选并稳定排序公告，不修改入参切片。
func Filter(items []Item, now time.Time, version, channel string) []Item {
	normChannel := "stable"
	if strings.ToLower(strings.TrimSpace(channel)) == "prerelease" {
		normChannel = "prerelease"
	}

	out := make([]Item, 0, len(items))
	for _, it := range items {
		if it.StartsAt != nil && now.Before(*it.StartsAt) {
			continue
		}
		if it.ExpiresAt != nil && !now.Before(*it.ExpiresAt) {
			continue
		}
		if !matchesTarget(it.Target, version, normChannel) {
			continue
		}
		out = append(out, it)
	}

	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Urgent != b.Urgent {
			return a.Urgent
		}
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		if ra, rb := levelRank(a.Level), levelRank(b.Level); ra != rb {
			return ra > rb
		}
		ta, tb := publishedTime(a.PublishedAt), publishedTime(b.PublishedAt)
		if !ta.Equal(tb) {
			return ta.After(tb)
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Revision > b.Revision
	})
	return out
}

func matchesTarget(t *Target, version, normChannel string) bool {
	if t == nil {
		return true
	}
	if t.MinVersion != "" || t.MaxVersion != "" {
		if !changelog.ValidBuild(version) {
			return false
		}
		if t.MinVersion != "" && changelog.Compare(version, t.MinVersion) < 0 {
			return false
		}
		if t.MaxVersion != "" && changelog.Compare(version, t.MaxVersion) > 0 {
			return false
		}
	}
	if len(t.Channels) > 0 && !slices.Contains(t.Channels, normChannel) {
		return false
	}
	return true
}

func levelRank(level string) int {
	switch level {
	case LevelDanger:
		return 3
	case LevelWarning:
		return 2
	case LevelInfo:
		return 1
	default:
		return 0
	}
}

func publishedTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
