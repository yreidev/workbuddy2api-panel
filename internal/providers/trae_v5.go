// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

// Trae CN 原生 Agent V5（POST /api/agent/v5/generate，agent_type=solo_agent_remote）协议适配：
// - 协议结构核对官方 Trae CN Linux 3.4.46（libharness.so / manifest.json）及开源实现 jiunianyyds/traework2api-android（MIT）；
// - 传输层复用 requestRaw 与 ProfileTraeCode（Linux TTNet 身份、代理重检、Brotli 保护与空闲超时）；
// - 请求体采用官方客户端通用协议混淆密钥做 8 字节随机盐 XOR + AES-256-GCM 加密（非账号凭证）。
const (
	// traeV5BaseKeyHex 为 Trae CN 客户端内嵌的请求体混淆基础密钥（masticate 机制，非账号凭证）。
	traeV5BaseKeyHex   = "6195f24ca4d430f8a4833de7db8dac37d148a084e7464a351ffa68585c16b955"
	traeV5GeneratePath = "/api/agent/v5/generate"
	traeV5InvokePath   = "/api/agent/v5/invoke"

	// traeV5VersionCode 决定上游返回的模型配置表与 V5 准入，沿用实测可用的 20261222；产品版本与 Linux 包对齐（traeVersion）。
	traeV5VersionCode = "20261222"
	traeV5AppAID      = "787976"
	traeV5AgentType   = "solo_agent_remote"
	traeV5ModeType    = 2
	traeV5MCPServer   = "local"
	traeV5ToolPrefix  = "mcp_local_"
	traeV5ToolSearch  = "ToolSearch"
	traeV5DeferTool   = "DeferExecuteTool"

	traeV5MaxAutoRounds             = 10
	traeV5StallTimeout              = 90 * time.Second
	traeV5DefaultInvokeRetryDelay   = 400 * time.Millisecond
	traeV5DefaultPlain4011RetryWait = 1500 * time.Millisecond
)

var (
	errV5Plain4011   = errors.New("trae v5 plain 4011 rate limit")
	errV5ContextBusy = errors.New("trae v5 context busy")
)

type v5Sealed struct {
	Body string
	Pin  string
	At   string
}

func (t *Trae) v5Base() string {
	return strings.TrimRight(strings.TrimSpace(t.codeBase()), "/")
}

func (t *Trae) v5InvokeRetryDelay() time.Duration {
	if t.V5InvokeRetryDelay > 0 {
		return t.V5InvokeRetryDelay
	}
	return traeV5DefaultInvokeRetryDelay
}

func (t *Trae) v5Plain4011RetryDelay() time.Duration {
	if t.V5Plain4011RetryDelay > 0 {
		return t.V5Plain4011RetryDelay
	}
	return traeV5DefaultPlain4011RetryWait
}

func sealV5(plain []byte) (v5Sealed, error) {
	baseKey, err := hex.DecodeString(traeV5BaseKeyHex)
	if err != nil || len(baseKey) != 32 {
		return v5Sealed{}, errors.New("Trae v5 基础密钥无效")
	}
	var salt [8]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return v5Sealed{}, err
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return v5Sealed{}, err
	}
	key := make([]byte, 32)
	copy(key, baseKey)
	for i := 0; i < 8; i++ {
		key[i] ^= salt[i]
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return v5Sealed{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return v5Sealed{}, err
	}
	at := strconv.FormatInt(time.Now().Unix(), 10)
	sealed := aead.Seal(append([]byte(nil), nonce[:]...), nonce[:], plain, []byte(at))
	return v5Sealed{
		Body: base64.StdEncoding.EncodeToString(sealed),
		Pin:  hex.EncodeToString(salt[:]),
		At:   at,
	}, nil
}

func v5RandomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// v5Headers 基于本仓库 Linux TTNet 身份（traeHeaders）叠加上游 V5 所需请求头，
// 保持同账号在 Models() 与 Chat() 上的平台、版本、设备与 UA 一致，不发送硬编码 Windows 品牌头。
func v5Headers(c Credential, sealed v5Sealed, sse bool) http.Header {
	h := traeHeaders(c, false)
	h.Set("Content-Type", "application/json")
	if sse {
		h.Set("Accept", "text/event-stream")
	} else {
		h.Set("Accept", "application/json, text/event-stream")
	}
	if strings.TrimSpace(c.UID) == "" {
		h.Del("X-Uid")
	}
	h.Set("App-Version", traeVersion)
	h.Set("X-App-Version", traeVersion)
	h.Set("X-Ide-Version", traeVersion)
	h.Set("X-Ide-Version-Code", traeV5VersionCode)
	h.Set("X-App-Version-Code", traeV5VersionCode)
	h.Set("X-Plugin-Channel", "stable_cn")
	h.Set("Package-Type", "stable_cn")
	h.Set("X-User-Region", "CN")
	h.Set("X-Ide-Function", "chat_v3")
	h.Set("X-Harness", "1")
	h.Set("X-Agent-Host-Type", "0")
	h.Set("X-Lgw-Req-Sdk-Type", "3")
	h.Set("X-Bridge-Transport", "http")
	h.Set("X-Lscbd-Aid", traeV5AppAID)
	h.Set("X-Lscbd-Platform", "linux")
	h.Set("X-Ss-Dp", traeV5AppAID)
	h.Set("X-Ahanet-Timeout", "86400")
	h.Set("X-Request-Id", uuid.NewString())
	h.Set("X-Trae-Request-Id", uuid.NewString())
	h.Set("X-Custom-Trace-Id", v5RandomHex(16))
	h.Set("X-Request-Pin", sealed.Pin)
	h.Set("X-Requested-At", sealed.At)
	h.Set("X-Requested-At-Ms", strconv.FormatInt(time.Now().UnixMilli(), 10))
	return h
}

func checkV5Dispatch(ctx context.Context) error {
	if check, ok := ctx.Value(dispatchCheckKey{}).(func() error); ok && check != nil {
		return check()
	}
	return nil
}

func wrapV5Dispatched(err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var existing *dispatchedError
	if errors.As(err, &existing) {
		return err
	}
	return &dispatchedError{err}
}

// v5Chat 走 Trae CN 原生 Agent V5 通道（POST /api/agent/v5/generate，agent_type=solo_agent_remote），
// 并在声明工具时通过 /api/agent/v5/invoke 完成 ToolSearch 内部闭环后输出标准 OpenAI chunk。
func (t *Trae) v5Chat(ctx context.Context, c Credential, model Model, src map[string]any, session string, emit func(map[string]any) error) error {
	if strings.TrimSpace(c.AccessToken) == "" {
		return &Error{Status: http.StatusUnauthorized, Code: "unauthorized", Message: "Trae 凭证缺少 AccessToken"}
	}
	if strings.TrimSpace(model.ID) == "" {
		return &Error{Status: http.StatusBadRequest, Code: "invalid_model", Message: "Trae 模型 ID 不能为空"}
	}

	pack := buildV5ToolPack(src)
	sysText, prompt := buildV5Prompt(src, pack.caps != nil)
	imageIDs, imgErr := t.v5ResolveImageIDs(ctx, c, v5CurrentTurnImageURLs(src))
	if imgErr != nil {
		return imgErr
	}

	// 仅在尚未输出任何内容且上游尚未受理（!dispatched）时，对普通 4011 同号退避重试 1 次；
	// 仍 4011 时返回 Retry=true 交给账号池冷却并切号；若已输出或已受理，则绝不重试或换号重放。
	for retry4011 := 0; retry4011 < 2; retry4011++ {
		emittedAny, dispatched, err := t.v5RunOnce(ctx, c, model, sysText, prompt, imageIDs, pack, session, emit)
		if errors.Is(err, errV5Plain4011) {
			if emittedAny || dispatched {
				return wrapV5Dispatched(&Error{
					Status:  http.StatusTooManyRequests,
					Code:    "4011",
					Retry:   false,
					Message: "Trae CN v5 触发限流（4011）",
				})
			}
			if retry4011 == 0 {
				if sleepErr := v5Sleep(ctx, t.v5Plain4011RetryDelay()); sleepErr != nil {
					return sleepErr
				}
				continue
			}
			return &Error{
				Status:  http.StatusTooManyRequests,
				Code:    "4011",
				Retry:   true,
				Message: "Trae CN v5 触发限流（4011）",
			}
		}
		if err != nil && (emittedAny || dispatched) {
			return wrapV5Dispatched(err)
		}
		return err
	}
	return nil
}

func (t *Trae) v5RunOnce(ctx context.Context, c Credential, model Model, sysText, prompt string, imageIDs []string, pack v5ToolPack, session string, emit func(map[string]any) error) (emittedAny bool, dispatched bool, err error) {
	convID := strings.ReplaceAll(uuid.NewString(), "-", "")
	if len(convID) > 24 {
		convID = convID[:24]
	}
	if convID == "" {
		convID = v5RandomHex(12)
	}
	agentRunID := uuid.NewString()
	umID := "m_" + v5RandomHex(8)
	_ = session // 每次推理独立 conversation_id，防止跨账号污染历史

	contextID := ""
	var histIDs []string
	var pendingResults []map[string]any
	totalUsage := map[string]float64{}

	for round := 0; round < traeV5MaxAutoRounds; round++ {
		if err := ctx.Err(); err != nil {
			return emittedAny, dispatched, err
		}
		if err := checkV5Dispatch(ctx); err != nil {
			return emittedAny, dispatched, err
		}
		var bodyObj map[string]any
		if round == 0 || contextID == "" {
			bodyObj = buildV5FreshBody(model.ID, prompt, imageIDs, pack.caps, sysText, convID, umID, agentRunID)
		} else {
			dispatched = true
			bodyObj = buildV5ContBody(contextID, histIDs, umID, convID, agentRunID, pendingResults)
		}

		res, genErr := t.v5ExecuteGenerate(ctx, c, model.ID, bodyObj, &contextID, &histIDs, &emittedAny, &dispatched, emit)
		if genErr != nil {
			return emittedAny, dispatched, genErr
		}
		mergeV5Usage(totalUsage, res.usage)

		plan := classifyV5Calls(res.calls, pack.backMap, pack.declared)
		if len(plan.external) > 0 {
			// 若同一轮混有 ToolSearch 云端调用，先消解上下文，但遇到取消/权限/代理错误时立即中止。
			if len(plan.cloud) > 0 && contextID != "" {
				dispatched = true
				for _, cc := range plan.cloud {
					if _, invErr := t.v5InvokeWithRetry(ctx, c, contextID, cc); invErr != nil {
						if errors.Is(invErr, context.Canceled) || errors.Is(invErr, context.DeadlineExceeded) {
							return emittedAny, dispatched, invErr
						}
					}
				}
			}
			callsOut := make([]any, 0, len(plan.external))
			for i, ec := range plan.external {
				id := ec.id
				if strings.TrimSpace(id) == "" {
					id = "call_" + strings.ReplaceAll(uuid.NewString(), "-", "")
				}
				callsOut = append(callsOut, map[string]any{
					"index": i,
					"id":    id,
					"type":  "function",
					"function": map[string]any{
						"name":      ec.name,
						"arguments": ec.arguments,
					},
				})
			}
			emittedAny = true
			dispatched = true
			if err := emit(chunk(model.ID, map[string]any{"tool_calls": callsOut}, nil, nil)); err != nil {
				return emittedAny, dispatched, err
			}
			if len(totalUsage) > 0 {
				if err := emit(chunk(model.ID, map[string]any{}, nil, v5UsageToAny(totalUsage))); err != nil {
					return emittedAny, dispatched, err
				}
			}
			return emittedAny, dispatched, emit(chunk(model.ID, map[string]any{}, "tool_calls", nil))
		}

		if len(plan.cloud) > 0 {
			if contextID == "" {
				return emittedAny, dispatched, &Error{Status: http.StatusBadGateway, Code: "missing_context_id", Message: "Trae v5 未返回 ToolSearch 所需的 context_id"}
			}
			dispatched = true
			results := make([]map[string]any, 0, len(plan.cloud))
			for _, cc := range plan.cloud {
				entry, invErr := t.v5InvokeWithRetry(ctx, c, contextID, cc)
				if invErr != nil {
					if errors.Is(invErr, context.Canceled) || errors.Is(invErr, context.DeadlineExceeded) || upstream.IsRouteError(invErr) {
						return emittedAny, dispatched, invErr
					}
					var pe *Error
					if errors.As(invErr, &pe) && (pe.Status == http.StatusBadRequest || pe.Status == http.StatusForbidden) {
						return emittedAny, dispatched, invErr
					}
					entry = map[string]any{
						"tool_call_id": cc.id,
						"tool_name":    traeV5ToolSearch,
						"status":       "error",
						"content":      "Tool lookup temporarily unavailable",
						"is_truncated": false,
					}
				}
				results = append(results, entry)
			}
			pendingResults = results
			continue
		}

		finish := res.finishReason
		if finish == "" {
			finish = "stop"
		}
		if finish == "tool_calls" {
			if !emittedAny {
				return emittedAny, dispatched, &Error{Status: http.StatusBadGateway, Code: "empty_response", Retry: false, Message: "Trae v5 返回 tool_calls 但未包含任何已声明工具"}
			}
			finish = "stop"
		}
		if len(totalUsage) > 0 {
			if err := emit(chunk(model.ID, map[string]any{}, nil, v5UsageToAny(totalUsage))); err != nil {
				return emittedAny, dispatched, err
			}
		}
		emittedAny = true
		dispatched = true
		return emittedAny, dispatched, emit(chunk(model.ID, map[string]any{}, finish, nil))
	}
	return emittedAny, dispatched, &Error{Status: http.StatusBadGateway, Code: "tool_loop", Message: "Trae CN v5 工具发现轮次超过上限"}
}

type v5RoundResult struct {
	finishReason string
	calls        []*v5Call
	usage        map[string]float64
}

func (t *Trae) v5ExecuteGenerate(
	ctx context.Context,
	c Credential,
	modelID string,
	bodyObj map[string]any,
	contextID *string,
	histIDs *[]string,
	emittedAny *bool,
	dispatched *bool,
	emit func(map[string]any) error,
) (v5RoundResult, error) {
	plain, err := json.Marshal(bodyObj)
	if err != nil {
		return v5RoundResult{}, err
	}
	sealed, err := sealV5(plain)
	if err != nil {
		return v5RoundResult{}, err
	}
	reqCtx := upstream.WithClientProfile(ctx, upstream.ProfileTraeCode)
	resp, rawErr, err := requestRaw(reqCtx, t.HTTP, http.MethodPost, t.v5Base()+traeV5GeneratePath, []byte(sealed.Body), v5Headers(c, sealed, true))
	if err != nil {
		return v5RoundResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return v5RoundResult{}, classifyV5HTTPError(resp.StatusCode, rawErr)
	}
	defer resp.Body.Close()

	// HTTP 200 但返回 application/json，说明上游以 JSON 报错。
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if readErr != nil {
			return v5RoundResult{}, fmt.Errorf("读取 Trae v5 JSON 错误: %w", readErr)
		}
		return v5RoundResult{}, classifyV5HTTPError(http.StatusBadGateway, raw)
	}

	var result v5RoundResult
	callsByID := map[string]*v5Call{}
	callOrder := []*v5Call{}
	roundUsage := map[string]float64{}
	sawCompletion := false
	lastProgress := time.Now()
	var streamErr error

	err = scanSSE(ctx, resp.Body, func(event string, data map[string]any) error {
		if text(data["parent_agent_run_id"]) != "" {
			return nil
		}
		if cid := text(data["context_id"]); cid != "" && *contextID == "" {
			*contextID = cid
			*dispatched = true
		}
		switch event {
		case "context_config", "request_wait_in_queue", "queue_continue", "queue_begin", "turn_completion":
			return nil
		case "progress_notice":
			if time.Since(lastProgress) > traeV5StallTimeout {
				streamErr = &Error{Status: http.StatusBadRequest, Code: "V5_STALL", Retry: false, Message: "Trae CN v5 长时间无实际输出"}
				return errSSEDone
			}
			return nil
		case "history":
			*dispatched = true
			applyV5HistoryFrame(data, histIDs)
			return nil
		case "missing_history":
			streamErr = &Error{Status: http.StatusBadGateway, Code: "missing_history", Retry: false, Message: "Trae v5 上下文历史缺失"}
			return errSSEDone
		case "content_security":
			streamErr = &Error{Status: http.StatusBadRequest, Code: "content_security", Retry: false, Message: "Trae v5 内容安全拦截"}
			return errSSEDone
		case "error":
			streamErr = classifyV5ErrorObject(http.StatusBadGateway, data)
			return errSSEDone
		case "reasoning_delta":
			if d := firstNonEmptyText(data, "delta", "reasoning_content", "text"); d != "" {
				lastProgress = time.Now()
				*emittedAny = true
				*dispatched = true
				return emit(chunk(modelID, map[string]any{"reasoning_content": d}, nil, nil))
			}
			return nil
		case "output_text_delta":
			d := text(data["delta"])
			if d == "" {
				return nil
			}
			lastProgress = time.Now()
			*emittedAny = true
			*dispatched = true
			phase := strings.ToLower(strings.TrimSpace(text(data["phase"])))
			if phase == "thinking" || phase == "reasoning" || phase == "thought" || phase == "analysis" {
				return emit(chunk(modelID, map[string]any{"reasoning_content": d}, nil, nil))
			}
			return emit(chunk(modelID, map[string]any{"content": d}, nil, nil))
		case "tool_call_delta", "tool_call":
			cid := firstNonEmptyText(data, "tool_call_id", "id", "toolcall_id")
			if cid == "" {
				return nil
			}
			lastProgress = time.Now()
			*dispatched = true
			call, ok := callsByID[cid]
			if !ok {
				idx := len(callOrder)
				if data["index"] != nil {
					idx = int(number(data["index"]))
				}
				call = &v5Call{id: cid, index: idx, args: map[string]any{}}
				callsByID[cid] = call
				callOrder = append(callOrder, call)
			}
			if name := firstNonEmptyText(data, "tool_name", "name"); name != "" && call.name == "" {
				call.name = name
			}
			if tgt := text(data["target"]); tgt != "" && call.target == "" {
				call.target = tgt
			}
			if frag, exists := data["arguments_delta"]; exists {
				call.feedFrag(frag)
			} else if frag, exists := data["arguments"]; exists {
				call.feedFrag(frag)
			}
			return nil
		case "tool_call_done":
			cid := text(data["tool_call_id"])
			if call := callsByID[cid]; call != nil {
				call.done = true
				if call.isEmpty() {
					if a, exists := data["arguments"]; exists && a != nil {
						call.feedFrag(a)
					}
				}
			}
			return nil
		case "token_usage":
			u := object(data["usage"])
			if u == nil {
				u = data
			}
			mergeV5SingleRoundUsage(roundUsage, u)
			return nil
		case "request_completion":
			sawCompletion = true
			status := strings.ToLower(strings.TrimSpace(text(data["status"])))
			if status != "" && status != "completed" {
				if status == "compaction_required" {
					streamErr = &Error{Status: http.StatusBadRequest, Code: "context_length_exceeded", Retry: false, Message: "Trae v5 上下文长度超出限制"}
				} else {
					code := "V5_" + strings.ToUpper(safeCode(status))
					streamErr = &Error{Status: http.StatusBadGateway, Code: code, Retry: false, Message: "Trae v5 回合异常结束"}
				}
				return errSSEDone
			}
			if fr := firstNonEmptyText(data, "finish_reason", "stop_reason"); fr != "" {
				result.finishReason = normalizeV5Finish(fr)
			} else {
				result.finishReason = "stop"
			}
			return nil
		case "done":
			sawCompletion = true
			if result.finishReason == "" {
				if len(callOrder) > 0 {
					result.finishReason = "tool_calls"
				} else {
					result.finishReason = "stop"
				}
			}
			return errSSEDone
		}
		return nil
	})

	if streamErr != nil {
		return v5RoundResult{}, streamErr
	}
	if err != nil {
		// Trae v5 在 request_completion 后可能直接 EOF 而不再额外发送 done 事件。
		if !sawCompletion || !errors.Is(err, errSSEUnexpectedEOF) {
			return v5RoundResult{}, err
		}
	}
	if !sawCompletion && !*emittedAny && len(callOrder) == 0 {
		return v5RoundResult{}, &Error{Status: http.StatusBadGateway, Code: "empty_stream", Message: "Trae v5 流提前结束且无有效输出"}
	}
	result.calls = callOrder
	result.usage = roundUsage
	return result, nil
}

func (t *Trae) v5InvokeWithRetry(ctx context.Context, c Credential, contextID string, call *v5Call) (map[string]any, error) {
	argsObj := call.finish()
	argsJSON, err := json.Marshal(argsObj)
	if err != nil {
		return nil, err
	}
	reqObj := map[string]any{
		"context_id":   contextID,
		"tool_call_id": call.id,
		"tool_name":    call.name,
		"arguments":    string(argsJSON),
	}
	plain, err := json.Marshal(reqObj)
	if err != nil {
		return nil, err
	}

	var lastErr error
	for attempt := 0; attempt <= 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := checkV5Dispatch(ctx); err != nil {
			return nil, err
		}
		sealed, err := sealV5(plain)
		if err != nil {
			return nil, err
		}
		reqCtx := upstream.WithClientProfile(ctx, upstream.ProfileTraeCode)
		resp, rawErr, err := requestRaw(reqCtx, t.HTTP, http.MethodPost, t.v5Base()+traeV5InvokePath, []byte(sealed.Body), v5Headers(c, sealed, false))
		if err != nil {
			if upstream.IsRouteError(err) {
				return nil, err
			}
			lastErr = err
			if attempt < 2 {
				if sleepErr := v5Sleep(ctx, time.Duration(attempt+1)*t.v5InvokeRetryDelay()); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, lastErr
		}
		if resp.StatusCode == http.StatusConflict {
			lastErr = errV5ContextBusy
			if attempt < 2 {
				if sleepErr := v5Sleep(ctx, time.Duration(attempt+1)*t.v5InvokeRetryDelay()); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, &Error{Status: http.StatusBadGateway, Code: "5200000", Retry: false, Message: "Trae v5 工具上下文繁忙"}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, classifyV5HTTPError(resp.StatusCode, rawErr)
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, fmt.Errorf("解析 Trae v5 invoke 响应: %w", err)
		}
		if obj["code"] != nil && number(obj["code"]) != 0 {
			mapped := classifyV5ErrorObject(http.StatusBadGateway, obj)
			if errors.Is(mapped, errV5ContextBusy) && attempt < 2 {
				if sleepErr := v5Sleep(ctx, time.Duration(attempt+1)*t.v5InvokeRetryDelay()); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, mapped
		}
		if tr := object(obj["tool_result"]); tr != nil {
			if text(tr["tool_call_id"]) == "" {
				tr["tool_call_id"] = call.id
			}
			if text(tr["tool_name"]) == "" {
				tr["tool_name"] = call.name
			}
			return tr, nil
		}
		return nil, &Error{Status: http.StatusBadGateway, Code: "invoke_missing_result", Message: "Trae v5 invoke 缺少 tool_result"}
	}
	return nil, lastErr
}

func classifyV5HTTPError(status int, raw []byte) error {
	var obj map[string]any
	_ = json.Unmarshal(raw, &obj)
	if obj != nil {
		return classifyV5ErrorObject(status, obj)
	}
	lower := strings.ToLower(strings.TrimSpace(string(raw)))
	if strings.Contains(lower, "u001") || strings.Contains(lower, "compaction_required") || strings.Contains(lower, "context_length_exceeded") {
		return &Error{Status: http.StatusBadRequest, Code: "context_length_exceeded", Retry: false, Message: "上下文长度超出 Trae v5 限制"}
	}
	code := safeCode(http.StatusText(status))
	if code == "" {
		code = "upstream_error"
	}
	return &Error{Status: status, Code: code, Retry: status == http.StatusTooManyRequests || status >= 500}
}

func classifyV5ErrorObject(httpStatus int, obj map[string]any) error {
	errObj := object(obj["error"])
	code := safeCode(obj["code"])
	if code == "" && errObj != nil {
		code = safeCode(errObj["code"])
	}
	msg := firstNonEmptyText(obj, "message", "msg", "detail")
	if msg == "" && errObj != nil {
		msg = firstNonEmptyText(errObj, "message", "msg", "detail")
	}
	lower := strings.ToLower(msg)

	if code == "4026" || code == "V5_COMPACTION_REQUIRED" ||
		strings.Contains(lower, "compaction_required") ||
		strings.Contains(lower, "no consumed history prefix") ||
		strings.Contains(lower, "context_length_exceeded") ||
		strings.Contains(lower, "u001") {
		return &Error{Status: http.StatusBadRequest, Code: "context_length_exceeded", Retry: false, Message: "上下文长度超出 Trae v5 限制"}
	}
	if code == "5200000" || strings.Contains(lower, "context is busy") {
		return errV5ContextBusy
	}
	if reason, forbidden := detectProviderModelForbidden(obj, code); forbidden {
		return &Error{Status: http.StatusBadRequest, Code: "model_unavailable", ModelForbidden: true, Message: "当前账号套餐无权使用该模型", InternalReason: reason}
	}
	if code == "4011" {
		if strings.Contains(lower, "access_rejected") || strings.Contains(lower, "u002") {
			status := httpStatus
			if status < 400 || status >= 500 {
				status = http.StatusForbidden
			}
			return &Error{Status: status, Code: "4011", Retry: false, Message: "Trae CN v5 拒绝访问（4011）"}
		}
		return errV5Plain4011
	}
	if code == "" {
		code = safeCode(http.StatusText(httpStatus))
	}
	return &Error{Status: httpStatus, Code: code, Retry: httpStatus == http.StatusTooManyRequests || httpStatus >= 500}
}

func v5Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// ==================== ToolPack / Prompt / Body 构造 ====================

type v5ToolPack struct {
	caps     map[string]any
	backMap  map[string]string
	declared map[string]bool
}

func v5SafeToolName(orig string, used map[string]bool) string {
	var b strings.Builder
	for i := 0; i < len(orig); i++ {
		ch := orig[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
	}
	base := strings.Trim(b.String(), "_")
	if base == "" {
		base = "tool"
	}
	candidate := base
	for n := 2; used[candidate]; n++ {
		candidate = fmt.Sprintf("%s_%d", base, n)
	}
	used[candidate] = true
	return candidate
}

func v5ToolParamsJSON(fn map[string]any) string {
	raw := fn["parameters"]
	if raw == nil {
		raw = fn["input_schema"]
	}
	switch v := raw.(type) {
	case map[string]any:
		b, err := json.Marshal(v)
		if err == nil {
			return string(b)
		}
	case string:
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
			return trimmed
		}
	}
	return `{"type":"object","properties":{}}`
}

func buildV5ToolPack(src map[string]any) v5ToolPack {
	choice := src["tool_choice"]
	noneChoice := false
	namedChoice := ""
	switch c := choice.(type) {
	case string:
		switch strings.TrimSpace(c) {
		case "none":
			noneChoice = true
		case "", "auto", "required", "any":
		default:
			namedChoice = strings.TrimSpace(c)
		}
	case map[string]any:
		if text(c["type"]) == "none" {
			noneChoice = true
		} else if fn := object(c["function"]); fn != nil {
			namedChoice = strings.TrimSpace(text(fn["name"]))
		}
	}

	tools, _ := src["tools"].([]any)
	back := map[string]string{}
	declared := map[string]bool{}
	used := map[string]bool{}
	var names []string
	var defs []map[string]any

	if !noneChoice {
		for _, item := range tools {
			tm := object(item)
			if tm == nil {
				continue
			}
			fn := object(tm["function"])
			if fn == nil {
				fn = tm
			}
			orig := strings.TrimSpace(text(fn["name"]))
			if orig == "" || orig == traeV5ToolSearch || orig == traeV5DeferTool {
				continue
			}
			if namedChoice != "" && orig != namedChoice {
				continue
			}
			safe := v5SafeToolName(orig, used)
			back[traeV5ToolPrefix+safe] = orig
			back[safe] = orig
			back[orig] = orig
			back["client_"+safe] = orig
			declared[orig] = true
			names = append(names, safe)
			defs = append(defs, map[string]any{
				"name":         safe,
				"description":  text(fn["description"]),
				"input_schema": v5ToolParamsJSON(fn),
			})
		}
	}
	if len(declared) == 0 {
		return v5ToolPack{}
	}

	caps := map[string]any{
		"available_tool_list": []string{traeV5DeferTool, traeV5ToolSearch},
		"mcp_tool_names":      map[string]any{traeV5MCPServer: names},
		"mcp_tools": []any{
			map[string]any{
				"server_name": traeV5MCPServer,
				"description": "local client tools",
				"tools":       defs,
			},
		},
		"sub_session_agents":         []any{},
		"sub_session_agent_groups":   map[string]any{},
		"skills":                     []any{},
		"available_plugins":          []any{},
		"connectors":                 []any{},
		"authorization_service_mode": "",
		"supports_server_skills":     false,
		"mcp_folder_base_path":       "",
	}
	return v5ToolPack{caps: caps, backMap: back, declared: declared}
}

func v5MessageText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case map[string]any:
		if s := text(c["text"]); s != "" {
			return s
		}
		return text(c["text_content"])
	case []any:
		var sb strings.Builder
		for _, item := range c {
			switch p := item.(type) {
			case string:
				sb.WriteString(p)
			case map[string]any:
				pt := text(p["type"])
				switch pt {
				case "", "text", "input_text", "output_text":
					if s := text(p["text"]); s != "" {
						sb.WriteString(s)
					} else {
						sb.WriteString(text(p["text_content"]))
					}
				case "image_url", "image", "input_image":
					// 历史旧图不重复上传，在 transcript 中以 [图片] 占位；当前轮图片由 image_id 附在 user_message.messages 中。
					sb.WriteString("[图片]")
				}
			}
		}
		return sb.String()
	}
	return ""
}

func buildV5Prompt(src map[string]any, hasTools bool) (sysText, prompt string) {
	messages, _ := src["messages"].([]any)
	var sysParts []string
	var transcript strings.Builder
	transcript.WriteString("## Conversation Transcript\n")

	for _, rawMsg := range messages {
		msg := object(rawMsg)
		if msg == nil {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(text(msg["role"])))
		if role == "system" || role == "developer" {
			if t := strings.TrimSpace(v5MessageText(msg["content"])); t != "" {
				sysParts = append(sysParts, t)
			}
			continue
		}
		switch role {
		case "user":
			transcript.WriteString("User: ")
			transcript.WriteString(v5MessageText(msg["content"]))
			transcript.WriteByte('\n')
		case "assistant":
			t := v5MessageText(msg["content"])
			if t != "" {
				transcript.WriteString("Assistant: ")
				transcript.WriteString(t)
				transcript.WriteByte('\n')
			}
			calls, _ := msg["tool_calls"].([]any)
			if len(calls) > 0 {
				transcript.WriteString("[assistant tool calls]\n")
				for _, rawCall := range calls {
					c := object(rawCall)
					if c == nil {
						continue
					}
					fn := object(c["function"])
					if fn == nil {
						fn = object(c["function_call"])
					}
					if fn == nil {
						fn = c
					}
					args := text(fn["arguments"])
					if args == "" {
						args = "{}"
					}
					transcript.WriteString(text(fn["name"]))
					transcript.WriteByte('(')
					transcript.WriteString(args)
					transcript.WriteString(")\n")
				}
			}
		case "tool", "function":
			transcript.WriteString("Tool result(")
			transcript.WriteString(text(msg["tool_call_id"]))
			transcript.WriteString("): ")
			transcript.WriteString(v5MessageText(msg["content"]))
			transcript.WriteByte('\n')
		}
	}
	if hasTools {
		transcript.WriteString("\n[Tool use in this session]\n")
		transcript.WriteString("The text above is the conversation so far. Continue it as the assistant. ")
		transcript.WriteString("The tools of this session are loaded on demand: to use any tool you must call ToolSearch first and then DeferExecuteTool, in exactly this form:\n")
		transcript.WriteString("1. ToolSearch({\"tool_names\":[\"mcp_local_<ToolName>\"]})\n")
		transcript.WriteString("2. DeferExecuteTool({\"toolName\":\"mcp_local_<ToolName>\",\"params\":{<arguments of the tool>}})\n")
		transcript.WriteString("Example: to use the Read tool, call ToolSearch({\"tool_names\":[\"mcp_local_Read\"]}) and then DeferExecuteTool({\"toolName\":\"mcp_local_Read\",\"params\":{\"file_path\":\"src/app.py\"}}).\n")
		transcript.WriteString("Never write a tool call as plain text, and never end your turn with only a description of what you intend to do. If the task needs a tool, finish this turn with the DeferExecuteTool call.")
	}
	return strings.Join(sysParts, "\n\n"), transcript.String()
}

func buildV5FreshBody(modelID, prompt string, imageIDs []string, caps map[string]any, sysText, convID, umID, agentRunID string) map[string]any {
	agent := map[string]any{
		"agent_type":  traeV5AgentType,
		"config_name": modelID,
		"model_name":  modelID,
		"mode_type":   traeV5ModeType,
	}
	rc := map[string]any{"agent": agent}
	if caps != nil {
		rc["capabilities"] = caps
	}
	if strings.TrimSpace(sysText) != "" {
		rc["base_render_context"] = map[string]any{
			"raw_rules": []any{
				map[string]any{
					"file_path": "SYSTEM_INSTRUCTIONS.md",
					"content":   sysText,
					"rule_type": "always_apply",
				},
			},
		}
	}
	userMessages := []any{
		map[string]any{"type": "text", "text_content": prompt},
	}
	for _, id := range imageIDs {
		if id = strings.TrimSpace(id); id != "" {
			userMessages = append(userMessages, map[string]any{"type": "image", "image_id": id})
		}
	}
	return map[string]any{
		"history_id_list": []any{},
		"input": map[string]any{
			"user_message": map[string]any{
				"messages": userMessages,
			},
		},
		"turn": map[string]any{
			"user_message_id": umID,
			"conversation_id": convID,
			"agent_run_id":    agentRunID,
			"session_id":      convID,
		},
		"run_context":                      rc,
		"output_length_recovery_supported": true,
		"after_compaction":                 true,
	}
}

func buildV5ContBody(contextID string, histIDs []string, umID, convID, agentRunID string, toolResults []map[string]any) map[string]any {
	ids := make([]any, 0, len(histIDs))
	for _, id := range histIDs {
		ids = append(ids, id)
	}
	return map[string]any{
		"context_id":      contextID,
		"history_id_list": ids,
		"input": map[string]any{
			"tool_results": map[string]any{
				"results": toolResults,
			},
		},
		"turn": map[string]any{
			"user_message_id": umID,
			"conversation_id": convID,
			"agent_run_id":    agentRunID,
			"session_id":      convID,
		},
		"output_length_recovery_supported": true,
		"after_compaction":                 true,
	}
}

// ==================== ToolCall 递归合并与分类映射 ====================

type v5Call struct {
	id     string
	index  int
	name   string
	target string
	args   map[string]any
	rawBuf strings.Builder
	done   bool
}

func (c *v5Call) feedFrag(raw any) {
	switch v := raw.(type) {
	case map[string]any:
		c.flushRaw()
		if merged, ok := mergeV5JSON(c.args, v).(map[string]any); ok {
			c.args = merged
		}
	case string:
		if v == "" {
			return
		}
		var obj map[string]any
		if c.rawBuf.Len() == 0 && json.Unmarshal([]byte(v), &obj) == nil && obj != nil {
			if merged, ok := mergeV5JSON(c.args, obj).(map[string]any); ok {
				c.args = merged
			}
			return
		}
		c.rawBuf.WriteString(v)
	}
}

func (c *v5Call) flushRaw() {
	if c.rawBuf.Len() == 0 {
		return
	}
	joined := c.rawBuf.String()
	c.rawBuf.Reset()
	var obj map[string]any
	if json.Unmarshal([]byte(joined), &obj) == nil && obj != nil {
		if merged, ok := mergeV5JSON(c.args, obj).(map[string]any); ok {
			c.args = merged
		}
	}
}

func (c *v5Call) isEmpty() bool {
	c.flushRaw()
	return len(c.args) == 0
}

func (c *v5Call) finish() map[string]any {
	c.flushRaw()
	if c.args == nil {
		return map[string]any{}
	}
	return c.args
}

// mergeV5JSON 递归合并 v5 流式工具参数：对象按 key 合并（忽略空 {} 占位）、数组按 index 稀疏合并、字符串处理累积前缀与分片拼接。
func mergeV5JSON(acc, delta any) any {
	if acc == nil {
		return cloneV5Val(delta)
	}
	if delta == nil {
		return acc
	}
	switch d := delta.(type) {
	case map[string]any:
		aMap, ok := acc.(map[string]any)
		if !ok {
			return cloneV5Val(d)
		}
		if len(d) == 0 && len(aMap) > 0 {
			return aMap
		}
		out := make(map[string]any, len(aMap)+len(d))
		for k, v := range aMap {
			out[k] = v
		}
		for k, dv := range d {
			if existing, exists := out[k]; exists && existing != nil {
				out[k] = mergeV5JSON(existing, dv)
			} else {
				out[k] = cloneV5Val(dv)
			}
		}
		return out
	case []any:
		aArr, ok := acc.([]any)
		if !ok {
			return cloneV5Val(d)
		}
		maxLen := len(aArr)
		if len(d) > maxLen {
			maxLen = len(d)
		}
		out := make([]any, maxLen)
		copy(out, aArr)
		for i, dv := range d {
			if i < len(aArr) && aArr[i] != nil {
				out[i] = mergeV5JSON(aArr[i], dv)
			} else {
				out[i] = cloneV5Val(dv)
			}
		}
		return out
	case string:
		aStr, ok := acc.(string)
		if !ok {
			return d
		}
		if aStr != "" && !strings.HasPrefix(d, aStr) {
			return aStr + d
		}
		return d
	default:
		return cloneV5Val(delta)
	}
}

func cloneV5Val(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = cloneV5Val(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = cloneV5Val(val)
		}
		return out
	default:
		return v
	}
}

type v5ExternalCall struct {
	id        string
	name      string
	arguments string
}

type v5CallPlan struct {
	external []v5ExternalCall
	cloud    []*v5Call
}

var v5MCPRunners = map[string]bool{
	"run_mcp":       true,
	"mcp_run":       true,
	"use_mcp_tool":  true,
	"call_mcp_tool": true,
}

func v5JSONString(v any) string {
	switch x := v.(type) {
	case map[string]any:
		b, err := json.Marshal(x)
		if err == nil {
			return string(b)
		}
	case string:
		t := strings.TrimSpace(x)
		if strings.HasPrefix(t, "{") && json.Valid([]byte(t)) {
			return t
		}
	}
	return "{}"
}

func mapV5ToolAndArgs(rawName string, params any, backMap map[string]string) (string, string) {
	if v5MCPRunners[rawName] {
		var p map[string]any
		switch x := params.(type) {
		case map[string]any:
			p = x
		case string:
			_ = json.Unmarshal([]byte(x), &p)
		}
		if p != nil {
			inner := strings.TrimSpace(firstNonEmptyText(p, "tool_name", "name"))
			inner = strings.TrimPrefix(inner, traeV5ToolPrefix)
			server := text(p["server_name"])
			if inner != "" && (server == "" || server == traeV5MCPServer || server == "client") {
				mapped := backMap[traeV5ToolPrefix+inner]
				if mapped == "" {
					mapped = backMap[inner]
				}
				if mapped == "" {
					mapped = inner
				}
				argVal := p["args"]
				if argVal == nil {
					argVal = p["arguments"]
				}
				return mapped, v5JSONString(argVal)
			}
		}
		return "", "{}"
	}
	bare := strings.TrimPrefix(strings.TrimPrefix(rawName, traeV5ToolPrefix), "client_")
	mapped := backMap[rawName]
	if mapped == "" {
		mapped = backMap[bare]
	}
	return mapped, v5JSONString(params)
}

func classifyV5Calls(calls []*v5Call, backMap map[string]string, declared map[string]bool) v5CallPlan {
	sorted := append([]*v5Call(nil), calls...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].index < sorted[j].index })
	var plan v5CallPlan
	for _, c := range sorted {
		a := c.finish()
		switch {
		case c.name == traeV5ToolSearch:
			plan.cloud = append(plan.cloud, c)
		case v5MCPRunners[c.name]:
			mapped, argsJ := mapV5ToolAndArgs(c.name, a, backMap)
			if declared[mapped] {
				plan.external = append(plan.external, v5ExternalCall{id: c.id, name: mapped, arguments: argsJ})
			}
		case backMap[c.name] != "" || strings.HasPrefix(c.name, traeV5ToolPrefix) || strings.HasPrefix(c.name, "client_"):
			mapped, argsJ := mapV5ToolAndArgs(c.name, a, backMap)
			if declared[mapped] {
				plan.external = append(plan.external, v5ExternalCall{id: c.id, name: mapped, arguments: argsJ})
			}
		case c.name == traeV5DeferTool || c.target == "harness":
			tn := firstNonEmptyText(a, "toolName", "tool_name")
			paramVal := a["params"]
			if paramVal == nil {
				paramVal = a["arguments"]
			}
			if paramVal == nil {
				paramVal = a["args"]
			}
			mapped, argsJ := mapV5ToolAndArgs(tn, paramVal, backMap)
			if declared[mapped] {
				plan.external = append(plan.external, v5ExternalCall{id: c.id, name: mapped, arguments: argsJ})
			}
		case declared[c.name]:
			plan.external = append(plan.external, v5ExternalCall{id: c.id, name: c.name, arguments: v5JSONString(a)})
		case c.target == "cloud":
			plan.cloud = append(plan.cloud, c)
		}
	}
	return plan
}

// ==================== History / Usage / Finish 辅助 ====================

func applyV5HistoryFrame(data map[string]any, histIDs *[]string) {
	rep, _ := data["replaces_history_ids"].([]any)
	if len(rep) == 0 {
		if h := object(data["history"]); h != nil {
			rep, _ = h["replaces_history_ids"].([]any)
		}
	}
	if len(rep) > 0 {
		drop := map[string]bool{}
		for _, r := range rep {
			if s := text(r); s != "" {
				drop[s] = true
			}
		}
		kept := (*histIDs)[:0]
		for _, id := range *histIDs {
			if !drop[id] {
				kept = append(kept, id)
			}
		}
		*histIDs = kept
	}
	if h := object(data["history"]); h != nil {
		if hid := text(h["history_id"]); hid != "" {
			found := false
			for _, id := range *histIDs {
				if id == hid {
					found = true
					break
				}
			}
			if !found {
				*histIDs = append(*histIDs, hid)
			}
		}
	}
}

func mergeV5SingleRoundUsage(acc map[string]float64, u map[string]any) {
	for k, v := range u {
		var val float64
		switch n := v.(type) {
		case float64:
			val = n
		case int64:
			val = float64(n)
		case int:
			val = float64(n)
		default:
			continue
		}
		switch k {
		case "prompt_tokens", "input_tokens", "cache_creation_input_tokens", "cache_read_input_tokens", "prompt_cache_hit_tokens":
			if val > acc[k] {
				acc[k] = val
			}
		case "completion_tokens", "output_tokens", "reasoning_tokens":
			acc[k] += val
		}
	}
	if acc["prompt_tokens"] == 0 && acc["input_tokens"] > 0 {
		acc["prompt_tokens"] = acc["input_tokens"]
	}
	if acc["completion_tokens"] == 0 && acc["output_tokens"] > 0 {
		acc["completion_tokens"] = acc["output_tokens"]
	}
}

func mergeV5Usage(total, round map[string]float64) {
	for k, val := range round {
		switch k {
		case "prompt_tokens", "input_tokens", "cache_creation_input_tokens", "cache_read_input_tokens", "prompt_cache_hit_tokens":
			if val > total[k] {
				total[k] = val
			}
		case "completion_tokens", "output_tokens", "reasoning_tokens":
			total[k] += val
		}
	}
	if total["prompt_tokens"] > 0 || total["completion_tokens"] > 0 {
		total["total_tokens"] = total["prompt_tokens"] + total["completion_tokens"]
	}
}

func v5UsageToAny(u map[string]float64) map[string]any {
	out := make(map[string]any, len(u))
	for k, v := range u {
		out[k] = v
	}
	return out
}

func normalizeV5Finish(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "end_turn", "stop":
		return "stop"
	case "tool_use", "tool_calls":
		return "tool_calls"
	case "max_tokens", "length":
		return "length"
	case "content_filter":
		return "content_filter"
	default:
		if s := strings.TrimSpace(raw); s != "" {
			return s
		}
		return "stop"
	}
}
