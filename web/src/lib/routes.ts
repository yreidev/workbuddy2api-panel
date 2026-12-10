// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 模型路由规则（config.json 的 model_routes）：匹配口径与网关 internal/server/model_route.go、internal/glob 一致。

import { parseModelTargetFold, publicModelId } from './targets'

export interface ModelRoute {
  match: string
  target?: string
  targets?: string[]
  override_catalog?: boolean
}

export const MAX_ROUTE_TARGETS = 16

/** 读取一条规则中的有序候选目标数组（UI 编辑态至少保留 1 个槽位） */
export function routeTargets(r: ModelRoute): string[] {
  if (Array.isArray(r.targets) && r.targets.length > 0) return [...r.targets]
  if (typeof r.target === 'string') return [r.target]
  return ['']
}

function canonicalTarget(raw: string): string {
  const t = raw.trim()
  if (!t) return ''
  const parsed = parseModelTargetFold(t)
  if (parsed.target && parsed.native.trim()) {
    return publicModelId(parsed.target, parsed.native)
  }
  return t
}

export function countStars(pattern: string): number {
  let n = 0
  for (const ch of pattern) {
    if (ch === '*') n++
  }
  return n
}

/** 只认 * 通配（任意长度，含空串），不区分大小写；其余字符按字面比较 */
export function globMatch(pattern: string, s: string): boolean {
  const p = pattern.toLowerCase()
  let rest = s.toLowerCase()
  const parts = p.split('*')
  if (parts.length === 1) return p === rest
  if (!rest.startsWith(parts[0])) return false
  rest = rest.slice(parts[0].length)
  for (const part of parts.slice(1, -1)) {
    const i = rest.indexOf(part)
    if (i < 0) return false
    rest = rest.slice(i + part.length)
  }
  return rest.endsWith(parts[parts.length - 1])
}

/**
 * 在 globMatch 基础上支持单 * 捕获（与网关 internal/glob.MatchCapture 一致）：
 * pattern 恰含 1 个 * 时，保留 s 中被 * 覆盖子串的原始大小写。
 */
export function globMatchCapture(pattern: string, s: string): { matched: boolean; captured: string; hasCapture: boolean } {
  if (countStars(pattern) !== 1) {
    return { matched: globMatch(pattern, s), captured: '', hasCapture: false }
  }
  const starIdx = pattern.indexOf('*')
  const pre = Array.from(pattern.slice(0, starIdx))
  const suf = Array.from(pattern.slice(starIdx + 1))
  const input = Array.from(s)
  if (input.length < pre.length + suf.length) {
    return { matched: false, captured: '', hasCapture: false }
  }
  const head = input.slice(0, pre.length).join('')
  const tail = input.slice(input.length - suf.length).join('')
  if (head.toLowerCase() !== pre.join('').toLowerCase()) {
    return { matched: false, captured: '', hasCapture: false }
  }
  if (suf.length > 0 && tail.toLowerCase() !== suf.join('').toLowerCase()) {
    return { matched: false, captured: '', hasCapture: false }
  }
  const captured = input.slice(pre.length, input.length - suf.length).join('')
  return { matched: true, captured, hasCapture: true }
}

export function expandStar(tmpl: string, captured: string, hasCapture: boolean): string {
  if (!hasCapture || !tmpl.includes('*')) return tmpl
  return tmpl.replace('*', captured)
}

/** 读配置里的规则表：缺失 / null → 空表，形状不对的项丢掉；同时兼容单 target 与多 targets 并保序去重 */
export function routesFromConfig(cfg: Record<string, unknown>): ModelRoute[] {
  const raw = cfg.model_routes
  if (!Array.isArray(raw)) return []
  const str = (v: unknown) => (typeof v === 'string' ? v : '')
  return raw
    .filter((r): r is Record<string, unknown> => !!r && typeof r === 'object')
    .map((r) => {
      const match = str(r.match)
      const list: string[] = []
      if (Array.isArray(r.targets)) {
        for (const x of r.targets) {
          if (typeof x !== 'string') continue
          const c = canonicalTarget(x)
          if (c && !list.includes(c)) list.push(c)
        }
      }
      const override = r.override_catalog === true ? { override_catalog: true } : {}
      if (list.length > 1) {
        return { match, targets: list, ...override }
      }
      const single = list[0] ?? canonicalTarget(str(r.target))
      return { match, target: single, ...override }
    })
}

/** 提交前整理：去掉两端空白，整行空着的丢掉；单目标写 target、多目标写 targets；override_catalog 为假时省略键 */
export function cleanRoutes(rs: ModelRoute[]): ModelRoute[] {
  const out: ModelRoute[] = []
  for (const r of rs) {
    const match = r.match.trim()
    const rawTargets = routeTargets(r).map((t) => canonicalTarget(t))
    const nonEmpty: string[] = []
    for (const t of rawTargets) {
      if (t && !nonEmpty.includes(t)) nonEmpty.push(t)
    }
    if (!match && nonEmpty.length === 0) continue
    const override = r.override_catalog ? { override_catalog: true } : {}
    if (nonEmpty.length > 1) {
      out.push({ match, targets: nonEmpty, ...override })
    } else {
      out.push({ match, target: nonEmpty[0] ?? '', ...override })
    }
  }
  return out
}

/**
 * 判断编辑中的规则表是否与已保存状态存在差异（包含尚未填完的空备选槽位或重复目标，
 * 避免 cleanRoutes 去重后把未填完的错误态误判为「未修改」）。
 */
export function hasRouteDraftChanges(rows: ModelRoute[], saved: ModelRoute[]): boolean {
  const draftShape = (rs: ModelRoute[]) => rs
    .map((r) => ({
      match: r.match.trim(),
      targets: routeTargets(r).map((t) => canonicalTarget(t)),
      override: !!r.override_catalog,
    }))
    .filter((r) => r.match || r.targets.some(Boolean) || r.targets.length > 1)
  return JSON.stringify(draftShape(rows)) !== JSON.stringify(draftShape(saved))
}

function formatSlotMessage(rowNo: number, slot: string, detail: string): string {
  const sep = /\d$/.test(slot) ? ' ' : ''
  return `第 ${rowNo} 条的${slot}${sep}${detail}`
}

/** 校验（与网关 cmd/server/config.go 同口径）：返回第一处问题，没问题返回 null。行号对应当前可见非空行（从 1 起） */
export function validateRoutes(rs: ModelRoute[]): string | null {
  let rowNo = 0
  for (const r of rs) {
    const match = r.match.trim()
    const rawTargets = routeTargets(r).map((t) => t.trim())
    if (!match && rawTargets.every((t) => !t) && rawTargets.length <= 1) continue
    rowNo++
    if (!match) return `第 ${rowNo} 条缺少匹配`
    if (/\s/.test(match)) return `第 ${rowNo} 条的匹配不能有空白字符`
    const pm = parseModelTargetFold(match)
    if (pm.target && !pm.native.trim()) return `第 ${rowNo} 条的匹配在渠道前缀后缺少模型名`
    if (rawTargets.length === 0 || (rawTargets.length === 1 && !rawTargets[0])) {
      return `第 ${rowNo} 条缺少目标模型`
    }
    if (rawTargets.length > MAX_ROUTE_TARGETS) {
      return `第 ${rowNo} 条的候选目标最多 ${MAX_ROUTE_TARGETS} 个`
    }
    const matchStars = countStars(match)
    const seen = new Set<string>()
    for (const [k, raw] of rawTargets.entries()) {
      const slot = rawTargets.length > 1 ? (k === 0 ? '首选目标' : `备选 ${k}`) : '目标模型'
      if (!raw) return formatSlotMessage(rowNo, slot, '缺少目标模型')
      if (/\s/.test(raw)) return formatSlotMessage(rowNo, slot, '不能有空白字符')
      const pt = parseModelTargetFold(raw)
      if (pt.target && !pt.native.trim()) return formatSlotMessage(rowNo, slot, '在渠道前缀后缺少模型名')
      const t = canonicalTarget(raw)
      const starIdx = t.indexOf('*')
      if (starIdx >= 0) {
        if (matchStars !== 1) return formatSlotMessage(rowNo, slot, '不能带 *')
        if (countStars(t) > 1) return formatSlotMessage(rowNo, slot, '最多只能带一个 *')
        if (t.slice(starIdx).includes(':')) return formatSlotMessage(rowNo, slot, '不能用 * 通配渠道前缀')
      }
      if (seen.has(t)) return `第 ${rowNo} 条包含重复的目标模型 ${t}`
      seen.add(t)
    }
  }
  return null
}

/** 判断一个非通配匹配串是否已存在于默认目录（未开 override_catalog 时规则会被目录直通跳过） */
export function isMatchInDefaultCatalog(match: string, catalog: string[]): boolean {
  const n = match.trim()
  if (!n || n.includes('*')) return false
  const parsed = parseModelTargetFold(n)
  if (parsed.target) {
    if (!parsed.native.trim()) return false
    const pub = publicModelId(parsed.target, parsed.native)
    return catalog.includes(pub)
  }
  return catalog.some((id) => /^(cn|global):/.test(id) && id.replace(/^(cn|global):/, '').toLowerCase() === n.toLowerCase())
}

export type RouteVerdict =
  | { kind: 'empty' }
  | { kind: 'prefixed' }
  | { kind: 'catalog' }
  | { kind: 'route'; index: number; target: string; targets: string[]; override?: boolean }
  | { kind: 'none' }

/**
 * 「试一下」：这个模型名会被怎么处理。catalog 是面板模型列表的 id（带 cn: / global: / 平台前缀）。
 * index 对应原始 rs 数组的真实下标（即使前面有空行也不会偏移）。
 */
export function explainRoute(rs: ModelRoute[], name: string, catalog: string[]): RouteVerdict {
  const n = name.trim()
  if (!n) return { kind: 'empty' }
  const inParsed = parseModelTargetFold(n)
  const inExplicit = Boolean(inParsed.target)
  const inCatalog = inExplicit
    ? Boolean(inParsed.native.trim()) && catalog.includes(publicModelId(inParsed.target, inParsed.native))
    : catalog.some((id) => /^(cn|global):/.test(id) && id.replace(/^(cn|global):/, '') === n)

  for (const [index, r] of rs.entries()) {
    const match = r.match.trim()
    if (!match) continue
    const ruleExplicit = Boolean(parseModelTargetFold(match).target)
    if (inExplicit && !ruleExplicit) continue
    const { matched, captured, hasCapture } = globMatchCapture(match, n)
    if (!matched) continue
    if (inCatalog && !r.override_catalog) continue
    const expanded: string[] = []
    for (const tmpl of routeTargets(r)) {
      const rawCand = expandStar(tmpl.trim(), captured, hasCapture).trim()
      if (!rawCand) continue
      const cp = parseModelTargetFold(rawCand)
      if (cp.target && !cp.native.trim()) continue
      const cand = cp.target ? publicModelId(cp.target, cp.native) : rawCand
      if (!expanded.includes(cand)) expanded.push(cand)
    }
    if (expanded.length === 0) {
      return { kind: 'route', index, target: '', targets: [], ...(inCatalog ? { override: true } : {}) }
    }
    return {
      kind: 'route',
      index,
      target: expanded[0],
      targets: expanded,
      ...(inCatalog ? { override: true } : {}),
    }
  }
  if (inExplicit) return { kind: 'prefixed' }
  return inCatalog ? { kind: 'catalog' } : { kind: 'none' }
}

/**
 * 每条规则被前面哪条挡住（下标），没被挡住为 null。
 * 注意：裸匹配规则（如 *）不会拦截带显式已注册渠道前缀的请求，因此不会遮蔽显式前缀规则。
 */
export function shadowedBy(rs: ModelRoute[]): (number | null)[] {
  return rs.map((r, j) => {
    const m = r.match.trim()
    if (!m) return null
    const rExplicit = Boolean(parseModelTargetFold(m).target)
    const i = rs.slice(0, j).findIndex((e) => {
      const em = e.match.trim()
      if (!em) return false
      const eExplicit = Boolean(parseModelTargetFold(em).target)
      if (rExplicit && !eExplicit) return false
      if (!globMatch(em, m)) return false
      return !!e.override_catalog || !r.override_catalog
    })
    return i < 0 ? null : i
  })
}

/** Claude Code 三档的常用匹配，填进表里后只需选目标 */
export const CLAUDE_TIERS: ModelRoute[] = [
  { match: 'claude-*opus*', target: '' },
  { match: 'claude-*sonnet*', target: '' },
  { match: 'claude-*haiku*', target: '' },
]
