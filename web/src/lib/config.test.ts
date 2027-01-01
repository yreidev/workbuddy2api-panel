// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { describe, expect, it } from 'vitest'
import {
  ALL_FIELDS, CONFIG_TABS, buildAntiRiskPreset, changedFields, formatPresetValue, fromForm,
  isDynamicDeviceTokenMode, presetDraftPatch, tabOfField, toForm, validateField,
} from './config'

const field = (name: string) => ALL_FIELDS.find((f) => f.name === name)!

describe('配置表单', () => {
  it('回填与提交互为逆运算：数组变「9, 21」，空输入不提交，开关总是提交', () => {
    const cfg = {
      listen: ':7863',
      schedule: { checkin_hours: [9, 21], checkin_enabled: true },
      pool: { max_in_flight: 3 },
      prompt: { mode: 'custom' },
    }
    const form = toForm(cfg)
    expect(form.checkin_hours).toBe('9, 21')
    expect(form.max_in_flight).toBe('3')
    expect(form.api_key).toBe('')
    expect(form.prefer_expiring).toBe(false)
    const body = fromForm(form) as Record<string, Record<string, unknown>>
    expect(body.listen).toBe(':7863')
    expect(body.schedule.checkin_hours).toEqual([9, 21])
    expect(body.pool.max_in_flight).toBe(3)
    expect('api_key' in body).toBe(false)
    expect(body.pool.prefer_expiring).toBe(false)
    expect(body.schedule.include_disabled_in_tasks).toBe(false)
    expect('server' in body).toBe(false)
  })

  // 从上游 internal/panel/frontend_test.go 的 TestAppJSCollectConfigClearable 平移（期望值原样保留）：
  // 覆盖型字段（user_agent / prompt_file）空串必须照发，其余文本字段空串仍不下发。
  it('覆盖型字段清空也提交，其余空输入不提交', () => {
    const form = { ...toForm({}), listen: '', api_key: 'secret', user_agent: '', prompt_file: '', checkin_hours: '' }
    const out = fromForm(form) as Record<string, Record<string, unknown> | string>
    const has = (o: unknown, k: string) => Object.prototype.hasOwnProperty.call(o || {}, k)
    const up = out.upstream as Record<string, unknown>
    const prompt = out.prompt as Record<string, unknown>
    expect([
      has(up, 'user_agent'), up.user_agent,
      has(prompt, 'file'), prompt.file,
      has(out, 'listen'),
      has(out.schedule, 'checkin_hours'),
      out.api_key,
    ]).toEqual([true, '', true, '', false, false, 'secret'])
  })

  // 上游 TestConfigFormMatchesCFGMap 钉的是「表单控件 ↔ CFG_MAP」一一对应；这里两者是同一份
  // 字段定义，对应关系天然成立，剩下要钉的是：名字和路径不重复，且关键热改键确实在表单里。
  it('字段名与配置路径不重复，request_client_info 在表单里', () => {
    const names = ALL_FIELDS.map((f) => f.name)
    const paths = ALL_FIELDS.map((f) => f.path.join('.'))
    expect(new Set(names).size).toBe(names.length)
    expect(new Set(paths).size).toBe(paths.length)
    expect(field('request_client_info').path).toEqual(['logging', 'request_client_info'])
    expect(field('request_client_info').kind).toBe('switch')
  })

  it('跨域负载均衡是三选一：回填后端规范化过的取值，原样提交', () => {
    expect(field('cross_realm').kind).toBe('select')
    expect(field('cross_realm').options!.map((o) => o.id)).toEqual(['off', 'merge', 'cn_first'])
    const form = toForm({ pool: { cross_realm: 'cn_first' } })
    expect(form.cross_realm).toBe('cn_first')
    const body = fromForm(form) as Record<string, Record<string, unknown>>
    expect(body.pool.cross_realm).toBe('cn_first')
  })

  it('限免耗尽消耗积分兜底开关位于号池页：默认关闭、热生效、原样回填并提交', () => {
    expect(tabOfField('free_quota_credit_fallback')).toBe('pool')
    expect(field('free_quota_credit_fallback').path).toEqual(['pool', 'free_quota_credit_fallback'])
    expect(field('free_quota_credit_fallback').kind).toBe('switch')
    expect(field('free_quota_credit_fallback').restart).toBeFalsy()
    expect((fromForm(toForm({})) as { pool: Record<string, unknown> }).pool.free_quota_credit_fallback).toBe(false)
    const body = fromForm(toForm({ pool: { free_quota_credit_fallback: true } })) as { pool: Record<string, unknown> }
    expect(body.pool.free_quota_credit_fallback).toBe(true)
  })

  it('官方公告开关位于服务标签页、热生效、回填并原样提交', () => {
    expect(tabOfField('announcements')).toBe('service')
    expect(field('announcements').path).toEqual(['panel', 'announcements'])
    expect(field('announcements').kind).toBe('switch')
    expect(field('announcements').restart).toBeFalsy()
    const form = toForm({ panel: { announcements: true } })
    expect(form.announcements).toBe(true)
    const body = fromForm(form) as { panel: Record<string, unknown> }
    expect(body.panel.announcements).toBe(true)
    expect((fromForm(toForm({})) as { panel: Record<string, unknown> }).panel.announcements).toBe(false)
  })

  it('更新通道是二选一：位于服务标签页、热生效、原样回填并提交', () => {
    expect(tabOfField('update_channel')).toBe('service')
    expect(field('update_channel').kind).toBe('select')
    expect(field('update_channel').restart).toBeFalsy()
    expect(field('update_channel').options!.map((o) => o.id)).toEqual(['stable', 'prerelease'])
    const form = toForm({ panel: { update_channel: 'prerelease' } })
    expect(form.update_channel).toBe('prerelease')
    const body = fromForm(form) as Record<string, Record<string, unknown>>
    expect(body.panel.update_channel).toBe('prerelease')
  })

  it('时长、时点、数字校验', () => {
    expect(validateField(field('soft_rate'), '1h30m')).toBeNull()
    expect(validateField(field('soft_rate'), '30 分钟')).not.toBeNull()
    expect(validateField(field('soft_rate'), '')).toBeNull()
    // 单写 0 是 Go 合法时长（「0 关闭 / 不限制」），其余数字必须带单位
    expect(validateField(field('read_timeout'), '0')).toBeNull()
    expect(validateField(field('expiring_soon'), '0')).toBeNull()
    expect(validateField(field('read_timeout'), '300')).not.toBeNull()
    expect(validateField(field('read_timeout'), '00')).not.toBeNull()
    expect(validateField(field('checkin_hours'), '9，21')).toBeNull()
    expect(validateField(field('checkin_hours'), '9, 24')).not.toBeNull()
    expect(validateField(field('max_in_flight_global'), '0')).not.toBeNull()
    // 保留天数 0 = 永久保留，容量上限至少 1 MiB
    expect(validateField(field('request_retention_days'), '0')).toBeNull()
    expect(validateField(field('task_log_retention_days'), '-1')).not.toBeNull()
    expect(validateField(field('system_log_max_mb'), '0')).not.toBeNull()
  })

  it('日志留存：五类各一张卡片，保存即生效，不标需重启', () => {
    const tab = CONFIG_TABS.find((t) => t.id === 'logs')!
    expect(tab.sections.map((s) => s.store)).toEqual(['requests', 'task', 'system', 'usage', 'credit'])
    expect(tab.sections.flatMap((s) => s.fields).filter((f) => f.restart)).toEqual([])
    expect(field('task_log_enabled').path).toEqual(['logging', 'task_log_enabled'])
    expect(field('system_log_max_mb').path).toEqual(['logging', 'system_log_max_mb'])
    expect(field('usage_retention_days').path).toEqual(['logging', 'usage_retention_days'])
    expect(field('credit_log_retention_days').path).toEqual(['logging', 'credit_log_retention_days'])
    expect(tabOfField('request_client_info')).toBe('logs')
    const body = fromForm({ ...toForm({}), usage_retention_days: '0', task_log_retention_days: '14' }) as { logging: Record<string, unknown> }
    expect(body.logging).toMatchObject({ usage_retention_days: 0, task_log_retention_days: 14, task_log_enabled: false })
  })

  it('统计改动项（忽略首尾空格）', () => {
    const a = toForm({ listen: ':7863' })
    expect(changedFields(a, { ...a, listen: ' :7863 ' })).toEqual([])
    expect(changedFields(a, { ...a, listen: ':8000', prefer_expiring: true })).toEqual(['listen', 'prefer_expiring'])
  })

  it('每号每分钟 Token 上限（max_tpm / max_tpm_global）：在账号池标签页、热生效、支持 0 不限并拦截负值', () => {
    expect(tabOfField('max_tpm')).toBe('pool')
    expect(tabOfField('max_tpm_global')).toBe('pool')
    expect(field('max_tpm').path).toEqual(['pool', 'max_tpm'])
    expect(field('max_tpm_global').path).toEqual(['pool', 'max_tpm_global'])
    expect(field('max_tpm').restart).toBeFalsy()
    expect(field('max_tpm_global').restart).toBeFalsy()
    expect(validateField(field('max_tpm'), '0')).toBeNull()
    expect(validateField(field('max_tpm'), '200000')).toBeNull()
    expect(validateField(field('max_tpm'), '-1')).not.toBeNull()
    expect(validateField(field('max_tpm_global'), '-10')).not.toBeNull()
    const form = toForm({ pool: { max_tpm: 120000, max_tpm_global: 60000 } })
    expect(form.max_tpm).toBe('120000')
    expect(form.max_tpm_global).toBe('60000')
    const body = fromForm(form) as { pool: Record<string, unknown> }
    expect(body.pool).toMatchObject({ max_tpm: 120000, max_tpm_global: 60000 })
  })

  it('保活提前续期窗口与任务间隔/随机抖动：在定时任务标签页、全部热生效并支持 0 关闭', () => {
    const names = ['keepalive_renew_before', 'keepalive_account_delay', 'task_slot_jitter', 'task_kind_stagger', 'task_account_delay', 'task_account_jitter']
    for (const name of names) {
      expect(tabOfField(name)).toBe('schedule')
      expect(field(name).path).toEqual(['schedule', name])
      expect(field(name).restart).toBeFalsy()
      expect(validateField(field(name), '0')).toBeNull()
      expect(validateField(field(name), '5m')).toBeNull()
      expect(validateField(field(name), 'abc')).not.toBeNull()
    }
    expect(validateField(field('task_slot_jitter'), '55m')).toBeNull()
    expect(validateField(field('task_slot_jitter'), '56m')).not.toBeNull()
    expect(validateField(field('task_slot_jitter'), '1h')).not.toBeNull()
    const form = toForm({
      schedule: {
        keepalive_renew_before: '72h',
        keepalive_account_delay: '5m',
        task_slot_jitter: '10m',
        task_kind_stagger: '15s',
        task_account_delay: '3s',
        task_account_jitter: '5s',
      },
    })
    const body = fromForm(form) as { schedule: Record<string, unknown> }
    expect(body.schedule).toMatchObject({
      keepalive_renew_before: '72h',
      keepalive_account_delay: '5m',
      task_slot_jitter: '10m',
      task_kind_stagger: '15s',
      task_account_delay: '3s',
      task_account_jitter: '5s',
    })
  })

  it('调试模式在服务标签页：开关、热生效、回填与提交', () => {
    expect(tabOfField('debug')).toBe('service')
    expect(field('debug').path).toEqual(['debug'])
    expect(field('debug').kind).toBe('switch')
    expect(field('debug').restart).toBeFalsy()
    const form = toForm({ debug: true })
    expect(form.debug).toBe(true)
    expect((fromForm(form) as { debug?: boolean }).debug).toBe(true)
    expect((fromForm(toForm({})) as { debug?: boolean }).debug).toBe(false)
  })

  it.each(['checkin_on_add', 'checkin_spread'])('%s 在定时任务页默认关闭，支持热更新与回填', (name) => {
    expect(tabOfField(name)).toBe('schedule')
    expect(field(name).path).toEqual(['schedule', name])
    expect(field(name).kind).toBe('switch')
    expect(field(name).restart).toBeFalsy()
    expect((fromForm(toForm({})) as { schedule: Record<string, unknown> }).schedule[name]).toBe(false)
    expect((fromForm(toForm({ schedule: { [name]: true } })) as { schedule: Record<string, unknown> }).schedule[name]).toBe(true)
  })

  it('单账号活跃粘性会话上限在号池页：热生效、非负整数回填与提交', () => {
    expect(tabOfField('max_per_account')).toBe('pool')
    expect(field('max_per_account').path).toEqual(['session_sticky', 'max_per_account'])
    expect(field('max_per_account').kind).toBe('number')
    expect(field('max_per_account').restart).toBeFalsy()
    expect(validateField(field('max_per_account'), '0')).toBeNull()
    expect(validateField(field('max_per_account'), '2')).toBeNull()
    expect(validateField(field('max_per_account'), '-1')).not.toBeNull()
    const out = fromForm(toForm({ session_sticky: { max_per_account: 3 } })) as { session_sticky: Record<string, unknown> }
    expect(out.session_sticky.max_per_account).toBe(3)
  })

  it('外部设备令牌路径在上游与高级页：热生效、可清空提交', () => {
    expect(tabOfField('device_token_file')).toBe('upstream')
    expect(field('device_token_file').path).toEqual(['upstream', 'device_token_file'])
    expect(field('device_token_file').restart).toBeFalsy()
    expect(field('device_token_file').clearable).toBe(true)
    const filled = fromForm({ ...toForm({}), device_token_file: '/app/device-tokens' }) as { upstream: Record<string, unknown> }
    expect(filled.upstream.device_token_file).toBe('/app/device-tokens')
    const cleared = fromForm({ ...toForm({ upstream: { device_token_file: '/app/device-tokens' } }), device_token_file: '' }) as { upstream: Record<string, unknown> }
    expect(cleared.upstream.device_token_file).toBe('')
  })

  it('默认出站设备画像与外部令牌超期硬作废在上游与高级页：热生效、合法校验', () => {
    expect(tabOfField('device_platform')).toBe('upstream')
    expect(field('device_platform').path).toEqual(['upstream', 'device_platform'])
    expect(field('device_platform').restart).toBeFalsy()
    const win = fromForm({ ...toForm({ upstream: { device_platform: 'macos' } }), device_platform: 'windows' }) as { upstream: Record<string, unknown> }
    expect(win.upstream.device_platform).toBe('windows')

    expect(tabOfField('device_token_max_age')).toBe('upstream')
    expect(field('device_token_max_age').path).toEqual(['upstream', 'device_token_max_age'])
    expect(field('device_token_max_age').restart).toBeFalsy()
    expect(validateField(field('device_token_max_age'), '0')).toBeNull()
    expect(validateField(field('device_token_max_age'), '5m')).toBeNull()
    expect(validateField(field('device_token_max_age'), 'bad')).not.toBeNull()
    const maxAge = fromForm(toForm({ upstream: { device_token_max_age: '5m' } })) as { upstream: Record<string, unknown> }
    expect(maxAge.upstream.device_token_max_age).toBe('5m')
  })

  it('国内版防风控保守预设：全部热生效、只设国内版 max_rpm=6、不改 max_in_flight 且按供票模式条件填入 device_token_max_age', () => {
    expect(isDynamicDeviceTokenMode('file')).toBe(true)
    expect(isDynamicDeviceTokenMode('dir')).toBe(true)
    expect(isDynamicDeviceTokenMode('push_global')).toBe(true)
    expect(isDynamicDeviceTokenMode('push_per_account')).toBe(true)
    expect(isDynamicDeviceTokenMode('config')).toBe(false)
    expect(isDynamicDeviceTokenMode('account_file')).toBe(false)
    expect(isDynamicDeviceTokenMode('none')).toBe(false)

    // 默认配置且未接入动态外部设备令牌：跳过 device_token_max_age，不触碰 max_rpm_global 与 max_in_flight
    const base = toForm({
      pool: { max_in_flight: 3, max_rpm: 0, max_rpm_global: 0 },
      schedule: {
        balance_refresh_minutes: 5,
        keepalive_account_delay: '0',
        task_account_delay: '2s',
        task_account_jitter: '3s',
        checkin_on_add: false,
      },
      upstream: { device_token_max_age: '0' },
    })
    const itemsNoDyn = buildAntiRiskPreset(base, { dynamicDeviceToken: false })
    for (const item of itemsNoDyn) {
      const f = field(item.name)
      expect(f.restart).toBeFalsy()
      expect(validateField(f, item.target)).toBeNull()
    }
    const patchNoDyn = presetDraftPatch(itemsNoDyn)
    expect(patchNoDyn).toEqual({
      max_rpm: '6',
      balance_refresh_minutes: '30',
      keepalive_account_delay: '3m',
      task_account_delay: '15s',
      task_account_jitter: '15s',
    })
    expect('max_in_flight' in patchNoDyn).toBe(false)
    expect('max_rpm_global' in patchNoDyn).toBe(false)
    expect('device_token_max_age' in patchNoDyn).toBe(false)
    expect(itemsNoDyn.find((x) => x.name === 'device_token_max_age')?.skippedReason).toContain('未检测到动态外部设备令牌')
    expect(itemsNoDyn.find((x) => x.name === 'checkin_on_add')?.changed).toBe(false)

    // 已接入动态外部设备令牌 + 曾手动开启 checkin_on_add：同时填入 device_token_max_age=5m 与 checkin_on_add=false
    const withDyn = buildAntiRiskPreset({ ...base, checkin_on_add: true }, { dynamicDeviceToken: true })
    expect(presetDraftPatch(withDyn)).toMatchObject({
      max_rpm: '6',
      balance_refresh_minutes: '30',
      keepalive_account_delay: '3m',
      task_account_delay: '15s',
      task_account_jitter: '15s',
      checkin_on_add: false,
      device_token_max_age: '5m',
    })

    // 等价时长写法（180s == 3m、300s == 5m）判为已对齐，不再重复产生改动
    const aligned = buildAntiRiskPreset({
      ...base,
      max_rpm: '6',
      balance_refresh_minutes: '30',
      keepalive_account_delay: '180s',
      task_account_delay: '15s',
      task_account_jitter: '15s',
      checkin_on_add: false,
      device_token_max_age: '300s',
    }, { dynamicDeviceToken: true })
    expect(presetDraftPatch(aligned)).toEqual({})

    expect(formatPresetValue('max_rpm', '0')).toBe('0（不限制）')
    expect(formatPresetValue('balance_refresh_minutes', '30')).toBe('30 分钟')
    expect(formatPresetValue('checkin_on_add', false)).toBe('关闭')
    expect(formatPresetValue('keepalive_account_delay', '0')).toBe('0（关闭）')
  })
})
