// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/livecfg"
	"github.com/yreidev/workbuddy2api-panel/internal/providers"
	"github.com/yreidev/workbuddy2api-panel/internal/reqlog"
	"github.com/yreidev/workbuddy2api-panel/internal/targets"
)

// routedCandidatesKey 桥接入口（Claude Code / Codex）已完成路由和源格式能力预筛后传递的候选模型链。
type routedCandidatesKey struct{}

func withRoutedCandidates(ctx context.Context, cands []string) context.Context {
	return context.WithValue(context.WithValue(ctx, routedKey{}, true), routedCandidatesKey{}, cands)
}

func routedCandidatesFrom(ctx context.Context) []string {
	c, _ := ctx.Value(routedCandidatesKey{}).([]string)
	return c
}

type candidateExecKey struct{}

// candidateExecState 多候选顺延期间的单跳控制与观测容器。
type candidateExecState struct {
	reqStart     time.Time
	holdStat     bool
	skipSlotWait bool
	maxRotate    int
	noFallback   bool // 上游已受理/扣费或非流式中途断流，禁止跨候选重放
	lastStat     *chatStat
}

func candidateExecFrom(ctx context.Context) *candidateExecState {
	s, _ := ctx.Value(candidateExecKey{}).(*candidateExecState)
	return s
}

type staticDenial struct {
	status int
	code   string
	msg    string
}

type plannedCandidate struct {
	raw    string
	target string
	tier   int // 0=Idle, 1=Busy, 2=Cold
}

const (
	candTierIdle = iota
	candTierBusy
	candTierCold
	maxMultiCandidateAttempts = 6
)

// dispatchCandidates 按顺序在多目标候选池中选前快筛、按空闲健康优先分层并执行首包前故障顺延。
// 整次入站请求保证只输出一行终端流水、只写入一条 reqlog，且客户端密钥配额净扣减至多 1 次。
func (h *Handler) dispatchCandidates(w http.ResponseWriter, r *http.Request, body []byte, stream bool, candidates []string) {
	reqStart := time.Now()
	if tr := requestTraceFrom(r); tr != nil && !tr.start.IsZero() {
		reqStart = tr.start
	}
	planned, denial := h.planCandidates(r.Context(), body, candidates)
	if len(planned) == 0 {
		if denial.status == 0 {
			denial = staticDenial{status: http.StatusBadRequest, code: "model_unavailable", msg: "没有可用的候选模型"}
		}
		st := newChatStat(reqStart, body, stream)
		st.status = denial.status
		st.outcome = reqlog.OutcomeHTTPError
		if tr := requestTraceFrom(r); tr != nil {
			tr.stat = st
			st.clientIP, st.userAgent = tr.clientIP, tr.userAgent
		}
		writeOpenAIError(w, denial.status, denial.code, denial.msg)
		st.done()
		return
	}
	if len(planned) == 1 {
		only := planned[0].raw
		if bw, ok := w.(*bridgeWriter); ok {
			resolved, _, _ := h.targetModel(r.Context(), only)
			bw.model = resolved
		}
		h.serveSingleModelChat(w, r.WithContext(context.WithValue(r.Context(), routedKey{}, true)), rewriteModel(body, only), only, stream)
		return
	}

	budget := max(h.cfg.MaxRotate, min(len(planned)*2, maxMultiCandidateAttempts))
	totalAttempts := 0
	slotWaited := false

	var bestWriter *candidateWriter
	var bestStat *chatStat
	// paidArmed 记录本次请求里已撞到模型级限流的原候选：只有它解锁对应的 -paid
	// 积分候选（见 paid_fallback.go）。别的失败原因不花积分。
	// origCandSet 是入参 candidates 的集合：只有「原候选也在入参里」的 -paid 名
	// 才是 withPaidFallbackCandidates 追加的积分候选（用户直接点名 xxx-paid 不算）。
	paidArmed := map[string]bool{}
	origCandSet := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		origCandSet[c] = true
	}

	for idx, cand := range planned {
		if base, paid := paidFallbackBase(cand.raw); paid && origCandSet[base] && !paidArmed[base] {
			continue
		}
		isLast := idx == len(planned)-1
		hasLaterActive := false
		for _, later := range planned[idx+1:] {
			if later.tier == candTierIdle || later.tier == candTierBusy {
				hasLaterActive = true
				break
			}
		}
		// 空闲层候选若后面还有其他活跃候选，不阻塞 30s 排队等位，优先溢出到下一个候选；
		// 进入忙层时仅允许首个忙层候选消耗一次排队预算。
		skipWait := true
		if cand.tier == candTierIdle && !hasLaterActive {
			skipWait = false
		} else if cand.tier == candTierBusy && !slotWaited {
			skipWait = false
			slotWaited = true
		}

		remaining := budget - totalAttempts
		if remaining <= 0 {
			remaining = 1
		}
		perCandRotate := min(h.cfg.MaxRotate, remaining)
		if perCandRotate <= 0 {
			perCandRotate = 1
		}

		if bw, ok := w.(*bridgeWriter); ok {
			resolved, _, _ := h.targetModel(r.Context(), cand.raw)
			bw.model = resolved
		}
		candBody := rewriteModel(body, cand.raw)
		cw := newCandidateWriter(w)
		exec := &candidateExecState{
			reqStart:     reqStart,
			holdStat:     true,
			skipSlotWait: skipWait,
			maxRotate:    perCandRotate,
		}
		ctx := context.WithValue(context.WithValue(r.Context(), routedKey{}, true), candidateExecKey{}, exec)
		h.serveSingleModelChat(cw, r.WithContext(ctx), candBody, cand.raw, stream)

		st := exec.lastStat
		if st == nil {
			st = newChatStat(reqStart, candBody, stream)
			st.status = cw.statusCode()
			st.outcome = reqlog.OutcomeHTTPError
			if tr := requestTraceFrom(r); tr != nil {
				st.clientIP, st.userAgent = tr.clientIP, tr.userAgent
			}
		}
		st.start = reqStart
		thisAttempts := st.attempts
		totalAttempts += thisAttempts

		if cw.committed {
			st.attempts = totalAttempts
			if tr := requestTraceFrom(r); tr != nil {
				tr.stat = st
			}
			st.done()
			return
		}

		if bestWriter == nil || thisAttempts > 0 {
			bestWriter = cw
			bestStat = st
		}

		// 模型级限流是「到达限流 → 用积分继续」的触发条件：解锁这个候选的 -paid 积分候选。
		if isModelRateLimitFailure(cw.buf.Bytes()) {
			paidArmed[cand.raw] = true
		}
		if isLast || exec.noFallback || totalAttempts >= budget || shouldAbortCandidateFallback(r.Context(), cw, planned[idx+1:]) {
			break
		}
	}

	if bestWriter == nil {
		if r.Context().Err() != nil {
			return
		}
		writeOpenAIError(w, http.StatusServiceUnavailable, "no_healthy_account", "all candidate models are temporarily unavailable")
		return
	}
	if r.Context().Err() == nil || bestWriter.status != 0 {
		bestWriter.flushTo(w)
	}
	if bestStat != nil {
		bestStat.attempts = totalAttempts
		if tr := requestTraceFrom(r); tr != nil {
			tr.stat = bestStat
		}
		bestStat.done()
	}
}

// planCandidates 对有序候选链做零网络开销的静态准入（密钥权限、隐藏/屏蔽、协议能力）与实时就绪分层。
func (h *Handler) planCandidates(ctx context.Context, body []byte, candidates []string) ([]plannedCandidate, staticDenial) {
	live := h.loadLive()
	p := principalFrom(ctx)
	now := time.Now()
	// 客户端密钥已删除、停用或到期时不做静默跳过，直接保留首候选让鉴权层回 401。
	if p.key != nil && h.cfg.Keys != nil {
		if d := h.cfg.Keys.Check(p.key.ID, now); d != nil {
			return []plannedCandidate{{raw: candidates[0]}}, staticDenial{}
		}
	}

	var firstDenial staticDenial
	noteDenial := func(status int, code, msg string) {
		if firstDenial.status == 0 {
			firstDenial = staticDenial{status: status, code: code, msg: msg}
		}
	}

	type rawCand struct {
		raw      string
		resolved string
		target   string
		native   string
	}
	var eligible []rawCand
	for _, cand := range candidates {
		resolved, target, native := h.targetModel(ctx, cand)
		if strings.TrimSpace(native) == "" {
			noteDenial(http.StatusBadRequest, "invalid_model", "候选模型名缺少原生模型 ID")
			continue
		}
		if target != "" {
			if target == "workbuddy:global" && !h.cfg.GlobalEnabled {
				noteDenial(http.StatusBadRequest, "model_unavailable", fmt.Sprintf("model %s requires global realm which is disabled", cand))
				continue
			}
			pub := targets.Public(target, native)
			if _, hide := live.HiddenModels[pub]; hide {
				noteDenial(http.StatusBadRequest, "model_unavailable", fmt.Sprintf("model %s is hidden by gateway configuration (models.hidden), try another model", pub))
				continue
			}
			if live.IsChannelBlocked(target, native) {
				noteDenial(http.StatusBadRequest, "model_unavailable", fmt.Sprintf("model %s is blocked on channel %s (models.blocked), try another model or channel", pub, target))
				continue
			}
			if !h.targetAllowed(ctx, target, nil, false) {
				noteDenial(http.StatusForbidden, "target_not_allowed", "密钥不允许使用该上游")
				continue
			}
			if !h.targetModelAllowed(ctx, target, native, nil, false) {
				noteDenial(http.StatusForbidden, "model_not_allowed", fmt.Sprintf("密钥不允许使用模型 %s", pub))
				continue
			}
			if !targets.WorkBuddy(target) {
				if h.cfg.Providers == nil {
					noteDenial(http.StatusServiceUnavailable, "provider_not_configured", "平台账号管理未启用")
					continue
				}
				if err := providers.ValidateChat(target, body); err != nil {
					noteDenial(http.StatusBadRequest, "unsupported_content", err.Error())
					continue
				}
			} else if h.cfg.Upstream == nil {
				noteDenial(http.StatusServiceUnavailable, "no_healthy_account", "WorkBuddy upstream is not configured")
				continue
			}
		} else {
			if h.cfg.Upstream == nil {
				noteDenial(http.StatusServiceUnavailable, "no_healthy_account", "WorkBuddy upstream is not configured")
				continue
			}
			cnBlocked := isWorkBuddyHiddenOrBlocked(live, "cn", native)
			glBlocked := !h.cfg.GlobalEnabled || !crossRealmOn(live.CrossRealm) || isWorkBuddyHiddenOrBlocked(live, "global", native)
			if cnBlocked && glBlocked {
				noteDenial(http.StatusBadRequest, "model_unavailable", fmt.Sprintf("model %s is hidden or blocked by gateway configuration", native))
				continue
			}
			allowGlobal := h.cfg.GlobalEnabled && crossRealmOn(live.CrossRealm)
			if !h.targetAllowed(ctx, "workbuddy:cn", nil, false) && (!allowGlobal || !h.targetAllowed(ctx, "workbuddy:global", nil, false)) {
				noteDenial(http.StatusForbidden, "target_not_allowed", "密钥不允许使用该上游")
				continue
			}
			if !h.targetModelAllowed(ctx, "workbuddy:cn", native, nil, false) &&
				(!allowGlobal || !h.targetModelAllowed(ctx, "workbuddy:global", native, nil, false)) {
				noteDenial(http.StatusForbidden, "model_not_allowed", fmt.Sprintf("密钥不允许使用模型 %s", native))
				continue
			}
		}
		eligible = append(eligible, rawCand{raw: cand, resolved: resolved, target: target, native: native})
	}

	// -paid 积分候选必须依附于它的原候选：原候选没进候选链（被权限/隐藏/屏蔽过滤）
	// 时积分候选也不留，不能单独放行。它的就绪分层沿用原候选（原候选在模型级冷却
	// 里时 -paid 同样排后面，先撞原候选再顺延，不会在冷却期里被当成 idle 抢先）。
	if len(eligible) > 0 {
		hasEligible := make(map[string]bool, len(eligible))
		for _, c := range eligible {
			hasEligible[c.raw] = true
		}
		origCandSet := make(map[string]bool, len(candidates))
		for _, c := range candidates {
			origCandSet[c] = true
		}
		kept := eligible[:0]
		for _, c := range eligible {
			if base, paid := paidFallbackBase(c.raw); paid && origCandSet[base] && !hasEligible[base] {
				continue
			}
			kept = append(kept, c)
		}
		eligible = kept
	}

	if len(eligible) <= 1 {
		if len(eligible) == 1 {
			return []plannedCandidate{{raw: eligible[0].raw, target: eligible[0].target}}, firstDenial
		}
		return nil, firstDenial
	}

	triedBase, _ := h.keyScope(ctx)
	var idleList, busyList, coldList []plannedCandidate
	tiers := make(map[string]int, len(eligible))
	for _, c := range eligible {
		tier := h.classifyCandidateTier(ctx, live, triedBase, c.resolved, c.target, c.native)
		if base, paid := paidFallbackBase(c.raw); paid {
			if t, ok := tiers[base]; ok {
				tier = t
			}
		}
		tiers[c.raw] = tier
		pc := plannedCandidate{raw: c.raw, target: c.target, tier: tier}
		switch tier {
		case candTierIdle:
			idleList = append(idleList, pc)
		case candTierBusy:
			busyList = append(busyList, pc)
		default:
			coldList = append(coldList, pc)
		}
	}
	out := make([]plannedCandidate, 0, len(eligible))
	out = append(out, idleList...)
	out = append(out, busyList...)
	out = append(out, coldList...)
	return out, firstDenial
}

func isWorkBuddyHiddenOrBlocked(live livecfg.Snapshot, realm, bare string) bool {
	if _, hide := live.HiddenModels[realm+":"+bare]; hide {
		return true
	}
	return live.IsChannelBlocked("workbuddy:"+realm, bare)
}

func (h *Handler) classifyCandidateTier(ctx context.Context, live livecfg.Snapshot, triedBase map[string]bool, resolved, target, native string) int {
	if target != "" && !targets.WorkBuddy(target) {
		if h.cfg.Providers == nil {
			return candTierCold
		}
		switch h.cfg.Providers.Availability(target, native, func(t string, groups []string) bool {
			return h.targetModelAllowed(ctx, t, native, groups, true)
		}) {
		case providers.AvailabilityIdle:
			return candTierIdle
		case providers.AvailabilityBusy:
			return candTierBusy
		default:
			return candTierCold
		}
	}
	if h.cfg.Pool == nil {
		return candTierCold
	}
	model := resolved
	realm, bare := resolveModel(model)
	if mode := live.CrossRealm; bare == model && bare != "" && h.cfg.GlobalEnabled && h.cfg.Upstream != nil && crossRealmOn(mode) {
		realm = crossRealmFor(bare, func(r, m string) bool {
			return !paidHiddenOrBlocked(live, r, m) && h.realmHasModelForCrossRealm(r, m)
		})
	}
	tried := maps.Clone(triedBase)
	h.excludeSessionDeadExits(tried, realm)
	if h.cfg.Pool.ServableForModel(tried, bare, realm) {
		return candTierIdle
	}
	if h.cfg.Pool.ServableIgnoringInFlight(tried, bare, realm) {
		return candTierBusy
	}
	return candTierCold
}

// shouldAbortCandidateFallback 判断当前未提交的错误是否属于「换备选模型也无效或不应继续放大」的止损场景。
func shouldAbortCandidateFallback(ctx context.Context, cw *candidateWriter, remaining []plannedCandidate) bool {
	if ctx.Err() != nil {
		return true
	}
	status := cw.statusCode()
	if status == http.StatusUnauthorized {
		return true
	}
	code, msg := parseBufferedErrorCode(cw.buf.Bytes())
	switch code {
	case "bad_params", "prompt_too_long", "image_invalid", "content_blocked",
		"upstream_timeout", "upstream_parse", "stream_error", "provider_parse",
		"ledger_unavailable", "ledger_write_failed":
		return true
	case "key_quota_exceeded":
		// WorkBuddy 积分上限耗尽（错误消息形如 "...（积分 ...）"）仅拦截 WorkBuddy；若后续还有非 WorkBuddy 平台候选，仍允许顺延。
		if strings.Contains(msg, "（积分 ") {
			for _, rem := range remaining {
				if rem.target != "" && !targets.WorkBuddy(rem.target) {
					return false
				}
			}
		}
		return true
	}
	return false
}

func parseBufferedErrorCode(raw []byte) (code, msg string) {
	var env struct {
		Error struct {
			Code    any    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return "", ""
	}
	if s, ok := env.Error.Code.(string); ok {
		code = s
	}
	return code, env.Error.Message
}

// candidateWriter 在响应正式提交（2xx 状态或流式首次写出）前暂存 >=400 错误响应；
// 一旦提交为 2xx 则零缓冲直通底层 ResponseWriter。
type candidateWriter struct {
	dst       http.ResponseWriter
	hdr       http.Header
	status    int
	committed bool
	buf       bytes.Buffer
}

func newCandidateWriter(dst http.ResponseWriter) *candidateWriter {
	return &candidateWriter{dst: dst, hdr: make(http.Header)}
}

func (w *candidateWriter) Header() http.Header {
	if w.committed {
		return w.dst.Header()
	}
	return w.hdr
}

func (w *candidateWriter) WriteHeader(code int) {
	if w.committed || w.status != 0 {
		return
	}
	w.status = code
	if code < 400 {
		w.commitHeaders(code)
	}
}

func (w *candidateWriter) commitHeaders(code int) {
	if w.committed {
		return
	}
	w.committed = true
	dstHdr := w.dst.Header()
	for k, vals := range w.hdr {
		dstHdr[k] = append([]string(nil), vals...)
	}
	w.dst.WriteHeader(code)
}

func (w *candidateWriter) Write(p []byte) (int, error) {
	if !w.committed {
		if w.status == 0 {
			w.commitHeaders(http.StatusOK)
		} else if w.status >= 400 {
			return w.buf.Write(p)
		} else {
			w.commitHeaders(w.status)
		}
	}
	return w.dst.Write(p)
}

func (w *candidateWriter) Flush() {
	if !w.committed {
		return
	}
	if f, ok := w.dst.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *candidateWriter) statusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *candidateWriter) flushTo(dst http.ResponseWriter) {
	dstHdr := dst.Header()
	for k, vals := range w.hdr {
		dstHdr[k] = append([]string(nil), vals...)
	}
	code := w.status
	if code == 0 {
		code = http.StatusServiceUnavailable
	}
	dst.WriteHeader(code)
	if w.buf.Len() > 0 {
		_, _ = dst.Write(w.buf.Bytes())
	}
}
