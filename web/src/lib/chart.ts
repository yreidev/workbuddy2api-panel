// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// Recharts 自定义提示框收到的参数（只用到这几项；写成宽类型，免得和 Recharts 的泛型参数较劲）
export interface TipProps {
  active?: boolean
  payload?: readonly { payload?: unknown }[]
  coordinate?: { x?: number; y?: number }
}

export interface RectBox {
  left: number
  top: number
  width: number
  height: number
}

/**
 * 计算挂载到视口顶层（document.body fixed）的图表悬浮提示坐标：
 * - 默认置于锚点右下侧（+12px）；右侧或底部放不下时自动翻转到左/上侧；
 * - 超长卡片最终夹紧在视口安全边距（8px）内，避免首尾被裁剪；
 * - 若传入滚动容器可视区 clipRect 且当前行锚点已滚出可视区上下边界，返回 null 隐藏浮层。
 */
export function placeChartTooltip(
  chartRect: RectBox,
  coordinate: { x?: number; y?: number } | undefined,
  tipSize: { width: number; height: number },
  viewport: { width: number; height: number },
  clipRect?: RectBox,
): { left: number; top: number } | null {
  const offset = 12
  const margin = 8
  const anchorX = chartRect.left + (coordinate?.x ?? chartRect.width / 2)
  const anchorY = chartRect.top + (coordinate?.y ?? chartRect.height / 2)

  if (anchorX < 0 || anchorX > viewport.width || anchorY < 0 || anchorY > viewport.height) {
    return null
  }
  if (clipRect && (anchorY < clipRect.top || anchorY > clipRect.top + clipRect.height)) {
    return null
  }

  let x = anchorX + offset
  if (x + tipSize.width > viewport.width - margin) {
    x = anchorX - offset - tipSize.width
  }
  const maxLeft = Math.max(margin, viewport.width - tipSize.width - margin)
  const left = Math.min(Math.max(margin, x), maxLeft)

  let y = anchorY + offset
  if (y + tipSize.height > viewport.height - margin) {
    y = anchorY - offset - tipSize.height
  }
  const maxTop = Math.max(margin, viewport.height - tipSize.height - margin)
  const top = Math.min(Math.max(margin, y), maxTop)

  return { left, top }
}
