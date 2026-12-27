// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package pool

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
)

func TestSessionPresenceAndRevokedLifecycle(t *testing.T) {
	dir := t.TempDir()
	stateFp := filepath.Join(dir, "state.json")
	authFp := filepath.Join(dir, "workbuddy-u1.json")

	p := New(stateFp)
	oldAuth := &auth.Auth{
		UID:         "u1",
		AccessToken: "at-old",
		Domain:      "www.workbuddy.cn",
		DeviceID:    "11111111-2222-4333-8444-555555555555",
		FilePath:    authFp,
	}
	p.Add(oldAuth)

	t1 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(30 * time.Minute)
	p.RecordSessionReport(oldAuth, t1, "")
	p.RecordSessionHeartbeat(oldAuth, t1, t2, "")
	if !p.HasSessionReported("u1") {
		t.Fatal("expected HasSessionReported=true")
	}
	if got := p.NextSessionHeartbeat("u1"); !got.Equal(t2) {
		t.Fatalf("NextSessionHeartbeat = %v, want %v", got, t2)
	}

	revoked := SessionRevokedInfo{
		Reason:    "session_revoked",
		Title:     "会话失效",
		Content:   "账号已下线",
		RevokedAt: t1,
		CheckedAt: t1,
	}
	if !p.RecordSessionRevoked(oldAuth, revoked) {
		t.Fatal("expected RecordSessionRevoked=true")
	}
	p.Flush()

	// 模拟重启加载：占位替换应保留 lastSessionReportAt 与 sessionRevoked。
	p2 := New(stateFp)
	p2.Add(&auth.Auth{UID: "u1", AccessToken: "at-old", Domain: "www.workbuddy.cn", DeviceID: oldAuth.DeviceID, FilePath: authFp})
	st, ok := p2.Status("u1")
	if !ok || st.SessionPresence == nil || st.SessionRevoked == nil {
		t.Fatalf("restart lost session state: %+v", st)
	}
	if !st.SessionPresence.LastReportAt.Equal(t1) || st.SessionRevoked.Reason != "session_revoked" {
		t.Fatalf("unexpected restored state: presence=%+v revoked=%+v", st.SessionPresence, st.SessionRevoked)
	}

	// ReplaceLogin：沿用旧 device_id，清掉旧会话上报/吊销记录；旧指针后续写入必须被忽略。
	cur := p2.AuthByUID("u1")
	nextAuth := &auth.Auth{
		UID:         "u1",
		AccessToken: "at-new",
		Domain:      "www.workbuddy.cn",
		FilePath:    authFp,
	}
	if err := p2.ReplaceLogin(cur, nextAuth); err != nil {
		t.Fatalf("ReplaceLogin failed: %v", err)
	}
	if nextAuth.DeviceIDValue() != oldAuth.DeviceID {
		t.Fatalf("ReplaceLogin did not inherit DeviceID: got %q, want %q", nextAuth.DeviceIDValue(), oldAuth.DeviceID)
	}
	if p2.HasSessionReported("u1") {
		t.Fatal("ReplaceLogin should clear lastSessionReportAt for new session")
	}
	if p2.RecordSessionRevoked(cur, revoked) {
		t.Fatal("stale auth pointer must not record revoked info onto replaced session")
	}
	st2, _ := p2.Status("u1")
	if st2.SessionRevoked != nil {
		t.Fatalf("expected nil SessionRevoked after relogin, got %+v", st2.SessionRevoked)
	}
}
