// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/logfmt"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
	"github.com/yreidev/workbuddy2api-panel/internal/usage"
)

const (
	CheckinClaimed     = "claimed"
	CheckinAlready     = "already"
	CheckinUnavailable = "unavailable"
	CheckinFailed      = "failed"
)

var (
	// ErrCheckinUnsupported 账号所属平台不支持网关自动或手动签到。
	ErrCheckinUnsupported = errors.New("该平台暂不支持签到")
	// ErrCheckinPersist 签到已完成上游交互但写入本地平台文件失败。
	ErrCheckinPersist = errors.New("保存平台签到状态失败")
)

// ProviderCheckinDelay 批量签到账号间节流间隔，避免连发触发上游限流；测试可置 0。
var ProviderCheckinDelay = 1500 * time.Millisecond

var (
	checkinCST = time.FixedZone("CST", 8*60*60)
	checkinNow = time.Now
)

// CheckinStatus 记录平台账号最近一次每日签到的结果，不与 WorkBuddy 积分流水混记。
type CheckinStatus struct {
	CheckedAt    time.Time `json:"checked_at"`
	Day          string    `json:"day,omitempty"` // 北京时间 2006-01-02
	Status       string    `json:"status"`
	Credits      *float64  `json:"credits,omitempty"`
	ExtraCredits *float64  `json:"extra_credits,omitempty"`
	Unit         string    `json:"unit,omitempty"`
	Message      string    `json:"message,omitempty"`
	QuotaError   string    `json:"quota_error,omitempty"`
}

type checkinAdapter interface {
	Checkin(context.Context, string, Credential, string) (CheckinStatus, error)
}

type checkinFlight struct {
	ownerCanceled bool
	done          chan struct{}
	status        CheckinStatus
	err           error
}

// SupportsCheckin 判断平台账号的目标集合是否支持签到（当前仅 Trae 国内版开放官方桌面端每日签到接口）。
func SupportsCheckin(targets []string) bool {
	return slices.Contains(targets, "traework:cn") || slices.Contains(targets, "traecode:cn")
}

func checkinTarget(targets []string) string {
	if slices.Contains(targets, "traecode:cn") {
		return "traecode:cn"
	}
	if slices.Contains(targets, "traework:cn") {
		return "traework:cn"
	}
	return ""
}

func checkinDay(now time.Time) string {
	return now.In(checkinCST).Format("2006-01-02")
}

func traePayHeaders(c Credential) http.Header {
	h := traeHeaders(c, true)
	h.Set("Content-Type", "application/json")
	h.Set("Origin", "https://work.trae.cn")
	h.Set("Sec-Fetch-Site", "same-site")
	// fetchEntitlementUsage 直接调用网页端 fetch，不经过会话请求的自定义头拦截器。
	h.Del("X-Trae-Client-Type")
	h.Del("X-Trae-User-Timezone")
	h.Del("X-Preferenced-Language")
	return h
}

// traeCheckinHeaders 对齐官方 Trae CN 3.4.28 主进程 _requestCheckinCredits（electron.net.fetch + _applyUgDeviceHeaders）。
func traeCheckinHeaders(c Credential, deviceID string) http.Header {
	h := traeAuthHeaders(c)
	h.Del("X-Cloudide-Token")
	h.Set("Authorization", "Cloud-IDE-JWT "+c.AccessToken)
	h.Set("X-Device-Id", deviceID)
	h.Set("X-Device-Type", "linux")
	h.Set("X-Os-Version", "Linux")
	h.Set("X-App-Version", traeVersion)
	h.Set("X-Rust-Request-Timeout", "30000")
	return h
}

func positiveFiniteNumber(v any) *float64 {
	n, ok := v.(float64)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return nil
	}
	norm := usage.NormalizeCredit(n)
	return &norm
}

func cleanCheckinText(s string) string {
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = s[:idx]
	}
	return logfmt.Truncate(logfmt.MaskIPs(s), 200)
}

func cloneCheckinStatus(s CheckinStatus) CheckinStatus {
	out := s
	if s.Credits != nil {
		v := *s.Credits
		out.Credits = &v
	}
	if s.ExtraCredits != nil {
		v := *s.ExtraCredits
		out.ExtraCredits = &v
	}
	return out
}

func normalizeCheckinStatus(c *CheckinStatus) *CheckinStatus {
	if c == nil {
		return nil
	}
	out := *c
	if c.Credits != nil {
		out.Credits = positiveFiniteNumber(*c.Credits)
	}
	if c.ExtraCredits != nil {
		out.ExtraCredits = positiveFiniteNumber(*c.ExtraCredits)
	}
	return &out
}

func checkTraeBusinessCode(obj map[string]any, step string) (int64, string, error) {
	if obj == nil {
		return 0, "", nil
	}
	rawCode, exists := obj["code"]
	if !exists || rawCode == nil {
		return 0, "", nil
	}
	code, ok := rawCode.(float64)
	if !ok || math.IsNaN(code) || math.IsInf(code, 0) || code != math.Trunc(code) {
		return 0, "", fmt.Errorf("Trae %s响应的 code 字段不是有效整数", step)
	}
	intCode := int64(code)
	if intCode != 0 {
		msg := cleanCheckinText(text(obj["message"]))
		if msg == "" {
			msg = cleanCheckinText(text(obj["msg"]))
		}
		if msg != "" {
			return intCode, msg, fmt.Errorf("Trae %s业务拒绝 (code=%d): %s", step, intCode, msg)
		}
		return intCode, "", fmt.Errorf("Trae %s业务拒绝 (code=%d)", step, intCode)
	}
	return 0, "", nil
}

func traeCheckinPost(ctx context.Context, client *http.Client, endpoint string, body []byte, headers http.Header) (map[string]any, error) {
	resp, err := request(ctx, client, "POST", endpoint, body, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &Error{Status: resp.StatusCode, Code: http.StatusText(resp.StatusCode)}
	}
	const maxJSONBody = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody+1))
	if err != nil {
		return nil, fmt.Errorf("读取签到响应: %w", err)
	}
	if len(raw) > maxJSONBody {
		return nil, errors.New("签到响应超过 1 MiB")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, errors.New("签到响应不是有效的 JSON 对象")
	}
	return obj, nil
}

// Checkin 对齐官方 Trae CN 桌面端主进程 _requestCheckinCredits：先查 status（校验 enable、checked_in、did_checked_in），未签时再发 claim。
func (t *Trae) Checkin(ctx context.Context, _ string, c Credential, checkinDeviceID string) (CheckinStatus, error) {
	base := t.PayBase
	if base == "" {
		base = "https://api.trae.cn"
	}
	did, explicitDID := resolveTraeCheckinDeviceID(checkinDeviceID, c)
	h := traeCheckinHeaders(c, did)
	ctx = upstream.WithClientProfile(ctx, upstream.ProfileTraeAuth)
	payload := []byte(`{"req_source":1}`)

	statusObj, err := traeCheckinPost(ctx, t.HTTP, base+"/trae/api/v2/ug/checkin_credits/status", payload, h)
	if err != nil {
		return CheckinStatus{}, fmt.Errorf("Trae 签到状态查询: %w", err)
	}
	if _, _, err := checkTraeBusinessCode(statusObj, "签到状态查询"); err != nil {
		return CheckinStatus{}, err
	}
	enable, okEnable := statusObj["enable"].(bool)
	checkedIn, okChecked := statusObj["checked_in"].(bool)
	if !okEnable || !okChecked {
		return CheckinStatus{}, errors.New("Trae 签到状态响应缺少有效的 enable 或 checked_in 字段")
	}
	credits := positiveFiniteNumber(statusObj["credits"])
	extraCredits := positiveFiniteNumber(statusObj["extra_credits"])
	if !enable {
		return CheckinStatus{
			Status:  CheckinUnavailable,
			Message: "官方未开放每日签到",
		}, nil
	}
	if checkedIn {
		return CheckinStatus{
			Status:       CheckinAlready,
			Credits:      credits,
			ExtraCredits: extraCredits,
			Unit:         "credits",
			Message:      "今日已签到",
		}, nil
	}
	if didCheckedIn, ok := statusObj["did_checked_in"].(bool); ok && didCheckedIn {
		return CheckinStatus{}, errors.New("Trae 签到预检拒绝: 该设备 ID (did) 今日已为其他账号签到，每台设备每日限签 1 个号")
	}

	claimObj, err := traeCheckinPost(ctx, t.HTTP, base+"/trae/api/v2/ug/checkin_credits/claim", payload, h)
	if err != nil {
		return CheckinStatus{}, fmt.Errorf("Trae 签到领取: %w", err)
	}
	if code, msg, err := checkTraeBusinessCode(claimObj, "签到领取"); err != nil {
		switch {
		case code == 9095:
			return CheckinStatus{}, errors.New("Trae 签到领取业务拒绝 (code=9095): 该设备 ID (did) 今日已为其他账号签到，每台设备每日限签 1 个号")
		case code == 9074 && !explicitDID:
			if msg != "" {
				return CheckinStatus{}, fmt.Errorf("Trae 签到领取业务拒绝 (code=9074): %s（请重新网页授权登录，或在账号设置填写客户端 storage.json 的 did）", msg)
			}
			return CheckinStatus{}, errors.New("Trae 签到领取业务拒绝 (code=9074)：请重新网页授权登录，或在账号设置填写客户端 storage.json 的 did")
		default:
			return CheckinStatus{}, err
		}
	}
	if claimObj != nil {
		if credits == nil {
			credits = positiveFiniteNumber(claimObj["credits"])
		}
		if extraCredits == nil {
			extraCredits = positiveFiniteNumber(claimObj["extra_credits"])
		}
	}
	return CheckinStatus{
		Status:       CheckinClaimed,
		Credits:      credits,
		ExtraCredits: extraCredits,
		Unit:         "credits",
		Message:      "签到成功",
	}, nil
}

// Checkin 对指定平台账号立即执行一次签到预检与领取，并在新领取成功后强制刷新官方额度。
func (m *Manager) Checkin(ctx context.Context, id string) (CheckinStatus, error) {
	status, _, err := m.checkinAccount(ctx, id, false)
	return status, err
}

func (m *Manager) checkinAccount(ctx context.Context, id string, skipDoneToday bool) (CheckinStatus, bool, error) {
	for {
		m.mu.Lock()
		rt := m.running[id]
		if rt == nil {
			m.mu.Unlock()
			return CheckinStatus{}, false, os.ErrNotExist
		}
		var account Account
		for _, a := range m.data.Accounts {
			if a.ID == id {
				account = a
				break
			}
		}
		target := checkinTarget(account.Targets)
		if target == "" {
			m.mu.Unlock()
			return CheckinStatus{}, false, ErrCheckinUnsupported
		}
		today := checkinDay(checkinNow())
		if skipDoneToday && account.LastCheckin != nil && account.LastCheckin.Day == today {
			switch account.LastCheckin.Status {
			case CheckinClaimed, CheckinAlready, CheckinUnavailable:
				prev := cloneCheckinStatus(*account.LastCheckin)
				m.mu.Unlock()
				return prev, true, nil
			}
		}
		if rt.importing {
			m.mu.Unlock()
			return CheckinStatus{}, false, errors.New("账号正在导入凭证，请稍后签到")
		}
		if flight := rt.checkinFlight; flight != nil {
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return CheckinStatus{}, false, ctx.Err()
			case <-flight.done:
				if err := ctx.Err(); err != nil {
					return CheckinStatus{}, false, err
				}
				if flight.ownerCanceled {
					continue
				}
				return cloneCheckinStatus(flight.status), false, flight.err
			}
		}
		flight := &checkinFlight{
			done:   make(chan struct{}),
			status: CheckinStatus{CheckedAt: checkinNow(), Day: today, Status: CheckinFailed, Message: "平台账号签到异常退出"},
			err:    errors.New("平台账号签到异常退出"),
		}
		rt.checkinFlight = flight
		rt.inFlight++
		m.mu.Unlock()

		var completed bool
		var status CheckinStatus
		var runErr error
		func() {
			defer func() {
				m.mu.Lock()
				if rt.checkinFlight == flight {
					rt.checkinFlight = nil
				}
				if !completed {
					flight.ownerCanceled = true
				}
				close(flight.done)
				rt.inFlight--
				m.wakeLocked()
				m.mu.Unlock()
			}()
			rctx, err := m.route(ctx, account.ProxyID)
			if err == nil {
				var credential Credential
				credential, err = m.credential(rctx, id, target)
				if err == nil {
					adapter, ok := m.adapters[strings.Split(target, ":")[0]].(checkinAdapter)
					if !ok {
						err = ErrCheckinUnsupported
					} else {
						checkinDID := account.CheckinDeviceID
						m.mu.Lock()
						for _, cur := range m.data.Accounts {
							if cur.ID == id {
								checkinDID = cur.CheckinDeviceID
								break
							}
						}
						m.mu.Unlock()
						status, err = adapter.Checkin(rctx, target, credential, checkinDID)
					}
				}
			}
			if err != nil && ctx.Err() != nil {
				return
			}
			now := checkinNow()
			day := checkinDay(now)
			if err != nil {
				cleanMsg := cleanCheckinText(err.Error())
				status = CheckinStatus{
					CheckedAt: now,
					Day:       day,
					Status:    CheckinFailed,
					Message:   cleanMsg,
				}
				if errors.Is(err, ErrCheckinUnsupported) {
					runErr = ErrCheckinUnsupported
				} else {
					runErr = errors.New(cleanMsg)
				}
			} else {
				status.CheckedAt = now
				status.Day = day
			}
			m.mu.Lock()
			for i := range m.data.Accounts {
				if m.data.Accounts[i].ID == id {
					prev := m.data.Accounts[i].LastCheckin
					saved := cloneCheckinStatus(status)
					m.data.Accounts[i].LastCheckin = &saved
					if saveErr := m.saveLocked(); saveErr != nil {
						m.data.Accounts[i].LastCheckin = prev
						if runErr == nil {
							runErr = fmt.Errorf("%w: %s", ErrCheckinPersist, cleanCheckinText(saveErr.Error()))
						}
					} else if runErr == nil && status.Status == CheckinClaimed && !m.data.Accounts[i].Disabled && !rt.blocked {
						rt.coolUntil = time.Time{}
					}
					break
				}
			}
			flight.status = cloneCheckinStatus(status)
			flight.err = runErr
			completed = true
			m.mu.Unlock()

			// 额度联动刷新保持在同一单飞周期与 inFlight 保护内，使并发等待方拿到一致的新额度与 QuotaError。
			if runErr == nil && (status.Status == CheckinClaimed || (!skipDoneToday && status.Status == CheckinAlready && account.Quota == nil)) {
				qStatus, qErr := m.Quota(ctx, id, true)
				quotaErr := ""
				if qErr != nil {
					quotaErr = cleanCheckinText(qErr.Error())
				} else if qStatus.Error != "" {
					quotaErr = cleanCheckinText(qStatus.Error)
				}
				if quotaErr != "" {
					status.QuotaError = quotaErr
					m.mu.Lock()
					for i := range m.data.Accounts {
						if m.data.Accounts[i].ID == id && m.data.Accounts[i].LastCheckin != nil {
							prev := m.data.Accounts[i].LastCheckin
							updated := cloneCheckinStatus(*prev)
							updated.QuotaError = quotaErr
							m.data.Accounts[i].LastCheckin = &updated
							if err := m.saveLocked(); err != nil {
								m.data.Accounts[i].LastCheckin = prev
							}
							break
						}
					}
					flight.status = cloneCheckinStatus(status)
					m.mu.Unlock()
				}
			}
		}()
		if !completed {
			return CheckinStatus{}, false, ctx.Err()
		}
		return cloneCheckinStatus(status), false, runErr
	}
}

func formatCheckinReward(s CheckinStatus) string {
	var parts []string
	if s.Credits != nil {
		parts = append(parts, "+"+strconv.FormatFloat(*s.Credits, 'f', -1, 64))
	}
	if s.ExtraCredits != nil {
		parts = append(parts, "额外 +"+strconv.FormatFloat(*s.ExtraCredits, 'f', -1, 64))
	}
	if len(parts) == 0 {
		return ""
	}
	unit := s.Unit
	if unit == "" {
		unit = "credits"
	}
	return "（" + strings.Join(parts, "，") + " " + unit + "）"
}

// SetCheckinPacer 挂载后台自动签到的账号间节流函数（复用 scheduler 的 TaskPacing）；未挂载时回落 ProviderCheckinDelay。
func (m *Manager) SetCheckinPacer(fn func(ctx context.Context, fallback time.Duration) bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.checkinPace = fn
	m.mu.Unlock()
}

// RunCheckin 供定时排程与全量签到调用：遍历支持签到的平台账号，跳过当日已完成账号并节流执行。
func (m *Manager) RunCheckin(ctx context.Context, includeDisabled bool) {
	if m == nil {
		return
	}
	type candidate struct {
		id   string
		name string
	}
	today := checkinDay(checkinNow())
	m.mu.Lock()
	pace := m.checkinPace
	var list []candidate
	for _, a := range m.data.Accounts {
		if !SupportsCheckin(a.Targets) {
			continue
		}
		rt := m.running[a.ID]
		if rt == nil || rt.blocked || (a.Disabled && !includeDisabled) {
			continue
		}
		if a.LastCheckin != nil && a.LastCheckin.Day == today {
			switch a.LastCheckin.Status {
			case CheckinClaimed, CheckinAlready, CheckinUnavailable:
				continue
			}
		}
		list = append(list, candidate{id: a.ID, name: a.Name})
	}
	m.mu.Unlock()

	needDelay := false
	for _, item := range list {
		if ctx.Err() != nil {
			return
		}
		if needDelay {
			if pace != nil {
				if !pace(ctx, ProviderCheckinDelay) {
					return
				}
			} else if ProviderCheckinDelay > 0 {
				timer := time.NewTimer(ProviderCheckinDelay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			needDelay = false
		}
		status, skipped, err := m.checkinAccount(ctx, item.id, true)
		if skipped {
			continue
		}
		needDelay = true
		name := cleanCheckinText(item.name)
		switch {
		case err != nil:
			log.Printf("checkin trae %s(%s): 签到失败: %s", name, item.id, cleanCheckinText(err.Error()))
		case status.Status == CheckinClaimed:
			log.Printf("checkin trae %s(%s): 签到成功%s", name, item.id, formatCheckinReward(status))
		case status.Status == CheckinAlready:
			log.Printf("checkin trae %s(%s): 今天已签到（幂等）", name, item.id)
		default:
			log.Printf("checkin trae %s(%s): %s", name, item.id, cleanCheckinText(status.Message))
		}
		if status.QuotaError != "" {
			log.Printf("checkin trae %s(%s): warn 签到后刷新额度: %s", name, item.id, cleanCheckinText(status.QuotaError))
		}
	}
}
