// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 积分到期提醒：默认紧凑单行摘要，仅展开真正有到期批次或报错的账号（隐藏「没有会到期的积分」空占位行），
// 既不掩盖临期预警，又把桌面首屏空间让给账号列表主体。数据与积分构成页共用一份缓存。
import { useMemo, useState } from 'react'
import { ChevronDown, ChevronUp } from '@gravity-ui/icons'
import { Button, Card } from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { fmtTok } from '../../lib/format'
import { useNow, usePagedList } from '../../lib/hooks'
import { expiryTone, mergeExpiryAccounts, sortExpiryRows } from '../../lib/packages'
import { qk, useAccountNames, usePackages } from '../../lib/queries'
import type { Account } from '../../lib/types'
import { BusyButton, Loaded } from '../../components/Feedback'
import { DETAIL_PAGE_SIZES } from '../../lib/pagination'
import { Pagination } from '../../components/Pagination'
import { InfoTip } from '../../components/Panel'

const DOT = { danger: 'bg-danger', warning: 'bg-warning', success: 'bg-success' } as const
const TONE_TEXT = { danger: 'text-danger', warning: 'text-warning', success: 'text-muted' } as const
const dayWord = (days: number) => (days === 0 ? '今天到期' : days === 1 ? '明天到期' : days + ' 天后到期')

export function ExpiryReminder({ accounts, filterKey }: { filterKey: string; accounts: Account[] | null | undefined }) {
  const qc = useQueryClient()
  const query = usePackages(false)
  const now = useNow(60_000)
  const names = useAccountNames()
  const [expanded, setExpanded] = useState(false)
  const [showNoExpiry, setShowNoExpiry] = useState(false)
  const list = useMemo(() => mergeExpiryAccounts(query.data?.accounts, accounts), [query.data, accounts])
  const rows = useMemo(() => sortExpiryRows(list, now), [list, now])
  const activeRows = useMemo(() => rows.filter(({ a, r }) => !!a.error || !!r), [rows])
  const idleCount = rows.length - activeRows.length
  const age = query.dataUpdatedAt ? Math.floor((now - query.dataUpdatedAt) / 60_000) : 0

  if (!rows.length) return null

  const urgent = activeRows.find(({ r }) => !!r)
  const urgentTone = urgent?.r ? expiryTone(urgent.r.first.days) : 'success'

  const details = <Rows shown={showNoExpiry ? rows : activeRows} filterKey={JSON.stringify([filterKey, showNoExpiry])}
    showNoExpiry={showNoExpiry} idleCount={idleCount} onToggleIdle={() => setShowNoExpiry((v) => !v)} />
  return (
    <Card
      aria-label="积分到期提醒"
      className="px-4 py-2.5"
    >
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2.5 gap-y-1 text-sm">
          <span className="inline-flex shrink-0 items-center gap-1 font-medium text-foreground">
            积分到期提醒
            <InfoTip label="到期提醒说明">
              签到、任务发的积分包约一个月失效，用不完的部分到期直接作废；订阅、体验这类按周期刷新的包，按刷新时刻算。
              这里仅统计未禁用账号，按每个账号最近要到期的一批估算：日均需耗 = 该批剩余 ÷ 距到期天数。
              打开页面默认读取本地快照（仅最早一批）；点「检查上游」逐账号实时查询上游全部批次（账号多时需稍等）。
            </InfoTip>
          </span>
          {activeRows.length === 0 ? (
            <span className="text-xs text-muted">当前 {rows.length} 个账号暂无即将到期的积分批次</span>
          ) : (
            <span className="min-w-0 truncate text-xs text-muted tabular-nums">
              <span className={`font-medium ${TONE_TEXT[urgentTone]}`}>{activeRows.length} 个账号有到期批次</span>
              {urgent?.r && (
                <>
                  {' · '}最近：{names.name(urgent.a.uid, urgent.a.nickname)}{' '}
                  <span className="font-medium text-foreground">{dayWord(urgent.r.first.days)}</span>（{fmtTok(urgent.r.first.remain)} 分，日均 ≥{fmtTok(urgent.r.daily)}）
                </>
              )}
              {query.data && age > 0 && <> · {age} 分钟前检查</>}
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {rows.length > 0 && (
            <Button
              size="sm"
              variant="ghost"
              className="h-7 px-2 text-xs text-muted"
              onPress={() => setExpanded((v) => !v)}
            >
              {expanded ? '收起' : `查看明细（${activeRows.length}）`}
              {expanded ? <ChevronUp className="size-3.5" /> : <ChevronDown className="size-3.5" />}
            </Button>
          )}
          <BusyButton size="sm" variant="secondary" className="h-7" busy={query.isFetching} onPress={() => { setExpanded(true); void qc.invalidateQueries({ queryKey: qk.overview }); void query.refetch() }}>
            检查上游
          </BusyButton>
        </div>
      </div>

      {expanded && (
        <div className="mt-2.5 border-t border-separator pt-2">
          {query.data === undefined && !query.error ? (
            details
          ) : (
            <Loaded query={query} rows={2}>
              {() => details}
            </Loaded>
          )}
        </div>
      )}
    </Card>
  )
}

function Rows({ shown, filterKey, showNoExpiry, idleCount, onToggleIdle }: {
  shown: ReturnType<typeof sortExpiryRows>
  filterKey: string
  showNoExpiry: boolean
  idleCount: number
  onToggleIdle: () => void
}) {
  const names = useAccountNames()
  const paged = usePagedList(shown, 'wb2api.expiryPageSize', filterKey, DETAIL_PAGE_SIZES)
  return (
    <div className="flex flex-col gap-1.5">
      {shown.length > 0 && (
        <div key={paged.page} className="max-h-64 divide-y divide-separator/70 overflow-y-auto overscroll-contain">
          {paged.items.map(({ a, r }) => (
            <div key={a.uid} className="flex items-start gap-2.5 py-2 text-sm">
              <span className={`mt-1.5 size-2 shrink-0 rounded-full ${a.error ? 'bg-muted' : DOT[r ? expiryTone(r.first.days) : 'success']}`} />
              <div className="flex min-w-0 flex-1 flex-col gap-0.5 sm:flex-row sm:gap-3">
                <span className="shrink-0 truncate font-medium sm:w-36">{names.name(a.uid, a.nickname)}</span>
                {a.error ? (
                  <span className="text-danger">查询失败：{a.error}</span>
                ) : !r ? (
                  <span className="text-muted">没有会到期的积分</span>
                ) : (
                  <div className="min-w-0 text-xs leading-5 sm:text-sm">
                    <span>
                      最近到期 <b className="font-mono font-medium tabular-nums">{r.first.date}</b>（{dayWord(r.first.days)}）· 该批{' '}
                      <b className="font-mono font-medium tabular-nums">{fmtTok(r.first.remain)}</b> 积分 · 到期前日均需耗 ≥
                      <b className="font-mono font-medium tabular-nums">{fmtTok(r.daily)}</b>
                      {r.week > r.first.remain && <> · 7 天内合计 {fmtTok(r.week)}</>}
                    </span>
                    {r.next.length > 0 && (
                      <div className="text-xs text-muted">
                        {r.next.map((b) => '随后 ' + b.date.slice(5) + ' · ' + fmtTok(b.remain)).join('　')}
                        {r.count > 4 && '　等 ' + r.count + ' 批'}
                      </div>
                    )}
                  </div>
                )}
              </div>
            </div>
          ))}
        </div>
      )}
      <Pagination {...paged.controls} label="个账号" />
      {idleCount > 0 && (
        <div className="flex items-center justify-between pt-0.5 text-xs text-muted">
          <span>另有 {idleCount} 个账号暂无近期到期积分</span>
          <Button size="sm" variant="ghost" className="h-6 min-w-0 px-2 text-xs text-muted" onPress={onToggleIdle}>
            {showNoExpiry ? '隐藏无到期项' : '显示全部'}
          </Button>
        </div>
      )}
    </div>
  )
}
