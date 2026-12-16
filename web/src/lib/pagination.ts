// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

export const DEFAULT_PAGE_SIZES = [24, 48, 100, 0] as const
export const DETAIL_PAGE_SIZES = [12, 24, 48, 0] as const

export interface PageSlice<T> {
  items: T[]
  page: number
  totalPages: number
  /** 当前页起止序号（1-based），列表为空时均为 0 */
  start: number
  end: number
}

/** 按 1-based 页码切片；pageSize <= 0 表示显示全部。页码越界时自动钳制到有效范围。 */
export function paginate<T>(items: readonly T[], page: number, pageSize: number): PageSlice<T> {
  const total = items.length
  if (total === 0) return { items: [], page: 1, totalPages: 1, start: 0, end: 0 }
  if (pageSize <= 0) return { items: [...items], page: 1, totalPages: 1, start: 1, end: total }
  const totalPages = Math.max(1, Math.ceil(total / pageSize))
  const safePage = Math.min(totalPages, Math.max(1, Math.floor(page) || 1))
  const offset = (safePage - 1) * pageSize
  const slice = items.slice(offset, offset + pageSize)
  return {
    items: slice,
    page: safePage,
    totalPages,
    start: offset + 1,
    end: offset + slice.length,
  }
}
