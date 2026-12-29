// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package panel

import (
	"net/http"
	"testing"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/pool"
)

func TestAccountCreditFloorAndStickyLimitEndpoints(t *testing.T) {
	p := pool.New("")
	p.SetCreditFloor(80)
	p.Add(&auth.Auth{UID: "u1", Nickname: "一"})
	p.Add(&auth.Auth{UID: "u2", Nickname: "二"})

	pn := New(Config{
		Version:      "test",
		Pool:         p,
		StickyCount:  func() int { return 2 },
		StickyCounts: func() map[string]int { return map[string]int{"u1": 2} },
		StickyLimit:  func() int { return 3 },
	})

	// 单号设保底积分：正数 / 0 / null（清除恢复跟随全局）
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/u1/credit_floor", `{"credit_floor":200}`), http.StatusOK)
	st, _ := p.Status("u1")
	if st.CreditFloor == nil || *st.CreditFloor != 200 {
		t.Fatalf("u1 保底应为 200: %+v", st.CreditFloor)
	}
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/u1/credit_floor", `{"credit_floor":0}`), http.StatusOK)
	st, _ = p.Status("u1")
	if st.CreditFloor == nil || *st.CreditFloor != 0 {
		t.Fatalf("u1 保底应为显式 0: %+v", st.CreditFloor)
	}
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/u1/credit_floor", `{"credit_floor":null}`), http.StatusOK)
	st, _ = p.Status("u1")
	if st.CreditFloor != nil {
		t.Fatalf("u1 保底 null 后应清除覆盖: %+v", *st.CreditFloor)
	}
	for _, body := range []string{`{`, `{}`, `{"credit_floor":-1}`, `{"credit_floor":"abc"}`} {
		autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/u1/credit_floor", body), http.StatusBadRequest)
	}
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/missing/credit_floor", `{"credit_floor":10}`), http.StatusNotFound)

	// 单号设粘性会话上限：正数 / 0 / null
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/u1/sticky_limit", `{"max_sticky_sessions":2}`), http.StatusOK)
	st, _ = p.Status("u1")
	if st.MaxStickySessions == nil || *st.MaxStickySessions != 2 {
		t.Fatalf("u1 粘性上限应为 2: %+v", st.MaxStickySessions)
	}
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/u1/sticky_limit", `{"max_sticky_sessions":0}`), http.StatusOK)
	st, _ = p.Status("u1")
	if st.MaxStickySessions == nil || *st.MaxStickySessions != 0 {
		t.Fatalf("u1 粘性上限应为显式 0: %+v", st.MaxStickySessions)
	}
	for _, body := range []string{`{`, `{}`, `{"max_sticky_sessions":-1}`, `{"max_sticky_sessions":"abc"}`} {
		autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/u1/sticky_limit", body), http.StatusBadRequest)
	}
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/missing/sticky_limit", `{"max_sticky_sessions":1}`), http.StatusNotFound)

	// 批量设置与批量清除覆盖
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/batch", `{"action":"credit_floor","uids":["u1","u2"],"credit_floor":150}`), http.StatusOK)
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/batch", `{"action":"sticky_limit","uids":["u1","u2"],"max_sticky_sessions":4}`), http.StatusOK)
	for _, uid := range []string{"u1", "u2"} {
		st, _ := p.Status(uid)
		if st.CreditFloor == nil || *st.CreditFloor != 150 || st.MaxStickySessions == nil || *st.MaxStickySessions != 4 {
			t.Fatalf("%s 批量设置失败: floor=%v sticky=%v", uid, st.CreditFloor, st.MaxStickySessions)
		}
	}
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/batch", `{"action":"credit_floor","uids":["u2"],"credit_floor":null}`), http.StatusOK)
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/batch", `{"action":"sticky_limit","uids":["u2"],"max_sticky_sessions":null}`), http.StatusOK)
	st2, _ := p.Status("u2")
	if st2.CreditFloor != nil || st2.MaxStickySessions != nil {
		t.Fatalf("u2 批量清除覆盖失败: floor=%v sticky=%v", st2.CreditFloor, st2.MaxStickySessions)
	}
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/batch", `{"action":"credit_floor","uids":["u1"]}`), http.StatusBadRequest)
	autoWantCode(t, postJSON(t, pn, "/panel/api/accounts/batch", `{"action":"sticky_limit","uids":["u1"],"max_sticky_sessions":-2}`), http.StatusBadRequest)

	// 总览接口应透出全局默认与单号活跃粘性会话数
	rec := get(pn, http.MethodGet, "/panel/api/overview")
	autoWantCode(t, rec, http.StatusOK)
	ov := autoDecode(t, rec)
	if ov["credit_floor"] != float64(80) || ov["sticky_enabled"] != true || ov["sticky_max_per_account"] != float64(3) {
		t.Fatalf("overview 缺少全局默认字段: %v", ov)
	}
	accts, _ := ov["accounts"].([]any)
	foundU1 := false
	for _, raw := range accts {
		m, _ := raw.(map[string]any)
		if m["uid"] == "u1" {
			foundU1 = true
			if m["sticky_sessions"] != float64(2) || m["credit_floor"] != float64(150) || m["max_sticky_sessions"] != float64(4) {
				t.Fatalf("overview u1 账号字段不符: %v", m)
			}
		}
	}
	if !foundU1 {
		t.Fatal("overview 缺少 u1")
	}
}
