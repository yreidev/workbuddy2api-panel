// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package glob

import "testing"

func TestMatch(t *testing.T) {
	cases := []struct {
		pattern, s string
		want       bool
	}{
		{"claude-*haiku*", "claude-haiku-4-5-20251001", true},
		{"claude-*haiku*", "Claude-3-5-HAIKU", true},
		{"claude-*", "claude", false},
		{"claude-*", "claude-", true},
		{"*", "anything", true},
		{"gpt-*-codex*", "gpt-5.5-codex", true},
		{"gpt-*-codex*", "gpt-5.5", false},
		{"a*a", "a", false},
		{"a*b*c", "axxbyyc", true},
		{"a*b*c", "acb", false},
		{"exact", "EXACT", true},
		{"exact", "exactly", false},
	}
	for _, c := range cases {
		if got := Match(c.pattern, c.s); got != c.want {
			t.Errorf("Match(%q, %q)=%v want %v", c.pattern, c.s, got, c.want)
		}
	}
}

func TestMatchCaptureAndExpandStar(t *testing.T) {
	cases := []struct {
		pattern, s string
		wantCap    string
		wantHas    bool
		wantOK     bool
		tmpl, exp  string
	}{
		{"trae:*", "TRAE:Doubao-Seed-Code", "Doubao-Seed-Code", true, true, "traecode:cn:*", "traecode:cn:Doubao-Seed-Code"},
		{"trae:*", "trae:deepseek-v4.1-flash", "deepseek-v4.1-flash", true, true, "*", "deepseek-v4.1-flash"},
		{"global:*-free", "GLOBAL:deepseek-v4.1-flash-FREE", "deepseek-v4.1-flash", true, true, "global:*-sg", "global:deepseek-v4.1-flash-sg"},
		{"trae:*", "trae:", "", true, true, "cn:*", "cn:"},
		{"trae:*", "qoder:auto", "", false, false, "cn:*", "cn:*"},
		{"deepseek-v4.1-flash", "DeepSeek-V4.1-Flash", "", false, true, "global:deepseek-v4.1-flash", "global:deepseek-v4.1-flash"},
		{"claude-*haiku*", "claude-3-5-haiku", "", false, true, "glm-5.2", "glm-5.2"},
		{"前缀-*-后缀", "前缀-AbC模型-后缀", "AbC模型", true, true, "cn:*", "cn:AbC模型"},
	}
	for _, c := range cases {
		capStr, hasCap, ok := MatchCapture(c.pattern, c.s)
		if capStr != c.wantCap || hasCap != c.wantHas || ok != c.wantOK {
			t.Fatalf("MatchCapture(%q, %q) = (%q, %v, %v), want (%q, %v, %v)",
				c.pattern, c.s, capStr, hasCap, ok, c.wantCap, c.wantHas, c.wantOK)
		}
		if ok {
			if got := ExpandStar(c.tmpl, capStr, hasCap); got != c.exp {
				t.Fatalf("ExpandStar(%q, %q, %v) = %q, want %q", c.tmpl, capStr, hasCap, got, c.exp)
			}
		}
	}
}
