// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"testing"
)

// TestPrepareChatBodyMatchesTwoStep 单趟合并管线与旧的两步（PrepareBodyOptWithEffortsAndDefault 后再
// InjectOfficialBodyFieldsWithOpts）输出逐字节一致：结构归一化、thinking、sanitize、官方字段补齐都在。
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
			if string(one) != string(two) {
				t.Fatalf("单趟输出与两步不一致:\n one=%s\n two=%s", one, two)
			}
		})
	}
}
