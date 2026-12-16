// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 轻量前端分页条：账号、代理、积分包明细较多时避免一次性挂载全部 DOM 导致卡顿；
// 列表总数未超过最小每页条数时自动隐藏，小号池保持原样清爽。
import { Button, Label, ListBox, Select } from '@heroui/react'
import { DEFAULT_PAGE_SIZES } from '../lib/pagination'

export function Pagination({
  total,
  page,
  pageSize,
  pageSizes = DEFAULT_PAGE_SIZES,
  onPageChange,
  onPageSizeChange,
  label = '项',
  borderless = false,
}: {
  total: number
  page: number
  pageSize: number
  pageSizes?: readonly number[]
  onPageChange: (page: number) => void
  onPageSizeChange: (size: number) => void
  label?: string
  borderless?: boolean
}) {
  const positives = pageSizes.filter((n) => n > 0)
  const minSize = positives.length > 0 ? Math.min(...positives) : 24
  if (total <= minSize) return null

  const totalPages = pageSize > 0 ? Math.max(1, Math.ceil(total / pageSize)) : 1
  const safePage = Math.min(totalPages, Math.max(1, page))
  const start = pageSize > 0 ? (safePage - 1) * pageSize + 1 : 1
  const end = pageSize > 0 ? Math.min(total, safePage * pageSize) : total

  return (
    <div className={`flex flex-wrap items-center justify-between gap-2 text-xs text-muted ${borderless ? '' : 'border-t border-separator/70 pt-2.5'}`}>
      <span className="tabular-nums">
        第 {start}–{end} / 共 {total} {label}
      </span>
      <div className="flex flex-wrap items-center gap-2">
        <Select
          aria-label="每页显示数量"
          value={String(pageSize)}
          onChange={(k) => {
            if (k == null) return
            const next = Number(k)
            if (Number.isFinite(next)) {
              onPageSizeChange(next)
              onPageChange(1)
            }
          }}
          className="w-28"
        >
          <Label className="sr-only">每页显示数量</Label>
          <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
          <Select.Popover>
            <ListBox>
              {pageSizes.map((n) => {
                const text = n > 0 ? `${n} / 页` : '全部显示'
                return (
                  <ListBox.Item key={n} id={String(n)} textValue={text}>
                    {text}
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                )
              })}
            </ListBox>
          </Select.Popover>
        </Select>
        {totalPages > 1 && (
          <div className="flex items-center gap-1" role="navigation" aria-label="分页导航">
            <Button
              size="sm"
              variant="secondary"
              className="h-7 px-2 text-xs"
              isDisabled={safePage <= 1}
              onPress={() => onPageChange(safePage - 1)}
            >
              上一页
            </Button>
            <span className="px-1.5 tabular-nums text-foreground">
              {safePage} / {totalPages}
            </span>
            <Button
              size="sm"
              variant="secondary"
              className="h-7 px-2 text-xs"
              isDisabled={safePage >= totalPages}
              onPress={() => onPageChange(safePage + 1)}
            >
              下一页
            </Button>
          </div>
        )}
      </div>
    </div>
  )
}
