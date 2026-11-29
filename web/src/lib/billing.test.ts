// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { expect, it } from 'vitest'
import { chargeText, creditUnitName, providerChargeText } from './billing'
import { requestCredit, requestCreditCell } from './requests'
import type { ProviderUsage, RequestEvent } from './types'

it('单次费用区分未知、真实零和小额扣费，保留单位及精度', () => {
  const event = { target: 'qoder:cn', credit_known: true, credit_unit: 'credits', credit: 0.000012345 } as RequestEvent
  expect(requestCredit(event)).toBe('0.000012345 credits')
  expect(requestCreditCell(event)).toBe('0.000012345 credits')
  expect(requestCreditCell({ target: 'qoder:cn', credit_known: true, credit_unit: 'credits', credit: 0.5 } as RequestEvent)).toBe('0.5 credits')
  expect(requestCreditCell({ credit_known: true, credit: 1.5 } as RequestEvent)).toBe('1.5')
  expect(requestCreditCell({ ...event, credit_known: false })).toBe('—')
  expect(requestCredit({ ...event, credit_known: false })).toBe('credit —')
  expect(requestCredit({ ...event, credit: undefined })).toBe('0 credits')
  expect(requestCredit({ ...event, credit: Number.NaN })).toBe('credits —')
  expect(chargeText(-1)).toBe('未知')
  expect(chargeText(Infinity)).toBe('未知')
})

it('累计费用保留已知样本覆盖率，平台单位不能合并', () => {
  const usage = { charge: 0.000012345, charge_known: 2, requests: 3, unit: 'credits' } as ProviderUsage
  expect(providerChargeText(usage)).toBe('0.000012345 credits（2/3 次已知）')
  expect(providerChargeText({ ...usage, charge_known: 0 })).toBe('未知')
  expect(providerChargeText({ ...usage, charge: 0 })).toBe('0 credits（2/3 次已知）')
  expect(creditUnitName('qoder:cn:credits')).toBe('Qoder 国内 credits')
  expect(creditUnitName('qoder:global:credits')).toBe('Qoder 国际 credits')
  expect(creditUnitName('traework:cn:credits')).toBe('TraeWork 国内 credits')
  expect(creditUnitName('workbuddy:credits')).toBe('WorkBuddy credit')
})

it('消除二进制浮点尾差且极小扣费不输出科学计数法或抹零', () => {
  expect(chargeText(181.52000000000004)).toBe('181.52')
  expect(chargeText(0.1 + 0.2)).toBe('0.3')
  expect(chargeText(0.6 + 0.7)).toBe('1.3')
  expect(chargeText(1000000 + 0.1 + 0.2)).toBe('1000000.3')

  expect(chargeText(0.000012345)).toBe('0.000012345')
  expect(chargeText(1e-7)).toBe('0.0000001')
  expect(chargeText(1e-8)).toBe('0.00000001')
  expect(chargeText(1e-12)).toBe('0.000000000001')

  expect(chargeText(0)).toBe('0')
  expect(chargeText(-0)).toBe('0')
  expect(chargeText(9007199254740991)).toBe('9007199254740991')
  expect(chargeText(-0.001)).toBe('未知')
  expect(chargeText(Number.NaN)).toBe('未知')
  expect(chargeText(Number.POSITIVE_INFINITY)).toBe('未知')
  expect(chargeText(Number.NEGATIVE_INFINITY)).toBe('未知')

  expect(providerChargeText({ charge: 181.52000000000004, charge_known: 10, requests: 10, unit: 'credits' } as ProviderUsage)).toBe('181.52 credits（10/10 次已知）')
  expect(providerChargeText({ charge: 1e-7, charge_known: 1, requests: 1, unit: 'credits' } as ProviderUsage)).toBe('0.0000001 credits（1/1 次已知）')
  expect(requestCredit({ target: 'qoder:cn', credit_known: true, credit_unit: 'credits', credit: 181.52000000000004 } as RequestEvent)).toBe('181.52 credits')
  expect(requestCreditCell({ credit_known: true, credit: 181.52000000000004 } as RequestEvent)).toBe('181.52')
  expect(requestCredit({ target: 'qoder:cn', credit_known: true, credit_unit: 'credits', credit: 1e-7 } as RequestEvent)).toBe('0.0000001 credits')
  expect(requestCreditCell({ target: 'qoder:cn', credit_known: true, credit_unit: 'credits', credit: 1e-7 } as RequestEvent)).toBe('0.0000001 credits')
})
