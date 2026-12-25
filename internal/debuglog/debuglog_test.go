// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package debuglog

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestSetAndPrintf(t *testing.T) {
	var buf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() {
		log.SetOutput(oldOut)
		Set(false)
	})

	Set(false)
	if Enabled() {
		t.Fatal("默认应关闭")
	}
	Printf("不应输出 %d", 1)
	if buf.Len() != 0 {
		t.Fatalf("关闭时不应有输出: %q", buf.String())
	}

	Set(true)
	if !Enabled() {
		t.Fatal("Set(true) 后 Enabled 应为 true")
	}
	Printf("hello %s", "debug")
	if !strings.Contains(buf.String(), "DEBUG: hello debug") {
		t.Fatalf("打开时应输出带 DEBUG: 前缀的日志: %q", buf.String())
	}
}
