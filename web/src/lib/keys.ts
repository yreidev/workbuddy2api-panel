// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 客户端密钥的展示与表单整理（纯函数，见 keys.test.ts）。口径与网关 internal/apikeys 一致：
// 上限按「已用 ≥ 上限」拦，0 或不填 = 不限；白名单只认 * 通配，按实际发上游的模型名（不带域前缀）匹配。
import { chargeText, creditUnitName } from './billing'
import { parseModelTarget, publicModelId, WORKBUDDY_TARGETS } from './targets'
import { fmtCredit, fmtTok, timeMs } from './format'
import { isChannelBlockedModel, isGroupBlockedModel, matchesGroupPatterns } from './models'
import { globMatch } from './routes'
import type { ApiKey, Group, KeyInput, KeyLimits, KeyUsage, UsageAgg } from './types'

export type KeyStatus = 'active' | 'disabled' | 'expired'

/** 和网关鉴权的判断顺序一致：先看停用，再看到期 */
export function keyStatus(k: Pick<ApiKey, 'enabled' | 'expired'>): KeyStatus {
  if (!k.enabled) return 'disabled'
  return k.expired ? 'expired' : 'active'
}

export const KEY_STATUS: Record<KeyStatus, { label: string; color: 'success' | 'default' | 'warning' }> = {
  active: { label: '启用中', color: 'success' },
  disabled: { label: '已停用', color: 'default' },
  expired: { label: '已过期', color: 'warning' },
}

/** 列表里遮住中间：sk-AbCd••••wxyz */
export function maskSecret(s: string): string {
  return s.length <= 12 ? s.slice(0, 3) + '••••' : s.slice(0, 7) + '••••' + s.slice(-4)
}

export type LimitKind = keyof KeyLimits

export const LIMIT_KINDS: { id: LimitKind; label: string }[] = [
  { id: 'requests', label: '请求次数' },
  { id: 'tokens', label: 'token' },
  { id: 'credits', label: '积分' },
]

export const fmtLimit = (kind: LimitKind, v: number) => (kind === 'credits' ? fmtCredit(v) : fmtTok(v))

export interface LimitRow {
  kind: LimitKind
  label: string
  used: number
  limit: number
  /** 0–100 */
  pct: number
  /** 已到上限：网关会拦下一次请求 */
  full: boolean
}

/** 设了上限的几项：已用 / 上限 / 占比 */
export function limitRows(limit: KeyLimits, used: KeyUsage): LimitRow[] {
  const out: LimitRow[] = []
  for (const k of LIMIT_KINDS) {
    const max = Number(limit[k.id] || 0)
    if (max <= 0) continue
    const u = Number(used[k.id] || 0)
    out.push({ kind: k.id, label: k.label, used: u, limit: max, pct: Math.min(100, u / max * 100), full: u >= max })
  }
  return out
}

/** 表单里的上限：null = 不限 */
export type LimitForm = Record<LimitKind, number | null>

export interface KeyForm {
 allowedTargets: string[]
 defaultTarget: string
  name: string
  note: string
  enabled: boolean
  /** 毫秒时间戳，null = 不过期 */
  expires: number | null
  daily: LimitForm
  total: LimitForm
  models: string[]
  /** 限定的账号分组 id，空 = 不限 */
  groups: string[]
}

const noLimits = (): LimitForm => ({ requests: null, tokens: null, credits: null })

export const emptyKeyForm = (): KeyForm => ({ name: '', note: '', enabled: true, expires: null, daily: noLimits(), total: noLimits(), models: [], groups: [], allowedTargets: [...WORKBUDDY_TARGETS], defaultTarget: '' })

function limitForm(l: KeyLimits): LimitForm {
  const f = noLimits()
  for (const k of LIMIT_KINDS) f[k.id] = l[k.id] ? Number(l[k.id]) : null
  return f
}

export function keyFormFrom(k: ApiKey): KeyForm {
  return {
    allowedTargets: [...(k.allowed_targets?.length ? k.allowed_targets : WORKBUDDY_TARGETS)],
    defaultTarget: k.default_target || '',
    name: k.name,
    note: k.note || '',
    enabled: k.enabled,
    expires: timeMs(k.expires_at),
    daily: limitForm(k.daily_limit),
    total: limitForm(k.total_limit),
    models: [...(k.models || [])],
    groups: [...(k.groups || [])],
  }
}

function limitsOut(f: LimitForm): KeyLimits {
  const out: KeyLimits = {}
  for (const k of LIMIT_KINDS) {
    const v = f[k.id]
    if (v != null && Number.isFinite(v) && v > 0) out[k.id] = k.id === 'credits' ? v : Math.floor(v)
  }
  return out
}

/** 提交给网关的整份设置（修改也是整份提交） */
export function keyInput(f: KeyForm): KeyInput {
  return {
    allowed_targets: f.allowedTargets,
    default_target: f.defaultTarget,
    name: f.name.trim(),
    note: f.note.trim(),
    enabled: f.enabled,
    expires_at: f.expires == null ? null : new Date(f.expires).toISOString(),
    daily_limit: limitsOut(f.daily),
    total_limit: limitsOut(f.total),
    models: f.models,
    groups: f.groups,
  }
}

/** 提交前先在本地挡住网关一定会拒的输入（文案和网关一致） */
export function validateKeyForm(f: KeyForm): string | null {
  const name = f.name.trim()
  if (!name) return '密钥名称不能为空'
  if ([...name].length > 64) return '密钥名称最多 64 个字'
  if ([...f.note.trim()].length > 500) return '备注最多 500 个字'
  for (const l of [f.daily, f.total]) {
    if (Object.values(l).some((v) => v != null && v < 0)) return '用量上限不能是负数'
  }
  if (!f.allowedTargets.length) return '至少允许一个上游'
  if (f.defaultTarget && !f.allowedTargets.includes(f.defaultTarget)) return '默认上游必须在允许的上游中'
  if (f.models.length > 100) return '模型白名单最多 100 项'
  return null
}

export interface ModelPatternOptions {
  /** 仅允许非 WorkBuddy 平台完整模型名（须带 traework:cn: / traecode:cn: / qoder:cn: / qoder:global: 前缀） */
  providerOnly?: boolean
  /** 分组级屏蔽：允许裸名/通配（作用于全渠道）或带任意已注册渠道前缀（仅作用于该渠道） */
  allowGroupScoped?: boolean
  /** 渠道级屏蔽：必须带已注册渠道前缀（含 cn: / global: / traework:cn: 等） */
  requireTargetPrefix?: boolean
  /** 限定允许的上游前缀（如账号的 targets 或密钥的 allowed_targets） */
  allowedTargets?: readonly string[]
}

/** 往模型名单（密钥的白名单、账号/分组/渠道不接的模型）里加一项：去首尾空白，校验上游前缀与空格，不区分大小写去重。
 * 返回新列表或错误文案 */
export function addModelPattern(list: string[], raw: string, opts?: ModelPatternOptions): string[] | string {
  let p = raw.trim()
  if (!p) return list
  const { target, native } = parseModelTarget(p)
  const isProviderTarget = !!target && !WORKBUDDY_TARGETS.includes(target)
  const allowed = opts?.allowedTargets?.length ? opts.allowedTargets : null
  if (opts?.requireTargetPrefix) {
    if (!target || !native) return '须带渠道前缀（如 global:gpt-* 或 traework:cn:glm-5.4）'
    if (allowed && !allowed.includes(target)) return '上游前缀不在允许的上游范围内'
    p = publicModelId(target, native)
  } else if (opts?.allowGroupScoped) {
    if (target) {
      if (!native) return '带渠道前缀时模型名不能为空'
      if (allowed && !allowed.includes(target)) return '上游前缀不在允许的上游范围内'
      p = publicModelId(target, native)
    }
  } else if (opts?.providerOnly) {
    if (!isProviderTarget || !native) return '平台模型须带完整上游前缀（如 qoder:cn:模型名）'
    if (allowed && !allowed.includes(target)) return '上游前缀不在允许的上游范围内'
  } else if (p.includes(':')) {
    if (!isProviderTarget || !native) return '按模型名填，不带 cn: / global: 前缀'
    if (allowed && !allowed.includes(target)) return '上游前缀不在允许的上游范围内'
  } else if (allowed && !allowed.some((t) => WORKBUDDY_TARGETS.includes(t))) {
    return '平台模型须带完整上游前缀（如 qoder:cn:模型名）'
  }
  if (/\s/.test(p)) return '模型名里不能有空格'
  if (p.length > 128) return '一项最长 128 个字符'
  if (list.some((x) => x.toLowerCase() === p.toLowerCase())) return list
  return [...list, p]
}

export interface ModelPatternCandidateFilter {
  workbuddyOnly?: boolean
  /** 渠道级禁用名单（models.blocked）：自动从候选里过滤掉已禁用的模型 */
  channelBlocked?: readonly string[]
  /** 对外隐藏集合（hiddenModelSet）：自动从候选里过滤掉已隐藏的模型 */
  hiddenModels?: ReadonlySet<string>
  /** 账号所属分组及全量分组配置：自动过滤掉已被所属分组屏蔽的模型 */
  accountGroups?: readonly string[]
  groups?: readonly Pick<Group, 'id' | 'blocked_models'>[]
  /** 当前已添加的规则：自动从下拉候选里过滤掉已被现有规则覆盖的模型 */
  existingPatterns?: readonly string[]
}

/** 按上游范围筛选目录里的模型候选：WorkBuddy 默认去掉域前缀，分组级/渠道级按需保留完整前缀，并可联动过滤已禁用或已覆盖的模型 */
export function modelPatternCandidates(ids: readonly string[], opts?: ModelPatternOptions & ModelPatternCandidateFilter): string[] {
  const allowed = opts?.allowedTargets?.length ? opts.allowedTargets : null
  const out: string[] = []
  for (const id of ids) {
    const { target, native } = parseModelTarget(id)
    if (!native) continue
    const resolved = target || 'workbuddy:cn'
    const workbuddy = WORKBUDDY_TARGETS.includes(resolved)
    if (opts?.workbuddyOnly && !workbuddy) continue
    if (opts?.providerOnly && workbuddy) continue
    if (allowed && !allowed.includes(resolved)) continue
    const fullId = publicModelId(resolved, native)
    if (opts?.hiddenModels?.has(fullId)) continue
    if (opts?.channelBlocked?.length && isChannelBlockedModel(fullId, opts.channelBlocked)) continue
    if (opts?.accountGroups?.length && opts?.groups?.length && isGroupBlockedModel(resolved, native, opts.accountGroups, opts.groups)) continue
    if (opts?.existingPatterns?.length) {
      const matched = opts.requireTargetPrefix
        ? isChannelBlockedModel(fullId, opts.existingPatterns)
        : opts.allowGroupScoped
          ? matchesGroupPatterns(resolved, native, opts.existingPatterns)
          : workbuddy
            ? opts.existingPatterns.some((p) => !!p.trim() && globMatch(p.trim(), native))
            : opts.existingPatterns.some((p) => !!p.trim() && globMatch(p.trim(), fullId))
      if (matched) continue
    }
    if (opts?.requireTargetPrefix) {
      out.push(fullId)
    } else if (opts?.allowGroupScoped) {
      out.push(native, fullId)
    } else {
      out.push(workbuddy ? native : fullId)
    }
  }
  return [...new Set(out)].sort()
}

/** 目录里的模型名去掉域前缀、去重、排序（白名单的候选） */
export function bareModelIds(ids: string[]): string[] {
  return [...new Set(ids.map((id) => id.replace(/^(cn|global):/, '')))].sort()
}

/** 白名单放行目录里的哪些模型（空白名单 = 全部；可选剔除已被渠道禁用或对外隐藏的模型） */
export function allowedModels(
  patterns: string[],
  catalog: string[],
  allowedTargets: string[],
  opts?: { channelBlocked?: readonly string[]; hiddenModels?: ReadonlySet<string> },
): string[] {
  const visible = catalog.flatMap((id) => {
    const { target, native } = parseModelTarget(id)
    const resolved = target || 'workbuddy:cn'
    if (!allowedTargets.includes(resolved)) return []
    const fullId = publicModelId(resolved, native)
    if (opts?.hiddenModels?.has(fullId)) return []
    if (opts?.channelBlocked?.length && isChannelBlockedModel(fullId, opts.channelBlocked)) return []
    const workbuddy = !target || WORKBUDDY_TARGETS.includes(target)
    const name = workbuddy ? native : fullId
    if (patterns.length && !patterns.some((p) =>
      (workbuddy || parseModelTarget(p).target === target) && globMatch(p, name))) return []
    return [name]
  })
  return [...new Set(visible)].sort()
}

/** 用量页的密钥筛选：空串 = 全部，admin = 管理员密钥，- = 没开鉴权或加密钥维度之前的数据 */
export const USAGE_KEY_ALL = ''
export const USAGE_KEY_ADMIN = 'admin'
export const USAGE_KEY_NONE = '-'

/** 管理员密钥可能跨多个平台上游调用：按平台单位分别格式化扣费，不跨平台相加 */
export function adminCreditParts(agg?: UsageAgg): string[] {
  if (!agg) return ['0 积分']
  const byUnit = agg.credit_by_unit ?? []
  if (byUnit.length === 1 && (!byUnit[0].unit || byUnit[0].unit === 'workbuddy:credits')) {
    return [`${chargeText(byUnit[0].credits)} 积分`]
  }
  if (byUnit.length > 0) {
    return byUnit.map((u) => `${chargeText(u.credits)} ${creditUnitName(u.unit)}`)
  }
  if (agg.credits) return [`${chargeText(agg.credits)} 积分`]
  return ['0 积分']
}
