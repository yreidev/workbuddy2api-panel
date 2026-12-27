// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// Package auth 解析 WorkBuddy auth 文件（嵌套形/扁平形双形态），
// 提供 refresh 后的原子写回。
package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yreidev/workbuddy2api-panel/internal/logfmt"
)

// Auth 是归一化后的账号凭证（来源可以是插件 OAuth 嵌套形或手写扁平形）。
type Auth struct {
	// mu 串行化 RefreshToken 写与 SaveAtomic 读，防止并发写回半更新 token。
	mu sync.Mutex

	AccessToken  string
	RefreshToken string
	ExpiresAt    int64 // Unix 秒
	Domain       string
	// realm 账号域（"cn" / "global"），落盘于 auth.realm（嵌套形）或顶层 realm（扁平形）。
	// 空 = 缺省：Realm() 按 domain 后缀回落，最终恒非空。
	//
	// 命名注记：Go 不允许字段与方法同名，持久化字段用未导出 realm，计算访问器用
	// 导出的 Realm()（跨包调用全部走方法）。Parse/SaveAtomic/login 在包内读写字段。
	realm        string
	UID          string
	EnterpriseID string
	Nickname     string
	// DepartmentFullName 企业号的部门全名（账号接口的 departmentFullName，落盘于
	// account.departmentFullName）。官方有值时给桌面端请求带 X-Department-Info、给上报事件带
	// enterprise；个人号为空。登录时取，刷新令牌后随取账号更新（RefreshToken 在锁内改写，
	// 读用 DepartmentValue）。
	DepartmentFullName string
	// DepartmentSet 凭证里有 departmentFullName 这个键（值可以为空）。官方核对身份时缺这个键和
	// 空串算不同的值，见 AccountType。
	DepartmentSet bool
	// AccountType、OneIDAccountID、IDP、TokenType 是官方刷新令牌后核对身份用的其余字段
	// （getAuthenticationAuthorityKey：account 的 type、oneidAccountId、idp 与 auth 的 tokenType），
	// 网关别处不用，原样存在凭证里原来的位置。指针为 nil 表示凭证里没有这个键。AccountType 为
	// nil 也说明凭证是 1.1.2 以前的网关写的（账号接口恒有 type），刷新时只补字段、不比对。
	AccountType    *string
	OneIDAccountID *string
	IDP            *string
	TokenType      *string
	FilePath       string // 来源文件；refresh 后原子写回此处

	// DeviceToken 设备风控 Token（X-Device-Token 头），来源 auth 文件的 device_token 键。
	// 缺省为空 = 不注入该头（容器内无桌面端 Turing SDK 的常见部署）。
	// 手写扁平形 auth 文件可直接写 "device_token": "..."；插件 OAuth 嵌套形
	// 顶层 device_token 也会被解析（与桌面端共用状态文件的部署方式）。
	DeviceToken string
	// DeviceID 账号绑定的稳定设备标识（小写 UUID，来源 auth 文件顶层 device_id 键）。
	// 登录发起 /auth/state 时生成并持久化，后续 /auth/sessions/report 与重新登录复用同一值，
	// 使登录与会话上报保持一致的 X-Device-Id / X-Channel-Device-Id；旧文件缺失时由上游按 UID 稳定派生。
	DeviceID string

	// proxy 号绑的出站代理（代理池，见 internal/proxies），落盘于顶层 proxy 对象，嵌套形与扁平形
	// 共用。零值 = 没绑，走默认线路（环境变量里的代理或直连）。读写都持 a.mu（ProxyBinding /
	// SetProxyBinding），刷新令牌写回凭证时原样保留。
	proxy ProxyBinding
	// proxyURL 凭证顶层的 proxy_url（CLIProxyAPI 插件等工具的写法）：只在导入、启动时用来认出该绑
	// 哪个代理（TakeProxyURL），取走即清空，不写回。
	proxyURL string
	// retired 该凭证对象已被新登录/重新登录或移除替换；置为 true 后 SaveAtomic 直接跳过写盘，
	// 防止并发在途刷新把旧凭证写回磁盘覆盖新凭证。读写均持 a.mu。
	retired bool
}

// ProxyBinding 号绑的出站代理。ID 为空而 Pool 非空 = 绑了池但池里暂时没有空位（等代理）。
// Manual 表示代理是单独指定的，池内重新均分时不动它。
type ProxyBinding struct {
	Pool   string `json:"pool,omitempty"`
	ID     string `json:"id,omitempty"`
	Manual bool   `json:"manual,omitempty"`
}

// Empty 没绑任何池或代理。
func (b ProxyBinding) Empty() bool { return b.Pool == "" && b.ID == "" }

// ProxyBinding 读号绑的出站代理。
func (a *Auth) ProxyBinding() ProxyBinding {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.proxy
}

// SetProxyBinding 改号绑的出站代理（只改内存，落盘由调用方 SaveAtomic）。
func (a *Auth) SetProxyBinding(b ProxyBinding) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.proxy = b
}

// SetProxyURL 记下凭证里带的 proxy_url（自己解析凭证文件、不走 Parse 的命令行工具用），号进代理池时认出代理。
func (a *Auth) SetProxyURL(u string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.proxyURL = strings.TrimSpace(u)
}

// TakeProxyURL 取走凭证里带的 proxy_url（取一次就清空）。
func (a *Auth) TakeProxyURL() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	u := a.proxyURL
	a.proxyURL = ""
	return u
}

// Lock 供同进程内其他包（upstream.RefreshToken）在改写 Auth 字段期间加锁。
func (a *Auth) Lock() { a.mu.Lock() }

// Unlock 释放 a.Lock 获取的锁。
func (a *Auth) Unlock() { a.mu.Unlock() }

// Retire 将当前凭证对象标为已退役，阻止其后续 SaveAtomic 覆写已被新凭证替换或移除的磁盘文件。
func (a *Auth) Retire() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.retired = true
	a.mu.Unlock()
}

// IsRetired 报告该凭证对象是否已被替换或移除。
func (a *Auth) IsRetired() bool {
	if a == nil {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.retired
}

// ReplaceAtomic 将 next 原子落盘并把 old 标为已退役，阻止旧凭证对象并发写回覆盖新文件。
// 全程持 old.mu：等正在进行的旧 SaveAtomic 结束，新凭证写盘成功后再置 old.retired=true；
// 若新凭证写盘失败，old 维持未退役、原状态不受影响。
func ReplaceAtomic(old, next *Auth) error {
	if next == nil {
		return fmt.Errorf("nil auth")
	}
	if old == nil || old == next {
		return next.SaveAtomic()
	}
	old.mu.Lock()
	defer old.mu.Unlock()
	if err := next.SaveAtomic(); err != nil {
		return err
	}
	old.retired = true
	return nil
}

// AdoptDiskTokens 若当前凭证对象尚未退役，且磁盘凭证带有不同的 refreshToken（且到期时间不倒退），
// 在锁内原子采纳磁盘令牌三元组并返回 true。已退役对象一律返回 false，阻止旧刷新读取并消耗并发重登的新令牌。
func (a *Auth) AdoptDiskTokens(disk *Auth) bool {
	if a == nil || disk == nil || strings.TrimSpace(disk.RefreshToken) == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.retired || disk.RefreshToken == a.RefreshToken {
		return false
	}
	// 单调性守卫：若内存与磁盘都有明确到期时间且磁盘更早，说明磁盘是此前写盘失败遗留的旧凭证，绝不倒退回旧 RT。
	if a.ExpiresAt > 0 && disk.ExpiresAt > 0 && disk.ExpiresAt < a.ExpiresAt {
		return false
	}
	a.AccessToken = disk.AccessToken
	a.RefreshToken = disk.RefreshToken
	if disk.ExpiresAt > 0 {
		a.ExpiresAt = disk.ExpiresAt
	}
	return true
}

// AccessTokenValue 加锁读取 AccessToken（出站请求头一律经此取值，勿直读字段）。
//
// 为什么必须加锁：RefreshToken 在 a.mu 内改写 AccessToken/RefreshToken/Domain/ExpiresAt
// （client.go「第 2 段（锁内）：校验快照一致后写回」），而所有出站请求头构造
// （ChatHeaders / BillingHeaders / fetchEnterpriseModels / fetchV3Models /
// global_models）与调度器的 token 检查都在锁外直读这些字段。生产上两侧真会并发：
// Scheduler.RunKeepaliveNow 定时对**每个**非禁用账号刷新（与是否有在途请求无关），
// 而 handler 正基于**同一个** *auth.Auth 指针构造请求头（Pool.AuthByUID/List 返回的
// 就是池内同一个对象）。无同步直读构成数据竞争（go test -race 实证）。
func (a *Auth) AccessTokenValue() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.AccessToken
}

// DomainValue 加锁读取 Domain（同 AccessTokenValue：RefreshToken 在锁内改写它）。
func (a *Auth) DomainValue() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Domain
}

// DepartmentValue 加锁读取 DepartmentFullName（RefreshToken 在锁内改写它）。
func (a *Auth) DepartmentValue() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.DepartmentFullName
}

// AccountTypeValue 加锁读取账号类型，没有时为空串（RefreshToken 在锁内改写 AccountType）。
func (a *Auth) AccountTypeValue() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.AccountType == nil {
		return ""
	}
	return *a.AccountType
}

// RefreshTokenValue 加锁读取 RefreshToken（同 AccessTokenValue：RefreshToken 在锁内
// 改写它）。调度器的「有无凭证」前置守卫（checkin/keepalive/travel 的
// `a.RefreshToken == ""`）必须经此取值，勿直读字段。
func (a *Auth) RefreshTokenValue() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.RefreshToken
}

// DeviceIDValue 加锁读取账号绑定的稳定设备标识（空表示未落盘，由调用方按 UID 派生）。
func (a *Auth) DeviceIDValue() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return strings.TrimSpace(a.DeviceID)
}

// globalEnabled 全局开关：global realm 是否路由（D5 双保险）。
// 默认开启（与 config global.enabled 缺省 true 一致）：Realm() 正常按显式 realm/
// domain 判定 global/cn。显式 SetGlobalEnabled(false)（config "enabled": false）关闭
// → 逃生门：纯 CN 部署，即便 auth 文件写了 realm=global 或 domain 为 .workbuddy.ai
// 也恒判 cn——「关了才锁死」的单一闸口集中收敛在 Realm()/IsGlobal() 里。
var globalEnabled atomic.Bool

func init() { globalEnabled.Store(true) }

// SetGlobalEnabled 注入 global realm 路由开关（false = 锁死纯 CN，逃生门）。
func SetGlobalEnabled(enabled bool) { globalEnabled.Store(enabled) }

// GlobalEnabled 报告 global realm 路由开关当前状态（测试/运维观测）。
func GlobalEnabled() bool { return globalEnabled.Load() }

// Realm 返回账号的归一化域：显式 Realm=="global" 或 domain 后缀 .workbuddy.ai → "global"，
// 否则 "cn"。显式 global 优先于 domain 回落（D1）。
// 全局开关 SetGlobalEnabled(false) 时恒 "cn"（逃生门：纯 CN 锁定，不影响默认行为）。
// 空 realm + 空 domain → "cn"（老 CN 凭证零回归）。
func (a *Auth) Realm() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.realmLocked()
}

// realmLocked Realm 的无锁内部实现：仅限**已持 a.mu** 的调用方使用（sync.Mutex 不可重入，
// 锁内再调 Realm() 会自锁）。realm 由 BackfillRealm 改写、Domain 由 RefreshToken 在锁内
// 改写，故读取必须与写方同锁（理由见 AccessTokenValue 注释）。
func (a *Auth) realmLocked() string {
	if !globalEnabled.Load() {
		return "cn"
	}
	if strings.TrimSpace(a.realm) == "global" || isGlobalDomain(a.Domain) {
		return "global"
	}
	return "cn"
}

// ResolveRealm 归一化 realm（cn/global）：显式非空优先，否则按原始 domain 推断
// （isGlobalDomain）。不受逃生门影响（逃生门是路由锁，不应影响标识判定）；
// domain 也为空 → "cn"（老 CN 凭证零回归）。
func ResolveRealm(explicit, domain string) string {
	if r := strings.TrimSpace(explicit); r != "" {
		return r
	}
	if isGlobalDomain(domain) {
		return "global"
	}
	return "cn"
}

// BackfillRealm 为缺省 realm 标识的账号持久化补标识：a.realm 为空时按「原始 domain 推断」
// 写回（cn/global），返回 (是否有变更, 归一化后的 realm)。已有标识不动（幂等）。
//
// 注意用 isGlobalDomain(a.Domain) 直接推断，而非 Realm()——Realm() 在逃生门
// （SetGlobalEnabled(false)）下恒降级 cn，把 global 账号写死成 cn 会永久污染凭证
// （逃生门是纯 CN 部署的临时锁，不应改写落盘数据）。domain 也为空时写 "cn"（老 CN 凭证）。
func (a *Auth) BackfillRealm() (bool, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if strings.TrimSpace(a.realm) != "" {
		return false, a.realm
	}
	r := ResolveRealm("", a.Domain)
	a.realm = r
	return true, r
}

// RealmStored 直读持久化的 realm 标识（可能为空 = 未 backfill 的旧文件，Realm() 会 fallback）。
func (a *Auth) RealmStored() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.realm
}

// BackfillRealmFor 显式写入 realm 标识（包外登录路径使用：panel login 已知用户选了
// global，直接落盘 realm=global，不依赖 domain 后缀推断）。realm 需为 cn/global，
// 非法值报错（防写脏）。返回是否发生变更。
func BackfillRealmFor(a *Auth, realm string) (bool, error) {
	if a == nil {
		return false, fmt.Errorf("nil auth")
	}
	realm = strings.TrimSpace(realm)
	switch realm {
	case "cn", "global":
	default:
		return false, fmt.Errorf("realm must be cn/global, got %q", realm)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.realm == realm {
		return false, nil
	}
	a.realm = realm
	return true, nil
}

// IsGlobal 报告账号是否属于 global realm（= Realm() == "global"）。
func (a *Auth) IsGlobal() bool { return a.Realm() == "global" }

// IsEnterprise 报告账号是否为企业版（auth 文件带非空 enterpriseId）。
//
// 企业版**没有个人成长体系**：签到 / 成长任务 / 连登管家 / 猫猫旅行 / 夜猫子
// 在上游一律被拒——实测（2026-10-07，同一时刻 A/B 对照）：
//   - POST /v2/billing/meter/daily-checkin                → 400 code 10001「企业账号不支持该操作」
//   - POST /billing/meter/claim-gift / claim-compensation → 400 code 10001 同上
//   - GET  /activity/growth/{streak,buddy/info,heatmap,lottery/summary}
//     与 GET /v2/activity/growth/tasks                    → 403「growth system is only available for personal users」
//
// 因此引用处（scheduler 各个人成长任务 + panel 成长任务/签到入口）必须对企业号门控
// 跳过，避免每日对注定失败的端点空发请求、面板按钮必然报错。
//
// 不受影响的能力：选号派发、保活（token 刷新）、额度查询（企业额度改走
// /v2/billing/meter/get-enterprise-user-usage，见 upstream.enterpriseResource）。
//
// 直读字段（EnterpriseID 自 Parse 后不再改写，与 upstream 读取方式一致），
// 无需加锁——Realm() 加锁是因为 realm/Domain 会被 RefreshToken 在锁内改写。
func (a *Auth) IsEnterprise() bool { return strings.TrimSpace(a.EnterpriseID) != "" }

// isGlobalDomain 判定 domain 是否指向国际版域名家族（workbuddy.ai 与 codebuddy.ai）。
// 依据官方国际版 cli/product.json authentication.attributes.externalDomain
// （www.workbuddy.ai / www.codebuddy.ai 等），同时接受裸域与任意子域。
func isGlobalDomain(d string) bool {
	d = strings.ToLower(strings.TrimSpace(d))
	return d == "workbuddy.ai" || strings.HasSuffix(d, ".workbuddy.ai") ||
		d == "codebuddy.ai" || strings.HasSuffix(d, ".codebuddy.ai")
}

// NeedsRefresh 报告 token 是否将在 within 内过期（或已过期/无 expiry）。
func (a *Auth) NeedsRefresh(within time.Duration) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ExpiresAt <= 0 {
		return true
	}
	return time.Now().Add(within).Unix() >= a.ExpiresAt
}

// NormalizeExpiresAt 把凭证里的到期时间统一成 Unix 秒：
//   - <= 0 归一为 0（未知或未提供到期时间，NeedsRefresh 会判为需要刷新以补齐真实到期时间）；
//   - > 1e11 按毫秒算（网关自己写的是秒，官方客户端 calculateExpiresAt 存的是毫秒；
//     1e11 秒是公元 5138 年，1e11 毫秒是 1973 年，不会混）。
func NormalizeExpiresAt(v int64) int64 {
	if v <= 0 {
		return 0
	}
	if v > 1e11 {
		return v / 1000
	}
	return v
}

func expiresAtSeconds(v int64) int64 {
	return NormalizeExpiresAt(v)
}

// Parse 兼容两种磁盘形态：
//
//	嵌套形 {"auth":{...},"account":{...}}  （插件 OAuth 输出）
//	扁平形 {"accessToken":...,"uid":...}   （手写/旧版）
//
// expiresAt 秒和毫秒都认，读进来一律是秒（expiresAtSeconds）。
func Parse(raw []byte) (*Auth, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty auth storage")
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, fmt.Errorf("storage_parse_error: %w", err)
	}
	var a Auth
	if _, nested := probe["auth"]; nested {
		var n struct {
			Auth struct {
				AccessToken  string  `json:"accessToken"`
				RefreshToken string  `json:"refreshToken"`
				ExpiresAt    int64   `json:"expiresAt"`
				Domain       string  `json:"domain"`
				Realm        string  `json:"realm"`
				TokenType    *string `json:"tokenType"`
			} `json:"auth"`
			Account struct {
				UID            string  `json:"uid"`
				EnterpriseID   string  `json:"enterpriseId"`
				Nickname       string  `json:"nickname"`
				Department     *string `json:"departmentFullName"`
				Type           *string `json:"type"`
				OneIDAccountID *string `json:"oneidAccountId"`
				IDP            *string `json:"idp"`
			} `json:"account"`
			// DeviceToken 顶层 device_token（嵌套形与扁平形共用；手写时无需嵌进 auth 对象）。
			DeviceToken string `json:"device_token"`
			// DeviceID 顶层 device_id（稳定设备 UUID，嵌套形与扁平形共用）。
			DeviceID string `json:"device_id"`
			// Proxy、ProxyURL 顶层 proxy、proxy_url（两种形状共用），见 Auth.proxy。
			Proxy    ProxyBinding `json:"proxy"`
			ProxyURL string       `json:"proxy_url"`
		}
		if err := json.Unmarshal(raw, &n); err != nil {
			return nil, fmt.Errorf("storage_parse_error: %w", err)
		}
		a = Auth{
			AccessToken:        n.Auth.AccessToken,
			RefreshToken:       n.Auth.RefreshToken,
			ExpiresAt:          expiresAtSeconds(n.Auth.ExpiresAt),
			Domain:             n.Auth.Domain,
			realm:              n.Auth.Realm,
			UID:                n.Account.UID,
			EnterpriseID:       n.Account.EnterpriseID,
			Nickname:           n.Account.Nickname,
			DepartmentFullName: deref(n.Account.Department),
			DepartmentSet:      n.Account.Department != nil,
			AccountType:        n.Account.Type,
			OneIDAccountID:     n.Account.OneIDAccountID,
			IDP:                n.Account.IDP,
			TokenType:          n.Auth.TokenType,
			DeviceToken:        n.DeviceToken,
			DeviceID:           strings.TrimSpace(n.DeviceID),
			proxy:              n.Proxy,
			proxyURL:           strings.TrimSpace(n.ProxyURL),
		}
	} else {
		var f struct {
			AccessToken    string       `json:"accessToken"`
			RefreshToken   string       `json:"refreshToken"`
			ExpiresAt      int64        `json:"expiresAt"`
			Domain         string       `json:"domain"`
			Realm          string       `json:"realm"`
			UID            string       `json:"uid"`
			EnterpriseID   string       `json:"enterpriseId"`
			Nickname       string       `json:"nickname"`
			Department     *string      `json:"departmentFullName"`
			Type           *string      `json:"type"`
			OneIDAccountID *string      `json:"oneidAccountId"`
			IDP            *string      `json:"idp"`
			TokenType      *string      `json:"tokenType"`
			DeviceToken    string       `json:"device_token"`
			DeviceID       string       `json:"device_id"`
			Proxy          ProxyBinding `json:"proxy"`
			ProxyURL       string       `json:"proxy_url"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, fmt.Errorf("storage_parse_error: %w", err)
		}
		a = Auth{
			AccessToken:        f.AccessToken,
			RefreshToken:       f.RefreshToken,
			ExpiresAt:          expiresAtSeconds(f.ExpiresAt),
			Domain:             f.Domain,
			realm:              f.Realm,
			UID:                f.UID,
			EnterpriseID:       f.EnterpriseID,
			Nickname:           f.Nickname,
			DepartmentFullName: deref(f.Department),
			DepartmentSet:      f.Department != nil,
			AccountType:        f.Type,
			OneIDAccountID:     f.OneIDAccountID,
			IDP:                f.IDP,
			TokenType:          f.TokenType,
			DeviceToken:        f.DeviceToken,
			DeviceID:           strings.TrimSpace(f.DeviceID),
			proxy:              f.Proxy,
			proxyURL:           strings.TrimSpace(f.ProxyURL),
		}
	}
	if strings.TrimSpace(a.AccessToken) == "" {
		return nil, fmt.Errorf("parse_error: missing accessToken")
	}
	return &a, nil
}

// deref 取指针的值，nil 为空串。
func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Document 返回凭证的嵌套形文档，与 SaveAtomic 写进 auth 文件的内容一致（面板导出用，
// Parse 原样读回）。加锁读取：keepalive 刷新会在 a.mu 内改写 token 字段。
func (a *Auth) Document() map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.documentLocked()
}

// documentLocked Document 的无锁实现，仅限已持 a.mu 的调用方。
func (a *Auth) documentLocked() map[string]any {
	doc := map[string]any{
		"auth": map[string]any{
			"accessToken":  a.AccessToken,
			"refreshToken": a.RefreshToken,
			"expiresAt":    a.ExpiresAt,
			"domain":       a.Domain,
			"realm":        a.realm,
		},
		"account": map[string]any{
			"uid":          a.UID,
			"enterpriseId": a.EnterpriseID,
			"nickname":     a.Nickname,
		},
	}
	// 部门全名与官方核对身份用的字段：有这个键才写，个人号没有部门全名这个键。
	account, authDoc := doc["account"].(map[string]any), doc["auth"].(map[string]any)
	if a.DepartmentSet || a.DepartmentFullName != "" {
		account["departmentFullName"] = a.DepartmentFullName
	}
	for k, v := range map[string]*string{"type": a.AccountType, "oneidAccountId": a.OneIDAccountID, "idp": a.IDP} {
		if v != nil {
			account[k] = *v
		}
	}
	if a.TokenType != nil {
		authDoc["tokenType"] = *a.TokenType
	}
	// DeviceToken 非空才写回顶层 device_token：避免在无该字段的旧文件里引入空键
	// （保持与插件 OAuth 输出形状一致，插件读取忽略未知键）。
	if a.DeviceToken != "" {
		doc["device_token"] = a.DeviceToken
	}
	if id := strings.TrimSpace(a.DeviceID); id != "" {
		doc["device_id"] = id
	}
	// 绑了代理才写 proxy；proxy_url 只是导入时的线索，不写回（认出的代理已记在 proxy 里）。
	if !a.proxy.Empty() {
		doc["proxy"] = a.proxy
	}
	return doc
}

// SaveAtomic 以嵌套形原子写回 FilePath（tmp + rename），保持嵌套形（插件可读）格式。
// 全程持 a.mu：防止与 RefreshToken 修改 token 字段并发，杜绝写回半更新。
// 防御：accessToken 为空时拒绝写回，避免误用空凭证覆盖有效文件；对象已退役（retired）时静默跳过。
func (a *Auth) SaveAtomic() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.retired {
		return nil
	}
	if strings.TrimSpace(a.AccessToken) == "" {
		return fmt.Errorf("save refused: empty accessToken (uid=%s)", a.UID)
	}
	if a.FilePath == "" {
		return fmt.Errorf("no FilePath set")
	}
	raw, err := json.MarshalIndent(a.documentLocked(), "", "  ")
	if err != nil {
		return err
	}
	tmp := a.FilePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		// Docker bind-mount 权限问题的典型现场：容器内 app 用户（uid 10001）
		// 对宿主机挂载目录无写权限。给出可操作指引而不是裸 syscall 错误。
		msg := fmt.Sprintf("写入 %s 失败: %v", tmp, err)
		if errors.Is(err, fs.ErrPermission) {
			msg += "\n（Docker 部署：容器内用户对宿主机挂载目录无写权限。解法任选：" +
				"1) 以本机 uid 运行容器：PUID=$(id -u) PGID=$(id -g) docker compose up -d；" +
				"2) sudo chown -R 10001:10001 ./auths ./data ./config.json；" +
				"3) compose 设 user: \"0:0\" 以 root 运行）"
		}
		return errors.New(msg)
	}
	return os.Rename(tmp, a.FilePath)
}

// LoadDir 扫描并解析 dir 下 workbuddy*.json；解析失败的文件静默跳过（启动日志由调用方统计）。
// 顺带做 realm 标识存量迁移：对空 realm 的 auth 自动 backfill（原始 domain 推断）并 SaveAtomic
// 落盘，一次性把旧文件补上 realm 键。单个文件写失败不阻断启动（log WARN 继续），
// 避免历史 auth 目录个别文件不可写时整个服务起不来。
func LoadDir(dir string) ([]*Auth, error) {
	files, err := filepath.Glob(filepath.Join(dir, "workbuddy*.json"))
	if err != nil {
		return nil, err
	}
	// seenUID 重复 UID 检测：同 UID 出现在多个文件时（双 realm 同名 UID 概率近零）
	// 打 WARN 告警含两文件路径，由「后载入者胜出」保持现状行为（不改变加载结果）。
	seenUID := make(map[string]string, len(files))
	var out []*Auth
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		a, err := Parse(raw)
		if err != nil {
			continue
		}
		a.FilePath = f
		if prev, ok := seenUID[a.UID]; ok {
			log.Printf("WARN: uid %s duplicated across %s and %s — 后者覆盖（不同 realm 同名 UID？）",
				logfmt.Label(a.UID, a.Nickname), prev, f)
		}
		seenUID[a.UID] = f
		if a.RealmStored() == "" {
			if changed, r := a.BackfillRealm(); changed {
				if err := a.SaveAtomic(); err != nil {
					log.Printf("WARN: auth %s realm backfill save: %v", logfmt.Label(a.UID, a.Nickname), err)
				} else if r == "global" {
					log.Printf("auth %s 存量迁移: 补 realm=global（domain=%s）", logfmt.Label(a.UID, a.Nickname), a.Domain)
				}
			}
		}
		out = append(out, a)
	}
	return out, nil
}
