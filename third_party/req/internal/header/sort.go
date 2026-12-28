// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package header

import (
	"net/textproto"
	"sort"
	"strings"
)

type KeyValues struct {
	Key    string
	Values []string
}

type sorter struct {
	order map[string]int
	kvs   []KeyValues
}

func (s *sorter) Len() int      { return len(s.kvs) }
func (s *sorter) Swap(i, j int) { s.kvs[i], s.kvs[j] = s.kvs[j], s.kvs[i] }
func (s *sorter) Less(i, j int) bool {
	ordI, okI := s.order[textproto.CanonicalMIMEHeaderKey(s.kvs[i].Key)]
	ordJ, okJ := s.order[textproto.CanonicalMIMEHeaderKey(s.kvs[j].Key)]
	if okI && okJ {
		return ordI < ordJ
	}
	if okI != okJ {
		return okI
	}
	li, lj := strings.ToLower(s.kvs[i].Key), strings.ToLower(s.kvs[j].Key)
	if li != lj {
		return li < lj
	}
	return s.kvs[i].Key < s.kvs[j].Key
}

func SortKeyValues(kvs []KeyValues, orderedKeys []string) {
	order := make(map[string]int, len(orderedKeys))
	for i, key := range orderedKeys {
		ck := textproto.CanonicalMIMEHeaderKey(key)
		if _, exists := order[ck]; !exists {
			order[ck] = i
		}
	}
	s := &sorter{
		order: order,
		kvs:   kvs,
	}
	sort.Sort(s)
}
