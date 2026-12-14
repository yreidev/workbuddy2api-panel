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
 * 统计指标单元格：保留原版柔和彩底图标徽章与清晰字级，放进 MetricStrip 时共乘一张浮起白卡并用细线分隔。
 */
export function Stat({ label, value, tone, icon, sub, children, className = '', bare = false }: {
  label: ReactNode
  value: ReactNode
  tone?: 'success' | 'warning' | 'danger'
  icon?: ReactNode
  sub?: ReactNode
  children?: ReactNode
  className?: string
  /** 置于 MetricStrip 内部时去掉外层卡片，仅靠网格分隔 */
  bare?: boolean
}) {
  const color = tone === 'success' ? 'text-success' : tone === 'warning' ? 'text-warning' : tone === 'danger' ? 'text-danger' : 'text-foreground'
  const iconTone = tone === 'success' ? 'bg-success/12 text-success'
    : tone === 'warning' ? 'bg-warning/12 text-warning'
    : tone === 'danger' ? 'bg-danger/12 text-danger'
    : 'bg-default text-muted'
  const body = (
    <>
      <div className="flex items-start justify-between gap-2">
        <span className={`text-[22px] leading-7 font-semibold tracking-tight tabular-nums ${color}`}>{value}</span>
        {icon && (
          <span className={`flex size-8 shrink-0 items-center justify-center rounded-xl ${iconTone}`} aria-hidden="true">
            {icon}
          </span>
        )}
      </div>
      <span className="truncate text-xs text-muted">{label}</span>
      {children}
      {sub && <span className="text-xs leading-4.5 text-muted tabular-nums">{sub}</span>}
    </>
  )
  if (bare) {
    return <div className={`flex min-w-0 flex-col gap-1 px-4 py-3.5 ${className}`}>{body}</div>
  }
  return <Card className={`gap-1 p-4 transition-shadow duration-200 hover:shadow-sm ${className}`}>{body}</Card>
}

/** 紧凑指标条：沿用 HeroUI 原版浮起白卡质感，用细分隔线收纳一组关联指标 */
export function MetricStrip({ children, className = '' }: { children: ReactNode; className?: string }) {
  return (
    <Card className="overflow-hidden p-0">
      <div className={`grid divide-y divide-separator/70 sm:divide-y-0 sm:divide-x ${className}`}>
        {children}
      </div>
    </Card>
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
