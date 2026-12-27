// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/proxies"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

// 批量导入多账号时在账号间留出随机节拍，避免瞬间集中发出大量初始化请求。
// 包级变量供离线单测缩短等待时长。
var (
	importAccountDelay  = 1200 * time.Millisecond
	importAccountJitter = 400 * time.Millisecond
)

func sleepImportGap(ctx context.Context) bool {
	d := importAccountDelay
	if importAccountJitter > 0 {
		d += time.Duration(rand.Int64N(int64(importAccountJitter) + 1))
	}
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// cockpitAccount 映射 cockpit tools 导出格式的单个账号。
type cockpitAccount struct {
	ID             string `json:"id"`
	Email          string `json:"email"`
	UID            string `json:"uid"`
	Nickname       string `json:"nickname"`
	AccessToken    string `json:"access_token"`
	RefreshToken   string `json:"refresh_token"`
	TokenType      string `json:"token_type"`
	ExpiresAt      int64  `json:"expires_at"`
	Domain         string `json:"domain"`
	Realm          string `json:"realm"`
	DosageNotify   string `json:"dosage_notify_code"`
	PaymentType    string `json:"payment_type"`
	Status         string `json:"status"`
	UsageUpdatedAt int64  `json:"usage_updated_at"`
	LastCheckin    int64  `json:"last_checkin_time"`
	CheckinStreak  int    `json:"checkin_streak"`
	CreatedAt      int64  `json:"created_at"`
	LastUsed       int64  `json:"last_used"`
}

// importAccounts 导入账号凭证，两种格式逐项自动识别：
//   - 网关自己的凭证（auth 文件的嵌套形 / 扁平形，即面板「导出凭证」得到的文件）：
//     企业 ID、域、设备 token 原样保留；
//   - cockpit tools 导出的账号（snake_case 字段）：没有企业 ID / 域，域按 domain 推断。
//
// 文件可以是单个对象（单个导出的 workbuddy-<uid>.json）或数组（支持嵌套与连续数组），可重复提交 file 字段。
//
//	POST /panel/api/import（旧路径 /panel/api/import/cockpit 保留，同一个处理）
//	Content-Type: multipart/form-data
//	Body: file=<json>, proxy_pool=<池 ID>（可省：空 = 新号进这个域的默认池，"-" = 新号不绑）
//
// 代理：凭证里带 proxy_url 的认出（或新建）那个代理单独指定；选了池的号都放进那个池；原来就在号池里、
// 凭证里又没带代理的号沿用原来的绑定。导入后现在不能出站的号（代理不通、在等代理、没绑代理）先不签到，
// 记进 notes。
//
// 返回 {ok, total, imported, skipped, duplicates, failed_files, errors, notes}。
func (p *Panel) importAccounts(w http.ResponseWriter, r *http.Request) {
	// 额外预留 2 MiB 给 1000 个 multipart 分段的 boundary 与头部，避免满批 1000 文件被提前截断。
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBytes+(2<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "无法解析上传表单")
		return
	}

	var items []importItem
	var errs, notes []string
	var totalBytes int64
	var fileCount, partCount, failedFiles int
	var pool string

	for {
		part, perr := mr.NextPart()
		if errors.Is(perr, io.EOF) {
			break
		}
		if perr != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(perr, &tooLarge) {
				writeErr(w, http.StatusRequestEntityTooLarge, "上传超过 32 MiB")
				return
			}
			writeErr(w, http.StatusBadRequest, "无法解析上传表单")
			return
		}
		partCount++
		if partCount > maxImportParts {
			_ = part.Close()
			writeErr(w, http.StatusBadRequest, "表单字段过多")
			return
		}
		switch part.FormName() {
		case "proxy_pool":
			rawPool, rerr := io.ReadAll(io.LimitReader(part, 256))
			_ = part.Close()
			if rerr != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(rerr, &tooLarge) {
					writeErr(w, http.StatusRequestEntityTooLarge, "上传超过 32 MiB")
					return
				}
				writeErr(w, http.StatusBadRequest, "无法解析上传表单")
				return
			}
			pool = strings.TrimSpace(string(rawPool))
		case "file":
			fileCount++
			if fileCount > maxImportFiles {
				_ = part.Close()
				writeErr(w, http.StatusBadRequest, "单批最多 1000 个文件")
				return
			}
			raw, rerr := io.ReadAll(io.LimitReader(part, (maxImportBytes-totalBytes)+1))
			_ = part.Close()
			if rerr != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(rerr, &tooLarge) {
					writeErr(w, http.StatusRequestEntityTooLarge, "上传超过 32 MiB")
					return
				}
				errs = append(errs, fmt.Sprintf("文件 %d · 读取失败", fileCount))
				failedFiles++
				continue
			}
			totalBytes += int64(len(raw))
			if totalBytes > maxImportBytes {
				writeErr(w, http.StatusRequestEntityTooLarge, "上传超过 32 MiB")
				return
			}
			prefix := fmt.Sprintf("文件 %d · ", fileCount)
			batch, serr := splitImportItems(raw)
			if serr != nil {
				errs = append(errs, prefix+serr.Error())
				failedFiles++
				continue
			}
			if len(items)+len(batch) > maxImportItems {
				writeErr(w, http.StatusBadRequest, "单批最多 50000 项")
				return
			}
			for j := range batch {
				batch[j].where = prefix + batch[j].where
			}
			items = append(items, batch...)
		default:
			_ = part.Close()
		}
	}
	if fileCount == 0 {
		writeErr(w, http.StatusBadRequest, "missing file field")
		return
	}
	if len(items) == 0 {
		writeErr(w, http.StatusBadRequest, strings.Join(errs, "；"))
		return
	}
	if p.cfg.Proxies != nil && pool != "" && pool != proxies.NoPool && p.cfg.Proxies.PoolByName(pool) != pool {
		writeErr(w, http.StatusNotFound, "代理池不存在")
		return
	}
	var imported, skipped, outboundCount int
	duplicates := 0
	seen := make(map[string]string)
	for _, entry := range items {
		item, where := entry.raw, entry.where
		var a *auth.Auth
		var msg string
		if isGatewayAuth(item) {
			a, msg = p.gatewayImportAuth(item)
		} else {
			a, msg = p.cockpitImportAuth(item)
		}
		if a == nil {
			skipped++
			errs = append(errs, where+"："+msg)
			continue
		}
		uid := a.UID
		if previous, ok := seen[uid]; ok {
			duplicates++
			skipped++
			errs = append(errs, where+"：与"+previous+"重复，已跳过")
			continue
		}
		if p.cfg.Proxies != nil && a.ProxyBinding().Empty() {
			a.SetProxyBinding(p.cfg.Proxies.Binding(uid)) // 凭证里没带绑定：已有的号沿用原来的（新号是零值）
		}

		if err := a.SaveAtomic(); err != nil {
			skipped++
			errs = append(errs, fmt.Sprintf("%s：保存凭证失败（%v）", where, err))
			continue
		}

		seen[uid] = where
		p.cfg.Pool.Add(a)
		p.cfg.Pool.Revive(uid)
		if p.cfg.Proxies != nil {
			if pool == proxies.NoPool {
				p.cfg.Proxies.Track(a, false)
			} else {
				p.cfg.Proxies.TrackInto(a, pool)
			}
			if reason := p.cfg.Proxies.Blocked(uid); reason != "" {
				notes = append(notes, fmt.Sprintf("%s：先不签到，%s", where, reason))
				imported++
				continue
			}
		}

		// 批量导入多账号时在相邻账号出站前留出随机节拍；请求已取消时跳过后续出站。
		if r.Context().Err() != nil || (outboundCount > 0 && !sleepImportGap(r.Context())) {
			notes = append(notes, where+"：请求已取消，已保存凭证并跳过初始化出站请求（余额/签到/国际激活）")
			imported++
			continue
		}
		outboundCount++

		// 顺带激活 + 余额刷新（可选签到；幂等；失败仅记日志，不阻断导入）。
		if a.IsGlobal() {
			if activated, err := p.cfg.Upstream.GlobalCompleteRegistration(a); err != nil {
				log.Printf("panel: import global 注册激活 uid=%s (%s): %v", uid, where, err)
			} else if activated {
				log.Printf("panel: import global 注册激活 uid=%s (%s) 完成", uid, where)
			}
			if claimed, err := p.cfg.Upstream.ClaimTrial(a); err != nil {
				log.Printf("panel: import global trial uid=%s (%s): %v", uid, where, err)
			} else if claimed {
				log.Printf("panel: import global trial uid=%s (%s) 已领", uid, where)
			}
		}
		if p.checkinOnAdd() && !a.IsEnterprise() {
			// 仅当 schedule.checkin_on_add=true 时在导入后立即签到；默认关闭，交由定时签到错峰执行。
			// 企业版跳过签到（上游 400 code 10001「企业账号不支持该操作」），同 loginPoll。
			// 签到成功与上游「今天已签到」幂等拒绝均标记当日已签。
			if err := p.cfg.Upstream.DailyCheckin(a); err != nil {
				if upstream.IsAlreadyCheckin(err) {
					p.cfg.Pool.NoteCheckinDone(uid)
				} else {
					log.Printf("panel: import checkin uid=%s (%s): %v", uid, where, err)
				}
			} else {
				p.cfg.Pool.NoteCheckinDone(uid)
			}
		}
		if rm, tt, expiring, earliestAt, earliestRemaining, err := p.cfg.Upstream.UserResourceDetailedWithExpiry(a, p.expiringSoonWindow()); err == nil {
			p.cfg.Pool.ReenableIfCredits(uid, rm, tt)
			p.cfg.Pool.SetCreditsDetailed(uid, rm, tt, expiring, earliestAt, earliestRemaining)
		}

		imported++
	}

	total := len(items)
	log.Printf("panel: import finished total=%d imported=%d skipped=%d", total, imported, skipped)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"total":        total,
		"imported":     imported,
		"skipped":      skipped,
		"duplicates":   duplicates,
		"failed_files": failedFiles,
		"errors":       errs,
		"notes":        notes,
	})
}

const (
	maxImportBytes = 32 << 20
	maxImportFiles = 1000
	maxImportParts = maxImportFiles + 64
	maxImportItems = 50000
)

type importItem struct {
	raw   json.RawMessage
	where string
}

// 先验证整个文件，再写入；仅展开凭证外层数组，不改对象内的数组和数字。
func splitImportItems(raw []byte) ([]importItem, error) {
	var items []importItem
	// 只解析一次数组层次。More 负责跳过空白，分隔符和闭合由标准库校验。
	var walk func(*json.Decoder, []byte, string, int) error
	walk = func(dec *json.Decoder, data []byte, path string, depth int) error {
		next := bytes.TrimLeft(data[dec.InputOffset():], ", \t\r\n")
		if len(next) == 0 || next[0] != '[' {
			if len(items) >= maxImportItems {
				return errors.New("单文件最多 50000 项")
			}
			var item json.RawMessage
			if err := dec.Decode(&item); err != nil {
				return err
			}
			items = append(items, importItem{item, path})
			return nil
		}
		if depth >= 32 {
			return fmt.Errorf("%s：数组嵌套超过 32 层", path)
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
		for i := 1; dec.More(); i++ {
			if err := walk(dec, data, fmt.Sprintf("%s[%d]", path, i), depth+1); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	}
	rest := raw
	rawObject := false
	for part := 1; ; part++ {
		rest = bytes.TrimLeft(rest, " \t\r\n\ufeff")
		if len(rest) == 0 {
			break
		}
		path := fmt.Sprintf("数组 %d", part)
		if rest[0] == '{' && part == 1 {
			path = "对象"
			rawObject = true
		} else if rest[0] != '[' || rawObject {
			return nil, fmt.Errorf("第 %d 段：请提供单个对象或连续数组", part)
		}
		dec := json.NewDecoder(bytes.NewReader(rest))
		if err := walk(dec, rest, path, 0); err != nil {
			offset := dec.InputOffset() + 1
			var syntax *json.SyntaxError
			if errors.As(err, &syntax) {
				offset = syntax.Offset
			} else if err != io.EOF && err != io.ErrUnexpectedEOF {
				return nil, err
			}
			return nil, fmt.Errorf("第 %d 段：JSON 格式错误（文件第 %d 字节）", part, int64(len(raw)-len(rest))+offset)
		}
		rest = rest[dec.InputOffset():]
	}
	if len(items) == 0 {
		return nil, errors.New("文件为空或数组没有账号")
	}
	return items, nil
}

// isGatewayAuth 报告一项是不是网关自己的凭证格式：嵌套形带 "auth"、扁平形带 "accessToken"
// （与 auth.Parse 的两种形态一致）。cockpit tools 用 snake_case 的 access_token，不会误判。
func isGatewayAuth(item json.RawMessage) bool {
	var probe map[string]json.RawMessage
	if json.Unmarshal(item, &probe) != nil {
		return false
	}
	_, nested := probe["auth"]
	_, flat := probe["accessToken"]
	return nested || flat
}

// gatewayImportAuth 解析网关格式的一项，返回待落盘的凭证；失败时 Auth 为 nil、附原因。
// 企业 ID / 域 / 设备 token 由 auth.Parse 原样带回；旧文件没存域时按 domain 补上。
func (p *Panel) gatewayImportAuth(item json.RawMessage) (*auth.Auth, string) {
	a, err := auth.Parse(item)
	if err != nil {
		return nil, "网关凭证格式错误"
	}
	a.UID = strings.TrimSpace(a.UID)
	if a.UID == "" || strings.TrimSpace(a.RefreshToken) == "" {
		return nil, "缺少必填字段"
	}
	if !validImportUID(a.UID) {
		return nil, "UID 格式错误"
	}
	a.FilePath = filepath.Join(p.cfg.AuthDir, fmt.Sprintf("workbuddy-%s.json", a.UID))
	_, _ = a.BackfillRealm()
	return a, ""
}

// cockpitImportAuth 把 cockpit tools 格式的一项转成待落盘的凭证；失败时 Auth 为 nil、附原因。
func (p *Panel) cockpitImportAuth(item json.RawMessage) (*auth.Auth, string) {
	var acc cockpitAccount
	if err := json.Unmarshal(item, &acc); err != nil {
		return nil, "需要账号对象，请检查字段类型"
	}
	uid := strings.TrimSpace(acc.UID)
	at := strings.TrimSpace(acc.AccessToken)
	rt := strings.TrimSpace(acc.RefreshToken)
	if uid == "" || at == "" || rt == "" {
		return nil, "缺少必填字段"
	}
	if !validImportUID(uid) {
		return nil, "UID 格式错误"
	}

	// expires_at 兼容秒与毫秒；未提供（<=0）保持 0，让首次使用或保活刷新补回真实到期时间，
	// 不再伪造一年后到期导致过期 accessToken 长期跳过预刷新。
	expiresAt := auth.NormalizeExpiresAt(acc.ExpiresAt)

	nickname := acc.Nickname
	if strings.TrimSpace(nickname) == "" {
		nickname = acc.Email
	}

	a := &auth.Auth{
		AccessToken:  at,
		RefreshToken: rt,
		ExpiresAt:    expiresAt,
		Domain:       acc.Domain,
		UID:          uid,
		Nickname:     nickname,
		FilePath:     filepath.Join(p.cfg.AuthDir, fmt.Sprintf("workbuddy-%s.json", uid)),
	}

	explicitRealm := strings.ToLower(strings.TrimSpace(acc.Realm))
	if explicitRealm != "cn" && explicitRealm != "global" {
		explicitRealm = ""
	}
	realm := auth.ResolveRealm(explicitRealm, acc.Domain)
	if _, err := auth.BackfillRealmFor(a, realm); err != nil {
		return nil, fmt.Sprintf("设置地区失败：%v", err)
	}
	return a, ""
}

// validImportUID 校验导入 uid 是否可用于拼文件名（同 login.go validUID 口径）。
func validImportUID(uid string) bool {
	if uid == "" || len(uid) > 64 {
		return false
	}
	for _, c := range uid {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}
