// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

// TestPrepareChatBodyMatchesTwoStep 单趟合并管线与旧的两步（PrepareBodyOptWithEffortsAndDefault 后再
// InjectOfficialBodyFieldsWithOpts）语义一致（同一份 JSON，解码后逐字段一致；编码不再转义
// HTML，字节可能不同）：结构归一化、thinking、sanitize、官方字段补齐都在。
func TestPrepareChatBodyMatchesTwoStep(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		sanitize bool
	}{
		{"typical", `{"model":"glm-5.2","stream":false,"messages":[{"role":"system","content":"be nice"},{"role":"user","content":"a<b & c>d"}],"max_completion_tokens":100,"tool_choice":"auto","tools":[{"type":"function","function":{"name":"f"}}]}`, true},
		{"effort_high", `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"xhigh"}`, true},
		{"already_official", `{"model":"m","messages":[],"cache_retention":"long","extra_vars":{"harnessMetadata":"{}","initiator":"user"}}`, false},
		{"no_messages", `{"model":"m","prompt":"x"}`, true},
		{"invalid_json", `{broken`, true},
		{"null_json", `null`, true},
		{"empty", ``, true},
	}
	efforts := map[string][]string{"deepseek-v4.1-flash": {"low", "high"}, "glm-5.2": {"low", "high"}}
	defs := map[string]string{"deepseek-v4.1-flash": "high"}
	opts := OfficialBodyOpts{CliVersion: "2.185.0"}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			two := InjectOfficialBodyFieldsWithOpts(PrepareBodyOptWithEffortsAndDefault([]byte(c.body), c.sanitize, efforts, defs), opts)
			one := prepareChatBody([]byte(c.body), c.sanitize, efforts, defs, opts)
			var a, b any
			if json.Unmarshal(one, &a) != nil || json.Unmarshal(two, &b) != nil {
				// 非 JSON（空体 / 坏 JSON）：应原样返回。
				if string(one) != string(two) {
					t.Fatalf("非 JSON 输入输出不一致:\n one=%s\n two=%s", one, two)
				}
				return
			}
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("单趟输出与两步语义不一致:\n one=%s\n two=%s", one, two)
			}
		})
	}
}

// TestPrepareChatBodyNoEscapeHTML 即便官方字段已齐全（未发生补写），< > & 也不转义成 \u003c 等六字节序列。
func TestPrepareChatBodyNoEscapeHTML(t *testing.T) {
	src := `{"model":"m","messages":[{"role":"user","content":"a<b & c>d"}],"cache_retention":"long","extra_vars":{"harnessMetadata":"{}","initiator":"user"}}`
	out := prepareChatBody([]byte(src), false, nil, nil, OfficialBodyOpts{CliVersion: "2.185.0"})
	if !bytes.Contains(out, []byte("a<b & c>d")) {
		t.Fatalf("应保留原始 < > & 字符，实际：%s", out)
	}
	if bytes.Contains(out, []byte(`\u003c`)) || bytes.Contains(out, []byte(`\u003e`)) || bytes.Contains(out, []byte(`\u0026`)) {
		t.Fatalf("不应转义 HTML 字符：%s", out)
	}
	// global 兜底 system 注入同样不转义 HTML。
	outGlobal := ensureConsoleSystem(out)
	if !bytes.Contains(outGlobal, []byte("a<b & c>d")) {
		t.Fatalf("ensureConsoleSystem 后应保留原始 < > & 字符，实际：%s", outGlobal)
	}
}

// TestPrepareChatBodyEnsureConsoleSystem 验证 EnsureConsoleSystem 选项与 prepare 后再
// ensureConsoleSystem 等价：非 system 首条时前置兜底 system，首条已 system 时不重复注入。
func TestPrepareChatBodyEnsureConsoleSystem(t *testing.T) {
	src := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	base := prepareChatBody(src, false, nil, nil, OfficialBodyOpts{CliVersion: "2.185.0"})
	want := ensureConsoleSystem(base)
	got := prepareChatBody(src, false, nil, nil, OfficialBodyOpts{CliVersion: "2.185.0", EnsureConsoleSystem: true})
	if !bytes.Equal(got, want) {
		t.Fatalf("EnsureConsoleSystem 结果不一致:\n got=%s\nwant=%s", got, want)
	}
	sys := []byte(`{"model":"m","messages":[{"role":"system","content":"s"},{"role":"user","content":"hi"}]}`)
	got2 := prepareChatBody(sys, false, nil, nil, OfficialBodyOpts{CliVersion: "2.185.0", EnsureConsoleSystem: true})
	if bytes.Count(got2, []byte(`"role":"system"`)) != 1 {
		t.Fatalf("首条已 system 不应重复注入: %s", got2)
	}
}
