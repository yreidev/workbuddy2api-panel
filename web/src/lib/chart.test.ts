// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { describe, expect, it } from 'vitest'
import { placeChartTooltip } from './chart'

describe('placeChartTooltip', () => {
  const chart = { left: 100, top: 200, width: 600, height: 180 }
  const viewport = { width: 1280, height: 800 }

  it('默认置于锚点右下侧', () => {
    const pos = placeChartTooltip(chart, { x: 150, y: 60 }, { width: 280, height: 160 }, viewport)
    expect(pos).toEqual({ left: 262, top: 272 })
  })

  it('靠右与靠底放不下时翻转到左上侧，超长卡片夹紧在视口内', () => {
    const flipped = placeChartTooltip(chart, { x: 550, y: 160 }, { width: 320, height: 500 }, { width: 900, height: 600 })
    expect(flipped).toEqual({ left: 318, top: 8 })
  })

  it('锚点滚出列表容器可视区或浏览器视口时返回 null 隐藏提示框', () => {
    const clip = { left: 100, top: 240, width: 600, height: 120 }
    expect(placeChartTooltip(chart, { x: 150, y: 20 }, { width: 240, height: 120 }, viewport, clip)).toBeNull()
    expect(placeChartTooltip(chart, { x: 150, y: 170 }, { width: 240, height: 120 }, viewport, clip)).toBeNull()
    expect(placeChartTooltip(chart, { x: 150, y: 80 }, { width: 240, height: 120 }, viewport, clip)).not.toBeNull()
    expect(placeChartTooltip({ left: 100, top: -220, width: 600, height: 180 }, { x: 150, y: 60 }, { width: 240, height: 120 }, viewport)).toBeNull()
  })
})
