// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { describe, expect, it } from 'vitest'
import { credentialFile } from './credentials'

const now = new Date(2026, 9, 19, 9, 5)
const fixture = (uid: string) => ({
  account: { uid, nickname: '合成账号', enterpriseId: 'demo', oneidAccountId: 'omit' },
  auth: { accessToken: `fake-${uid}`, refreshToken: 'fake-refresh', expiresAt: 1793368047, domain: 'example.invalid', realm: 'cn' },
  device_token: 'omit', proxy: { id: 'omit' }, proxy_url: 'omit', auth_raw: { extra: 'omit' },
})

describe('Cockpit 凭证导出', () => {
  it('单号也导出数组，只包含 WorkBuddy 识别的字段，过期时间换成毫秒', () => {
    const f = credentialFile([fixture('a')], now, 'cockpit')
    expect(f.name).toBe('workbuddy-cockpit-20261019-0905-1.json')
    expect(JSON.parse(f.text)).toEqual([{
      uid: 'a', nickname: '合成账号', enterprise_id: 'demo', access_token: 'fake-a',
      refresh_token: 'fake-refresh', expires_at: 1793368047000, domain: 'example.invalid',
    }])
  })

  it('多号按返回顺序合为一个文件，不补造可选字段，也不改变原格式', () => {
    const docs = [fixture('b'), { account: { uid: 'a', enterpriseId: '' }, auth: { accessToken: 'fake-a', expiresAt: 0 } }]
    const original = credentialFile(docs, now)
    const f = credentialFile(docs, now, 'cockpit')
    expect(f.name).toBe('workbuddy-cockpit-20261019-0905-2.json')
    expect(JSON.parse(f.text)).toEqual([
      expect.objectContaining({ uid: 'b' }),
      { uid: 'a', access_token: 'fake-a' },
    ])
    expect(credentialFile(docs, now, 'gateway')).toEqual(original)
  })

  it('空数组或缺失身份、令牌时整批拒绝，不在错误中显示凭证', () => {
    expect(() => credentialFile([], now, 'cockpit')).toThrow('没有可导出的账号')
    for (const bad of [null, { auth: { accessToken: 'fake' } }, { account: { uid: 'a' }, auth: { accessToken: ' ' } }]) {
      expect(() => credentialFile([fixture('b'), bad], now, 'cockpit')).toThrow(/^第 2 个账号缺少 UID 或访问令牌，未导出文件$/)
    }
  })
})
