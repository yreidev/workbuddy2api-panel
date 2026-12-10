// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// Package glob 模型名通配：模型路由的匹配规则和客户端密钥的模型白名单共用这一套。
package glob

import "strings"

// Match 只认 * 通配（任意长度，含空串），不区分大小写；其余字符按字面比较。
func Match(pattern, s string) bool {
	pattern, s = strings.ToLower(pattern), strings.ToLower(s)
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(s, part)
		if i < 0 {
			return false
		}
		s = s[i+len(part):]
	}
	return strings.HasSuffix(s, parts[len(parts)-1])
}

// CountStars 返回模式串中 * 的个数。
func CountStars(pattern string) int {
	return strings.Count(pattern, "*")
}

// MatchCapture 在 Match 基础上支持单 * 捕获：
//   - pattern 不含 *：大小写不敏感整串相等时返回 ("", false, true)；
//   - pattern 恰含 1 个 *：前后缀大小写不敏感匹配时返回 s 中被 * 覆盖的原始大小写子串 (captured, true, true)；
//   - pattern 含多个 *：复用 Match，匹配时返回 ("", false, true)。
func MatchCapture(pattern, s string) (captured string, hasCapture bool, ok bool) {
	if CountStars(pattern) != 1 {
		return "", false, Match(pattern, s)
	}
	pre, suf, _ := strings.Cut(pattern, "*")
	pRunes, sRunes, inRunes := []rune(pre), []rune(suf), []rune(s)
	if len(inRunes) < len(pRunes)+len(sRunes) {
		return "", false, false
	}
	if !strings.EqualFold(string(inRunes[:len(pRunes)]), pre) {
		return "", false, false
	}
	end := len(inRunes) - len(sRunes)
	if !strings.EqualFold(string(inRunes[end:]), suf) {
		return "", false, false
	}
	return string(inRunes[len(pRunes):end]), true, true
}

// ExpandStar 将目标模板中的单个 * 替换为 captured；hasCapture 为假或模板不含 * 时原样返回 tmpl。
func ExpandStar(tmpl, captured string, hasCapture bool) string {
	if !hasCapture || !strings.Contains(tmpl, "*") {
		return tmpl
	}
	return strings.Replace(tmpl, "*", captured, 1)
}
