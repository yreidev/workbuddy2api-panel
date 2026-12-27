// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package pool

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

// TestNoteSessionDeadThresholdNotReached 前 2 次连续 12153 不 Disable（误判防护）。
func TestNoteSessionDeadThresholdNotReached(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	if p.NoteSessionDead("u1") {
		t.Fatal("第 1 次 12153 不应禁用")
	}
	if p.NoteSessionDead("u1") {
		t.Fatal("第 2 次 12153 不应禁用")
	}
	st, ok := p.Status("u1")
	if !ok {
		t.Fatal("no status")
	}
	if st.Disabled {
		t.Fatalf("连续 2 次 12153 不应禁用: %+v", st)
	}
	// 未达阈值时账号仍可选（keepalive 失败不污染选号）。
	if got := p.Pick(); got == nil || got.UID != "u1" {
		t.Fatalf("账号应保持可选, got %+v", got)
	}
}

// TestNoteSessionDeadDisablesAtThird 连续第 3 次 12153 → 禁用并清计数。
func TestNoteSessionDeadDisablesAtThird(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.NoteSessionDead("u1")
	p.NoteSessionDead("u1")
	if !p.NoteSessionDead("u1") {
		t.Fatal("第 3 次 12153 应禁用")
	}
	st, _ := p.Status("u1")
	if !st.Disabled {
		t.Fatalf("第 3 次后应 disabled: %+v", st)
	}
	if st.Reason != "12153 session dead" {
		t.Errorf("reason=%q want 12153 session dead", st.Reason)
	}
	// 禁用后不再可选。
	if p.Pick() != nil {
		t.Fatal("禁用账号不可被选中")
	}
}

// TestClearSessionDeadResetsCount 中间成功（refresh 成功）清计数，后续从 1 重新计。
func TestClearSessionDeadResetsCount(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.NoteSessionDead("u1")
	p.NoteSessionDead("u1")
	p.ClearSessionDead("u1") // 模拟 refresh 成功：清计数
	if p.NoteSessionDead("u1") {
		t.Fatal("清计数后第 1 次不应禁用")
	}
	if p.NoteSessionDead("u1") {
		t.Fatal("清计数后第 2 次不应禁用")
	}
	if !p.NoteSessionDead("u1") {
		t.Fatal("清计数后第 3 次应禁用（从 1 重新计够 3 次）")
	}
}

// TestNoteSuccessClearsSessionDeadCount 任意成功（chat 成功）也是 session 未死的强证据，
// 同样清计数——与 refresh 成功口径一致。
func TestNoteSuccessClearsSessionDeadCount(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.NoteSessionDead("u1")
	p.NoteSessionDead("u1")
	p.NoteSuccess("u1")
	if p.NoteSessionDead("u1") {
		t.Fatal("成功清计数后第 1 次不应禁用")
	}
}

// TestReviveDisabled 复活入口：清 disabled + reason + 误判计数，账号回到池子。
func TestReviveDisabled(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.NoteSessionDead("u1")
	p.NoteSessionDead("u1")
	p.NoteSessionDead("u1") // 触发禁用
	if st, _ := p.Status("u1"); !st.Disabled {
		t.Fatal("precondition: 应已禁用")
	}
	p.ReviveDisabled("u1")
	st, ok := p.Status("u1")
	if !ok {
		t.Fatal("no status")
	}
	if st.Disabled {
		t.Fatalf("revive 应清 disabled: %+v", st)
	}
	if st.Reason != "" {
		t.Errorf("reason=%q want 空（revive 清 reason）", st.Reason)
	}
	if got := p.Pick(); got == nil || got.UID != "u1" {
		t.Fatalf("复活后账号应回到池子, got %+v", got)
	}
	// 误判计数一并清零：复活后重新计满 3 次才禁用。
	p.NoteSessionDead("u1")
	if p.NoteSessionDead("u1") {
		t.Fatal("复活后第 2 次不应禁用（应从新计数）")
	}
	if !p.NoteSessionDead("u1") {
		t.Fatal("复活后第 3 次应禁用（从新计数够 3 次）")
	}
}

// TestReviveDisabledPersists 复活清 disabled + reason 落盘持久化（重启后不回退）。
func TestReviveDisabledPersists(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "state.json")
	p := New(fp)
	p.Add(&auth.Auth{UID: "u1"})
	p.Disable("u1", "12153 session dead")
	p.ReviveDisabled("u1")
	p.Flush()

	p2 := New(fp)
	p2.Add(&auth.Auth{UID: "u1"})
	st, ok := p2.Status("u1")
	if !ok || st.Disabled || st.Reason != "" {
		t.Fatalf("revive 应持久化（disabled=%v reason=%q）ok=%v", st.Disabled, st.Reason, ok)
	}
}

// TestStatusDisabledReasonDisabled when disabled, Status 透出 disabled_reason。
func TestStatusDisabledReasonDisabled(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.Disable("u1", "12153 session dead")
	st, _ := p.Status("u1")
	if !st.Disabled || st.DisabledReason != "12153 session dead" {
		t.Errorf("disabled_reason=%q want 12153 session dead (disabled=%v)", st.DisabledReason, st.Disabled)
	}
}

// TestStatusDisabledReasonClearedByRevive 复活后 disabled_reason 归空。
func TestStatusDisabledReasonClearedByRevive(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.Disable("u1", "12153 session dead")
	p.ReviveDisabled("u1")
	st, _ := p.Status("u1")
	if st.DisabledReason != "" {
		t.Errorf("revive 后 disabled_reason=%q want 空", st.DisabledReason)
	}
	if st.Reason != "" {
		t.Errorf("revive 后 reason=%q want 空", st.Reason)
	}
}

// TestReplaceLoginConcurrencyGuards 验证重新登录替换后的并发防护：
// 1. 主动重登清掉旧会话遗留的连续 12153 计数；
// 2. 旧凭证退役，后续 SaveAtomic 不会覆盖新凭证文件；
// 3. 旧请求持旧 *auth.Auth 调 DisableAuth / NoteSessionDeadAuth 不会误伤新会话；
// 4. old.FilePath 为空时保留 next.FilePath，账号已变更与写盘失败返回对应哨兵错误。
func TestReplaceLoginConcurrencyGuards(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "workbuddy-u1.json")
	stateFP := filepath.Join(dir, "state.json")
	p := New(stateFP)
	defer p.Close()
	oldAuth := &auth.Auth{UID: "u1", AccessToken: "at-old", RefreshToken: "rt-old", FilePath: fp}
	if err := oldAuth.SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	p.Add(oldAuth)
	// 先累计 2 次 12153（距阈值还差 1 次，账号未禁用）并落盘，验证重登清零会同步置 dirty 落盘。
	p.NoteSessionDead("u1")
	p.NoteSessionDead("u1")
	p.Flush()

	nextAuth := &auth.Auth{UID: "u1", AccessToken: "at-new", RefreshToken: "rt-new", FilePath: filepath.Join(dir, "ignored.json")}
	if err := p.ReplaceLogin(oldAuth, nextAuth); err != nil {
		t.Fatalf("ReplaceLogin 失败: %v", err)
	}
	if !p.dirty.Load() {
		t.Fatal("清零旧会话 12153 计数后应标记 dirty 以便持久化")
	}
	p.Flush()
	pReload := New(stateFP)
	defer pReload.Close()
	pReload.Add(&auth.Auth{UID: "u1", AccessToken: "at-new"})
	for i := 1; i <= 2; i++ {
		if pReload.NoteSessionDead("u1") {
			t.Fatalf("重启恢复后第 %d 次 12153 不应触发禁用（旧计数应已清零持久化）", i)
		}
	}
	if nextAuth.FilePath != fp {
		t.Fatalf("应沿用原文件路径 %q，got %q", fp, nextAuth.FilePath)
	}
	if !oldAuth.IsRetired() {
		t.Fatal("替换后旧凭证应已退役")
	}

	// 旧对象并发写盘不得覆盖磁盘上的新凭证。
	oldAuth.AccessToken = "at-stale"
	if err := oldAuth.SaveAtomic(); err != nil {
		t.Fatalf("旧对象 SaveAtomic 应静默返回 nil: %v", err)
	}
	raw, err := os.ReadFile(fp)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := auth.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if disk.AccessToken != "at-new" {
		t.Fatalf("磁盘凭证被旧对象覆盖: %q", disk.AccessToken)
	}

	// 旧在途请求的 DisableAuth / NoteSessionDeadAuth 不得影响新凭证。
	if p.DisableAuth(oldAuth, "refresh session dead") {
		t.Fatal("旧凭证不应能禁用已替换的新账号")
	}
	for range 5 {
		if p.NoteSessionDeadAuth(oldAuth) {
			t.Fatal("旧凭证的 12153 计数不应触发禁用")
		}
	}
	if st, _ := p.Status("u1"); st.Disabled {
		t.Fatalf("新凭证不应被旧请求禁用: %+v", st)
	}

	// 主动重登后已清零旧 12153 计数：新会话前两次 12153 不应触发禁用，第三次才禁用。
	for i := 1; i <= 2; i++ {
		if p.NoteSessionDeadAuth(nextAuth) {
			t.Fatalf("重登后第 %d 次 12153 不应立即禁用（旧计数应已清零）", i)
		}
	}
	if !p.NoteSessionDeadAuth(nextAuth) {
		t.Fatal("新会话连续第 3 次 12153 应触发禁用")
	}
	if st, _ := p.Status("u1"); !st.Disabled || st.DisabledReason != sessionDeadReason {
		t.Fatalf("期望被 12153 禁用，got %+v", st)
	}

	// 再次对过期指针 oldAuth 调 ReplaceLogin 应报 ErrAccountChanged。
	if err := p.ReplaceLogin(oldAuth, &auth.Auth{UID: "u1", AccessToken: "at-3"}); !errors.Is(err, ErrAccountChanged) {
		t.Fatalf("过期目标应报 ErrAccountChanged，got %v", err)
	}

	// 写盘失败应返回 ErrSaveAuth（例如空 accessToken）。
	if err := p.ReplaceLogin(nextAuth, &auth.Auth{UID: "u1", AccessToken: ""}); !errors.Is(err, ErrSaveAuth) {
		t.Fatalf("写盘失败应报 ErrSaveAuth，got %v", err)
	}
	if nextAuth.IsRetired() {
		t.Fatal("写盘失败时当前凭证不得退役")
	}

	// old.FilePath 为空时保留 next.FilePath。
	memOld := &auth.Auth{UID: "u2", AccessToken: "at-old"}
	p.Add(memOld)
	fp2 := filepath.Join(dir, "workbuddy-u2.json")
	memNext := &auth.Auth{UID: "u2", AccessToken: "at-new", FilePath: fp2}
	if err := p.ReplaceLogin(memOld, memNext); err != nil {
		t.Fatalf("old.FilePath 为空时应使用 next.FilePath 落盘: %v", err)
	}
	if _, err := os.Stat(fp2); err != nil {
		t.Fatalf("应落盘到 %q: %v", fp2, err)
	}
}
