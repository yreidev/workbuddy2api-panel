// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 账号分组与优先级（见 pool/groups.go）：分组的增删改、号的分组和优先级。多选后批量加进、退出分组和设优先级在
// accounts_batch.go。客户端密钥限定分组在 keys.go 保存时查分组在不在。

package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yreidev/workbuddy2api-panel/internal/pool"
	"github.com/yreidev/workbuddy2api-panel/internal/targets"
)

const (
	// groupNameMax、groupNoteMax 分组名字、备注最长几个字。
	groupNameMax          = 20
	groupNoteMax          = 100
	groupBlockedModelsMax = 100
)

// groupView 分组列表的一项：多带限定了这个分组的密钥名字。
type groupView struct {
	pool.GroupView
	Keys []string `json:"keys"`
}

// groupsList GET /panel/api/groups：全部分组，带组里几个号、哪些密钥限定了它。
func (p *Panel) groupsList(w http.ResponseWriter, _ *http.Request) {
	groups := p.cfg.Pool.Groups()
	out := make([]groupView, 0, len(groups))
	for _, g := range groups {
		for _, account := range p.cfg.Providers.List() {
			if slices.Contains(account.Groups, g.ID) {
				g.Accounts++
			}
		}
		out = append(out, groupView{GroupView: g, Keys: p.keysUsingGroup(g.ID)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": out})
}

// groupCreate POST /panel/api/groups：建分组，请求体 {"name","note","blocked_models"}。
func (p *Panel) groupCreate(w http.ResponseWriter, r *http.Request) {
	name, note, blocked, ok := groupInput(w, r)
	if !ok {
		return
	}
	var bm []string
	if blocked != nil {
		bm = *blocked
	}
	g, err := p.cfg.Pool.CreateGroupWithBlocked(name, note, bm)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	log.Printf("panel: 建分组 %s（%s）blocked=%d", g.Name, g.ID, len(g.BlockedModels))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "group": g})
}

// groupUpdate POST /panel/api/groups/{id}：改名字、备注及可选的组级不接模型列表。
func (p *Panel) groupUpdate(w http.ResponseWriter, r *http.Request) {
	name, note, blocked, ok := groupInput(w, r)
	if !ok {
		return
	}
	var (
		g   pool.Group
		err error
	)
	if blocked == nil {
		g, err = p.cfg.Pool.UpdateGroup(r.PathValue("id"), name, note)
	} else {
		g, err = p.cfg.Pool.UpdateGroupWithBlocked(r.PathValue("id"), name, note, *blocked)
	}
	switch {
	case errors.Is(err, pool.ErrGroupNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case err != nil:
		writeErr(w, http.StatusConflict, err.Error())
	default:
		log.Printf("panel: 改分组 %s（%s）blocked=%d", g.Name, g.ID, len(g.BlockedModels))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "group": g})
	}
}

// groupDelete POST /panel/api/groups/{id}/delete：删分组，组里的号（含 Trae/Qoder 平台账号）同步退出这个组。
// 还有密钥限定了它时回 409，免得那些密钥变成不限、什么号都能用。
func (p *Panel) groupDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if keys := p.keysUsingGroup(id); len(keys) > 0 {
		writeErr(w, http.StatusConflict, "这些密钥限定了这个分组，先在密钥里去掉它："+strings.Join(keys, "、"))
		return
	}
	if !p.cfg.Pool.HasGroup(id) {
		writeErr(w, http.StatusNotFound, pool.ErrGroupNotFound.Error())
		return
	}
	if err := p.cfg.Providers.RemoveGroup(id); err != nil {
		writeErr(w, http.StatusInternalServerError, "清理平台账号分组失败："+err.Error())
		return
	}
	if err := p.cfg.Pool.DeleteGroup(id); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	log.Printf("panel: 删分组 %s", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// accountGroups POST /panel/api/accounts/{uid}/groups：整份替换号所在的分组，请求体 {"groups":["分组 id"]}。
func (p *Panel) accountGroups(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	var body struct {
		Groups []string `json:"groups"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体要有 groups 列表")
		return
	}
	var ids []string
	for _, id := range body.Groups {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	found, err := p.cfg.Pool.SetAccountGroups(uid, ids)
	switch {
	case !found:
		writeErr(w, http.StatusNotFound, errAccountNotFound.Error())
	case err != nil:
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		log.Printf("panel: 号 uid=%s 的分组改成 %v", uid, ids)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "groups": ids})
	}
}

// accountPriority POST /panel/api/accounts/{uid}/priority：改号的优先级，请求体 {"priority":0}，-99～99，越小越先用。
func (p *Panel) accountPriority(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	n, ok := priorityInput(w, r)
	if !ok {
		return
	}
	if !p.cfg.Pool.SetPriority(uid, n) {
		writeErr(w, http.StatusNotFound, errAccountNotFound.Error())
		return
	}
	log.Printf("panel: 号 uid=%s 的优先级改成 %d", uid, n)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "priority": n})
}

// keysUsingGroup 限定了这个分组的密钥名字；没有密钥库时为空。
func (p *Panel) keysUsingGroup(id string) []string {
	if p.cfg.Keys == nil {
		return []string{}
	}
	return append([]string{}, p.cfg.Keys.UsingGroup(id)...)
}

// checkGroups 密钥限定的分组都在不在，不在的报错。
func (p *Panel) checkGroups(ids []string) error {
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && !p.cfg.Pool.HasGroup(id) {
			return fmt.Errorf("%w：%s", pool.ErrGroupNotFound, id)
		}
	}
	return nil
}

// normalizeGroupBlockedModels 校验分组级不接的模型列表：支持裸模型通配（对全渠道生效）或带合法渠道前缀（只对该渠道生效）。
func normalizeGroupBlockedModels(models []string) ([]string, error) {
	out := make([]string, 0, len(models))
	for _, raw := range models {
		m := strings.TrimSpace(raw)
		switch {
		case m == "":
			continue
		case strings.IndexFunc(m, unicode.IsSpace) >= 0:
			return nil, fmt.Errorf("模型名里不能有空格：%s", m)
		case len(m) > blockedModelMax:
			return nil, fmt.Errorf("模型名最长 %d 个字符：%s", blockedModelMax, m)
		}
		if t, native, explicit := targets.Parse(m); explicit {
			if native == "" {
				return nil, fmt.Errorf("带渠道前缀时模型名不能为空：%s", m)
			}
			m = targets.Public(t, native)
		}
		if !slices.ContainsFunc(out, func(x string) bool { return strings.EqualFold(x, m) }) {
			out = append(out, m)
		}
	}
	if len(out) > groupBlockedModelsMax {
		return nil, fmt.Errorf("一个分组最多填 %d 个不接的模型", groupBlockedModelsMax)
	}
	return out, nil
}

// groupInput 读建、改分组的请求体：名字去掉首尾空白后 1～20 个字，备注最多 100 个字，都不能有换行等控制字符；
// blocked_models 省略时返回 nil（改分组时保留原列表不变）。
func groupInput(w http.ResponseWriter, r *http.Request) (name, note string, blocked *[]string, ok bool) {
	var body struct {
		Name          string    `json:"name"`
		Note          string    `json:"note"`
		BlockedModels *[]string `json:"blocked_models"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不对："+err.Error())
		return "", "", nil, false
	}
	name, note = strings.TrimSpace(body.Name), strings.TrimSpace(body.Note)
	switch {
	case name == "":
		writeErr(w, http.StatusBadRequest, "分组名字不能为空")
	case utf8.RuneCountInString(name) > groupNameMax:
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("分组名字最多 %d 个字", groupNameMax))
	case utf8.RuneCountInString(note) > groupNoteMax:
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("分组备注最多 %d 个字", groupNoteMax))
	case strings.IndexFunc(name+note, unicode.IsControl) >= 0:
		writeErr(w, http.StatusBadRequest, "分组名字和备注不能有换行或控制字符")
	default:
		if body.BlockedModels != nil {
			clean, err := normalizeGroupBlockedModels(*body.BlockedModels)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return "", "", nil, false
			}
			blocked = &clean
		}
		return name, note, blocked, true
	}
	return "", "", nil, false
}

// priorityInput 读 {"priority":n}，n 要在 pool.MinPriority～pool.MaxPriority。
func priorityInput(w http.ResponseWriter, r *http.Request) (int, bool) {
	var body struct {
		Priority *int `json:"priority"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Priority == nil {
		writeErr(w, http.StatusBadRequest, "请求体要有 priority 数字")
		return 0, false
	}
	if n := *body.Priority; n < pool.MinPriority || n > pool.MaxPriority {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("优先级要在 %d～%d 之间", pool.MinPriority, pool.MaxPriority))
		return 0, false
	}
	return *body.Priority, true
}
