// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 单账号保底积分与活跃粘性会话数上限覆盖接口（见 pool.SetAccountCreditFloor / SetAccountMaxStickySessions）。
// 三态语义：字段为 null 表示清除覆盖（跟随全局配置），0 表示显式关闭/不限制，正整数表示该号独立阈值。

package panel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
)

// optionalInt64 区分 JSON 中「字段缺席」「显式 null」「整数值」三态。
type optionalInt64 struct {
	Set   bool
	Value *int64
}

func (o *optionalInt64) UnmarshalJSON(data []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.Value = nil
		return nil
	}
	var v int64
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

// optionalInt 区分 JSON 中「字段缺席」「显式 null」「整数值」三态。
type optionalInt struct {
	Set   bool
	Value *int
}

func (o *optionalInt) UnmarshalJSON(data []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.Value = nil
		return nil
	}
	var v int
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

// accountCreditFloor POST /panel/api/accounts/{uid}/credit_floor：
// 改单账号积分保底覆盖，请求体 {"credit_floor": null | >=0}。
func (p *Panel) accountCreditFloor(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	val, ok := creditFloorInput(w, r)
	if !ok {
		return
	}
	if !p.cfg.Pool.SetAccountCreditFloor(uid, val) {
		writeErr(w, http.StatusNotFound, errAccountNotFound.Error())
		return
	}
	log.Printf("panel: 号 uid=%s 的保底积分覆盖改成 %s", uid, formatOptionalInt64(val))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "credit_floor": val})
}

// accountStickyLimit POST /panel/api/accounts/{uid}/sticky_limit：
// 改单账号活跃粘性会话数上限覆盖，请求体 {"max_sticky_sessions": null | >=0}。
func (p *Panel) accountStickyLimit(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	val, ok := stickyLimitInput(w, r)
	if !ok {
		return
	}
	if !p.cfg.Pool.SetAccountMaxStickySessions(uid, val) {
		writeErr(w, http.StatusNotFound, errAccountNotFound.Error())
		return
	}
	log.Printf("panel: 号 uid=%s 的活跃粘性会话上限覆盖改成 %s", uid, formatOptionalInt(val))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "max_sticky_sessions": val})
}

func creditFloorInput(w http.ResponseWriter, r *http.Request) (*int64, bool) {
	var body struct {
		CreditFloor optionalInt64 `json:"credit_floor"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.CreditFloor.Set {
		writeErr(w, http.StatusBadRequest, "请求体要有 credit_floor（非负整数或 null）")
		return nil, false
	}
	if body.CreditFloor.Value != nil && *body.CreditFloor.Value < 0 {
		writeErr(w, http.StatusBadRequest, "保底积分不能为负数")
		return nil, false
	}
	return body.CreditFloor.Value, true
}

func stickyLimitInput(w http.ResponseWriter, r *http.Request) (*int, bool) {
	var body struct {
		MaxStickySessions optionalInt `json:"max_sticky_sessions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.MaxStickySessions.Set {
		writeErr(w, http.StatusBadRequest, "请求体要有 max_sticky_sessions（非负整数或 null）")
		return nil, false
	}
	if body.MaxStickySessions.Value != nil && *body.MaxStickySessions.Value < 0 {
		writeErr(w, http.StatusBadRequest, "活跃粘性会话上限不能为负数")
		return nil, false
	}
	return body.MaxStickySessions.Value, true
}

func formatOptionalInt64(v *int64) string {
	if v == nil {
		return "跟随全局"
	}
	return fmt.Sprintf("%d", *v)
}

func formatOptionalInt(v *int) string {
	if v == nil {
		return "跟随全局"
	}
	return fmt.Sprintf("%d", *v)
}
