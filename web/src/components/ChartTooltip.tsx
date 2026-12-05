// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 统一的语义化图表提示气泡：与 HeroUI 浮层配色、圆角和深浅色主题保持一致。
import { useLayoutEffect, useRef, type ReactNode, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { placeChartTooltip } from '../lib/chart'

export function ChartTooltipPortal({ chartRef, scrollRef, coordinate, children }: {
  chartRef: RefObject<HTMLElement | null>
  scrollRef?: RefObject<HTMLElement | null>
  coordinate?: { x?: number; y?: number }
  children: ReactNode
}) {
  const tipRef = useRef<HTMLDivElement>(null)
  const applyRef = useRef<() => void>(() => {})
  const x = coordinate?.x
  const y = coordinate?.y

  useLayoutEffect(() => {
    const apply = () => {
      const tip = tipRef.current
      const chart = chartRef.current
      if (!tip || !chart) return
      const pos = placeChartTooltip(
        chart.getBoundingClientRect(),
        { x, y },
        { width: tip.offsetWidth, height: tip.offsetHeight },
        { width: window.innerWidth, height: window.innerHeight },
        scrollRef?.current?.getBoundingClientRect(),
      )
      if (!pos) {
        tip.style.visibility = 'hidden'
        return
      }
      tip.style.transform = `translate3d(${Math.round(pos.left)}px, ${Math.round(pos.top)}px, 0)`
      tip.style.visibility = 'visible'
    }
    applyRef.current = apply
    apply()
  })

  useLayoutEffect(() => {
    const onViewportChange = () => applyRef.current()
    window.addEventListener('scroll', onViewportChange, true)
    window.addEventListener('resize', onViewportChange)
    return () => {
      window.removeEventListener('scroll', onViewportChange, true)
      window.removeEventListener('resize', onViewportChange)
    }
  }, [chartRef, scrollRef])

  if (typeof document === 'undefined') return null
  return createPortal(
    <div
      ref={tipRef}
      style={{ position: 'fixed', top: 0, left: 0, visibility: 'hidden', pointerEvents: 'none', zIndex: 50 }}
    >
      {children}
    </div>,
    document.body,
  )
}

export function ChartTooltipCard({ title, footer, className = '', children }: {
  title: ReactNode
  footer?: ReactNode
  className?: string
  children: ReactNode
}) {
  return (
    <div className={`min-w-44 rounded-xl border border-separator/80 bg-overlay/95 px-3 py-2.5 text-xs shadow-lg backdrop-blur-md ${className}`}>
      <div className="mb-1.5 font-medium text-foreground">{title}</div>
      <div className="flex flex-col gap-1">{children}</div>
      {footer && <div className="mt-2 border-t border-separator/70 pt-1.5 text-muted">{footer}</div>}
    </div>
  )
}

export function ChartTooltipRow({ color, label, value, sub }: {
  color?: string
  label: ReactNode
  value: ReactNode
  sub?: ReactNode
}) {
  return (
    <div className="flex flex-col gap-0.5">
      <div className="flex items-center gap-2">
        {color && <span className="size-2 shrink-0 rounded-full" style={{ background: color }} />}
        <span className="min-w-0 truncate text-muted">{label}</span>
        <span className="ml-auto pl-3 font-medium text-foreground tabular-nums">{value}</span>
      </div>
      {sub && <div className="ps-4 text-[11px] text-muted">{sub}</div>}
    </div>
  )
}
