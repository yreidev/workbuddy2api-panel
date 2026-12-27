// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { expect, it } from 'vitest'
import { accountImportForm } from './importAccounts'

it('重复提交全部文件，保留顺序与代理池，不上传原始文件名', async () => {
  const files = ['[{}]', '[[{}]][]', '{}'].map(text => new File([text], 'private.JSON'))
  const form = accountImportForm(files, '-')
  const uploaded = form.getAll('file') as File[]
  expect(uploaded.map(f => f.name)).toEqual(['1.json', '2.json', '3.json'])
  expect(await Promise.all(uploaded.map(f => f.text()))).toEqual(['[{}]', '[[{}]][]', '{}'])
  expect(form.get('proxy_pool')).toBe('-')
})

it('在上传前拒绝总量超限的批次', () => {
  expect(() => accountImportForm([{ size: 32 << 20 }, { size: 1 }] as File[], '')).toThrow(RangeError)
})
