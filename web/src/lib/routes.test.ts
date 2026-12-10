// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { describe, expect, it } from 'vitest'
import {
  cleanRoutes, explainRoute, globMatch, globMatchCapture, hasRouteDraftChanges,
  isMatchInDefaultCatalog, routesFromConfig, shadowedBy, validateRoutes, type ModelRoute,
} from './routes'

it('完整新平台前缀默认不改写，显式前缀规则可按需匹配（含大小写不敏感前缀），裸名不会借同名新平台目录直通', () => {
  const rules: ModelRoute[] = [
    { match: '*', target: 'qoder:cn:target' },
    { match: 'Global:deepseek-v4.1-flash', targets: ['global:deepseek-v4.1-flash', 'global:deepseek-v4.1-flash-sg'], override_catalog: true },
  ]
  expect(explainRoute(rules, 'qoder:global:same', [])).toEqual({ kind: 'prefixed' })
  expect(explainRoute(rules, 'QODER:GLOBAL:same', [])).toEqual({ kind: 'prefixed' })
  expect(explainRoute(rules, 'same', ['qoder:cn:same'])).toEqual({
    kind: 'route',
    index: 0,
    target: 'qoder:cn:target',
    targets: ['qoder:cn:target'],
  })
  expect(explainRoute(rules, 'global:deepseek-v4.1-flash', ['global:deepseek-v4.1-flash'])).toEqual({
    kind: 'route',
    index: 1,
    target: 'global:deepseek-v4.1-flash',
    targets: ['global:deepseek-v4.1-flash', 'global:deepseek-v4.1-flash-sg'],
    override: true,
  })
})

describe('globMatch & globMatchCapture', () => {
  it.each([
    ['claude-*haiku*', 'claude-haiku-4-5-20251001', true],
    ['claude-*haiku*', 'Claude-3-5-HAIKU', true],
    ['claude-*', 'claude', false],
    ['claude-*', 'claude-', true],
    ['*', 'anything', true],
    ['gpt-*-codex*', 'gpt-5.5-codex', true],
    ['gpt-*-codex*', 'gpt-5.5', false],
    ['a*a', 'a', false],
    ['a*b*c', 'axxbyyc', true],
    ['a*b*c', 'acb', false],
    ['exact', 'exact', true],
    ['exact', 'exactly', false],
  ])('%s ~ %s → %s', (p, s, want) => {
    expect(globMatch(p, s)).toBe(want)
  })

  it('单 * 捕获保留原始大小写', () => {
    expect(globMatchCapture('trae:*', 'TRAE:Doubao-Seed-Code')).toEqual({
      matched: true,
      captured: 'Doubao-Seed-Code',
      hasCapture: true,
    })
  })
})

describe('routesFromConfig / cleanRoutes / validateRoutes / hasRouteDraftChanges', () => {
  it('缺失、null、坏项与多目标去重读取', () => {
    expect(routesFromConfig({})).toEqual([])
    expect(routesFromConfig({ model_routes: null })).toEqual([])
    expect(routesFromConfig({
      model_routes: [
        { match: 'a', target: 'b' },
        { match: 'f', targets: [' Global:m1 ', 'global:m1', 'global:m2'] },
        { match: 'dup-single', targets: ['cn:m1', 'cn:m1'] },
        null,
        'x',
        { match: 'c', override_catalog: true },
      ],
    })).toEqual([
      { match: 'a', target: 'b' },
      { match: 'f', targets: ['global:m1', 'global:m2'] },
      { match: 'dup-single', target: 'cn:m1' },
      { match: 'c', target: '', override_catalog: true },
    ])
  })
  it('整理、校验与编辑态脏检测（单目标、多目标与单 * 通配）', () => {
    const rs: ModelRoute[] = [
      { match: ' a* ', target: ' m ', override_catalog: true },
      { match: '', target: '' },
      { match: 'b', target: '', override_catalog: false },
    ]
    expect(cleanRoutes(rs)).toEqual([{ match: 'a*', target: 'm', override_catalog: true }, { match: 'b', target: '' }])
    expect(validateRoutes(rs)).toBe('第 2 条缺少目标模型')
    expect(validateRoutes([{ match: '', target: 'm' }])).toBe('第 1 条缺少匹配')
    expect(validateRoutes([{ match: 'a', target: 'm*' }])).toBe('第 1 条的目标模型不能带 *')
    expect(validateRoutes([{ match: 'trae:*', targets: ['traecode:cn:*', 'cn:*', '*'] }])).toBeNull()
    expect(validateRoutes([{ match: 'trae:*', target: '*:glm-5.2' }])).toBe('第 1 条的目标模型不能用 * 通配渠道前缀')
    expect(validateRoutes([{ match: 'a', targets: ['cn:m', ''] }])).toBe('第 1 条的备选 1 缺少目标模型')
    expect(validateRoutes([{ match: 'a', targets: ['cn:m', 'cn:m'] }])).toBe('第 1 条包含重复的目标模型 cn:m')
    expect(validateRoutes([{ match: 'a', target: 'GLOBAL:' }])).toBe('第 1 条的目标模型在渠道前缀后缺少模型名')
    expect(validateRoutes([{ match: 'a', target: 'cn:m' }])).toBeNull()

    // 新增空备选槽位或重复目标时，即使 cleanRoutes 去重后相等，草稿脏检测仍应返回 true 以显示校验提示。
    const saved: ModelRoute[] = [{ match: 'a', target: 'cn:m' }]
    expect(hasRouteDraftChanges([{ match: 'a', target: 'cn:m' }], saved)).toBe(false)
    expect(hasRouteDraftChanges([{ match: 'a', targets: ['cn:m', ''] }], saved)).toBe(true)
    expect(hasRouteDraftChanges([{ match: 'a', targets: ['cn:m', 'cn:m'] }], saved)).toBe(true)
  })
})

describe('explainRoute & isMatchInDefaultCatalog', () => {
  const rs: ModelRoute[] = [
    { match: 'claude-*haiku*', target: 'cn:deepseek-v4-flash' },
    { match: 'claude-*', target: 'glm-5.2' },
    { match: 'trae:*', targets: ['traecode:cn:*', 'cn:*'] },
  ]
  const catalog = ['cn:glm-5.2', 'global:gpt-5.5']
  it.each([
    ['', { kind: 'empty' }],
    ['global:whatever', { kind: 'prefixed' }],
    ['gpt-5.5', { kind: 'catalog' }],
    ['claude-haiku-4-5', { kind: 'route', index: 0, target: 'cn:deepseek-v4-flash', targets: ['cn:deepseek-v4-flash'] }],
    ['claude-sonnet-4-5', { kind: 'route', index: 1, target: 'glm-5.2', targets: ['glm-5.2'] }],
    ['trae:Doubao-Seed-Code', { kind: 'route', index: 2, target: 'traecode:cn:Doubao-Seed-Code', targets: ['traecode:cn:Doubao-Seed-Code', 'cn:Doubao-Seed-Code'] }],
    ['qwen-max', { kind: 'none' }],
  ])('%s', (name, want) => {
    expect(explainRoute(rs, name, catalog)).toEqual(want)
  })
  it('前面存在空白未填行时，试一下的行号仍与页面行号一致', () => {
    const withBlank: ModelRoute[] = [
      { match: '', target: '' },
      { match: 'trae:*', targets: ['traecode:cn:*', 'cn:*'] },
    ]
    expect(explainRoute(withBlank, 'trae:m', catalog)).toEqual({
      kind: 'route',
      index: 1,
      target: 'traecode:cn:m',
      targets: ['traecode:cn:m', 'cn:m'],
    })
  })
  it('override_catalog 覆盖目录已有同名裸模型，支持 workbuddy:global: 规范前缀识别目录', () => {
    const rules: ModelRoute[] = [
      { match: '*', target: 'cn:fallback' },
      { match: 'glm-5.2', targets: ['traecode:cn:GLM-5.2', 'cn:glm-5.2'], override_catalog: true },
    ]
    expect(explainRoute(rules, 'glm-5.2', catalog)).toEqual({
      kind: 'route',
      index: 1,
      target: 'traecode:cn:GLM-5.2',
      targets: ['traecode:cn:GLM-5.2', 'cn:glm-5.2'],
      override: true,
    })
    expect(explainRoute(rules, 'gpt-5.5', catalog)).toEqual({ kind: 'catalog' })
    expect(isMatchInDefaultCatalog('glm-5.2', catalog)).toBe(true)
    expect(isMatchInDefaultCatalog('workbuddy:global:gpt-5.5', catalog)).toBe(true)
    expect(isMatchInDefaultCatalog('glm-*', catalog)).toBe(false)
  })
})

describe('shadowedBy', () => {
  const r = (...ms: string[]): ModelRoute[] => ms.map((match) => ({ match, target: 'x' }))
  it('前面更宽的规则挡住后面的，但裸 * 不挡显式已注册前缀规则', () => {
    expect(shadowedBy(r('claude-*', 'claude-*sonnet*', 'claude-*haiku*'))).toEqual([null, 0, 0])
    expect(shadowedBy(r('*', 'gpt-5'))).toEqual([null, 0])
    expect(shadowedBy(r('*', 'global:gpt-5', 'global:*'))).toEqual([null, null, null])
    expect(shadowedBy(r('global:*', 'global:gpt-5'))).toEqual([null, 0])
    expect(shadowedBy(r('Claude-Haiku', 'claude-haiku'))).toEqual([null, 0])
  })
  it('前一条未开 override_catalog 不会遮挡后一条开启 override_catalog 的规则', () => {
    expect(shadowedBy([
      { match: '*', target: 'cn:fallback' },
      { match: 'glm-5.2', target: 'traecode:cn:GLM-5.2', override_catalog: true },
      { match: '*', target: 'global:all', override_catalog: true },
      { match: 'gpt-5.5', target: 'qoder:cn:gpt-5.5', override_catalog: true },
    ])).toEqual([null, null, null, 2])
  })
  it('窄的在前、互不包含、空匹配都不算', () => {
    expect(shadowedBy(r('claude-*haiku*', 'claude-*'))).toEqual([null, null])
    expect(shadowedBy(r('claude-*opus*', 'claude-*sonnet*'))).toEqual([null, null])
    expect(shadowedBy(r('', 'a', ' '))).toEqual([null, null, null])
  })
})
