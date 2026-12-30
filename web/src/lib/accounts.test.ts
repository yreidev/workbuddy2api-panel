// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { describe, expect, it } from 'vitest'
import {
  accountHealth, accountName, activeRateLimits, batchLivenessModels, batchParam, batchSummary, blockedLabel, cardSortKey, checkinNotice, creditPercent, creditsText, cstDay, filterAccounts, groupLine, isFrozen, isSessionExpired,
  livenessModels, livenessSummary, MANUAL_DISABLE_REASON, MAX_PRIORITY, MIN_PRIORITY, namesOf, NO_GROUP, normalizeRaccoonCredentialInput, normalizeTraeDeviceIdInput, notesOf, parseCardSort, poolCredits,
  providerCheckinDoneToday, providerCheckinSummary, raccoonMobileRewardDone, rateLimitInfo, relabel, sortAccounts, summarizeAccountStates, summarizeWorkBuddyByRealm,
  supportsProviderCheckin, supportsRaccoonMobileReward,
} from './accounts'
import { adaptivePoolPollMs } from './queries'
import { paginate } from './pagination'
import type { Account, Model } from './types'

const base: Account = {
  uid: 'u1', credits: 50, cooling: false, disabled: false, consecutive_fails: 0, in_flight: 0, breaker_fails: 0,
}
const now = Date.parse('2026-09-28T12:00:00Z')
const iso = (ms: number) => new Date(ms).toISOString()

describe('checkinNotice', () => {
  it('签到和余额刷新分别判断，查到余额也不能把失败当成成功', () => {
    expect(checkinNotice({ checkin_done: false, credits: 25, checkin_message: '活动未开启' }))
      .toEqual({ level: 'danger', text: '签到失败：活动未开启' })
    expect(checkinNotice({ checkin_done: true, credits: 0, credits_total: 200 }))
      .toEqual({ level: 'success', text: '签到成功，积分 0.00 / 200.00' })
    expect(checkinNotice({ checkin_done: true, checkin_message: '已签' }))
      .toEqual({ level: 'success', text: '今日已签到' })
    expect(checkinNotice({ checkin_done: true, balance_error: '超时' }))
      .toEqual({ level: 'warning', text: '签到成功，刷新余额失败：超时' })
    expect(checkinNotice({ checkin_done: false, checkin_message: '已结束', balance_error: '超时' }))
      .toEqual({ level: 'danger', text: '签到失败：已结束，刷新余额失败：超时' })
  })
})

describe('accountHealth', () => {
  it('禁用优先于冷却', () => {
    expect(accountHealth({ ...base, disabled: true, cool_remaining_sec: 60 }, now).state).toBe('disabled')
  })
  it('零值时间不算冷却', () => {
    expect(accountHealth({ ...base, breaker_until: '0001-01-01T00:00:00Z' }, now)).toEqual({ state: 'ok', coolEnd: null, kind: '可用' })
  })
  it('暂停选号：禁用优先；没冷却时只是暂停，冷却中照样带上冷却截止（按钮据此给「解冻」）', () => {
    expect(accountHealth({ ...base, disabled: true, paused: true }, now).state).toBe('disabled')
    expect(accountHealth({ ...base, paused: true }, now)).toEqual({ state: 'paused', coolEnd: null, kind: '已暂停选号' })
    expect(accountHealth({ ...base, paused: true, cool_remaining_sec: 60 }, now)).toEqual({ state: 'paused', coolEnd: now + 60_000, kind: '限流冷却' })
    expect(isFrozen(accountHealth({ ...base, paused: true }, now))).toBe(false)
    expect(isFrozen(accountHealth({ ...base, paused: true, cool_remaining_sec: 60 }, now))).toBe(true)
    expect(isFrozen(accountHealth({ ...base, disabled: true }, now))).toBe(true)
    expect(isFrozen(accountHealth(base, now))).toBe(false)
  })
  it('被代理拦着：排在禁用、暂停选号之后，冷却之前；冷却中照样带上冷却截止', () => {
    const reason = '等代理：池「国内」里没有可用的空位'
    expect(accountHealth({ ...base, proxy_blocked: reason }, now)).toEqual({ state: 'blocked', coolEnd: null, kind: '等代理', proxy: '等代理' })
    expect(accountHealth({ ...base, proxy_blocked: reason, cool_remaining_sec: 60 }, now))
      .toEqual({ state: 'blocked', coolEnd: now + 60_000, kind: '限流冷却', proxy: '等代理' })
    expect(accountHealth({ ...base, proxy_blocked: reason, paused: true }, now)).toEqual({ state: 'paused', coolEnd: null, kind: '已暂停选号', proxy: '等代理' })
    expect(accountHealth({ ...base, proxy_blocked: reason, disabled: true }, now).state).toBe('disabled')
    expect(isFrozen(accountHealth({ ...base, proxy_blocked: reason }, now))).toBe(false)
  })
  it('代理拦截原因归成短说明（文案同 internal/proxies 的 gateLocked）', () => {
    expect(blockedLabel('没绑代理（开着「只许走号的代理」）')).toBe('没绑代理')
    expect(blockedLabel('等代理：池「国内」里没有可用的空位')).toBe('等代理')
    expect(blockedLabel('代理「甲」已到期')).toBe('代理到期')
    expect(blockedLabel('代理「已到期」连不上（11-01 09:30 起）')).toBe('代理不通')
    expect(blockedLabel('别的原因')).toBe('因代理暂停')
  })
  it('取三种冷却里最晚的截止时刻，并按来源命名', () => {
    expect(accountHealth({ ...base, cool_remaining_sec: 60 }, now)).toEqual({ state: 'cooling', coolEnd: now + 60_000, kind: '限流冷却' })
    expect(accountHealth({ ...base, cool_remaining_sec: 60, cool_kind: 'hard_credit' }, now).kind).toBe('积分冷却')
    expect(accountHealth({ ...base, cool_remaining_sec: 60, cool_kind: 'restriction_wave' }, now).kind).toBe('风控暂停')
    expect(accountHealth({ ...base, cool_remaining_sec: 60, breaker_until: iso(now + 120_000) }, now).kind).toBe('熔断')
    expect(accountHealth({ ...base, cool_remaining_sec: 60, degrade_until: iso(now + 90_000) }, now).kind).toBe('连败降权')
  })
})

describe('账号表辅助', () => {
  it('限额台账原样展示后端返回的条目，只去掉缺模型名的', () => {
    const a = { ...base, rate_limited_models: [{ model: '' }, { model: 'y', until: iso(now + 1000) }, { model: 'z', kind: 'model_unavailable' }] }
    expect(activeRateLimits(a).map((m) => m.model)).toEqual(['y', 'z'])
  })
  it('积分百分比：有总额用总额，没有按池内最高并钳制在 0–100', () => {
    expect(creditPercent({ ...base, credits: 25, credits_total: 100 }, 999)).toBe(25)
    expect(creditPercent({ ...base, credits: 25 }, 50)).toBe(50)
    expect(creditPercent({ ...base, credits: 500, disabled: true }, 50)).toBe(100)
    expect(creditPercent({ ...base, credits: -10 }, 50)).toBe(0)
  })
  it('企业版不限量（credits_total=-1）：显示「不限」、进度满，不计入池内合计和最高余额', () => {
    const unlimited = { ...base, uid: 'ent', enterprise: true, credits: 2 ** 40, credits_total: -1 }
    expect(creditPercent(unlimited, 50)).toBe(100)
    expect(creditsText(unlimited.credits, unlimited.credits_total)).toBe('不限')
    expect(creditsText(120, 500)).toBe('120.00 / 500.00')
    expect(creditsText(120, 0)).toBe('120.00')
    expect(creditsText(null, undefined)).toBe('—')
    const pool = poolCredits([{ ...base, credits: 30, credits_total: 100 }, { ...base, credits: 80 }, unlimited])
    expect(pool).toEqual({ remain: 110, total: 100, unlimited: 1, max: 80 })
  })
  it('池内积分合计与最高余额排除已禁用账号（含禁用的企业不限量号），保留冷却与暂停选号账号并钳制异常值', () => {
    const disabledNormal = { ...base, uid: 'dis1', disabled: true, credits: 9000, credits_total: 10000 }
    const disabledUnlimited = { ...base, uid: 'dis2', disabled: true, enterprise: true, credits: 2 ** 40, credits_total: -1 }
    const cooling = { ...base, uid: 'cool', cooling: true, cool_remaining_sec: 60, credits: 40, credits_total: 200 }
    const paused = { ...base, uid: 'pause', paused: true, credits: 60, credits_total: 100 }
    expect(poolCredits([disabledNormal, disabledUnlimited, cooling, paused])).toEqual({
      remain: 100, total: 300, unlimited: 0, max: 60,
    })
    expect(poolCredits([disabledNormal, disabledUnlimited])).toEqual({
      remain: 0, total: 0, unlimited: 0, max: 1,
    })
    // 异常空值、负值与 credits_total=0 / 非 -1 负值不拉低合计
    expect(poolCredits([
      { ...base, uid: 'nullc', credits: null, credits_total: undefined },
      { ...base, uid: 'neg', credits: -50, credits_total: -20 },
      { ...base, uid: 'zero', credits: 25, credits_total: 0 },
    ])).toEqual({ remain: 25, total: 0, unlimited: 0, max: 25 })
  })
  it('按状态和关键字筛选、按列排序', () => {
    const list = [
      { ...base, uid: 'aaa', nickname: '甲', credits: 10, err_total: 3 },
      { ...base, uid: 'bbb', nickname: '乙', credits: 30, disabled: true },
      { ...base, uid: 'ccc', credits: 20, cool_remaining_sec: 30 },
    ]
    expect(filterAccounts(list, now, 'cooling', '').map((a) => a.uid)).toEqual(['ccc'])
    // 与后端总览计数同口径（上游 issue #125）：暂停选号单独一栏（哪怕在冷却），又禁用又暂停的算禁用
    const withPaused = [...list, { ...base, uid: 'ddd', paused: true, cool_remaining_sec: 30 }, { ...base, uid: 'eee', paused: true, disabled: true }]
    expect(filterAccounts(withPaused, now, 'disabled', '').map((a) => a.uid)).toEqual(['bbb', 'eee'])
    expect(filterAccounts(withPaused, now, 'paused', '').map((a) => a.uid)).toEqual(['ddd'])
    expect(filterAccounts(withPaused, now, 'cooling', '').map((a) => a.uid)).toEqual(['ccc'])
    // 被代理拦着的号也单独一栏（哪怕在冷却），不算进冷却
    const withBlocked = [...withPaused, { ...base, uid: 'fff', proxy_blocked: '代理「甲」已到期', cool_remaining_sec: 30 }]
    expect(filterAccounts(withBlocked, now, 'blocked', '').map((a) => a.uid)).toEqual(['fff'])
    expect(filterAccounts(withBlocked, now, 'cooling', '').map((a) => a.uid)).toEqual(['ccc'])
    expect(filterAccounts(list, now, 'all', '乙').map((a) => a.uid)).toEqual(['bbb'])
    expect(sortAccounts(list, 'credits', true).map((a) => a.uid)).toEqual(['bbb', 'ccc', 'aaa'])
    expect(sortAccounts(list, null, false)).toBe(list)
  })
  it('备注能搜到，按名称排序时备注优先于昵称', () => {
    const list = [
      { ...base, uid: 'aaa', nickname: '甲', note: '主力' },
      { ...base, uid: 'bbb', nickname: '乙' },
      { ...base, uid: 'ccc', note: 'Backup' },
    ]
    expect(filterAccounts(list, now, 'all', '主力').map((a) => a.uid)).toEqual(['aaa'])
    expect(filterAccounts(list, now, 'all', 'backup').map((a) => a.uid)).toEqual(['ccc'])
    // 按小写后的码位比：backup < 主力（U+4E3B）< 乙（U+4E59）
    expect(sortAccounts(list, 'name', false).map((a) => a.uid)).toEqual(['ccc', 'aaa', 'bbb'])
  })
  it('按分组筛选：全部、没分组的号、某个分组（一个号可以在好几个组里）', () => {
    const list = [
      { ...base, uid: 'aaa', groups: ['g1', 'g2'] },
      { ...base, uid: 'bbb', groups: ['g2'] },
      { ...base, uid: 'ccc' },
      { ...base, uid: 'ddd', groups: [] },
    ]
    expect(filterAccounts(list, now, 'all', '', '').map((a) => a.uid)).toEqual(['aaa', 'bbb', 'ccc', 'ddd'])
    expect(filterAccounts(list, now, 'all', '', NO_GROUP).map((a) => a.uid)).toEqual(['ccc', 'ddd'])
    expect(filterAccounts(list, now, 'all', '', 'g2').map((a) => a.uid)).toEqual(['aaa', 'bbb'])
    expect(filterAccounts(list, now, 'all', '', 'g1').map((a) => a.uid)).toEqual(['aaa'])
  })
  it('分组和优先级一行：查不到名字的分组不列，优先级 0 不写', () => {
    const names: Record<string, string> = { g1: '主力', g2: '备用' }
    const nameOf = (id: string) => names[id]
    expect(groupLine({ groups: ['g1', 'gone', 'g2'], priority: 3 }, nameOf)).toBe('分组 主力、备用 · 优先级 3')
    expect(groupLine({ groups: ['g1'], priority: 0 }, nameOf)).toBe('分组 主力')
    expect(groupLine({ priority: 5 }, nameOf)).toBe('优先级 5')
    expect(groupLine({ groups: ['gone'] }, nameOf)).toBe('')
  })
})

describe('账号显示名', () => {
  it('备注 > 昵称 > UID 前 8 位', () => {
    expect(accountName({ uid: 'u1234567890', nickname: '一号', note: '主力' })).toBe('主力')
    expect(accountName({ uid: 'u1234567890', nickname: '一号', note: '' })).toBe('一号')
    expect(accountName({ uid: 'u1234567890' })).toBe('u1234567')
  })
  it('总览里只收有备注的号', () => {
    const notes = notesOf({ accounts: [{ ...base, uid: 'a', note: '甲' }, { ...base, uid: 'b' }] })
    expect([...notes]).toEqual([['a', '甲']])
    expect(notesOf({ accounts: null }).size).toBe(0)
  })
  it('总览里的备注和昵称（只给 uid 的接口用昵称补上显示名）', () => {
    const n = namesOf({ accounts: [{ ...base, uid: 'a', note: '甲', nickname: '一号' }, { ...base, uid: 'b' }] })
    expect([...n.notes]).toEqual([['a', '甲']])
    expect([...n.nicks]).toEqual([['a', '一号']])
  })
  it('请求记录的标签按 uid8 换成备注，认不出的照原样', () => {
    const notes = new Map([['abcdefgh-1111', '主力'], ['zzzzzzzz-1', '甲'], ['zzzzzzzz-2', '乙']])
    expect(relabel('一号(abcdefgh)', notes)).toBe('主力(abcdefgh)')
    expect(relabel('abcdefgh', notes)).toBe('主力(abcdefgh)')
    // 昵称里自己带括号
    expect(relabel('小(号)(abcdefgh)', notes)).toBe('主力(abcdefgh)')
    expect(relabel('二号(12345678)', notes)).toBe('二号(12345678)')
    // uid8 对上了两个号：不猜
    expect(relabel('某号(zzzzzzzz)', notes)).toBe('某号(zzzzzzzz)')
  })
})

// 从上游 internal/panel/frontend_test.go 的 TestAppJSRateLimitMeta 平移（期望值原样保留）：
// 同时支持上游 reset_at、网关 until 和两者都没有三种形态，以及模型不可用。
describe('卡片排序', () => {
  it('表格排序状态与卡片下拉互转', () => {
    expect(cardSortKey(undefined)).toBe('default')
    expect(cardSortKey({ column: 'credits', direction: 'descending' })).toBe('credits:descending')
    expect(cardSortKey({ column: 'nope', direction: 'descending' })).toBe('default')
    expect(parseCardSort('credits:descending')).toEqual({ column: 'credits', direction: 'descending' })
    expect(parseCardSort('default')).toBeUndefined()
    expect(parseCardSort('credits:sideways')).toBeUndefined()
  })
})

describe('rateLimitInfo', () => {
  const t = (h: number) => new Date(2026, 8, 28, h, 0, 0).getTime()
  const at = t(14)
  it('上游重置时间 + 网关更早重试：两个时刻都写，倒计时跟着网关', () => {
    const r = rateLimitInfo({ model: 'glm-5.3', kind: 'rate_limit', reset_at: new Date(t(16)).toISOString(), until: new Date(t(15)).toISOString() }, at)
    expect(r.detail).toBe('网关 2026-09-28 15:00 起重试（剩余 1时00分） · 上游称 2026-09-28 16:00 恢复')
    expect(r.short).toBe('1时00分后重试')
    expect(r.unavailable).toBe(false)
  })
  it('网关重试时刻已过、上游还没恢复', () => {
    const r = rateLimitInfo({ model: 'glm-5.3', kind: 'rate_limit', reset_at: new Date(t(16)).toISOString(), until: new Date(t(13)).toISOString() }, at)
    expect(r.detail).toBe('网关 2026-09-28 13:00 起重试 · 上游称 2026-09-28 16:00 恢复')
    expect(r.short).toBe('等待重试')
  })
  it('只有上游重置时间', () => {
    const r = rateLimitInfo({ model: 'glm-5.3', kind: 'rate_limit', reset_at: new Date(t(16)).toISOString() }, at)
    expect(r.detail).toBe('2026-09-28 16:00 重置 · 剩余 2时00分')
    expect(r.short).toBe('16:00 重置 · 剩余 2时00分')
  })
  it('模型不可用', () => {
    const r = rateLimitInfo({ model: 'missing', kind: 'model_unavailable', until: new Date(t(15)).toISOString() }, at)
    expect(r.detail).toBe('预计 1时00分 后重试')
    expect(r.short).toBe('不可用 · 1时00分后重试')
    expect(r.unavailable).toBe(true)
    expect(rateLimitInfo({ model: 'missing', kind: 'model_unavailable' }, at).detail).toBe('等待重新探测')
  })
  it('没有任何时间', () => {
    expect(rateLimitInfo({ model: 'glm-5.3', kind: 'rate_limit' }, at).detail).toBe('预计解封时间未知')
  })
  it('只有网关重试时间；Go 零值时间当作没有', () => {
    const r = rateLimitInfo({ model: 'glm-5.3', until: new Date(t(15)).toISOString(), reset_at: '0001-01-01T00:00:00Z' }, at)
    expect(r.detail).toBe('预计 2026-09-28 15:00 恢复（剩余 1时00分）')
  })
})

describe('livenessSummary', () => {
  it('通：带上首字和总耗时，没有的省掉', () => {
    expect(livenessSummary({ at: '', ok: true, ttfb_ms: 1200, duration_ms: 2300 })).toBe('通 · 首字 1.2s · 共 2.3s')
    expect(livenessSummary({ at: '', ok: true, duration_ms: 800 })).toBe('通 · 共 800ms')
    expect(livenessSummary({ at: '', ok: true })).toBe('通')
  })
  it('不通：带上状态码和原因', () => {
    expect(livenessSummary({ at: '', ok: false, status: 429, error: 'rate limited' })).toBe('不通（429）：rate limited')
    expect(livenessSummary({ at: '', ok: false })).toBe('不通')
  })
})

describe('livenessModels', () => {
  const models: Model[] = [
    { id: 'cn:glm-5.2' }, { id: 'cn:claude-x', enterprise_only: true }, { id: 'global:gpt-x' }, { id: 'cn:deepseek-v4' },
  ]
  it('按号的域挑目录、去掉域前缀，保持目录顺序', () => {
    expect(livenessModels(models, {})).toEqual(['glm-5.2', 'deepseek-v4'])
    expect(livenessModels(models, { realm: 'cn' })).toEqual(['glm-5.2', 'deepseek-v4'])
    expect(livenessModels(models, { realm: 'global' })).toEqual(['gpt-x'])
  })
  it('企业专属模型只给企业号', () => {
    expect(livenessModels(models, { realm: 'cn', enterprise: true })).toEqual(['glm-5.2', 'claude-x', 'deepseek-v4'])
  })
  it('自动过滤渠道禁用、对外隐藏、所属分组屏蔽与单号手动屏蔽，保留上游自动拒绝项以便单测恢复', async () => {
    const { isProviderAccountModelBlocked, providerLivenessModels } = await import('./accounts')
    const wbCatalog: Model[] = [
      { id: 'global:gpt-5' },
      { id: 'global:gemini-2.5-pro' },
      { id: 'global:deepseek-v3' },
      { id: 'global:kimi-k3.1-pro' },
      { id: 'global:hidden-m' },
    ]
    const ctx = {
      channelBlocked: ['global:gpt-*'],
      hidden: new Set(['global:hidden-m', 'traework:cn:hidden-t']),
      groups: [{ id: 'g1', blocked_models: ['gemini-*', 'traework:cn:qwen4-*'] }],
    }
    expect(livenessModels(wbCatalog, {
      realm: 'global',
      groups: ['g1'],
      blocked_models: [
        { model: 'deepseek-*', at: '' },
        { model: 'kimi-k3.1-pro', auto: true, reason: '11158', at: '' },
      ],
    }, ctx)).toEqual(['kimi-k3.1-pro'])

    const providerAcc = {
      groups: ['g1'],
      blocked_models: ['traework:cn:glm-*'],
      auto_blocked_models: [{ model: 'traework:cn:kimi-k3.1-pro', reason: '10404' }],
    }
    const providerCatalog = [
      { id: 'qwen4-max', name: 'Qwen4' },
      { id: 'glm-5.4', name: 'GLM' },
      { id: 'hidden-t', name: 'Hidden' },
      { id: 'kimi-k3.1-pro', name: 'Kimi' },
      { id: 'doubao-seed', name: 'Doubao' },
    ]
    expect(providerLivenessModels(providerCatalog, 'traework:cn', providerAcc, ctx).map(([id]) => id)).toEqual([
      'traework:cn:kimi-k3.1-pro',
      'traework:cn:doubao-seed',
    ])
    expect(isProviderAccountModelBlocked('traework:cn:kimi-k3.1-pro', providerAcc, { ...ctx, includeAuto: true })).toBe(true)
    expect(isProviderAccountModelBlocked('traework:cn:doubao-seed', providerAcc, { ...ctx, includeAuto: true })).toBe(false)
  })
})

describe('batchLivenessModels', () => {
  const catalog: Model[] = [
    { id: 'cn:hy4.1-flash' },
    { id: 'cn:deepseek-v4.1-flash' },
    { id: 'cn:claude-ent', enterprise_only: true },
    { id: 'global:deepseek-v4.1-flash' },
    { id: 'global:gpt-5' },
  ]
  it('单域账号只列该域可用模型并过滤渠道禁用与隐藏模型', () => {
    const ctx = { channelBlocked: ['cn:hy4.1-flash'], hidden: new Set<string>() }
    expect(batchLivenessModels(catalog, [{ realm: 'cn' }, { realm: 'cn', enterprise: true }], ctx)).toEqual([
      { id: 'deepseek-v4.1-flash', realms: ['cn'] },
      { id: 'claude-ent', realms: ['cn'] },
    ])
  })
  it('国内外混选时按裸模型名去重并标注各自覆盖的域', () => {
    expect(batchLivenessModels(catalog, [{ realm: 'cn' }, { realm: 'global' }])).toEqual([
      { id: 'hy4.1-flash', realms: ['cn'] },
      { id: 'deepseek-v4.1-flash', realms: ['cn', 'global'] },
      { id: 'gpt-5', realms: ['global'] },
    ])
  })
  it('账号列表为空时回落到全部 WorkBuddy 域目录（仍遵守隐藏和渠道禁用）', () => {
    const ctx = { channelBlocked: ['global:gpt-*'], hidden: new Set(['cn:hy4.1-flash']) }
    expect(batchLivenessModels(catalog, [], ctx)).toEqual([
      { id: 'deepseek-v4.1-flash', realms: ['cn', 'global'] },
    ])
  })
})

describe('batchParam', () => {
  it('要先填参数的批量操作', () => {
    expect(batchParam('block_models')).toBe('models')
    expect(batchParam('unblock_models')).toBe('models')
    expect(batchParam('join_group')).toBe('group')
    expect(batchParam('leave_group')).toBe('group')
    expect(batchParam('priority')).toBe('priority')
    expect(batchParam('credit_floor')).toBe('credit_floor')
    expect(batchParam('sticky_limit')).toBe('sticky_limit')
    expect(batchParam('pause')).toBeNull()
  })
})

describe('batchSummary', () => {
  const nameOf = (uid: string) => ({ u1: '一号', u2: '二号' })[uid] ?? uid
  it('全部成功：一句话，不列号', () => {
    expect(batchSummary('禁用', { ok: 3, failed: [], file_errors: [] }, nameOf)).toEqual({ title: '禁用：3 个已完成', lines: [] })
  })
  it('有失败或凭证文件没删掉：逐个列出是哪个号', () => {
    const r = batchSummary('移除', {
      ok: 1,
      failed: [{ uid: 'gone', error: 'account not found' }],
      file_errors: [{ uid: 'u1', error: 'permission denied' }],
    }, nameOf)
    expect(r).toEqual({
      title: '移除：1 个成功，1 个失败',
      lines: ['gone：account not found', '一号 已移除，但凭证文件没删掉：permission denied'],
    })
  })
})

describe('providerCheckin', () => {
  it('按北京时间切日、仅识别 Trae 国内目标并汇总签到文案', () => {
    const crossUtcDay = Date.parse('2026-12-02T17:30:00Z') // 北京时间 2026-12-03 01:30
    expect(cstDay(crossUtcDay)).toBe('2026-12-03')
    expect(supportsProviderCheckin(['traework:cn'])).toBe(true)
    expect(supportsProviderCheckin(['traecode:cn'])).toBe(true)
    expect(supportsProviderCheckin(['qoder:cn', 'qoder:global'])).toBe(false)

    expect(providerCheckinDoneToday({ checked_at: '2026-12-02T17:30:00Z', day: '2026-12-03', status: 'claimed', credits: 100 }, crossUtcDay)).toBe(true)
    expect(providerCheckinDoneToday({ checked_at: '2026-12-02T10:00:00Z', day: '2026-12-02', status: 'claimed', credits: 100 }, crossUtcDay)).toBe(false)
    expect(providerCheckinDoneToday({ checked_at: '2026-12-02T17:30:00Z', day: '2026-12-03', status: 'failed', message: '401' }, crossUtcDay)).toBe(false)

    expect(providerCheckinSummary({ checked_at: '', status: 'claimed', credits: 100, extra_credits: 50, unit: 'credits' })).toBe('签到成功（+100，额外 +50 credits）')
    expect(providerCheckinSummary({ checked_at: '', status: 'already', credits: 100 })).toBe('今日已签到（+100 credits）')
    expect(providerCheckinSummary({ checked_at: '', status: 'unavailable', message: '官方未开放每日签到' })).toBe('官方未开放每日签到')
    expect(providerCheckinSummary({ checked_at: '', status: 'failed', message: 'HTTP 502' })).toBe('签到失败：HTTP 502')
  })

  it('从纯数字、iCubeAuthInfo 键名与 storage.json 中提取唯一 Trae 数字 did', () => {
    expect(normalizeTraeDeviceIdInput('  7483920192837465  ')).toBe('7483920192837465')
    expect(normalizeTraeDeviceIdInput('"iCubeAuthInfo://icube-dc:7483920192837465"')).toBe('7483920192837465')
    expect(normalizeTraeDeviceIdInput('"iCubeAuthInfo://icube-dc:7483920192837465": "encrypted=="')).toBe('7483920192837465')
    expect(normalizeTraeDeviceIdInput('{"iCubeAuthInfo://icube.cloudide":"enc","iCubeAuthInfo://icube-dc:7483920192837465":"kp"}')).toBe('7483920192837465')
    // 多个不同 did 原样保留交由后端返回冲突报错
    const multi = '{"iCubeAuthInfo://icube-dc:7483920192837465":"1","iCubeAuthInfo://icube-dc:8483920192837466":"2"}'
    expect(normalizeTraeDeviceIdInput(multi)).toBe(multi)
  })
})

describe('商汤小浣熊辅助函数', () => {
  it('识别支持手动移动端领分的账号与已领取状态', () => {
    expect(supportsRaccoonMobileReward(['raccoon:cn'])).toBe(true)
    expect(supportsRaccoonMobileReward(['qoder:cn'])).toBe(false)
    expect(supportsRaccoonMobileReward([])).toBe(false)

    expect(raccoonMobileRewardDone(undefined)).toBe(false)
    expect(raccoonMobileRewardDone({ status: 'failed' })).toBe(false)
    expect(raccoonMobileRewardDone({ status: 'granted' })).toBe(true)
    expect(raccoonMobileRewardDone({ status: 'already_granted' })).toBe(true)
  })

  it('规范化官方 auth.json / desktop-device-identity.json 为网关导入格式', () => {
    const out = normalizeRaccoonCredentialInput({
      access_token: 'acc-1',
      refresh_token: 'ref-1',
      office_identity: 'org-1',
      clientDeviceId: 'dev-uuid-1',
      deviceName: 'box-host',
      os: 'linux',
      osVersion: '6.12.0',
    })
    expect(out.access_token).toBe('acc-1')
    expect(out.refresh_token).toBe('ref-1')
    expect(out.org_code).toBe('org-1')
    expect(out.device_id).toBe('dev-uuid-1')
    expect(out.machine_hostname).toBe('box-host')
    expect(out.machine_os).toBe('linux')
    expect(out.os_version).toBe('6.12.0')

    // office_identity=personal 不映射为 org_code；已有字段不被覆盖；毫秒与字符串 expiresAt 归一化为 Unix 秒
    const personal = normalizeRaccoonCredentialInput({
      access_token: 'acc-2',
      office_identity: 'personal',
      device_id: 'keep-id',
      clientDeviceId: 'other-id',
      expiresAt: 1797251315000,
    })
    expect(personal.org_code).toBeUndefined()
    expect(personal.device_id).toBe('keep-id')
    expect(personal.expires_at).toBe(1797251315)

    const strExp = normalizeRaccoonCredentialInput({
      access_token: 'acc-3',
      expires_at: '1797251315',
    })
    expect(strExp.expires_at).toBe(1797251315)
  })
})

describe('负优先级、优先级排序与分域统计 / 分页辅助', () => {
  it('支持 -99～99 负优先级展示与按优先级稳定排序', () => {
    expect(MIN_PRIORITY).toBe(-99)
    expect(MAX_PRIORITY).toBe(99)
    expect(groupLine({ priority: -1 }, () => undefined)).toBe('优先级 -1')
    expect(groupLine({ priority: 0 }, () => undefined)).toBe('')
    expect(parseCardSort('priority:ascending')).toEqual({ column: 'priority', direction: 'ascending' })
    expect(cardSortKey({ column: 'priority', direction: 'descending' })).toBe('priority:descending')

    const list: Account[] = [
      { ...base, uid: 'def1' },
      { ...base, uid: 'low', priority: 5 },
      { ...base, uid: 'vip', priority: -10 },
      { ...base, uid: 'def2', priority: 0 },
      { ...base, uid: 'high', priority: -1 },
    ]
    expect(sortAccounts(list, 'priority', false).map((a) => a.uid)).toEqual(['vip', 'high', 'def1', 'def2', 'low'])
    expect(sortAccounts(list, 'priority', true).map((a) => a.uid)).toEqual(['low', 'def1', 'def2', 'high', 'vip'])
  })

  it('按国内版与国际版分开统计账号状态和积分（排除已禁用）', () => {
    const list: Account[] = [
      { ...base, uid: 'cn1', realm: 'cn', credits: 100, credits_total: 200 },
      { ...base, uid: 'cn2', realm: 'cn', disabled: true, credits: 900, credits_total: 1000 },
      { ...base, uid: 'cn3', enterprise: true, credits: 2 ** 40, credits_total: -1 },
      { ...base, uid: 'g1', realm: 'global', credits: 45, credits_total: 100 },
      { ...base, uid: 'g2', realm: 'global', cool_remaining_sec: 30, credits: 25, credits_total: 50 },
    ]
    expect(summarizeAccountStates(list, now)).toEqual({
      total: 5, healthy: 3, cooling: 1, disabled: 1, paused: 0, blocked: 0,
    })
    const realms = summarizeWorkBuddyByRealm(list, now)
    expect(realms.hasBoth).toBe(true)
    expect(realms.cn).toEqual({
      realm: 'cn', total: 3, healthy: 2, cooling: 0, disabled: 1, paused: 0, blocked: 0, remain: 100, creditsTotal: 200, unlimited: 1,
    })
    expect(realms.global).toEqual({
      realm: 'global', total: 2, healthy: 1, cooling: 1, disabled: 0, paused: 0, blocked: 0, remain: 70, creditsTotal: 150, unlimited: 0,
    })
    expect(summarizeWorkBuddyByRealm(list.slice(0, 2), now).hasBoth).toBe(false)
  })

  it('分页切片与大号池自适应轮询间隔', () => {
    const nums = Array.from({ length: 50 }, (_, i) => i + 1)
    expect(paginate(nums, 1, 24)).toEqual({ items: nums.slice(0, 24), page: 1, totalPages: 3, start: 1, end: 24 })
    expect(paginate(nums, 99, 24)).toEqual({ items: nums.slice(48, 50), page: 3, totalPages: 3, start: 49, end: 50 })
    expect(paginate(nums, 2, 0)).toEqual({ items: nums, page: 1, totalPages: 1, start: 1, end: 50 })
    expect(paginate([], 1, 24)).toEqual({ items: [], page: 1, totalPages: 1, start: 0, end: 0 })

    expect(adaptivePoolPollMs(10, 5000)).toBe(5000)
    expect(adaptivePoolPollMs(50, 5000)).toBe(15_000)
    expect(adaptivePoolPollMs(200, 5000)).toBe(30_000)
  })

  it('仅会话彻底失效导致的禁用判定为需重新登录', () => {
    expect(isSessionExpired({ disabled: true, disabled_reason: '12153 session dead' })).toBe(true)
    expect(isSessionExpired({ disabled: true, disabled_reason: 'refresh session dead' })).toBe(true)
    expect(isSessionExpired({ disabled: true, disabled_reason: 'other', session_revoked: { reason: 'session_revoked' } })).toBe(true)
    expect(isSessionExpired({ disabled: false, disabled_reason: 'other', session_revoked: { reason: 'session_revoked' } })).toBe(false)
    expect(isSessionExpired({ disabled: true, disabled_reason: MANUAL_DISABLE_REASON })).toBe(false)
    expect(isSessionExpired({ disabled: true, disabled_reason: 'account restricted by upstream (11140 request illegal)' })).toBe(false)
    expect(isSessionExpired({ disabled: false, disabled_reason: '12153 session dead' })).toBe(false)
  })
})
