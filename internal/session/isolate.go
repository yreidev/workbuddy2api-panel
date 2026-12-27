// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// isolate.go 按账号隔离客户端显式传入的会话 / 轮次 / 链路 ID（issue #38）。
//
// 背景：客户端常在请求体或请求头里自带固定的 conversation_id、X-Conversation-Request-ID、
// X-Trace-ID。单账号正常粘性使用时原样透传即可；但一旦账号池发生换号重试或中途换号续聊，
// 若把同一个入站 ID 原样发给另一个账号（不同的 X-User-Id），上游会在几秒内看到两个不同
// 用户发出完全相同的 128 位 UUID 会话 / 轮次 / 链路 ID，构成强烈的多账号池轮换特征。
//
// 做法（首次归属原样透传、其余账号独立派生）：
//   - 每个入站显式 ID 记住首次使用它的账号 uid（归属表）；
//   - 同一账号再次携带该 ID 时仍原样透传（保留单账号与粘性账号的既有行为和前缀缓存）；
//   - 其他账号携带同一 ID 时绝不复用原值，改为按 (uid, clientID) 稳定分配该号独立的
//     UUID v7（会话 ID 带连字符、轮次 ID 去连字符；Trace ID 返回空串，由上游头回落该号
//     自己的轮次 ID）。
//   - ConversationID 另接受 priorUIDs（来自 Router.WarmUIDs，经 sessions.json 跨重启保留）：
//     网关重启后若该会话此前用过别的账号，新账号也不会复用原始入站 ID。
package session

import (
	"crypto/sha256"
	"sync"
	"time"
)

const (
	// isolatorMax 归属表与按号映射表的最大条目数，超限先清过期再裁至九成。
	isolatorMax = 50000
)

type isoEntry struct {
	val string
	exp time.Time
}

// AccountIDIsolator 并发安全地按账号隔离客户端显式传入的会话 / 轮次 / 链路 ID。
// 由 Handler 实例持有（避免进程级全局状态在测试间串扰）；nil 接收者安全退化。
type AccountIDIsolator struct {
	mu      sync.Mutex
	owners  map[[32]byte]isoEntry // (kind, clientID) -> 首次使用该入站 ID 的 uid
	perAcct map[[32]byte]isoEntry // (kind, uid, clientID) -> 换号后分配给该号的独立 UUID v7
	now     func() time.Time
}

// NewAccountIDIsolator 创建按账号隔离器。
func NewAccountIDIsolator() *AccountIDIsolator {
	return &AccountIDIsolator{
		owners:  map[[32]byte]isoEntry{},
		perAcct: map[[32]byte]isoEntry{},
		now:     time.Now,
	}
}

func (a *AccountIDIsolator) clock() time.Time {
	if a != nil && a.now != nil {
		return a.now()
	}
	return time.Now()
}

func isoKey(parts ...string) [32]byte {
	var total int
	for _, p := range parts {
		total += len(p) + 1
	}
	buf := make([]byte, 0, total)
	for i, p := range parts {
		if i > 0 {
			buf = append(buf, 0)
		}
		buf = append(buf, p...)
	}
	return sha256.Sum256(buf)
}

// ConversationID 按账号隔离客户端显式传入的会话 ID：
// 首次使用的账号原样透传 clientID；换到其他账号（或重启后 priorUIDs 显示此前另有账号用过该会话）
// 则按 (uid, clientID) 稳定返回该号独立的带连字符 UUID v7，绝不跨号共用。
func (a *AccountIDIsolator) ConversationID(uid, clientID string, priorUIDs []string) string {
	if clientID == "" {
		return ""
	}
	if a == nil || uid == "" {
		return clientID
	}
	now := a.clock()
	ownerKey := isoKey("conv", clientID)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.owners == nil {
		a.owners = map[[32]byte]isoEntry{}
	}
	if a.perAcct == nil {
		a.perAcct = map[[32]byte]isoEntry{}
	}
	e, ok := a.owners[ownerKey]
	if !ok || !now.Before(e.exp) {
		// 检查跨重启留存的历史用号：若此前已有其他账号服务过该会话，则将原值保留给历史账号，
		// 当前新账号改用独立 UUID v7，避免重启换号后把旧号用过的 clientID 发给新号。
		owner := uid
		for _, p := range priorUIDs {
			if p != "" && p != uid {
				owner = p
				break
			}
		}
		a.putLocked(a.owners, ownerKey, isoEntry{val: owner, exp: now.Add(convIDTTL)}, now)
		if owner == uid {
			return clientID
		}
	} else if e.val == uid {
		e.exp = now.Add(convIDTTL)
		a.owners[ownerKey] = e
		return clientID
	}
	return a.perAccountIDLocked("conv", uid, clientID, true, convIDTTL, now)
}

// TurnID 按账号隔离客户端显式传入的 X-Conversation-Request-ID：
// 首次使用的账号原样透传；其他账号按 (uid, clientID) 稳定分配独立的 32 位小写 UUID v7。
func (a *AccountIDIsolator) TurnID(uid, clientID string) string {
	if clientID == "" {
		return ""
	}
	if a == nil || uid == "" {
		return clientID
	}
	now := a.clock()
	ownerKey := isoKey("turn", clientID)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.owners == nil {
		a.owners = map[[32]byte]isoEntry{}
	}
	if a.perAcct == nil {
		a.perAcct = map[[32]byte]isoEntry{}
	}
	e, ok := a.owners[ownerKey]
	if !ok || !now.Before(e.exp) {
		a.putLocked(a.owners, ownerKey, isoEntry{val: uid, exp: now.Add(derivedIDTTL)}, now)
		return clientID
	}
	if e.val == uid {
		e.exp = now.Add(derivedIDTTL)
		a.owners[ownerKey] = e
		return clientID
	}
	return a.perAccountIDLocked("turn", uid, clientID, false, derivedIDTTL, now)
}

// TraceID 按账号隔离客户端显式传入的 X-Trace-ID：
// 首次使用的账号原样透传；其他账号返回空串，让 ChatHeaders 回落该账号自己的 X-Conversation-Request-ID。
func (a *AccountIDIsolator) TraceID(uid, clientID string) string {
	if clientID == "" {
		return ""
	}
	if a == nil || uid == "" {
		return clientID
	}
	now := a.clock()
	ownerKey := isoKey("trace", clientID)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.owners == nil {
		a.owners = map[[32]byte]isoEntry{}
	}
	e, ok := a.owners[ownerKey]
	if !ok || !now.Before(e.exp) {
		a.putLocked(a.owners, ownerKey, isoEntry{val: uid, exp: now.Add(derivedIDTTL)}, now)
		return clientID
	}
	if e.val == uid {
		e.exp = now.Add(derivedIDTTL)
		a.owners[ownerKey] = e
		return clientID
	}
	return ""
}

// CacheKey 按账号隔离客户端显式传入的 prompt_cache_key：
// 首次使用的账号原样透传；换到其他账号（或重启后 priorUIDs 显示此前另有账号用过该键）
// 则按 (uid, clientKey) 稳定分配独立的带连字符 UUID v7，绝不跨账号共享同一缓存键。
func (a *AccountIDIsolator) CacheKey(uid, clientKey string, priorUIDs []string) string {
	if clientKey == "" {
		return ""
	}
	if a == nil || uid == "" {
		return clientKey
	}
	now := a.clock()
	ownerKey := isoKey("cachekey", clientKey)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.owners == nil {
		a.owners = map[[32]byte]isoEntry{}
	}
	if a.perAcct == nil {
		a.perAcct = map[[32]byte]isoEntry{}
	}
	e, ok := a.owners[ownerKey]
	if !ok || !now.Before(e.exp) {
		owner := uid
		for _, p := range priorUIDs {
			if p != "" && p != uid {
				owner = p
				break
			}
		}
		a.putLocked(a.owners, ownerKey, isoEntry{val: owner, exp: now.Add(convIDTTL)}, now)
		if owner == uid {
			return clientKey
		}
	} else if e.val == uid {
		e.exp = now.Add(convIDTTL)
		a.owners[ownerKey] = e
		return clientKey
	}
	return a.perAccountIDLocked("cachekey", uid, clientKey, true, convIDTTL, now)
}

func (a *AccountIDIsolator) perAccountIDLocked(kind, uid, clientID string, dashed bool, ttl time.Duration, now time.Time) string {
	k := isoKey(kind, uid, clientID)
	if e, ok := a.perAcct[k]; ok && now.Before(e.exp) {
		e.exp = now.Add(ttl)
		a.perAcct[k] = e
		return e.val
	}
	id := uuidV7Hex(now)
	if dashed {
		id = dashUUID(id)
	}
	a.putLocked(a.perAcct, k, isoEntry{val: id, exp: now.Add(ttl)}, now)
	return id
}

func (a *AccountIDIsolator) putLocked(m map[[32]byte]isoEntry, k [32]byte, e isoEntry, now time.Time) {
	if _, exists := m[k]; !exists && len(m) >= isolatorMax {
		for ek, ev := range m {
			if !now.Before(ev.exp) {
				delete(m, ek)
			}
		}
		target := isolatorMax * 9 / 10
		for ek := range m {
			if len(m) <= target {
				break
			}
			delete(m, ek)
		}
	}
	m[k] = e
}
