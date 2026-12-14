// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 积分构成：积分到期分布（按剩余天数、账号分色）、账号对比卡片、单账号逐包明细。
// 数据逐账号实时查上游（慢），与账号池页的到期提醒共用一份缓存：第一次进来自动查，之后切回来直接用缓存
// 并标出数据年龄，点「刷新」才实时查（同上游 8391a05）。
import { memo, useCallback, useEffect, useMemo, useRef, type RefObject } from 'react'
import { Accordion, Chip, Label, ListBox, Select, Surface, Table } from '@heroui/react'
import { useReducedMotion } from 'motion/react'
import { Bar, BarChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { ChevronDown } from '@gravity-ui/icons'
import { accountName } from '../../lib/accounts'
import { fmtTok } from '../../lib/format'
import { useNow, useStoredChoice } from '../../lib/hooks'
import type { TipProps } from '../../lib/chart'
import {
  activePackageAccounts, expiryTone, missingActivePackageUids, pkAccountColorMap, pkAccountSegments, pkBySource, pkColor, pkDetailGroups, pkDetailLimit,
  pkDetailLimitValue, pkExpiryDateTime, pkExpiryText, pkSourceKey, PK_SORT_OPTIONS, summarizeCreditDays, VIZ_OTHER, type CreditDayRow,
  type PkSortMode,
} from '../../lib/packages'
import { useAccountNames, useConfig, useOverview, usePackages, useProviders } from '../../lib/queries'
import { targetName } from '../../lib/targets'
import type { CreditPackage, PackageAccount } from '../../lib/types'
import { ChartTooltipCard, ChartTooltipPortal, ChartTooltipRow } from '../../components/ChartTooltip'
import { BusyButton, Empty, Loaded } from '../../components/Feedback'
import { Hint } from '../../components/Hint'
import { Panel } from '../../components/Panel'
import { ProviderQuota } from '../../components/ProviderQuota'

export function PackagesPage() {
  const query = usePackages()
  const providers = useProviders()
  const overview = useOverview()
  const providersFirst = overview.data?.total === 0
  const disabledCount = overview.data?.disabled ?? 0
  const cfg = useConfig()
  const limit = pkDetailLimit(cfg.data?.config)
  const names = useAccountNames()
  // 接口不带备注，从总览补上，下面各处的账号名都用 accountName；同时用实时总览剔除已禁用/已移除的缓存项
  const list = useMemo(
    () => activePackageAccounts(query.data?.accounts, overview.data?.accounts).map((a) => ({ ...a, note: names.note(a.uid) })),
    [query.data, overview.data?.accounts, names],
  )
  // 异步恢复（批量/定时测活、外部接口、热加载加号）使实时总览多出缓存里没有的未禁用账号时，自动补刷一次
  const missingKey = useMemo(
    () => missingActivePackageUids(query.data?.accounts, overview.data?.accounts).join(','),
    [query.data, overview.data?.accounts],
  )
  const autoRefetchedKey = useRef('')
  const refetchPackages = query.refetch
  useEffect(() => {
    if (!missingKey) {
      autoRefetchedKey.current = ''
      return
    }
    if (!query.data || query.isFetching || query.isError || autoRefetchedKey.current === missingKey) return
    autoRefetchedKey.current = missingKey
    void refetchPackages()
  }, [missingKey, query.data, query.isFetching, query.isError, refetchPackages])
  const colorOf = useMemo(() => sourceColors(list), [list])
  const [sortMode, setSortMode] = useStoredChoice<PkSortMode>('wb2api.pkSort', PK_SORT_OPTIONS.map((o) => o.id), 'end_asc')
  const providerDisabled = useMemo(
    () => (providers.data?.accounts || []).filter((a) => a.disabled).length,
    [providers.data],
  )
  const quotaPanel = providers.data?.accounts.length || providers.isError ? (
    <Panel
      title="Trae / Qoder / 商汤小浣熊 账号额度"
      desc={
        '各账号独立展示官方余额、已用额度与原单位；仅展示未停止派发的账号' +
        (providerDisabled > 0 ? `（不含 ${providerDisabled} 个已停止派发）` : '') +
        '，首次查看自动查询，之后点「刷新额度」更新。'
      }
    >
      <Loaded query={providers} rows={2}>{({ accounts }) => {
        const active = accounts.filter((a) => !a.disabled)
        if (!active.length) return <Empty title={providerDisabled > 0 ? '没有未停止派发的账号' : '没有账号'} />
        return (
          <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
            {active.map((a) => <Surface key={a.account_id} variant="secondary" className="flex flex-col gap-2 rounded-2xl p-3.5">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="text-sm font-medium">{a.name}</span>
                {a.targets.map((t) => <Chip key={t} size="sm" variant="soft">{targetName(t)}</Chip>)}
              </div>
              <ProviderQuota account={a} />
            </Surface>)}
          </div>
        )
      }}</Loaded>
    </Panel>
  ) : null
  return (
    <>
      {providersFirst && quotaPanel}
      <Panel title={providers.data?.accounts.length ? 'WorkBuddy 积分到期分布' : '积分到期分布'} desc="按批次到期日聚合，颜色区分账号（仅统计未禁用账号；左轴标红 ≤3 天、标橙 4–7 天）">
        <Loaded query={query} rows={4}>{() => <ExpiryDistribution list={list} disabledCount={disabledCount} now={query.dataUpdatedAt} />}</Loaded>
      </Panel>
      <Panel
        title="账号对比"
        desc={query.data ? <CompareAgeDesc count={list.length} disabledCount={disabledCount} updatedAt={query.dataUpdatedAt} /> : '逐账号向上游实时查询'}
        actions={
          <>
            <Select aria-label="逐包明细排序" value={sortMode} onChange={(k) => k != null && setSortMode(k as PkSortMode)} className="w-32">
              <Label className="sr-only">逐包明细排序</Label>
              <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
              <Select.Popover>
                <ListBox>
                  {PK_SORT_OPTIONS.map((o) => <ListBox.Item key={o.id} id={o.id} textValue={o.label}>{o.label}<ListBox.ItemIndicator /></ListBox.Item>)}
                </ListBox>
              </Select.Popover>
            </Select>
            <BusyButton
              size="sm"
              variant="secondary"
              busy={query.isFetching}
              onPress={() => {
                autoRefetchedKey.current = ''
                void Promise.all([overview.refetch(), query.refetch()])
              }}
            >
              刷新
            </BusyButton>
          </>
        }
      >
        <Loaded query={query} rows={3}>{() => <Compare list={list} disabledCount={disabledCount} now={query.dataUpdatedAt} />}</Loaded>
      </Panel>
      {!providersFirst && quotaPanel}
      {query.data && list.filter((a) => !a.error).map((a) => <Detail key={a.uid} a={a} limit={limit} sortMode={sortMode} colorOf={colorOf} />)}
    </>
  )
}

/** 包来源 → 稳定色（按各账号里该来源的最大面额排序，跨账号同色即同类） */
function sourceColors(list: PackageAccount[]) {
  const size = new Map<string, number>()
  for (const a of list) for (const s of pkBySource(a.packages || [])) size.set(s.key, Math.max(size.get(s.key) ?? 0, s.size))
  const keys = [...size.keys()].sort((x, y) => size.get(y)! - size.get(x)!)
  return (key: string) => pkColor(keys.indexOf(key))
}

interface ExpiryRow { label: string; total: string; days: number; row: CreditDayRow; [uid: string]: unknown }

function ExpiryTip({ active, payload, coordinate, colors, chartRef, scrollRef }: TipProps & {
  colors: Map<string, string>
  chartRef: RefObject<HTMLDivElement | null>
  scrollRef: RefObject<HTMLDivElement | null>
}) {
  const r = payload?.[0]?.payload as ExpiryRow | undefined
  if (!active || !r) return null
  const segs = r.row.segments
  return (
    <ChartTooltipPortal chartRef={chartRef} scrollRef={scrollRef} coordinate={coordinate}>
      <ChartTooltipCard
        title={`${r.label} · 共 ${r.total} 积分`}
        footer={segs.length > 8 ? `…另有 ${segs.length - 8} 段` : undefined}
        className="max-w-80"
      >
        {segs.slice(0, 8).map((s, i) => (
          <ChartTooltipRow
            key={i}
            color={colors.get(s.uid) ?? VIZ_OTHER}
            label={`${s.accountName} · ${s.source}`}
            value={fmtTok(s.amount)}
            sub={`到期 ${pkExpiryDateTime(s.expiresAt)}（${pkExpiryText(s.expiresAt)}）`}
          />
        ))}
      </ChartTooltipCard>
    </ChartTooltipPortal>
  )
}

/** 数据年龄时钟独立更新，避免整页和堆叠柱状图每分钟被重渲染并重播动画 */
function CompareAgeDesc({ count, disabledCount, updatedAt }: { count: number; disabledCount: number; updatedAt: number }) {
  const now = useNow(60_000)
  const age = updatedAt ? Math.floor((now - updatedAt) / 60_000) : 0
  const scope = disabledCount > 0 ? `${count} 个账号（不含 ${disabledCount} 个已禁用）` : `${count} 个账号`
  return <>{scope} · {age > 0 ? age + ' 分钟前的数据，点「刷新」更新' : '实时查询上游'}</>
}

// now 取数据拉取时刻：剩余天数按查询那一刻算，与旧版一致；memo + useMemo 稳定引用，切换明细排序不重播柱状图动画
const ExpiryDistribution = memo(function ExpiryDistribution({ list, disabledCount, now }: { list: PackageAccount[]; disabledCount: number; now: number }) {
  const reducedMotion = useReducedMotion()
  const scrollRef = useRef<HTMLDivElement>(null)
  const chartRef = useRef<HTMLDivElement>(null)
  const summary = useMemo(() => summarizeCreditDays(list, now), [list, now])
  const colors = useMemo(() => pkAccountColorMap(list), [list])
  const uids = useMemo(
    () => [...colors.keys()].filter((uid) => summary.rows.some((r) => r.segments.some((s) => s.uid === uid))),
    [colors, summary],
  )
  const data = useMemo<ExpiryRow[]>(() => summary.rows.map((row) => {
    const d: ExpiryRow = { label: row.days === 0 ? '已到期' : row.days + ' 天', total: fmtTok(row.credits), days: row.days, row }
    for (const s of row.segments) d[s.uid] = ((d[s.uid] as number | undefined) ?? 0) + s.amount
    return d
  }), [summary])
  const renderTip = useCallback(
    (props: TipProps) => <ExpiryTip {...props} colors={colors} chartRef={chartRef} scrollRef={scrollRef} />,
    [colors],
  )
  const dayTones = useMemo(() => new Map(data.map((r) => [r.label, expiryTone(r.days)])), [data])
  const legend = useMemo(
    () => list.filter((a) => uids.includes(a.uid)).map((a) => ({ uid: a.uid, name: accountName(a), color: colors.get(a.uid) ?? VIZ_OTHER })),
    [list, uids, colors],
  )
  const foot = summary.accountCount + ' 个账号' +
    (disabledCount > 0 ? `（不含 ${disabledCount} 个已禁用）` : '') +
    (summary.unavailable ? ' · ' + summary.unavailable + ' 个未获取余额' : '')
  if (!data.length) return <><Empty title="暂无可汇总积分" /><p className="text-xs text-muted">{foot}</p></>
  const tick = { fill: 'var(--muted)', fontSize: 11 }
  return (
    <div className="flex flex-col gap-2">
      <div className="flex text-xs text-muted">
        <span className="w-16 shrink-0">剩余天数</span>
        <span className="flex-1 text-center">各账号该批剩余</span>
        <span className="w-16 shrink-0 text-right">剩余积分</span>
      </div>
      <div ref={scrollRef} className="max-h-72 overflow-x-hidden overflow-y-auto overscroll-contain">
        <div ref={chartRef}>
          <ResponsiveContainer width="100%" height={data.length * 30 + 8}>
            <BarChart data={data} layout="vertical" margin={{ top: 4, right: 0, bottom: 4, left: 0 }} barCategoryGap={9}>
              <XAxis type="number" hide />
              <YAxis
                yAxisId="days"
                type="category"
                dataKey="label"
                width={64}
                tick={(props) => <DaysTick {...props} tones={dayTones} />}
                tickLine={false}
                axisLine={false}
              />
              <YAxis yAxisId="total" type="category" dataKey="total" orientation="right" width={64} tick={{ ...tick, fontFamily: 'ui-monospace, monospace' }} tickLine={false} axisLine={false} />
              <Tooltip axisId="days" content={renderTip} cursor={{ fill: 'var(--surface-secondary)' }} wrapperStyle={{ display: 'none' }} isAnimationActive={false} />
              {uids.map((uid) => (
                <Bar key={uid} yAxisId="days" dataKey={uid} stackId="c" fill={colors.get(uid) ?? VIZ_OTHER} stroke="var(--surface)" strokeWidth={1.5} radius={[3, 3, 3, 3]} isAnimationActive={!reducedMotion} animationDuration={420} />
              ))}
            </BarChart>
          </ResponsiveContainer>
        </div>
      </div>
      {legend.length > 0 && (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted">
          {legend.map((l) => (
            <span key={l.uid} className="flex items-center gap-1.5">
              <span className="size-2.5 rounded-sm" style={{ background: l.color }} />
              {l.name}
            </span>
          ))}
        </div>
      )}
      <p className="border-t border-separator pt-2 text-xs text-muted">{foot}</p>
    </div>
  )
})

function DaysTick({ x = 0, y = 0, payload, tones }: {
  x?: string | number
  y?: string | number
  payload?: { value?: string }
  tones: Map<string, string>
}) {
  const label = payload?.value ?? ''
  const tone = tones.get(label)
  const cls = tone === 'danger' ? 'fill-current font-semibold text-danger'
    : tone === 'warning' ? 'fill-current font-semibold text-warning'
    : 'fill-current text-muted'
  return (
    <text x={Number(x) - 6} y={Number(y)} dy={4} textAnchor="end" fontSize={11} className={cls}>
      {label}
    </text>
  )
}

/** 细条：各段按占比铺满（颜色 + 不透明度由调用方给），段间留 2px 缝 */
function MiniBar({ parts, label }: { parts: { key: string; width: number; color: string; opacity?: number; title: string }[]; label: string }) {
  return (
    <div role="group" aria-label={label} className="flex h-1.5 gap-0.5 overflow-hidden rounded-full bg-surface-secondary">
      {parts.map((p) => (
        <Hint key={p.key} tip={p.title} className="h-full min-w-0.5" style={{ flex: `${p.width} 1 0`, background: p.color, opacity: p.opacity }} />
      ))}
    </div>
  )
}

function Compare({ list, disabledCount, now }: { list: PackageAccount[]; disabledCount: number; now: number }) {
  const colorOf = useMemo(() => sourceColors(list), [list])
  const accountColors = useMemo(() => pkAccountColorMap(list), [list])
  if (!list.length) return <Empty title={disabledCount > 0 ? '没有未禁用的账号' : '没有账号'} />
  const maxRemain = Math.max(1, ...list.map((a) => Number(a.remain || 0)))
  return (
    <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
      {list.map((a) => {
        const name = accountName(a)
        if (a.error) {
          return (
            <Surface key={a.uid} variant="secondary" className="flex flex-col gap-1 rounded-2xl p-3.5">
              <span className="font-medium">{name} <span className="font-mono text-xs text-muted">{a.realm}</span></span>
              <span className="text-sm text-warning">查询失败：{a.error}</span>
            </Surface>
          )
        }
        const srcs = pkBySource(a.packages || [])
        const total = Math.max(1, Number(a.size || 0))
        const expiry = pkAccountSegments(a, now)
        const expiryTotal = Math.max(1, expiry.reduce((s, x) => s + x.amount, 0))
        return (
          <Surface key={a.uid} variant="secondary" className="flex flex-col gap-2 rounded-2xl p-3.5">
            <div className="flex items-baseline justify-between gap-2">
              <span className="truncate font-medium">{name} <span className="font-mono text-xs text-muted">{a.realm}</span></span>
              <span className="text-xs text-muted tabular-nums">占最高 {((Number(a.remain || 0) / maxRemain) * 100).toFixed(0)}%</span>
            </div>
            <div className="flex items-baseline gap-2">
              <span className="text-[22px] leading-7 font-semibold tracking-tight tabular-nums">{fmtTok(a.remain)}</span>
              <span className="text-xs text-muted tabular-nums">共 {fmtTok(a.size)} · {(a.packages || []).length} 个包</span>
            </div>
            <div className="flex flex-col gap-1">
              <span className="text-[11px] text-muted">来源构成</span>
              <MiniBar label="积分来源构成" parts={srcs.map((s) => ({ key: s.key, width: s.size / total, color: colorOf(s.key), title: s.name + ' ' + fmtTok(s.size) }))} />
            </div>
            {expiry.length > 0 && (
              <div className="flex flex-col gap-1">
                <span className="text-[11px] text-muted">到期分布（按到期先后，越临期越鲜明）</span>
                <MiniBar
                  label="积分到期分布"
                  parts={expiry.map((s, i) => ({
                    key: String(i),
                    width: s.amount / expiryTotal,
                    color: accountColors.get(a.uid) ?? 'var(--accent)',
                    opacity: s.days != null && s.days <= 3 ? 1 : s.days != null && s.days <= 7 ? 0.85 : 0.62,
                    title: s.source + ' ' + fmtTok(s.amount) + ' 积分，到期 ' + pkExpiryDateTime(s.expiresAt) + '（' + pkExpiryText(s.expiresAt) + '）',
                  }))}
                />
              </div>
            )}
            <div className="flex flex-wrap gap-x-3 gap-y-1 pt-0.5 text-xs text-muted">
              {srcs.map((s) => (
                <span key={s.key} className="flex items-center gap-1.5">
                  <span className="size-2 rounded-sm" style={{ background: colorOf(s.key) }} />
                  {s.name.replace(/^CodeBuddy/, '')} ×{s.n} · {fmtTok(s.size)}{s.minCreated ? ' · 首发 ' + s.minCreated.slice(5) : ''}
                </span>
              ))}
            </div>
          </Surface>
        )
      })}
    </div>
  )
}

function PackTable({ packs, colorOf, label }: { packs: CreditPackage[]; colorOf: (key: string) => string; label: string }) {
  return (
    <Table variant="secondary">
      <Table.ScrollContainer>
        <Table.Content aria-label={label} className="min-w-[640px]">
          <Table.Header>
            <Table.Column isRowHeader>包名 / 来源</Table.Column>
            <Table.Column className="text-right">面额</Table.Column>
            <Table.Column className="text-right">剩余</Table.Column>
            <Table.Column className="text-right">已用</Table.Column>
            <Table.Column className="text-right">发放</Table.Column>
            <Table.Column className="text-right">到期</Table.Column>
          </Table.Header>
          <Table.Body>
            {packs.map((p, i) => {
              const sub = (p.sub_product_code || '').replace(/^sp_tcaca_codebuddyide_?/, '') || (p.package_code || '').replace(/^TCACA_/, '')
              return (
                <Table.Row key={i} id={i}>
                  <Table.Cell>
                    <span className="flex items-start gap-2">
                      <span className="mt-1.5 size-2.5 shrink-0 rounded-sm" style={{ background: colorOf(pkSourceKey(p)) }} />
                      <span className="flex flex-col">
                        {p.name || '(未命名)'}
                        {sub && <span className="font-mono text-xs text-muted">{sub}</span>}
                      </span>
                    </span>
                  </Table.Cell>
                  <Table.Cell className="text-right font-mono tabular-nums">{fmtTok(p.size)}</Table.Cell>
                  <Table.Cell className="text-right font-mono tabular-nums">{fmtTok(p.remain)}</Table.Cell>
                  <Table.Cell className="text-right font-mono tabular-nums">{fmtTok(p.used)}</Table.Cell>
                  <Table.Cell className="whitespace-nowrap text-right font-mono tabular-nums">{(p.created_at || '').slice(0, 16).replace('T', ' ') || '—'}</Table.Cell>
                  <Table.Cell className="whitespace-nowrap text-right font-mono tabular-nums">
                    {(p.end_time || '').slice(0, 10) || '—'}
                    {p.refresh && p.end_time && <span className="ml-1 font-sans text-xs text-muted">刷新</span>}
                  </Table.Cell>
                </Table.Row>
              )
            })}
          </Table.Body>
        </Table.Content>
      </Table.ScrollContainer>
    </Table>
  )
}

/** 单账号逐包明细：按排序规则（默认最早到期）展示前 N 条，其余未用完的包和已用完的包各自折叠 */
function Detail({ a, limit, sortMode, colorOf }: { a: PackageAccount; limit: number; sortMode: PkSortMode; colorOf: (key: string) => string }) {
  const g = pkDetailGroups(a.packages || [], limit, sortMode)
  const name = accountName(a) + ' · ' + (a.realm || '')
  return (
    <Panel
      title={name}
      desc={
        '余额 ' + fmtTok(a.remain) + ' / 总额 ' + fmtTok(a.size) + ' · 可用 ' + (g.visible.length + g.rest.length) + ' 个包' +
        (g.used.length ? ' / 已用完 ' + g.used.length + ' 个' : '') + ' · 默认展示' + (sortMode === 'size_desc' ? '面额最大 ' : '最早到期 ') + pkDetailLimitValue(limit) + ' 条'
      }
      contentClassName="flex flex-col gap-2"
    >
      {g.visible.length > 0 ? <PackTable packs={g.visible} colorOf={colorOf} label={name + ' 积分包'} /> : <Empty title="没有未用完的积分包" />}
      {(g.rest.length > 0 || g.used.length > 0) && (
        <Accordion allowsMultipleExpanded>
          {g.rest.length > 0 ? (
            <Accordion.Item id="rest">
              <Accordion.Heading>
                <Accordion.Trigger className="text-sm">
                  其余未用完 {g.rest.length} 个包（面额合计 {fmtTok(g.restSize)} · 剩余 {fmtTok(g.restRemain)}）
                  <Accordion.Indicator><ChevronDown /></Accordion.Indicator>
                </Accordion.Trigger>
              </Accordion.Heading>
              <Accordion.Panel><Accordion.Body><PackTable packs={g.rest} colorOf={colorOf} label="其余未用完的包" /></Accordion.Body></Accordion.Panel>
            </Accordion.Item>
          ) : null}
          {g.used.length > 0 ? (
            <Accordion.Item id="used">
              <Accordion.Heading>
                <Accordion.Trigger className="text-sm">
                  已用完 {g.used.length} 个包（面额合计 {fmtTok(g.usedSize)}）
                  <Accordion.Indicator><ChevronDown /></Accordion.Indicator>
                </Accordion.Trigger>
              </Accordion.Heading>
              <Accordion.Panel><Accordion.Body><PackTable packs={g.used} colorOf={colorOf} label="已用完的包" /></Accordion.Body></Accordion.Panel>
            </Accordion.Item>
          ) : null}
        </Accordion>
      )}
    </Panel>
  )
}
