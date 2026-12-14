// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/yreidev/workbuddy2api-panel/internal/targets"
	"github.com/yreidev/workbuddy2api-panel/internal/upstream"
)

// traeCallbackAddr 本地 Trae OAuth 回调监听地址；测试可替换为 127.0.0.1:0。
var traeCallbackAddr = "127.0.0.1:1024"

// raccoonCallbackListenAddr 本地商汤小浣熊 Loopback 回调监听地址，默认自动选空闲端口。
var raccoonCallbackListenAddr = "127.0.0.1:0"

type Login struct {
	ProxyID         string
	mu              sync.Mutex
	Target          string               `json:"target"`
	Mode            string               `json:"mode,omitempty"`
	State           string               `json:"state"`
	URL             string               `json:"url"`
	ExpiresAt       time.Time            `json:"expires_at"`
	AccountID       string               `json:"account_id,omitempty"`
	DesktopReward   *RaccoonRewardStatus `json:"desktop_reward,omitempty"`
	verifier        string
	qrCode          string
	credential      Credential
	lastPoll        time.Time
	localCallback   bool
	deviceToken     string
	checkinDeviceID string
	done            atomic.Bool
}

type LoginView struct {
	Target        string               `json:"target"`
	Mode          string               `json:"mode,omitempty"`
	State         string               `json:"state"`
	URL           string               `json:"url"`
	ExpiresAt     time.Time            `json:"expires_at"`
	AccountID     string               `json:"account_id,omitempty"`
	Pending       bool                 `json:"pending"`
	LocalCallback bool                 `json:"local_callback"`
	DesktopReward *RaccoonRewardStatus `json:"desktop_reward,omitempty"`
}

func loginView(l *Login) LoginView {
	var reward *RaccoonRewardStatus
	if l.DesktopReward != nil {
		copied := *l.DesktopReward
		reward = &copied
	}
	return LoginView{Target: l.Target, Mode: l.Mode, State: l.State, URL: l.URL, ExpiresAt: l.ExpiresAt, AccountID: l.AccountID, Pending: l.AccountID == "", LocalCallback: l.localCallback, DesktopReward: reward}
}

func (m *Manager) StartLogin(target, proxyID string) (LoginView, error) {
	return m.StartLoginWithMode(target, proxyID, "", "")
}

func (m *Manager) StartLoginWithDevice(target, proxyID, rawDeviceID string) (LoginView, error) {
	return m.StartLoginWithMode(target, proxyID, rawDeviceID, "")
}

// StartLoginWithMode 启动平台浏览器授权或扫码登录；mode 仅对 raccoon:cn 生效（loopback / qr，默认 loopback）。
func (m *Manager) StartLoginWithMode(target, proxyID, rawDeviceID, mode string) (LoginView, error) {
	if !targets.Valid(target) || targets.WorkBuddy(target) {
		return LoginView{}, errors.New("未知登录平台")
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if strings.HasPrefix(target, "raccoon:") {
		if mode == "" {
			mode = "loopback"
		}
		if mode != "loopback" && mode != "qr" {
			return LoginView{}, errors.New("小浣熊仅支持 loopback 网页授权或 qr 扫码登录")
		}
	} else if mode != "" {
		return LoginView{}, errors.New("当前平台不支持自定义登录模式")
	}
	var explicitDID string
	if strings.TrimSpace(rawDeviceID) != "" {
		if !SupportsCheckin([]string{target}) {
			return LoginView{}, errors.New("仅 Trae 国内版登录支持指定设备 ID")
		}
		var err error
		explicitDID, err = ParseTraeDeviceID(rawDeviceID)
		if err != nil {
			return LoginView{}, err
		}
	}
	if _, err := m.route(context.Background(), proxyID); err != nil {
		return LoginView{}, err
	}
	var b [48]byte
	if _, err := rand.Read(b[:]); err != nil {
		return LoginView{}, err
	}
	verifier := base64.RawURLEncoding.EncodeToString(b[:])
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	deviceID := uuid.NewString()
	if strings.HasPrefix(target, "trae") {
		if explicitDID != "" {
			deviceID = explicitDID
		} else {
			did, err := newTraeDeviceID()
			if err != nil {
				return LoginView{}, err
			}
			deviceID = did
		}
	}
	state := uuid.NewString()
	if strings.HasPrefix(target, "raccoon:") {
		var sb [32]byte
		if _, err := rand.Read(sb[:]); err != nil {
			return LoginView{}, err
		}
		state = hex.EncodeToString(sb[:])
	}
	cred := Credential{MachineID: uuid.NewString(), DeviceID: deviceID, ClientID: "ono9krqynydwx5"}
	if strings.HasPrefix(target, "raccoon:") {
		cred = ensureRaccoonDeviceProfile(cred)
	}
	l := &Login{ProxyID: proxyID, Target: target, Mode: mode, State: state, ExpiresAt: time.Now().Add(15 * time.Minute), verifier: verifier, checkinDeviceID: explicitDID, credential: cred}
	var expired []*Login
	m.mu.Lock()
	now := time.Now()
	for id, v := range m.logins {
		if now.After(v.ExpiresAt) {
			delete(m.logins, id)
			expired = append(expired, v)
		}
	}
	if strings.HasPrefix(target, "qoder:") {
		site, _, client := qoderSite(target)
		q := url.Values{"challenge": {challenge}, "challenge_method": {"S256"}, "nonce": {l.State}, "machine_id": {l.credential.MachineID}, "client_id": {client}}
		l.URL = site + "/device/selectAccounts?" + q.Encode()
	} else if strings.HasPrefix(target, "raccoon:") {
		r := m.adapters["raccoon"].(*Raccoon)
		if mode == "qr" {
			var qb [16]byte
			if _, err := rand.Read(qb[:]); err != nil {
				m.mu.Unlock()
				return LoginView{}, err
			}
			l.qrCode = fmt.Sprintf("%d%s", time.Now().UnixMilli(), hex.EncodeToString(qb[:]))
			q := url.Values{"code": {l.qrCode}, "appname": {"小浣熊官网"}}
			l.URL = r.base() + "/login/mp?" + q.Encode()
		} else {
			addr, ok := m.ensureRaccoonCallbackLocked()
			l.localCallback = ok
			if addr == "" {
				addr = "127.0.0.1:18999"
			}
			redirectURL := "http://" + addr + "/auth/callback"
			q := url.Values{
				"login_source":     {"desktop"},
				"appname":          {"商汤小浣熊"},
				"desktop_callback": {"loopback"},
				"redirect":         {redirectURL},
				"state":            {l.State},
			}
			l.URL = r.base() + "/authorize?" + q.Encode()
		}
	} else {
		key, err := newTraeKey()
		if err != nil {
			m.mu.Unlock()
			return LoginView{}, err
		}
		l.credential.DeviceKey = key
		q := url.Values{"login_version": {"1"}, "auth_from": {"trae"}, "login_channel": {"native_ide"}, "plugin_version": {traePluginVersion}, "auth_type": {"local"}, "client_id": {l.credential.ClientID}, "redirect": {"0"}, "login_trace_id": {l.State}, "auth_callback_url": {"http://127.0.0.1:1024/authorize"}, "machine_id": {l.credential.MachineID}, "device_id": {l.credential.DeviceID}, "x_device_id": {l.credential.DeviceID}, "x_machine_id": {l.credential.MachineID}, "x_device_brand": {""}, "x_device_type": {"PC"}, "x_os_version": {"Linux"}, "x_app_version": {traeVersion}, "x_app_type": {"stable"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}}
		l.URL = "https://www.trae.cn/authorization?" + q.Encode()
		l.localCallback = m.ensureTraeCallbackLocked()
	}
	m.logins[l.State] = l
	view := loginView(l)
	m.mu.Unlock()
	for _, v := range expired {
		zeroLogin(v)
	}
	return view, nil
}

func zeroLogin(l *Login) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.credential = Credential{}
	l.verifier = ""
	l.qrCode = ""
	l.deviceToken = ""
	l.mu.Unlock()
}

func extractTraeTrace(values url.Values) string {
	for _, key := range []string{"loginTraceID", "loginTraceId", "login_trace_id", "state"} {
		if v := values.Get(key); v != "" {
			return v
		}
	}
	return ""
}

// ensureTraeCallbackLocked 在 Manager 级复用单一本地 127.0.0.1:1024 回调服务，
// 按 loginTraceID/state 分发到对应授权会话，避免连续发起登录冲突与 15m timer 泄漏。
func (m *Manager) ensureTraeCallbackLocked() bool {
	if m.callbackServer != nil {
		return true
	}
	listener, err := net.Listen("tcp4", traeCallbackAddr)
	if err != nil {
		log.Printf("[providers] 本地授权端口 %s 不可用，使用面板粘贴回调", traeCallbackAddr)
		return false
	}
	addr := listener.Addr().String()
	mux := http.NewServeMux()
	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	stop := make(chan struct{})
	m.callbackServer = server
	m.callbackStop = stop
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		state := extractTraeTrace(r.URL.Query())
		_, err := m.CompleteLogin(ctx, state, "http://"+addr+r.URL.RequestURI())
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if err != nil {
			w.WriteHeader(400)
			_, _ = w.Write([]byte("授权未完成，请回到面板检查授权结果。"))
			return
		}
		_, _ = w.Write([]byte("授权已保存，请返回管理面板。"))
	})
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[providers] 本地授权回调服务: %v", err)
		}
	}()
	go m.watchTraeCallback(server, stop)
	return true
}

// ensureRaccoonCallbackLocked 为商汤小浣熊 Loopback 授权启动或复用独立本地回调服务（127.0.0.1:0/auth/callback）。
func (m *Manager) ensureRaccoonCallbackLocked() (string, bool) {
	if m.raccoonCallbackServer != nil {
		return m.raccoonCallbackAddr, true
	}
	listener, err := net.Listen("tcp4", raccoonCallbackListenAddr)
	if err != nil {
		log.Printf("[providers] 小浣熊本地授权回调端口不可用，将改用面板粘贴回调: %v", err)
		return "", false
	}
	addr := listener.Addr().String()
	mux := http.NewServeMux()
	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	stop := make(chan struct{})
	m.raccoonCallbackServer = server
	m.raccoonCallbackAddr = addr
	m.raccoonCallbackStop = stop
	mux.HandleFunc("GET /auth/callback", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		state := r.URL.Query().Get("state")
		_, err := m.CompleteLogin(ctx, state, "http://"+addr+r.URL.RequestURI())
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if err != nil {
			w.WriteHeader(400)
			_, _ = w.Write([]byte("小浣熊授权未完成，请回到管理面板检查结果。"))
			return
		}
		_, _ = w.Write([]byte("小浣熊授权已保存，请返回管理面板。"))
	})
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[providers] 小浣熊本地授权回调服务: %v", err)
		}
	}()
	go m.watchRaccoonCallback(server, stop)
	return addr, true
}

func (m *Manager) watchRaccoonCallback(server *http.Server, stop <-chan struct{}) {
	for {
		var latest time.Time
		var expired []*Login
		m.mu.Lock()
		if m.raccoonCallbackServer != server {
			m.mu.Unlock()
			return
		}
		now := time.Now()
		for id, v := range m.logins {
			if now.After(v.ExpiresAt) {
				delete(m.logins, id)
				expired = append(expired, v)
				continue
			}
			if strings.HasPrefix(v.Target, "raccoon:") && v.Mode != "qr" && !v.done.Load() && v.ExpiresAt.After(latest) {
				latest = v.ExpiresAt
			}
		}
		if latest.IsZero() {
			m.raccoonCallbackServer = nil
			m.raccoonCallbackAddr = ""
			m.raccoonCallbackStop = nil
			m.mu.Unlock()
			for _, v := range expired {
				zeroLogin(v)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := server.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("[providers] 关闭小浣熊本地授权回调: %v", err)
			}
			return
		}
		m.mu.Unlock()
		for _, v := range expired {
			zeroLogin(v)
		}
		wait := time.Until(latest)
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		select {
		case <-stop:
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (m *Manager) watchTraeCallback(server *http.Server, stop <-chan struct{}) {
	for {
		var latest time.Time
		var expired []*Login
		m.mu.Lock()
		if m.callbackServer != server {
			m.mu.Unlock()
			return
		}
		now := time.Now()
		for id, v := range m.logins {
			if now.After(v.ExpiresAt) {
				delete(m.logins, id)
				expired = append(expired, v)
				continue
			}
			if strings.HasPrefix(v.Target, "trae") && !v.done.Load() && v.ExpiresAt.After(latest) {
				latest = v.ExpiresAt
			}
		}
		if latest.IsZero() {
			m.callbackServer = nil
			m.callbackStop = nil
			m.mu.Unlock()
			for _, v := range expired {
				zeroLogin(v)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := server.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("[providers] 关闭本地授权回调: %v", err)
			}
			return
		}
		m.mu.Unlock()
		for _, v := range expired {
			zeroLogin(v)
		}
		wait := time.Until(latest)
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		select {
		case <-stop:
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (m *Manager) detachIdleCallbackLocked() []*http.Server {
	var idle []*http.Server
	now := time.Now()
	if m.callbackServer != nil {
		active := false
		for _, v := range m.logins {
			if strings.HasPrefix(v.Target, "trae") && !v.done.Load() && !now.After(v.ExpiresAt) {
				active = true
				break
			}
		}
		if !active {
			idle = append(idle, m.callbackServer)
			m.callbackServer = nil
			if m.callbackStop != nil {
				close(m.callbackStop)
				m.callbackStop = nil
			}
		}
	}
	if m.raccoonCallbackServer != nil {
		active := false
		for _, v := range m.logins {
			if strings.HasPrefix(v.Target, "raccoon:") && v.Mode != "qr" && !v.done.Load() && !now.After(v.ExpiresAt) {
				active = true
				break
			}
		}
		if !active {
			idle = append(idle, m.raccoonCallbackServer)
			m.raccoonCallbackServer = nil
			m.raccoonCallbackAddr = ""
			if m.raccoonCallbackStop != nil {
				close(m.raccoonCallbackStop)
				m.raccoonCallbackStop = nil
			}
		}
	}
	return idle
}

func (m *Manager) finishLoginState(state string, remove bool) {
	m.mu.Lock()
	if remove {
		delete(m.logins, state)
	}
	servers := m.detachIdleCallbackLocked()
	m.mu.Unlock()
	for _, server := range servers {
		go func(srv *http.Server) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := srv.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("[providers] 停止本地授权回调: %v", err)
			}
		}(server)
	}
}

// Close 优雅关闭本地授权回调服务并清理所有进行中的授权敏感状态。
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	pending := make([]*Login, 0, len(m.logins))
	for id, v := range m.logins {
		pending = append(pending, v)
		delete(m.logins, id)
	}
	var servers []*http.Server
	if m.callbackServer != nil {
		servers = append(servers, m.callbackServer)
		m.callbackServer = nil
	}
	if m.callbackStop != nil {
		close(m.callbackStop)
		m.callbackStop = nil
	}
	if m.raccoonCallbackServer != nil {
		servers = append(servers, m.raccoonCallbackServer)
		m.raccoonCallbackServer = nil
		m.raccoonCallbackAddr = ""
	}
	if m.raccoonCallbackStop != nil {
		close(m.raccoonCallbackStop)
		m.raccoonCallbackStop = nil
	}
	m.mu.Unlock()
	for _, v := range pending {
		zeroLogin(v)
	}
	var firstErr error
	for _, server := range servers {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := server.Shutdown(ctx)
		cancel()
		if err != nil && !errors.Is(err, http.ErrServerClosed) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *Manager) CompleteLogin(ctx context.Context, state, callback string) (LoginView, error) {
	m.mu.Lock()
	l := m.logins[state]
	m.mu.Unlock()
	if l == nil {
		return LoginView{}, errors.New("授权会话不存在或已过期")
	}
	var releaseCallback, removeState bool
	defer func() {
		if releaseCallback {
			m.finishLoginState(state, removeState)
		}
	}()
	l.mu.Lock()
	defer l.mu.Unlock()
	defer func() {
		if l.AccountID == "" {
			return
		}
		l.credential = Credential{}
		l.verifier = ""
		l.deviceToken = ""
		l.qrCode = ""
		releaseCallback = true
	}()
	if time.Now().After(l.ExpiresAt) {
		l.credential = Credential{}
		l.verifier = ""
		l.deviceToken = ""
		l.qrCode = ""
		releaseCallback, removeState = true, true
		return LoginView{}, errors.New("授权已过期，请重新开始")
	}
	if l.AccountID != "" {
		return loginView(l), nil
	}
	routed, err := m.route(ctx, l.ProxyID)
	if err != nil {
		return LoginView{}, err
	}
	ctx = routed
	c := l.credential
	c, err = m.qoderIdentity(ctx, l.Target, l.ProxyID, c)
	if err != nil {
		return LoginView{}, err
	}
	l.credential = c
	if strings.HasPrefix(l.Target, "qoder:") {
		q := m.adapters["qoder"].(*Qoder)
		api := q.openAPINode(l.Target)
		if l.deviceToken == "" {
			if time.Since(l.lastPoll) < 2*time.Second {
				return loginView(l), nil
			}
			l.lastPoll = time.Now()
			query := url.Values{"nonce": {l.State}, "verifier": {l.verifier}, "challenge_method": {"S256"}}
			resp, err := request(ctx, q.HTTP, "GET", api.origin+"/api/v1/deviceToken/poll?"+query.Encode(), nil, setQoderRegion(qoderAPIHeaders(""), api.region))
			if err != nil {
				var upstreamErr *Error
				if errors.As(err, &upstreamErr) && upstreamErr.Status == http.StatusNotFound {
					return loginView(l), nil
				}
				return LoginView{}, fmt.Errorf("%s 领取设备令牌: %w", l.Target, err)
			}
			if resp.StatusCode == 202 || resp.StatusCode == 204 {
				resp.Body.Close()
				return loginView(l), nil
			}
			dt, err := decodeResponse(resp)
			if err != nil {
				return LoginView{}, err
			}
			// 先保留一次性轮询结果，后续失败时从未完成的阶段重试。
			l.deviceToken = text(dt["token"])
			if l.deviceToken == "" {
				return loginView(l), nil
			}
			if l.Target == "qoder:cn" {
				// 国内 CLI 直接使用设备令牌，不再兑换 job token。
				c.AccessToken = l.deviceToken
				c.RefreshToken = text(dt["refresh_token"])
				c.TokenKind = "device"
				c.ExpiresAt = oauthExpiry(dt, c.TokenKind)
				l.credential = c
			}
		}
		if c.AccessToken == "" {
			_, _, client := qoderSite(l.Target)
			jt, err := jsonRequest(ctx, q.HTTP, "POST", api.origin+"/api/v1/me/jobToken", map[string]any{"clientId": client}, setQoderRegion(qoderAPIHeaders(l.deviceToken), api.region))
			if err != nil {
				return LoginView{}, fmt.Errorf("%s 兑换 job token: %w", l.Target, err)
			}
			c.AccessToken = text(jt["token"])
			c.RefreshToken = text(jt["refresh_token"])
			c.TokenKind = "job"
			c.ExpiresAt = oauthExpiry(jt, c.TokenKind)
			if c.AccessToken == "" || c.ExpiresAt == 0 {
				return LoginView{}, errors.New("Qoder 授权结果缺少有效 token 或过期时间")
			}
			l.credential = c
		}
		if c.ExpiresAt == 0 {
			return LoginView{}, errors.New("Qoder 设备令牌缺少有效过期时间，请重新授权")
		}
		if c.UID == "" {
			c, err = q.tokenUser(ctx, api, l.deviceToken, c)
			if err != nil {
				return LoginView{}, fmt.Errorf("%s 核验授权用户信息: %w", l.Target, err)
			}
		}
	} else if strings.HasPrefix(l.Target, "raccoon:") {
		r := m.adapters["raccoon"].(*Raccoon)
		if c.AccessToken == "" {
			if l.Mode == "qr" {
				if time.Since(l.lastPoll) < 2*time.Second {
					return loginView(l), nil
				}
				l.lastPoll = time.Now()
				status, next, err := r.pollQRCode(ctx, l.qrCode, c)
				if err != nil {
					return LoginView{}, err
				}
				switch status {
				case "success":
					c = next
					l.credential = c
				case "canceled":
					l.credential = Credential{}
					l.verifier = ""
					l.deviceToken = ""
					l.qrCode = ""
					releaseCallback, removeState = true, true
					return LoginView{}, errors.New("扫码登录已取消，请重新发起")
				default:
					return loginView(l), nil
				}
			} else {
				if callback == "" && l.localCallback {
					return loginView(l), nil
				}
				u, err := url.Parse(strings.TrimSpace(callback))
				if err != nil {
					return LoginView{}, errors.New("小浣熊授权回调地址格式不对")
				}
				values := u.Query()
				if values.Get("state") != l.State {
					return LoginView{}, errors.New("授权回调不属于本次登录")
				}
				code := strings.TrimSpace(values.Get("code"))
				if code == "" {
					return LoginView{}, errors.New("授权回调缺少授权码")
				}
				c, err = r.exchangeAuthCode(ctx, code, c)
				if err != nil {
					return LoginView{}, err
				}
				l.credential = c
			}
		}
		if c.UID == "" {
			c, err = r.user(ctx, c)
			if err != nil {
				return LoginView{}, err
			}
			// 已有同一账号重新授权时，沿用其原有持久化设备画像，不更换 DeviceID。
			existingID := stableAccountID(l.Target, c.UID)
			m.mu.Lock()
			for _, a := range m.data.Accounts {
				if a.ID == existingID {
					c.DeviceID = a.Credential.DeviceID
					c.MachineOS = a.Credential.MachineOS
					c.MachineType = a.Credential.MachineType
					c.OSVersion = a.Credential.OSVersion
					c.MachineHostname = a.Credential.MachineHostname
					c = ensureRaccoonDeviceProfile(c)
					break
				}
			}
			m.mu.Unlock()
			l.credential = c
		}
		// 登录后按官方桌面端流程绑定可信设备并做首次心跳；失败只记日志，不阻塞账号落盘。
		// 若此前已完成绑定但 Import 失败重试，则不重复调用绑定接口。
		if c.TrustedDeviceID == "" {
			if devID, bindErr := r.bindCurrentDevice(ctx, c); bindErr != nil {
				log.Printf("[providers] 小浣熊登录后绑定可信设备失败: %v", bindErr)
			} else {
				c.TrustedDeviceID = devID
				l.credential = c
				if hbErr := r.deviceHeartbeat(ctx, c); hbErr != nil {
					log.Printf("[providers] 小浣熊登录后首次设备心跳失败: %v", hbErr)
				}
			}
		}
	} else if c.AccessToken == "" {
		if callback == "" && l.localCallback {
			return loginView(l), nil
		}
		u, err := url.Parse(callback)
		if err != nil {
			return LoginView{}, errors.New("授权回调地址格式不对")
		}
		values := u.Query()
		trace := extractTraeTrace(values)
		if trace != l.State {
			return LoginView{}, errors.New("授权回调不属于本次登录")
		}
		code := values.Get("code")
		if code == "" {
			code = values.Get("auth_code")
		}
		if code == "" {
			code = values.Get("authCode")
		}
		if info := values.Get("authCodeInfo"); info != "" {
			var authCodeInfo struct {
				AuthCode string `json:"AuthCode"`
			}
			if err := json.Unmarshal([]byte(info), &authCodeInfo); err != nil {
				return LoginView{}, errors.New("Trae 授权回调的 authCodeInfo 格式不对")
			}
			code = authCodeInfo.AuthCode
		}
		if code == "" {
			return LoginView{}, errors.New("授权回调缺少授权码")
		}
		t := m.adapters[strings.Split(l.Target, ":")[0]].(*Trae)
		device, err := traeDevice(c)
		if err != nil {
			return LoginView{}, err
		}
		root, err := jsonRequest(upstream.WithClientProfile(ctx, upstream.ProfileTraeAuth), t.HTTP, "POST", t.authBase()+"/trae/api/v3/oauth/ExchangeToken", map[string]any{"ClientID": c.ClientID, "AuthCode": code, "CodeVerifier": l.verifier, "IDEVersion": traeVersion, "DeviceInfo": device}, traeAuthHeaders(c))
		if err != nil {
			return LoginView{}, fmt.Errorf("%s 兑换授权码: %w", l.Target, err)
		}
		c, err = decodeTraeCredential(c, root)
		if err != nil {
			return LoginView{}, err
		}
		l.credential = c
		c, err = t.user(ctx, c)
		if err != nil {
			return LoginView{}, fmt.Errorf("%s 核验授权用户信息: %w", l.Target, err)
		}
	}
	l.credential = c
	id, err := m.Import(ctx, AccountInput{Target: l.Target, ProxyID: l.ProxyID, CheckinDeviceID: l.checkinDeviceID, Credential: c})
	if err != nil {
		return LoginView{}, fmt.Errorf("%s 保存授权账号: %w", l.Target, err)
	}
	if strings.HasPrefix(l.Target, "raccoon:") {
		r := m.adapters["raccoon"].(*Raccoon)
		reward, grantErr := r.grantDesktopLoginPoints(ctx, c)
		if grantErr != nil {
			log.Printf("[providers] 小浣熊登录后自动领取桌面奖励失败 id=%s: %v", id, grantErr)
		} else {
			copied := reward
			l.DesktopReward = &copied
			if reward.Status == "granted" {
				if _, qerr := m.Quota(ctx, id, true); qerr != nil {
					log.Printf("[providers] 小浣熊领桌面奖励后刷新积分失败 id=%s: %v", id, qerr)
				}
			}
		}
	}
	l.AccountID = id
	l.done.Store(true)
	return loginView(l), nil
}
func qoderSite(target string) (string, string, string) {
	if target == "qoder:cn" {
		return "https://qoder.cn", "https://gateway.qoder.com.cn", "e883ade2-e6e3-4d6d-adf7-f92ceff5fdcb"
	}
	return "https://qoder.com", "https://api.qoder.sh", "732aef47-9cf2-46a2-95fe-4cebb5d0d1fa"
}
func oauthExpiry(v map[string]any, tokenKind string) int64 {
	for _, k := range []string{"expire_time", "expires_at"} {
		if n := seconds(v[k]); n > 0 {
			return n
		}
	}
	if n := number(v["expires_in"]); n > 0 {
		if tokenKind == "job" {
			n /= 1000
		}
		return time.Now().Unix() + n
	}
	return 0
}
func (q *Qoder) tokenUser(ctx context.Context, api qoderNode, token string, c Credential) (Credential, error) {
	user, err := jsonRequest(ctx, q.HTTP, "GET", api.origin+"/api/v1/userinfo", nil, setQoderRegion(qoderAPIHeaders(token), api.region))
	if err != nil {
		return c, err
	}
	c.UID = text(user["id"])
	if c.UID == "" {
		c.UID = text(user["user_id"])
	}
	if c.UID == "" {
		return c, errors.New("Qoder 用户信息缺少稳定账号身份")
	}
	if name := text(user["name"]); name != "" {
		c.Name = name
	}
	return c, nil
}

func (q *Qoder) refreshOAuth(ctx context.Context, target string, c Credential) (Credential, error) {
	api := q.resolvedOpenAPINode(ctx, target)
	path := "/api/v1/jobToken/refresh"
	body := map[string]any{"refresh_token": c.RefreshToken}
	if c.TokenKind == "device" {
		path = "/api/v1/deviceToken/refresh"
		body["machine_id"] = c.MachineID
		if c.MachineToken != "" {
			body["machine_token"] = c.MachineToken
		}
	}
	root, err := jsonRequest(ctx, q.HTTP, "POST", api.origin+path, body, setQoderRegion(qoderAPIHeaders(""), api.region))
	if err != nil {
		return c, err
	}
	token := text(root["token"])
	if c.TokenKind == "device" && text(root["device_token"]) != "" {
		token = text(root["device_token"])
	}
	rt := text(root["refresh_token"])
	if token == "" || rt == "" {
		return c, errors.New("Qoder 刷新响应缺少新令牌对")
	}
	c.AccessToken = token
	c.RefreshToken = rt
	c.ExpiresAt = oauthExpiry(root, c.TokenKind)
	if c.ExpiresAt == 0 {
		return c, errors.New("Qoder 刷新响应缺少有效过期时间")
	}
	if uid := text(root["user_id"]); uid != "" {
		c.UID = uid
		return c, nil
	}
	fresh, err := q.tokenUser(ctx, api, c.AccessToken, c)
	return fresh, routeErrorAfterDispatch(err)
}
