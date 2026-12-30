// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// report.go growth 域「对话活跃上报」接口：POST {billingBase}/v2/report。
// 照抄客户端 chat_request_send 事件形状（含 conversationId/mode/inputLength 等全字段，
// 勿用最小 3 字段，防上游后续加严）。事件必须带 userId（=账号 uid），缺失则服务端
// 200 但静默丢弃（实测见 REPORT-active-map.md §2）。
//
// 一条上报同时点亮 growth 连登 + 解锁 first_buddy 任务（领养前置）。
// 风控口径：每号每天 1 次即可（activity_hours 单时点），不做多时点高频上报。
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/auth"
	"github.com/yreidev/workbuddy2api-panel/internal/logfmt"
)

// reportPath 活跃上报通道（实测）。
const reportPath = "/v2/report"

// billingJSON 发 billing 域（billingBase）请求并解信封；body 为 nil 时不带请求体。上报用它，请求头是
// BillingHeaders；信封与错误语义同 doJSON。
func (c *Client) billingJSON(ctx context.Context, a *auth.Auth, method, path string, body any) (json.RawMessage, error) {
	return c.billingDo(ctx, a, method, path, body, wbWireFramework, c.BillingHeaders, nil)
}

// authServiceJSON 同 billingJSON，请求头换成后台服务 AuthService 的那组（authServiceHeaders）：积分查询、
// 企业用量、签到状态与签到。extra 在它之后逐个调用，补个别接口才带的头（如积分的 Accept-Language）。
func (c *Client) authServiceJSON(ctx context.Context, a *auth.Auth, method, path string, body any, extra ...func(*http.Request)) (json.RawMessage, error) {
	return c.billingDo(ctx, a, method, path, body, wbWireAxiosDirect, c.authServiceHeaders, extra)
}

func (c *Client) billingDo(ctx context.Context, a *auth.Auth, method, path string, body any, wireKind workbuddyWireKind, headers func(*http.Request, *auth.Auth), extra []func(*http.Request)) (json.RawMessage, error) {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	doOnce := func() (json.RawMessage, string, error) {
		var rdr io.Reader
		if payload != nil {
			rdr = bytes.NewReader(payload)
		}
		req, err := newAccountRequest(withWorkBuddyWire(ctx, c.desktopWireKind(wireKind)), a, method, c.billingBase(a)+path, rdr)
		if err != nil {
			return nil, "", err
		}
		headers(req, a)
		for _, f := range extra {
			f(req)
		}
		data, err := c.doJSON(req)
		return data, bearerToken(req), err
	}
	data, usedToken, err := doOnce()
	if IsRefreshableError(err) {
		if ok, rerr := c.RefreshAfter401Ctx(ctx, a, usedToken); ok {
			var retryToken string
			data, retryToken, err = doOnce()
			if IsRefreshableError(err) {
				c.NoteRefresh401Rejected(a, retryToken, "billing "+path)
			}
			return data, err
		} else if isSessionDead(rerr) {
			return nil, rerr
		} else if rerr != nil {
			log.Printf("WARN: [upstream] billing %s refresh after 401 acct=%s: %v", path, logfmt.Label(a.UID, a.Nickname), rerr)
		}
	}
	return data, err
}

// withBillingLanguage 积分包查询才带的 Accept-Language（见 billingAcceptLanguage）。
func withBillingLanguage(a *auth.Auth) func(*http.Request) {
	return func(req *http.Request) { req.Header.Set("Accept-Language", billingAcceptLanguage(a)) }
}

// billingRetryDelay 签到/余额等维护类计费调用瞬时错误重试的间隔基数。
// 独立变量供测试缩短（生产固定 2s：第 1 次重试等 2s、第 2 次等 4s）。
var billingRetryDelay = 2 * time.Second

// isTransientBillingErr 报告 err 是否值得对计费维护类调用做有界重试：
// 上游 5xx（ErrServer，实测偶发 "code 10000 / API request failed with status
// code: 500"）或网络层错误（非 *Error 的传输失败）。业务错误（code!=0 的
// 已签到/参数错、4xx、限流）、代理线路错误（RouteError）与主动取消不重试——重试只会原样再失败一次。
func isTransientBillingErr(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || IsRouteError(err) {
		return false
	}
	var ue *Error
	if errors.As(err, &ue) {
		return ue.Kind == ErrServer
	}
	return true
}

// retryBillingTransient 对签到/余额这类低频维护调用做瞬时错误有界重试：
// 最多补打 2 次（间隔 2s、4s），首次成功或非瞬时错误立即返回。chat 热路径
// 不用本策略——它有自己的换号轮转语义，重试会放大在途请求。
func (c *Client) retryBillingTransient(ctx context.Context, fn func() error) error {
	err := fn()
	if err == nil || !isTransientBillingErr(err) {
		return err
	}
	for i := 1; i <= 2; i++ {
		t := time.NewTimer(time.Duration(i) * billingRetryDelay)
		select {
		case <-ctx.Done():
			t.Stop()
			return err
		case <-t.C:
		}
		if err = fn(); err == nil || !isTransientBillingErr(err) {
			return err
		}
	}
	return err
}

// chatRequestEvent 客户端 chat_request_send 事件完整形状（与 probe_active.py chat_event 对齐）。
// userId 为必填字段（= a.UID）；conversationId 由调用方生成，无需真实会话。
type chatRequestEvent struct {
	EventCode             string `json:"eventCode"`
	Timestamp             int64  `json:"timestamp"`
	ReportDelay           int    `json:"reportDelay"`
	Mode                  string `json:"mode"`
	ConversationID        string `json:"conversationId"`
	RequestID             string `json:"requestId"`
	InputLength           int    `json:"inputLength"`
	RequestModelID        string `json:"requestModelId"`
	RequestModelName      string `json:"requestModelName"`
	IsPlan                bool   `json:"isPlan"`
	IsAutoExecuteTerminal bool   `json:"isAutoExecuteTerminal"`
	IsAutoModify          bool   `json:"isAutoModify"`
	CodebaseEnable        bool   `json:"codebaseEnable"`
	MaxToken              int    `json:"maxToken"`
	MaxSteps              int    `json:"maxSteps"`
	Temperature           int    `json:"temperature"`
	MaxRetries            int    `json:"maxRetries"`
	MentionContexts       []any  `json:"mentionContexts"`
	KnowledgeID           []any  `json:"knowledgeId"`
	KnowledgeName         []any  `json:"knowledgeName"`
	CodebaseID            string `json:"codebaseId"`
	MentionContextCount   int    `json:"mentionContextCount"`
	Command               string `json:"command"`
	ExpertID              string `json:"expertId"`
	RecommendID           string `json:"recommendId"`
	SkillID               string `json:"skillId"`
	SkillCount            int    `json:"skillCount"`
	TotalCount            int    `json:"totalCount"`
	FileURI               string `json:"fileUri"`
	PresentAt             int64  `json:"presentAt"`
	TraceID               string `json:"traceId"`
	RootRequestID         string `json:"rootRequestId"`
	ParentConversationID  string `json:"parentConversationId"`
	AgentName             string `json:"agentName"`
	AgentType             string `json:"agentType"`
	UserID                string `json:"userId"`
}

// ReportChatActivity 向上游发送一条对话活跃上报（chat_request_send）。
// conversationID 由调用方生成（NewConversationID，形状同官方会话 id），无需真实会话——服务端不校验一致性。
// requestID 为本轮请求独立标识（多轮同会话上报时各条不同）；空时新生成一个（NewRequestID）。
// 错误语义与 doJSON 一致：HTTP 非 2xx / 业务 code != 0 → *Error。
func (c *Client) ReportChatActivity(a *auth.Auth, conversationID, requestID string) error {
	return c.ReportChatActivityModel(a, conversationID, requestID, "deepseek-v4-flash", "DeepSeek V4 Flash")
}

// ReportChatActivityModel 同上，但可指定上报携带的模型：供「体验某模型」类任务
// 对齐实际模型（如 Model_chat_GLM5.2 需 requestModelId=glm-5.2 与独立 requestID）。
func (c *Client) ReportChatActivityModel(a *auth.Auth, conversationID, requestID, modelID, modelName string) error {
	if requestID == "" {
		requestID = NewRequestID()
	}
	if modelID == "" {
		modelID = "deepseek-v4-flash"
	}
	if modelName == "" {
		modelName = modelID
	}
	// 内置 CLI 的上报服务同样补公共字段（eventFingerprint，sessionId 是 CLI 进程的 id），
	// 也是攒一批再发，timestamp 与 presentAt 取事件发生的时刻。
	fp := c.eventFingerprint(a, cliSessionID(a))
	now, _ := fp["timestamp"].(int64)
	ev := chatRequestEvent{
		EventCode:             "chat_request_send",
		Timestamp:             now,
		ReportDelay:           eventReportDelay,
		Mode:                  "craft",
		ConversationID:        conversationID,
		RequestID:             requestID,
		InputLength:           12,
		RequestModelID:        modelID,
		RequestModelName:      modelName,
		IsPlan:                false,
		IsAutoExecuteTerminal: false,
		IsAutoModify:          false,
		CodebaseEnable:        false,
		MaxToken:              0,
		MaxSteps:              0,
		Temperature:           0,
		MaxRetries:            0,
		MentionContexts:       []any{},
		KnowledgeID:           []any{},
		KnowledgeName:         []any{},
		CodebaseID:            "",
		MentionContextCount:   0,
		Command:               "",
		ExpertID:              "",
		RecommendID:           "",
		SkillID:               "",
		SkillCount:            0,
		TotalCount:            0,
		FileURI:               "",
		PresentAt:             now,
		TraceID:               "",
		RootRequestID:         requestID,
		ParentConversationID:  conversationID,
		AgentName:             "default",
		AgentType:             "conversation",
		UserID:                a.UID,
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	// 业务字段优先，公共字段只补没有的。
	for k, v := range fp {
		if _, ok := m[k]; !ok {
			m[k] = v
		}
	}
	raw, err = json.Marshal([]map[string]any{m})
	if err != nil {
		return err
	}
	_, err = c.billingJSON(context.Background(), a, http.MethodPost, reportPath, json.RawMessage(raw))
	return err
}
