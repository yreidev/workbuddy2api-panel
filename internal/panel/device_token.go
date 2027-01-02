// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package panel

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

const maxDeviceTokenPushBodyBytes = 128 << 10

type deviceTokenPushReq struct {
	Token      string `json:"token"`
	TTLSeconds int    `json:"ttl_seconds"`
	upstream.DeviceTokenProfile
	Device *upstream.DeviceTokenProfile `json:"device,omitempty"`
}

// deviceTokenStatus 返回当前外部设备令牌（X-Device-Token）的脱敏状态快照，绝不暴露完整正文。
func (p *Panel) deviceTokenStatus(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Upstream == nil {
		writeJSON(w, http.StatusOK, upstream.DeviceTokenStatus{Mode: "none", Source: "none"})
		return
	}
	writeJSON(w, http.StatusOK, p.cfg.Upstream.DeviceTokenStatus())
}

// accountDeviceTokenStatus 返回单个账号实际命中的外部设备令牌脱敏状态（绝不暴露完整正文）。
func (p *Panel) accountDeviceTokenStatus(w http.ResponseWriter, r *http.Request) {
	uid := strings.TrimSpace(r.PathValue("uid"))
	a := p.cfg.Pool.AuthByUID(uid)
	if a == nil {
		writeErr(w, http.StatusNotFound, "account not found")
		return
	}
	if p.cfg.Upstream == nil {
		writeJSON(w, http.StatusOK, upstream.DeviceTokenStatus{Mode: "none", Source: "none"})
		return
	}
	writeJSON(w, http.StatusOK, p.cfg.Upstream.AccountDeviceTokenStatus(a))
}

// deviceTokenRefresh 清除文件读取缓存并淘汰过期推送条目，返回最新脱敏状态。
func (p *Panel) deviceTokenRefresh(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Upstream == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     false,
			"error":  "upstream client unavailable",
			"status": upstream.DeviceTokenStatus{Source: "none"},
		})
		return
	}
	st := p.cfg.Upstream.RefreshDeviceToken()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"status": st,
	})
}

// deviceTokenPush 接收外部通过鉴权 API 推送的全局设备令牌（仅存内存，支持可选 ttl_seconds）。
func (p *Panel) deviceTokenPush(w http.ResponseWriter, r *http.Request) {
	p.handleDeviceTokenPush(w, r, "")
}

// accountDeviceTokenPush 接收外部通过鉴权 API 推送的按号设备令牌（仅存内存，支持可选 ttl_seconds）。
func (p *Panel) accountDeviceTokenPush(w http.ResponseWriter, r *http.Request) {
	uid := strings.TrimSpace(r.PathValue("uid"))
	if upstream.SanitizeDeviceTokenUID(uid) == "" {
		writeErr(w, http.StatusBadRequest, "账号 UID 格式非法")
		return
	}
	p.handleDeviceTokenPush(w, r, uid)
}

func (p *Panel) handleDeviceTokenPush(w http.ResponseWriter, r *http.Request, uid string) {
	if p.cfg.Upstream == nil {
		writeErr(w, http.StatusServiceUnavailable, "upstream client unavailable")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxDeviceTokenPushBodyBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "读取请求体失败")
		return
	}
	if len(raw) > maxDeviceTokenPushBodyBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "请求体过大")
		return
	}
	var req deviceTokenPushReq
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON 格式无效")
		return
	}
	profile := req.DeviceTokenProfile
	if req.Device != nil {
		profile = upstream.MergeDeviceTokenProfile(*req.Device, req.DeviceTokenProfile)
	}
	if strings.TrimSpace(profile.Platform) == "" {
		profile.Platform = strings.TrimSpace(r.Header.Get("X-Device-Platform"))
	}
	ttl := time.Duration(req.TTLSeconds) * time.Second
	st, err := p.cfg.Upstream.SetPushedDeviceTokenWithProfile(uid, req.Token, profile, ttl)
	if err != nil {
		if errors.Is(err, upstream.ErrDeviceTokenInvalid) ||
			errors.Is(err, upstream.ErrDeviceTokenUIDInvalid) ||
			errors.Is(err, upstream.ErrDeviceTokenTTLInvalid) ||
			errors.Is(err, upstream.ErrDeviceTokenPlatformInvalid) ||
			errors.Is(err, upstream.ErrDeviceTokenProfileInvalid) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"status": st,
	})
}

// deviceTokenDelete 清除全局内存推送令牌；传 ?all=1 时一并清空全部按号推送令牌。
func (p *Panel) deviceTokenDelete(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Upstream == nil {
		writeErr(w, http.StatusServiceUnavailable, "upstream client unavailable")
		return
	}
	var st upstream.DeviceTokenStatus
	if q := strings.TrimSpace(r.URL.Query().Get("all")); q == "1" || strings.EqualFold(q, "true") {
		st = p.cfg.Upstream.ClearAllPushedDeviceTokens()
	} else {
		st = p.cfg.Upstream.ClearPushedDeviceToken("")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"status": st,
	})
}

// accountDeviceTokenDelete 清除指定账号的内存推送令牌。
func (p *Panel) accountDeviceTokenDelete(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Upstream == nil {
		writeErr(w, http.StatusServiceUnavailable, "upstream client unavailable")
		return
	}
	uid := strings.TrimSpace(r.PathValue("uid"))
	if upstream.SanitizeDeviceTokenUID(uid) == "" {
		writeErr(w, http.StatusBadRequest, "账号 UID 格式非法")
		return
	}
	st := p.cfg.Upstream.ClearPushedDeviceToken(uid)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"status": st,
	})
}
