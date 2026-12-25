// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 从上游 internal/panel/frontend_test.go 的 TestAppJSRequestLogFormatting / TestAppJSRequestMatch 平移（期望值原样保留）。
import { describe, expect, it } from 'vitest'
import { cacheLevel, cacheRateText, matchRequest, outcomeLevel, requestCredit, requestCreditCell, requestLogText, requestSpeed, requestTokens, requestTTFB, type RequestFilter } from './requests'
import type { RequestEvent } from './types'

describe('请求指标', () => {
  it('新平台缺 token 显示未知，明确的零和旧 WorkBuddy 记录保持原语义', () => {
    const event = { target: 'qoder:cn', total_tokens: 0 } as RequestEvent
    expect(requestTokens(event)).toBeUndefined()
    expect(requestTokens({ ...event, tokens_known: true })).toBe(0)
    expect(requestTokens({ ...event, target: undefined })).toBe(0)
    expect(requestLogText(event)).toContain('token 未知')
  })
  it('摘要行紧凑可读，带调用来源与缓存命中；来源缺失时以 — 兜底', () => {
    const time = new Date(2026, 8, 28, 14, 5, 6).toISOString()
    const good: RequestEvent = {
      time, status: 200, ok: true, outcome: 'success', path: '/v1/chat/completions', model: 'glm-5.3', account: '账号(uid8)',
      duration_ms: 1250, total_tokens: 2300, credit_known: true, credit: 0.12, request_id: 'req-1',
      client_ip: '203.0.113.7', user_agent: 'python-requests/2.31.0',
    }
    const noSource: RequestEvent = { ...good, request_id: 'req-3', client_ip: '', user_agent: '' }
    const cached: RequestEvent = { ...good, request_id: 'req-2', cache_hit_tokens: 2257, cache_miss_tokens: 43 }
    const keyed: RequestEvent = { ...good, request_id: 'req-4', api_key: '张三' }
    expect(requestLogText(good)).toBe('14:05:06 | 200 成功 | glm-5.3 | 账号(uid8) | 203.0.113.7 | python-requests/2.31.0 | 1.25s | 2.3k tok | 0.12 credit | req-1')
    expect(requestLogText(noSource)).toBe('14:05:06 | 200 成功 | glm-5.3 | 账号(uid8) | — | — | 1.25s | 2.3k tok | 0.12 credit | req-3')
    expect(requestLogText(cached)).toBe('14:05:06 | 200 成功 | glm-5.3 | 账号(uid8) | 203.0.113.7 | python-requests/2.31.0 | 1.25s | 2.3k tok | 0.12 credit | 命中 98.1% | req-2')
    expect(requestLogText({ ...good, status: 400, ok: false, outcome: 'http_error', error: 'prompt is too long' }))
      .toBe('14:05:06 | 400 HTTP 错误 | 原因 prompt is too long | glm-5.3 | 账号(uid8) | 203.0.113.7 | python-requests/2.31.0 | 1.25s | 2.3k tok | 0.12 credit | req-1')
    expect(requestLogText(keyed)).toBe('14:05:06 | 200 成功 | glm-5.3 | 账号(uid8) | 密钥 张三 | 203.0.113.7 | python-requests/2.31.0 | 1.25s | 2.3k tok | 0.12 credit | req-4')
    expect(requestLogText({ ...keyed, proxy: '香港1' }))
      .toBe('14:05:06 | 200 成功 | glm-5.3 | 账号(uid8) | 代理 香港1 | 密钥 张三 | 203.0.113.7 | python-requests/2.31.0 | 1.25s | 2.3k tok | 0.12 credit | req-4')
    expect(outcomeLevel('success')).toBe('ok')
    expect(outcomeLevel('http_error')).toBe('error')
    expect(outcomeLevel('ledger_pending')).toBe('error')
    expect(requestLogText({ ...good, ok: false, outcome: 'ledger_pending' })).toContain('上游已完成，账本待补写')
    expect(outcomeLevel('interrupted')).toBe('warn')
  })

  it('没返回积分时不显示成 0', () => {
    const e: RequestEvent = { time: '', request_id: '', path: '', status: 200, ok: true, outcome: 'success', duration_ms: 0, prompt_tokens: 3, completion_tokens: 4, credit_known: false }
    expect(requestLogText(e)).toBe('— | 200 成功 | — | — | — | — | — | 7 tok | credit — | —')
    // 扣了 0 积分：后端 omitempty 省掉 credit 字段，但 credit_known 为真
    expect(requestCredit({ ...e, credit_known: true })).toBe('0 credit')
    expect(requestCreditCell(e)).toBe('—')
    expect(requestCreditCell({ ...e, credit_known: true, credit: 0.12 })).toBe('0.12')
    expect(requestCreditCell({ ...e, target: 'qoder:cn', credit_known: true, credit_unit: 'credits', credit: 0.5 })).toBe('0.5 credits')
    expect(requestCreditCell({ ...e, target: 'traework:cn', credit_known: true, credit: 0.00025 })).toBe('0.00025 credits')
  })

  it('缓存命中率：没有样本显示 —，按 90% / 80% 分级', () => {
    expect(cacheRateText(0, 0)).toBe('—')
    expect(cacheRateText(9, 1)).toBe('90%')
    expect([cacheLevel(95), cacheLevel(85), cacheLevel(50)]).toEqual(['ok', 'warn', 'error'])
  })

  it('筛选：IP / UA / 模型 / 账号 / 代理 / 密钥 / 失败原因 / 请求 ID 包含匹配（空格分词 AND），结果精确匹配', () => {
    const base = { outcome: 'success', client_ip: '203.0.113.7', user_agent: 'python-requests/2.31.0', model: 'cn:glm-5.3', account: '示例(uid8)', proxy: '香港1', api_key: '张三', request_id: 'req-1' } as RequestEvent
    const other = { outcome: 'http_error', client_ip: '198.51.100.4', user_agent: 'Mozilla/5.0 Chrome/120', model: 'global:hy3', account: '甲(uid9)', error: 'Prompt too long: 200000 tokens', request_id: 'req-2' } as RequestEvent
    const pick = (f: RequestFilter) => [base, other].filter((e) => matchRequest(e, f)).map((e) => e.request_id)
    expect(pick({ q: '', outcome: '' })).toEqual(['req-1', 'req-2'])
    expect(pick({ q: '203.0.113', outcome: '' })).toEqual(['req-1'])
    expect(pick({ q: 'chrome/120', outcome: '' })).toEqual(['req-2'])
    expect(pick({ q: 'glm', outcome: '' })).toEqual(['req-1'])
    expect(pick({ q: '张三', outcome: '' })).toEqual(['req-1'])
    expect(pick({ q: '香港', outcome: '' })).toEqual(['req-1'])
    // q 不匹配结果（结果有独立的下拉）
    expect(pick({ q: 'glm success', outcome: '' })).toEqual([])
    expect(pick({ q: 'glm chrome', outcome: '' })).toEqual([])
    expect(pick({ q: '', outcome: 'http_error' })).toEqual(['req-2'])
    expect(pick({ q: '198.51', outcome: 'http_error' })).toEqual(['req-2'])
    expect(pick({ q: 'prompt too', outcome: '' })).toEqual(['req-2'])
    // 账号现在的显示名（换成了备注）也能搜到，记录里的旧昵称与平台 account_id 照样能搜
    expect([base, other].filter((e) => matchRequest(e, { q: '主力', outcome: '' }, e === base ? '主力(uid8)' : '')).map((e) => e.request_id)).toEqual(['req-1'])
    expect(matchRequest(base, { q: '示例', outcome: '' }, '主力(uid8)')).toBe(true)
    const providerEvent = { ...base, account: '', account_id: 'qoder-cn-42', target: 'qoder:cn' } as RequestEvent
    expect(requestLogText(providerEvent)).toContain('| qoder-cn-42 |')
    expect(matchRequest(providerEvent, { q: 'qoder-cn-42', outcome: '' })).toBe(true)
  })

  it('首字耗时（TTFB）与吐字速率（tok/s）：按网关 tokensPerSecond 同口径计算并带进摘要行', () => {
    const e: RequestEvent = {
      time: '', request_id: 'req-9', path: '/v1/chat/completions', status: 200, ok: true, outcome: 'success',
      duration_ms: 1250, ttfb_ms: 250, completion_tokens: 100, credit_known: false,
    }
    expect(requestTTFB(e)).toBe(250)
    expect(requestTTFB({ ...e, ttfb_ms: undefined })).toBeUndefined()
    // 生成耗时 = 1250 − 250 = 1000ms → 100 tok/s
    expect(requestSpeed(e)).toBeCloseTo(100)
    // 首字占比过大（扣除后不足 200ms）→ 退回端到端耗时：100 / 1.25s = 80 tok/s
    expect(requestSpeed({ ...e, ttfb_ms: 1100 })).toBeCloseTo(80)
    // 没观测到 TTFB → 端到端：100 / 1.25s
    expect(requestSpeed({ ...e, ttfb_ms: undefined })).toBeCloseTo(80)
    // 缺 completion_tokens 或缺耗时 → 不出速率
    expect(requestSpeed({ ...e, completion_tokens: 0 })).toBeUndefined()
    expect(requestSpeed({ ...e, duration_ms: 0 })).toBeUndefined()
    expect(requestLogText(e)).toContain('| 1.25s | 首字 250ms | 100.0 tok/s | 100 tok |')
    // 没有 ttfb/tok/s 的旧记录摘要保持原样（不出现空段）
    const plain = requestLogText({ ...e, ttfb_ms: undefined, completion_tokens: 0, total_tokens: 2000 })
    expect(plain).toContain('| 1.25s | 2.0k tok |')
    expect(plain).not.toContain('首字')
    expect(plain).not.toContain('tok/s')
  })
})
