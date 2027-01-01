// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 模型列表的筛选、排序与实测上限关联（纯函数，见 models.test.ts）。
// 模型目录一次拉全（几十条），筛选排序都在前端做：改条件零延迟，也不会每调一次筛选就打一次上游。
import type { Account, Group, Model, ModelLockRow, Probe, RequestEvent } from './types'
import { globMatch } from './routes'
import { parseModelTarget, parseModelTargetFold, publicModelId, targetName } from './targets'

export type RealmFilter = 'all' | 'cn' | 'global'
export type Capability = 'tools' | 'vision' | 'reasoning' | 'default'
/** any = 有可调档位（任意一档）；off = 可以关闭思考 */
export type EffortFilter = '' | 'any' | 'off' | 'low' | 'medium' | 'high' | 'xhigh' | 'max'
/** promo = 有折扣或限时免费；free = 限时免费；discount = 打折但不免费 */
export type PromoFilter = '' | 'promo' | 'free' | 'discount'
export type ModelSort = 'default' | 'rate' | 'context' | 'output' | 'name'

export interface ModelFilter {
  /** 搜 ID / 名称 / 厂商 / 描述 / 标签，空格分词后逐个 AND（如「cn 视觉」） */
  q: string
  realm: RealmFilter
  product?: string
  /** 多选，全部满足才算 */
  caps: Capability[]
  effort: EffortFilter
  promo: PromoFilter
  /** 是否在模型能力列表中显示已屏蔽/已禁用/对外隐藏的模型（默认 false 收起不显示） */
  showBlocked?: boolean
}

export const EMPTY_MODEL_FILTER: ModelFilter = { q: '', realm: 'all', caps: [], effort: '', promo: '', showBlocked: false }

/** 模型 id 带域前缀（cn:glm-5.2 / global:gpt-5），就是调用时要填的完整 model 值 */
export const modelRealm = (id: string) => parseModelTarget(id).region

export function hasCapability(m: Model, c: Capability): boolean {
  if (c === 'tools') return !!m.supports_tool_call
  if (c === 'vision') return !!m.supports_images
  if (c === 'reasoning') return !!m.supports_reasoning
  return !!m.is_default
}

function searchText(m: Model): string {
  return [m.id, targetName(parseModelTarget(m.id).target), m.name, m.vendor, m.description, (m.tags || []).join(' '), m.enterprise_only ? '企业专属' : ''].filter(Boolean).join(' ').toLowerCase()
}

export function matchModel(m: Model, f: ModelFilter): boolean {
  if (f.realm !== 'all' && modelRealm(m.id) !== f.realm) return false
  if (f.product && parseModelTarget(m.id).product !== f.product) return false
  if (f.caps.some((c) => !hasCapability(m, c))) return false
  const efforts = m.supported_efforts || []
  if (f.effort === 'any' && !efforts.length) return false
  if (f.effort === 'off' && !m.can_disable_thinking) return false
  if (f.effort && f.effort !== 'any' && f.effort !== 'off' && !efforts.includes(f.effort)) return false
  const factor = m.promo_factor == null ? null : Number(m.promo_factor)
  if (f.promo === 'promo' && factor == null && !m.promo_label) return false
  if (f.promo === 'free' && factor !== 0) return false
  if (f.promo === 'discount' && !(factor != null && factor > 0)) return false
  const text = searchText(m)
  return f.q.toLowerCase().split(/\s+/).filter(Boolean).every((kw) => text.includes(kw))
}

/** 当前生效的积分倍率：优先促销价（限时免费 = 0）；没有倍率记为 Infinity 排到最后，不冒充最便宜 */
export function rateValue(m: Model): number {
  const raw = m.promo_credits != null && m.promo_credits !== '' ? m.promo_credits : m.credits
  const n = parseFloat(String(raw ?? '').replace(/[^\d.]/g, ''))
  return Number.isFinite(n) ? n : Infinity
}

const num = (v?: number) => (Number.isFinite(Number(v)) ? Number(v || 0) : 0)

/** 排序返回新数组；default 保持上游原始顺序 */
export function sortModels(list: Model[], sort: ModelSort): Model[] {
  const out = [...list]
  if (sort === 'rate') out.sort((a, b) => rateValue(a) - rateValue(b))
  else if (sort === 'context') out.sort((a, b) => num(b.context_length) - num(a.context_length))
  else if (sort === 'output') out.sort((a, b) => num(b.max_output_tokens) - num(a.max_output_tokens))
  else if (sort === 'name') out.sort((a, b) => a.id.localeCompare(b.id))
  return out
}

export const filterModels = (
  list: Model[],
  f: ModelFilter,
  sort: ModelSort = 'default',
  isBlocked?: (m: Model) => boolean,
) => sortModels(list.filter((m) => (f.showBlocked || !isBlocked?.(m)) && matchModel(m, f)), sort)

/** 探测键带域前缀（cn:glm-5.2），按「精确命中或 :后缀」关联到模型（与旧版口径一致） */
export function probeFor(probes: Record<string, Probe>, id: string): Probe | undefined {
  if (probes[id]) return probes[id]
  const key = Object.keys(probes).find((k) => k.endsWith(':' + id))
  return key ? probes[key] : undefined
}

/** 读配置里的 models.hidden：缺失或形状不对 → 空表，非字符串的项丢掉 */
export function hiddenFromConfig(cfg: Record<string, unknown>): string[] {
  const models = cfg.models
  if (!models || typeof models !== 'object') return []
  const raw = (models as Record<string, unknown>).hidden
  return Array.isArray(raw) ? raw.filter((v): v is string => typeof v === 'string') : []
}

/** models.hidden 归一成带域前缀的全名集合，口径同网关 livecfg.NormalizeHiddenModels：
 *  带 cn: / global: 前缀的只藏那个域，裸名两个域都藏；精确匹配、区分大小写 */
export function hiddenModelSet(hidden: string[]): Set<string> {
  const out = new Set<string>()
  for (const raw of hidden) {
    const m = raw.trim()
    if (!m) continue
    const parsed = parseModelTarget(m)
    if (parsed.target) {
      out.add(parsed.product === 'workbuddy' ? parsed.region + ':' + parsed.native : parsed.target + ':' + parsed.native)
    } else {
      out.add('cn:' + m)
      out.add('global:' + m)
    }
  }
  return out
}

/** 读配置里的 models.blocked：缺失或形状不对 → 空表，非字符串的项丢掉 */
export function blockedFromConfig(cfg: Record<string, unknown>): string[] {
  const models = cfg.models
  if (!models || typeof models !== 'object') return []
  const raw = (models as Record<string, unknown>).blocked
  return Array.isArray(raw) ? raw.filter((v): v is string => typeof v === 'string') : []
}

export type VisibleMode = 'all' | 'whitelist'

/** 读配置里的 models.visible_mode：仅认 whitelist，其余均回落 all */
export function visibleModeFromConfig(cfg: Record<string, unknown>): VisibleMode {
  const models = cfg.models
  if (!models || typeof models !== 'object') return 'all'
  const raw = (models as Record<string, unknown>).visible_mode
  return typeof raw === 'string' && raw.trim().toLowerCase() === 'whitelist' ? 'whitelist' : 'all'
}

/** 读配置里的 models.visible：缺失或形状不对 → 空表，非字符串的项丢掉 */
export function visibleFromConfig(cfg: Record<string, unknown>): string[] {
  const models = cfg.models
  if (!models || typeof models !== 'object') return []
  const raw = (models as Record<string, unknown>).visible
  return Array.isArray(raw) ? raw.filter((v): v is string => typeof v === 'string') : []
}

/** 读配置里的 models.paid_on_rate_limit：限流时用积分（-paid 候选）开关，缺省 false */
export function paidOnRateLimitFromConfig(cfg: Record<string, unknown>): boolean {
  const models = cfg.models
  if (!models || typeof models !== 'object') return false
  return (models as Record<string, unknown>).paid_on_rate_limit === true
}

/** 读配置里的 pool.cross_realm 是否开启跨域负载均衡（merge / cn_first / 兼容老布尔 true） */
export function crossRealmEnabledFromConfig(cfg: Record<string, unknown>): boolean {
  const pool = cfg.pool
  if (!pool || typeof pool !== 'object') return false
  const raw = (pool as Record<string, unknown>).cross_realm
  return raw === true || raw === 'merge' || raw === 'cn_first'
}

/** 往全局可见白名单里加一项：去空白、校验无内部空白和空前缀、规整显式渠道前缀并按不区分大小写去重。非法时返回错误文案。 */
export function addVisibleModel(list: string[], raw: string): string[] | string {
  const m = raw.trim()
  if (!m) return list
  if (/\s/.test(m)) return '模型名或通配规则不能包含空白字符'
  if (m.length > 128) return '单条规则最长 128 个字符'
  const parsed = parseModelTargetFold(m)
  let canon = m
  if (parsed.target) {
    if (!parsed.native.trim()) return '渠道前缀后缺少模型名'
    canon = publicModelId(parsed.target, parsed.native)
  }
  if (list.some((x) => x.toLowerCase() === canon.toLowerCase())) return list
  if (list.length >= 500) return '白名单最多添加 500 条规则'
  return [...list, canon]
}

/** 判断对外模型 ID 在当前展示模式下是否会出现在 /v1/models 中 */
export function isModelVisible(id: string, mode: VisibleMode, visible: readonly string[]): boolean {
  if (mode !== 'whitelist') return true
  if (!id || !visible.length) return false
  return visible.some((pattern) => !!pattern.trim() && globMatch(pattern.trim(), id))
}

/** 判断完整模型 id（如 global:gpt-5.5、traework:cn:glm-5.4）是否命中渠道级禁用规则（支持 * 通配，不区分大小写） */
export function isChannelBlockedModel(id: string, blocked: readonly string[]): boolean {
  const { target, native } = parseModelTarget(id)
  if (!target || !native || !blocked.length) return false
  return blocked.some((raw) => {
    const p = parseModelTarget(raw.trim())
    return p.target === target && !!p.native && globMatch(p.native, native)
  })
}

/** 判断指定渠道模型（target + native）是否命中分组级规则列表（裸通配拦全渠道，带渠道前缀只拦对应渠道） */
export function matchesGroupPatterns(target: string, native: string, patterns: readonly string[]): boolean {
  if (!target || !native || !patterns.length) return false
  return patterns.some((raw) => {
    const trimmed = raw.trim()
    if (!trimmed) return false
    const p = parseModelTarget(trimmed)
    return p.target ? p.target === target && !!p.native && globMatch(p.native, native) : globMatch(trimmed, native)
  })
}

/** 判断指定渠道模型是否命中账号所属任一分组的 blocked_models */
export function isGroupBlockedModel(
  target: string,
  native: string,
  groupIds: readonly string[] | undefined,
  groups: readonly Pick<Group, 'id' | 'blocked_models'>[],
): boolean {
  if (!target || !native || !groupIds?.length || !groups.length) return false
  return groups.some((g) => groupIds.includes(g.id) && !!g.blocked_models?.length && matchesGroupPatterns(target, native, g.blocked_models))
}

export type PoolBlockWbAccount = Partial<Pick<Account, 'realm' | 'enterprise' | 'disabled' | 'paused' | 'proxy_blocked' | 'groups' | 'blocked_models'>>
export interface PoolBlockProviderAccount {
  targets: readonly string[]
  disabled?: boolean
  paused?: boolean
  groups?: readonly string[]
  blocked_models?: readonly string[]
  auto_blocked_models?: readonly { model: string }[]
}

/** 判断某个模型在其所属渠道下，是否被当前所有可用（未禁用、未暂停、未被代理阻断）账号通过分组或单号名单确定性屏蔽 */
export function isPoolBlockedModel(
  m: Pick<Model, 'id' | 'enterprise_only'>,
  wbAccounts: readonly PoolBlockWbAccount[],
  providerAccounts: readonly PoolBlockProviderAccount[],
  groups: readonly Pick<Group, 'id' | 'blocked_models'>[],
): boolean {
  const { target, product, region, native } = parseModelTarget(m.id)
  if (!target || !native) return false
  if (product === 'workbuddy') {
    const active = wbAccounts.filter((a) => (a.realm || 'cn') === region && !a.disabled && !a.paused && !a.proxy_blocked && (!m.enterprise_only || a.enterprise))
    if (!active.length) return false
    return active.every((a) =>
      isGroupBlockedModel(target, native, a.groups, groups) ||
      (a.blocked_models || []).some((b) => !!b.model?.trim() && globMatch(b.model.trim(), native)),
    )
  }
  const publicId = publicModelId(target, native)
  const active = providerAccounts.filter((a) => a.targets.includes(target) && !a.disabled && !a.paused)
  if (!active.length) return false
  return active.every((a) =>
    isGroupBlockedModel(target, native, a.groups, groups) ||
    (a.blocked_models || []).some((p) => !!p.trim() && globMatch(p.trim(), publicId)) ||
    (a.auto_blocked_models || []).some((b) => b.model.trim().toLowerCase() === publicId.toLowerCase()),
  )
}

export interface ModelBlockState {
  hidden: boolean
  channelBlocked: boolean
  poolBlocked: boolean
  blocked: boolean
}

export function modelBlockState(
  m: Pick<Model, 'id' | 'enterprise_only'>,
  opts: {
    hidden?: ReadonlySet<string>
    channelBlocked?: readonly string[]
    wbAccounts?: readonly PoolBlockWbAccount[] | null
    providerAccounts?: readonly PoolBlockProviderAccount[] | null
    groups?: readonly Pick<Group, 'id' | 'blocked_models'>[] | null
  },
): ModelBlockState {
  const hidden = !!opts.hidden?.has(m.id)
  const channelBlocked = !!opts.channelBlocked?.length && isChannelBlockedModel(m.id, opts.channelBlocked)
  const poolBlocked = !channelBlocked && isPoolBlockedModel(m, opts.wbAccounts || [], opts.providerAccounts || [], opts.groups || [])
  return { hidden, channelBlocked, poolBlocked, blocked: hidden || channelBlocked || poolBlocked }
}

/** 往隐藏名单里加一项：去两端空白，空的不加，已有的（原样相同）不重复加 */
export function addHiddenModel(list: string[], raw: string): string[] {
  const m = raw.trim()
  if (!m || list.includes(m)) return list
  return [...list, m]
}

/** 模型当前可用性（模型页的「状态」列） */
export interface ModelAvailability {
  label: string
  color: 'success' | 'warning' | 'danger' | 'default'
  /** 悬停说明：依据和时间 */
  tip: string
}

/** 按模型锁和最近一次到过上游的真实请求判模型能不能用，两个域都判；不另发推理请求（照上游 74f8583）。
 *  模型锁优先；没有锁就看最近的请求（recent 最新的在前；没发到上游的，比如密钥白名单、隐藏名单拦下的，
 *  不算数）；都没有是「待验证」：目录里有不代表号能用。id 不带域前缀时返回 null。 */
export function modelAvailability(
  id: string,
  locks: ModelLockRow[],
  recent: RequestEvent[],
  fmtTime: (iso: string) => string,
  block?: Partial<Pick<ModelBlockState, 'hidden' | 'channelBlocked' | 'poolBlocked'>>,
): ModelAvailability | null {
  const parsed = parseModelTarget(id)
  if (!parsed.target) return null
  if (block?.channelBlocked) {
    return { label: '已禁用', color: 'danger', tip: '已在「渠道级禁用的模型」中屏蔽，该渠道账号均不承接' }
  }
  if (block?.poolBlocked) {
    return { label: '已屏蔽', color: 'danger', tip: '该渠道所有可用账号均已通过分组或单号名单屏蔽此模型' }
  }
  if (block?.hidden) {
    return { label: '已隐藏', color: 'default', tip: '已在「对外隐藏的模型」中隐藏，/v1/models 不列出且拒绝点名调用' }
  }
  const lock = parsed.product === 'workbuddy' ? locks.find((r) => r.realm === parsed.region && r.model === parsed.native) : undefined
  if (lock) {
    const reason = (lock.reason || '').trim()
    const why = reason ? '；上游：' + reason : ''
    if (lock.state === 'partial') {
      return { label: '部分可用', color: 'warning', tip: `还有 ${lock.servable} 个号能用，${lock.locked} 个号被这个模型的限流挡住${why}` }
    }
    if (lock.state === 'starved') {
      return { label: '暂无可用号', color: 'default', tip: '没有号能用这个模型，但不是这个模型被限流：看看账号冷却和在途占用' }
    }
    const lower = reason.toLowerCase()
    if (reason.includes('渠道屏蔽') || reason.includes('分组「')) {
      return { label: '已屏蔽', color: 'danger', tip: '所有可选号均因分组或渠道规则不接此模型（' + reason + '）' }
    }
    if (lower.startsWith('11158') || lower.includes('not allowed for user type')) {
      return { label: '无权限', color: 'danger', tip: '这一类账号不能用这个模型' + why }
    }
    if (lower.startsWith('11102') || lower.includes('service info not found')) {
      return { label: '上游无此模型', color: 'danger', tip: '目录里还列着，实际请求回模型不存在' + why }
    }
    return { label: '限流中', color: 'warning', tip: '所有号都被这个模型的限流挡住' + why }
  }
  const ev = recent.find((e) => e.model === id && (e.attempts ?? 0) > 0)
  if (!ev) return { label: '待验证', color: 'default', tip: '没有模型锁，最近的请求里也没用过它；目录里有不代表号能用' }
  const when = ev.time ? ' · ' + fmtTime(ev.time) : ''
  const err = ev.error ? '：' + ev.error : ''
  if (ev.outcome === 'success' || (!ev.outcome && ev.status >= 200 && ev.status < 300)) {
    return { label: '可用', color: 'success', tip: '最近一次真实请求成功' + when }
  }
  if (ev.status === 429) return { label: '限流', color: 'warning', tip: '最近一次请求被限流' + when + err }
  if (ev.status >= 500) return { label: '上游错误', color: 'danger', tip: `最近一次请求上游出错 HTTP ${ev.status}${when}${err}` }
  return { label: '最近失败', color: 'danger', tip: `最近一次请求失败 HTTP ${ev.status || '—'}${when}${err}` }
}
