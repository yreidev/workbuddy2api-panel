// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import type { ReactNode } from 'react'
import { CircleInfo } from '@gravity-ui/icons'
import { Button, Card, Popover } from '@heroui/react'

/** 页面里的一块：标题 + 说明 + 右侧操作 + 内容 */
export function Panel({ title, desc, actions, children, className = '', contentClassName }: {
  title?: ReactNode
  desc?: ReactNode
  actions?: ReactNode
  children?: ReactNode
  className?: string
  contentClassName?: string
}) {
  return (
    <Card className={className}>
      {(title || actions) && (
        <Card.Header className="flex flex-row flex-wrap items-center gap-x-3 gap-y-2">
          <div className="min-w-0">
            {title && <Card.Title>{title}</Card.Title>}
            {desc && <Card.Description>{desc}</Card.Description>}
          </div>
          {actions && <div className="flex w-full flex-wrap items-center gap-2 sm:ml-auto sm:w-auto">{actions}</div>}
        </Card.Header>
      )}
      {children !== undefined && <Card.Content className={contentClassName}>{children}</Card.Content>}
    </Card>
  )
}

/**
 * 统一统计指标单元格：放进 MetricStrip（无外层独立卡片墙）或独立使用时保持一致的字重与排版层级。
 * 数值用 22px font-medium + tabular-nums，靠尺度而非全员粗黑与标签拉开层次。
 */
export function Stat({ label, value, tone, icon, sub, children, className = '', bare = false }: {
  label: ReactNode
  value: ReactNode
  tone?: 'success' | 'warning' | 'danger'
  icon?: ReactNode
  sub?: ReactNode
  children?: ReactNode
  className?: string
  /** 置于 MetricStrip 内部时去掉外框，仅靠网格分隔 */
  bare?: boolean
}) {
  const color = tone === 'success' ? 'text-success' : tone === 'warning' ? 'text-warning' : tone === 'danger' ? 'text-danger' : 'text-foreground'
  const iconTone = tone === 'success' ? 'text-success'
    : tone === 'warning' ? 'text-warning'
    : tone === 'danger' ? 'text-danger'
    : 'text-muted'
  const shell = bare
    ? `flex min-w-0 flex-col gap-1 px-4 py-3 ${className}`
    : `flex min-w-0 flex-col gap-1 rounded-2xl border border-separator bg-surface px-4 py-3 ${className}`
  return (
    <div className={shell}>
      <div className="flex items-center justify-between gap-2">
        <span className="truncate text-xs text-muted">{label}</span>
        {icon && <span className={`shrink-0 ${iconTone}`} aria-hidden="true">{icon}</span>}
      </div>
      <span className={`text-[22px] leading-7 font-medium tracking-tight tabular-nums ${color}`}>{value}</span>
      {children}
      {sub && <span className="text-xs leading-4.5 text-muted tabular-nums">{sub}</span>}
    </div>
  )
}

/** 紧凑指标条：把一组关联指标收纳进单个通透面块，用细分隔线代替满屏独立卡片墙 */
export function MetricStrip({ children, className = '' }: { children: ReactNode; className?: string }) {
  return (
    <div className={`grid overflow-hidden rounded-2xl border border-separator bg-surface divide-y divide-separator/70 sm:divide-y-0 sm:divide-x ${className}`}>
      {children}
    </div>
  )
}

/** prompt / completion 构成条（宽度按百分比，随列宽伸缩） */
export function MixBar({ prompt, completion, total, className = '' }: { prompt?: number; completion?: number; total?: number; className?: string }) {
  const t = Number(total || 0)
  if (!t) return null
  const w = (v?: number) => Math.max(0, Math.min(100, Number(v || 0) / t * 100))
  return (
    <span className={`flex h-1 w-full overflow-hidden rounded-full bg-surface-secondary ${className}`} aria-hidden="true">
      <span className="h-full bg-(--viz-1)" style={{ width: w(prompt) + '%' }} />
      <span className="h-full bg-(--viz-2)" style={{ width: w(completion) + '%' }} />
    </span>
  )
}

/**
 * 点一下看说明（手机上没有悬停，原先藏在 title 悬停提示里的内容都改用它）。
 */
export function InfoTip({ label = '查看说明', children }: { label?: string; children: ReactNode }) {
  return (
    <Popover>
      <Button isIconOnly aria-label={label} size="sm" variant="ghost" className="size-6 min-w-6 shrink-0 text-muted">
        <CircleInfo className="size-3.5" />
      </Button>
      <Popover.Content className="max-w-xs">
        <Popover.Dialog>
          <div className="whitespace-pre-line text-sm leading-6">{children}</div>
        </Popover.Dialog>
      </Popover.Content>
    </Popover>
  )
}
