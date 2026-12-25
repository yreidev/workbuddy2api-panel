// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 请求指标（/panel/api/request_metrics、request_logs）的展示口径，与上游旧面板一致（见 requests.test.ts）。
import { fmtMs, fmtRate, fmtTok } from './format'
import type { RequestEvent } from './types'
import { chargeText } from './billing'

export const OUTCOME_LABEL: Record<string, string> = {
  success: '成功', http_error: 'HTTP 错误', stream_error: '流错误', interrupted: '中断', ledger_pending: '上游已完成，账本待补写',
}

/** 结果的级别：HTTP 错误、流错误算错误，中断算警告 */
export function outcomeLevel(outcome: string): 'error' | 'warn' | 'ok' {
  if (outcome === 'http_error' || outcome === 'stream_error' || outcome === 'ledger_pending') return 'error'
  if (outcome === 'interrupted') return 'warn'
  return 'ok'
}

export function requestTokens(e: RequestEvent): number | undefined {
  if (e.target && !e.target.startsWith('workbuddy:') && !e.tokens_known) return undefined
  return Number(e.total_tokens || 0) || Number(e.prompt_tokens || 0) + Number(e.completion_tokens || 0)
}

/** 积分：上游明确返回了才显示（没返回不等于扣了 0）。返回了 0 时后端省略 credit 字段（omitempty），按 0 显示 */
export function requestCredit(e: RequestEvent): string {
  if (!e.credit_known) return 'credit —'
  const v = Number(e.credit ?? 0)
  const unit = e.credit_unit || (e.target && !e.target.startsWith('workbuddy:') ? 'credits' : 'credit')
  return Number.isFinite(v) && v >= 0 ? chargeText(v) + ' ' + unit : unit + ' —'
}

/** 桌面表「积分」列的单元格文案：WorkBuddy 省掉末尾单数 credit，其他平台保留原单位（如 0.5 credits） */
export function requestCreditCell(e: RequestEvent): string {
  if (!e.credit_known) return '—'
  return requestCredit(e).replace(/ credit$/, '')
}

/** 缓存命中率 = 命中 / (命中 + 未命中)，百分数；上游没返回这一项时为 null */
export function cacheRate(hit?: number | null, miss?: number | null): number | null {
  const h = Number(hit || 0), total = h + Number(miss || 0)
  return total ? h / total * 100 : null
}

/** 缓存命中率文案：98.1%；没有样本时 — */
export function cacheRateText(hit?: number | null, miss?: number | null): string {
  const r = cacheRate(hit, miss)
  return r == null ? '—' : String(Math.round(r * 10) / 10) + '%'
}

/** 命中率的健康度：≥90% 好 / 80–90% 一般 / <80% 差（低命中意味着费用成倍放大） */
export function cacheLevel(rate: number): 'ok' | 'warn' | 'error' {
  return rate >= 90 ? 'ok' : rate >= 80 ? 'warn' : 'error'
}

/** 首字耗时（TTFB，毫秒）：只对流式请求首帧到达时观测得到；没有观测返回 undefined */
export function requestTTFB(e: RequestEvent): number | undefined {
  const v = Number(e.ttfb_ms || 0)
  return v > 0 ? v : undefined
}

/**
 * 吐字速率（tok/s），与网关流水行 / 用量页的 tokensPerSecond 同口径：
 * completion_tokens ÷ 生成耗时；生成耗时 = 总耗时 − 首字耗时（首字有观测且剩余 ≥ 200ms 时），
 * 其余退回端到端耗时。缺 token 或缺耗时返回 undefined。
 */
export function requestSpeed(e: RequestEvent): number | undefined {
  const tokens = Number(e.completion_tokens || 0)
  const total = Number(e.duration_ms || 0)
  if (tokens <= 0 || total <= 0) return undefined
  const ttfb = Number(e.ttfb_ms || 0)
  const gen = ttfb > 0 && total - ttfb >= 200 ? total - ttfb : total
  return tokens / (gen / 1000)
}

/** 一行文字摘要（屏幕阅读器与悬停提示用；表格按列展示同样的内容） */
export function requestLogText(e: RequestEvent): string {
  const when = e.time ? new Date(e.time).toLocaleTimeString('zh-CN', { hour12: false }) : '—'
  const cache = cacheRateText(e.cache_hit_tokens, e.cache_miss_tokens)
  return [
    when,
    String(e.status || '—') + ' ' + (OUTCOME_LABEL[e.outcome] || e.outcome || '—'),
    e.error ? '原因 ' + e.error : '',
    e.model || '—',
    e.account || e.account_id || '—',
    e.proxy ? '代理 ' + e.proxy : '',
    e.api_key ? '密钥 ' + e.api_key : '',
    e.client_ip || '—',
    e.user_agent || '—',
    fmtMs(e.duration_ms),
    requestTTFB(e) == null ? '' : '首字 ' + fmtMs(requestTTFB(e)),
    requestSpeed(e) == null ? '' : fmtRate(requestSpeed(e)),
    requestTokens(e) == null ? 'token 未知' : fmtTok(requestTokens(e)) + ' tok',
    requestCredit(e),
    cache === '—' ? '' : '命中 ' + cache,
    e.request_id || '—',
  ].filter(Boolean).join(' | ')
}

export interface RequestFilter {
  /** 对 IP / UA / 模型 / 账号 / 密钥 / 失败原因 / 请求 ID 做包含匹配，空格分词后逐个 AND */
  q: string
  /** 结果精确匹配，空 = 不筛 */
  outcome: string
}

/**
 * 请求记录筛选：只在已拉取的条目上做，不发新请求。account 是账号现在的显示名（记录里存的是当时的昵称，
 * 换成备注后的名字也要搜得到）。
 */
export function matchRequest(e: RequestEvent, f: RequestFilter, account = ''): boolean {
  if (f.outcome && e.outcome !== f.outcome) return false
  const kws = f.q.toLowerCase().split(/\s+/).filter(Boolean)
  if (!kws.length) return true
  const text = [e.client_ip, e.user_agent, e.model, e.account, e.account_id, account, e.proxy, e.api_key, e.error, e.request_id].filter(Boolean).join(' ').toLowerCase()
  return kws.every((kw) => text.includes(kw))
}
