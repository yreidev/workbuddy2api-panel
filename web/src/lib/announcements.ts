// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 远程公告：本浏览器的已读 / 本次会话暂关记录、筛选与级别计算、来源文案、安全链接与路由校验，
// 以及零依赖的安全 Markdown 解析（仅产出 AST，供 React 安全渲染，不使用 dangerouslySetInnerHTML）。
import { CONFIG_TAB_IDS, type ConfigTabId } from './config'
import type { AnnouncementItem, AnnouncementLevel } from './types'
import { readStored, writeStored } from './update'

/** 永久记住已读公告（id@revision） */
export const READ_ANNOUNCEMENTS_KEY = 'wb2api.readAnnouncements'
/** 当前会话暂关的紧急公告（id@revision） */
export const SESSION_DISMISSED_ANNOUNCEMENTS_KEY = 'wb2api.sessionDismissedAnnouncements'
/** 本地存储最多保留的公告记录条数 */
export const MAX_STORED_ANNOUNCEMENTS = 100
/** 单条公告键的最大长度 */
const MAX_ANNOUNCEMENT_KEY_LEN = 200
/** 行内 Markdown 链接 URL 最大扫描长度，避免恶意输入触发 O(n²) 回溯 */
const MAX_MD_URL_LEN = 2048
/** 行内 Markdown 递归解析最大嵌套深度 */
const MAX_MD_INLINE_DEPTH = 8

const PANEL_ROUTE_PATHS = [
  '/accounts',
  '/proxies',
  '/models',
  '/keys',
  '/usage',
  '/requests',
  '/packages',
  '/credits',
  '/taskscenter',
  '/config',
  '/logs',
] as const

export type PanelRoutePath = (typeof PANEL_ROUTE_PATHS)[number]

export type PanelRouteTarget =
  | { to: '/config'; search?: { tab?: ConfigTabId } }
  | { to: Exclude<PanelRoutePath, '/config'>; search?: Record<string, string> }

/** 允许公告按钮跳转的面板路由白名单 */
export const ALLOWED_PANEL_ROUTES: ReadonlySet<string> = new Set<string>(PANEL_ROUTE_PATHS)

/** 允许 /config?tab= 跳转的标签页白名单（与配置页定义保持一致） */
export const ALLOWED_CONFIG_TABS = new Set<string>(CONFIG_TAB_IDS)

function hasControlChar(s: string): boolean {
  for (let i = 0; i < s.length; i++) {
    const code = s.charCodeAt(i)
    if (code < 0x20 || code === 0x7f) return true
  }
  return false
}

function hasUnsafeRouteChar(s: string): boolean {
  for (let i = 0; i < s.length; i++) {
    const code = s.charCodeAt(i)
    if (code <= 0x20 || code === 0x7f || code === 0x5c || code === 0x23) return true
  }
  return /\s/.test(s)
}

function readSessionStored(key: string): string | null {
  try {
    return sessionStorage.getItem(key)
  } catch {
    return null
  }
}

function writeSessionStored(key: string, value: string) {
  try {
    sessionStorage.setItem(key, value)
  } catch {
    // 拿不到 sessionStorage：只在当前内存态生效
  }
}

/** 仅保留非空白且长度合法的字符串，去重（保留最后一次出现的位置）并截取最近 MAX_STORED_ANNOUNCEMENTS 条 */
function normalizeKeyList(values: readonly unknown[]): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (let i = values.length - 1; i >= 0; i--) {
    const v = values[i]
    if (typeof v !== 'string' || !v.trim() || v.length > MAX_ANNOUNCEMENT_KEY_LEN || seen.has(v)) continue
    seen.add(v)
    out.push(v)
  }
  out.reverse()
  return out.length > MAX_STORED_ANNOUNCEMENTS ? out.slice(-MAX_STORED_ANNOUNCEMENTS) : out
}

function parseKeyList(raw: string | null): string[] {
  if (!raw) return []
  try {
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    return normalizeKeyList(parsed)
  } catch {
    return []
  }
}

/** 生成公告的去重标识：修订号变化后视为新公告重新提醒，非正数修订号按 1 处理 */
export function announcementKey(item: Pick<AnnouncementItem, 'id' | 'revision'>): string {
  const rev = item.revision > 0 ? item.revision : 1
  return `${item.id}@${rev}`
}

/** 读取本浏览器已读公告标识列表 */
export function readAnnouncementKeys(): string[] {
  return parseKeyList(readStored(READ_ANNOUNCEMENTS_KEY))
}

/** 标记单条公告为已读并持久化；若已位于列表末尾则跳过重复写入 */
export function markAnnouncementRead(key: string): string[] {
  const current = readAnnouncementKeys()
  if (current.length > 0 && current[current.length - 1] === key) return current
  const next = normalizeKeyList([...current, key])
  writeStored(READ_ANNOUNCEMENTS_KEY, JSON.stringify(next))
  return next
}

/** 批量标记公告为已读并持久化；空数组不触发写入 */
export function markAnnouncementsRead(keys: readonly string[]): string[] {
  const current = readAnnouncementKeys()
  if (keys.length === 0) return current
  const next = normalizeKeyList([...current, ...keys])
  writeStored(READ_ANNOUNCEMENTS_KEY, JSON.stringify(next))
  return next
}

/** 读取当前会话已暂关的紧急公告标识列表 */
export function readSessionDismissedKeys(): string[] {
  return parseKeyList(readSessionStored(SESSION_DISMISSED_ANNOUNCEMENTS_KEY))
}

/** 仅在当前会话暂关单条紧急公告并持久化，返回更新后的列表 */
export function dismissAnnouncementForSession(key: string): string[] {
  const next = normalizeKeyList([...readSessionDismissedKeys(), key])
  writeSessionStored(SESSION_DISMISSED_ANNOUNCEMENTS_KEY, JSON.stringify(next))
  return next
}

/**
 * 选出本次应当自动弹出的公告：
 * - 普通公告（!urgent）：未读即弹出
 * - 紧急公告（urgent === true）：未读且当前会话未暂关才弹出
 */
export function pickAutoAnnouncements(
  items: readonly AnnouncementItem[] | null | undefined,
  readKeys: readonly string[],
  sessionDismissedKeys: readonly string[],
): AnnouncementItem[] {
  if (!items?.length) return []
  const readSet = new Set(readKeys)
  const sessionSet = new Set(sessionDismissedKeys)
  return items.filter((item) => {
    const key = announcementKey(item)
    if (readSet.has(key)) return false
    if (item.urgent === true && sessionSet.has(key)) return false
    return true
  })
}

/** 选出所有未读公告 */
export function getUnreadAnnouncements(
  items: readonly AnnouncementItem[] | null | undefined,
  readKeys: readonly string[],
): AnnouncementItem[] {
  if (!items?.length) return []
  const readSet = new Set(readKeys)
  return items.filter((item) => !readSet.has(announcementKey(item)))
}

const LEVEL_RANK: Record<AnnouncementLevel, number> = {
  info: 1,
  warning: 2,
  danger: 3,
}

/** 返回一组公告中的最高级别（danger > warning > info），空列表返回 null */
export function highestAnnouncementLevel(items: readonly AnnouncementItem[]): AnnouncementLevel | null {
  let highest: AnnouncementLevel | null = null
  for (const item of items) {
    if (!highest || LEVEL_RANK[item.level] > LEVEL_RANK[highest]) {
      highest = item.level
    }
  }
  return highest
}

/** 公告拉取来源的展示文案 */
export function announcementSourceLabel(source?: string): string {
  const s = source?.trim()
  if (!s) return '—'
  if (s === 'github') return 'GitHub'
  if (s === 'jsdelivr') return 'jsDelivr 镜像'
  return s
}

/** 校验外部链接：仅允许无控制字符、无反斜杠、无 userinfo 且带主机名的 https URL */
export function safeHttpsUrl(href?: string): string | null {
  if (!href || typeof href !== 'string') return null
  if (hasControlChar(href)) return null
  const trimmed = href.trim()
  if (!trimmed || trimmed.includes('\\')) return null
  if (!/^https:\/\/[^/]/i.test(trimmed)) return null
  try {
    const url = new URL(trimmed)
    if (url.protocol !== 'https:' || url.hostname.length === 0) return null
    if (url.username || url.password) return null
    return url.href
  } catch {
    return null
  }
}

/** 校验面板内跳转路由，防止开放重定向、非法路径、重复参数或无效配置标签页 */
export function safePanelRoute(target?: string): PanelRouteTarget | null {
  if (!target || typeof target !== 'string') return null
  if (hasControlChar(target)) return null
  const trimmed = target.trim()
  if (!trimmed.startsWith('/') || trimmed.startsWith('//')) return null
  if (hasUnsafeRouteChar(trimmed)) return null

  const qIndex = trimmed.indexOf('?')
  const rawPath = qIndex === -1 ? trimmed : trimmed.slice(0, qIndex)
  if (!ALLOWED_PANEL_ROUTES.has(rawPath)) return null
  const path = rawPath as PanelRoutePath
  if (qIndex === -1) return path === '/config' ? { to: '/config' } : { to: path }

  const params = new URLSearchParams(trimmed.slice(qIndex + 1))
  if (path === '/config') {
    if (params.getAll('tab').length > 1) return null
    const rawTab = params.get('tab')
    if (rawTab !== null) {
      if (!rawTab.trim() || !ALLOWED_CONFIG_TABS.has(rawTab)) return null
      return { to: '/config', search: { tab: rawTab as ConfigTabId } }
    }
    return { to: '/config' }
  }

  const search: Record<string, string> = {}
  for (const [k, v] of params.entries()) {
    if (!k.trim()) continue
    if (k === '__proto__' || k === 'constructor' || k === 'prototype') continue
    if (!v.trim()) continue
    search[k] = v
  }
  return Object.keys(search).length > 0 ? { to: path, search } : { to: path }
}

export type MdInline =
  | { kind: 'text'; text: string }
  | { kind: 'bold'; children: MdInline[] }
  | { kind: 'code'; text: string }
  | { kind: 'link'; text: string; href: string }

export type MdBlock =
  | { kind: 'heading'; level: 2 | 3; children: MdInline[] }
  | { kind: 'paragraph'; children: MdInline[] }
  | { kind: 'list'; ordered: boolean; start?: number; items: MdInline[][] }
  | { kind: 'quote'; children: MdInline[] }
  | { kind: 'code'; lang?: string; code: string }

/** 按 CommonMark 规则查找从 start 开始、以相同数量反引号闭合的行内代码片段 */
function findCodeSpan(text: string, start: number): { openEnd: number; closeStart: number; closeEnd: number } | null {
  let openEnd = start
  while (openEnd < text.length && text[openEnd] === '`') openEnd++
  const tickLen = openEnd - start
  if (tickLen === 0) return null
  let pos = openEnd
  while (pos < text.length) {
    const tickPos = text.indexOf('`', pos)
    if (tickPos === -1) return null
    let runEnd = tickPos
    while (runEnd < text.length && text[runEnd] === '`') runEnd++
    if (runEnd - tickPos === tickLen) {
      return { openEnd, closeStart: tickPos, closeEnd: runEnd }
    }
    pos = runEnd
  }
  return null
}

/** 查找闭合的 `**`，扫描时跳过反引号代码片段 */
function findClosingBold(text: string, start: number): number {
  let j = start
  while (j < text.length) {
    const c = text[j]
    if (c === '`') {
      const span = findCodeSpan(text, j)
      if (span) {
        j = span.closeEnd
        continue
      }
      while (j < text.length && text[j] === '`') j++
      continue
    }
    if (c === '*' && text[j + 1] === '*') {
      return j
    }
    j++
  }
  return -1
}

/**
 * 解析行内 Markdown：支持行内代码（变长反引号）、嵌套加粗与安全 https 链接。
 * 非 https 链接会被降级为纯文本，避免 javascript:/http:/data: 等协议注入。
 */
export function parseMarkdownInlines(text: string, depth = 0): MdInline[] {
  if (!text) return []
  if (depth > MAX_MD_INLINE_DEPTH) return [{ kind: 'text', text }]

  const out: MdInline[] = []
  let buf = ''
  const flush = () => {
    if (buf) {
      out.push({ kind: 'text', text: buf })
      buf = ''
    }
  }

  let i = 0
  while (i < text.length) {
    const ch = text[i]

    if (ch === '`') {
      const span = findCodeSpan(text, i)
      if (span) {
        let code = text.slice(span.openEnd, span.closeStart)
        if (code.length >= 2 && code.startsWith(' ') && code.endsWith(' ') && /[^ ]/.test(code)) {
          code = code.slice(1, -1)
        }
        flush()
        out.push({ kind: 'code', text: code })
        i = span.closeEnd
        continue
      }
      let openEnd = i
      while (openEnd < text.length && text[openEnd] === '`') openEnd++
      buf += text.slice(i, openEnd)
      i = openEnd
      continue
    }

    if (ch === '*' && text[i + 1] === '*') {
      const end = findClosingBold(text, i + 2)
      if (end > i + 2) {
        flush()
        out.push({ kind: 'bold', children: parseMarkdownInlines(text.slice(i + 2, end), depth + 1) })
        i = end + 2
        continue
      }
    }

    if (ch === '[') {
      const closeBracket = text.indexOf(']', i + 1)
      if (closeBracket > i + 1 && text[closeBracket + 1] === '(') {
        const label = text.slice(i + 1, closeBracket)
        if (!label.includes('[') && !label.includes('\n')) {
          const urlStart = closeBracket + 2
          const urlLimit = Math.min(text.length, urlStart + MAX_MD_URL_LEN)
          let parenDepth = 0
          let closeParen = -1
          for (let j = urlStart; j < urlLimit; j++) {
            const code = text.charCodeAt(j)
            if (code <= 0x20 || code === 0x7f) break
            if (code === 0x28 /* ( */) parenDepth++
            else if (code === 0x29 /* ) */) {
              if (parenDepth === 0) {
                closeParen = j
                break
              }
              parenDepth--
            }
          }
          if (closeParen > urlStart) {
            const rawUrl = text.slice(urlStart, closeParen)
            flush()
            const href = safeHttpsUrl(rawUrl)
            out.push(href ? { kind: 'link', text: label, href } : { kind: 'text', text: label })
            i = closeParen + 1
            continue
          }
        }
      }
    }

    buf += ch
    i++
  }

  flush()
  return out
}

const FENCE_OPEN_RE = /^ {0,3}(`{3,}|~{3,})(.*)$/
const FENCE_CLOSE_RE = /^ {0,3}(`{3,}|~{3,})\s*$/
const HEADING_RE = /^(#{1,6})\s+(.+)$/
const QUOTE_RE = /^>\s?(.*)$/
const UL_ITEM_RE = /^[-*]\s+(.+)$/
const OL_ITEM_RE = /^(\d+)\.\s+(.+)$/

function parseFenceOpen(line: string): { char: string; len: number; lang?: string } | null {
  const m = FENCE_OPEN_RE.exec(line)
  if (!m) return null
  const marker = m[1]
  const info = m[2]
  const char = marker[0]
  // CommonMark：反引号围栏的 info string 不能包含反引号
  if (char === '`' && info.includes('`')) return null
  const lang = info.trim() || undefined
  return { char, len: marker.length, lang }
}

function isFenceClose(line: string, char: string, openLen: number): boolean {
  const m = FENCE_CLOSE_RE.exec(line)
  return Boolean(m && m[1][0] === char && m[1].length >= openLen)
}

function isBlockStart(line: string): boolean {
  return (
    parseFenceOpen(line) !== null ||
    HEADING_RE.test(line) ||
    QUOTE_RE.test(line) ||
    UL_ITEM_RE.test(line) ||
    OL_ITEM_RE.test(line)
  )
}

/** 解析受限 Markdown 文本为块级 AST（支持围栏代码块、标题、引用、无序/有序列表与段落） */
export function parseMarkdownBlocks(md: string): MdBlock[] {
  if (!md) return []
  const lines = md.replace(/\r\n?/g, '\n').split('\n')
  const blocks: MdBlock[] = []

  let i = 0
  while (i < lines.length) {
    const line = lines[i]
    if (/^\s*$/.test(line)) {
      i++
      continue
    }

    const fence = parseFenceOpen(line)
    if (fence) {
      const codeLines: string[] = []
      i++
      while (i < lines.length && !isFenceClose(lines[i], fence.char, fence.len)) {
        codeLines.push(lines[i])
        i++
      }
      if (i < lines.length && isFenceClose(lines[i], fence.char, fence.len)) i++
      blocks.push(
        fence.lang
          ? { kind: 'code', lang: fence.lang, code: codeLines.join('\n') }
          : { kind: 'code', code: codeLines.join('\n') },
      )
      continue
    }

    const headingMatch = HEADING_RE.exec(line)
    if (headingMatch) {
      const level: 2 | 3 = headingMatch[1].length >= 3 ? 3 : 2
      blocks.push({ kind: 'heading', level, children: parseMarkdownInlines(headingMatch[2].trim()) })
      i++
      continue
    }

    if (QUOTE_RE.test(line)) {
      const quoteLines: string[] = []
      while (i < lines.length) {
        const m = QUOTE_RE.exec(lines[i])
        if (!m) break
        quoteLines.push(m[1])
        i++
      }
      blocks.push({ kind: 'quote', children: parseMarkdownInlines(quoteLines.join('\n')) })
      continue
    }

    if (UL_ITEM_RE.test(line)) {
      const items: MdInline[][] = []
      while (i < lines.length) {
        const m = UL_ITEM_RE.exec(lines[i])
        if (!m) break
        items.push(parseMarkdownInlines(m[1].trim()))
        i++
      }
      blocks.push({ kind: 'list', ordered: false, items })
      continue
    }

    const firstOl = OL_ITEM_RE.exec(line)
    if (firstOl) {
      const start = Number.parseInt(firstOl[1], 10)
      const items: MdInline[][] = []
      while (i < lines.length) {
        const m = OL_ITEM_RE.exec(lines[i])
        if (!m) break
        items.push(parseMarkdownInlines(m[2].trim()))
        i++
      }
      blocks.push(start !== 1 ? { kind: 'list', ordered: true, start, items } : { kind: 'list', ordered: true, items })
      continue
    }

    const paraLines: string[] = []
    while (i < lines.length && !/^\s*$/.test(lines[i]) && !isBlockStart(lines[i])) {
      paraLines.push(lines[i])
      i++
    }
    blocks.push({ kind: 'paragraph', children: parseMarkdownInlines(paraLines.join('\n')) })
  }

  return blocks
}
