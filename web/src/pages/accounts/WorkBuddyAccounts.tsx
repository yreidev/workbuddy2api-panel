// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// WorkBuddy 账号池：紧凑状态与积分条（点击状态直接筛选，并在列表区显式展示当前筛选标记）+ 提醒条 +
// 账号卡片/表格（1440px 表格无裁切）+ 批量任务 + 账号分组 + 模型锁池。
import { useCallback, useMemo, useState, type ReactNode } from 'react'
import { ChevronDown, CreditCard, Pulse, Xmark } from '@gravity-ui/icons'
import {
  Button, Card, Checkbox, Chip, Dropdown, Label, ListBox, Select, Table, ToggleButton, ToggleButtonGroup, useMediaQuery, type Selection, type SortDescriptor,
} from '@heroui/react'
import {
  accountHealth, accountName, activeRateLimits, CARD_SORT_OPTIONS, cardSortKey, filterAccounts, fmtCredits2, MANUAL_DISABLE_REASON, parseCardSort, poolCredits, sortAccounts,
  summarizeAccountStates, type AccountSortKey, type RealmSummary, type StatusFilter,
} from '../../lib/accounts'
import { post } from '../../lib/api'
import { ago } from '../../lib/format'
import { toastError, useNow, usePagedList, useStartedToast, useStoredChoice } from '../../lib/hooks'
import { useGroups } from '../../lib/queries'
import type { Account, Overview, ProxyAccount } from '../../lib/types'
import { AddAccountModal } from '../../components/AddAccountModal'
import { Empty } from '../../components/Feedback'
import { FloatingActionBar } from '../../components/FloatingActionBar'
import { Pagination } from '../../components/Pagination'
import { Panel } from '../../components/Panel'
import { AccountButtons } from './AccountButtons'
import { AccountCard } from './AccountCard'
import { AccountName, CreditsCell, GroupLine, StatusCell, UsageChips } from './AccountCells'
import { AccountDrawer } from './AccountDrawer'
import { BindProxyModal } from './BindProxyModal'
import { ExpiryReminder } from './ExpiryReminder'
import { ExportActions, SelectionCheckbox } from './ExportBar'
import { BatchLivenessModal, LivenessModal } from './LivenessModal'
import { ModelLocks } from './ModelLocks'
import { ProxyReminder } from './ProxyReminder'
import { TasksModal } from './TasksModal'
import { useAccountActions } from './useAccountActions'

const VIEWS = ['cards', 'table'] as const

const STATUS_LABELS: Record<StatusFilter, string> = {
  all: '全部',
  ok: '可用',
  cooling: '冷却中',
  disabled: '已禁用',
  paused: '已暂停选号',
  blocked: '因代理暂停',
}

const PRIMARY_BATCH: { path: string; label: string; done: string }[] = [
  { path: 'checkin_all', label: '全部签到', done: '全部签到已开始' },
]

const MORE_BATCH: { path: string; label: string; done: string }[] = [
  { path: 'travel_all', label: '旅行巡检', done: '旅行巡检已开始（含领养链路）' },
  { path: 'activity_all', label: '活跃上报', done: '活跃上报已开始' },
  { path: 'keepalive_all', label: '全部保活', done: '全部保活已开始' },
]

export function WorkBuddyAccounts({ filterKey, data, fetchedAt, status: controlledStatus, onStatusChange, region = 'all', onRegionChange, realmSummary, workBuddyOnly }: {
  filterKey: string
  data: Overview
  fetchedAt: number
  status?: StatusFilter
  onStatusChange?: (next: StatusFilter) => void
  region?: string
  onRegionChange?: (next: string) => void
  realmSummary?: { cn: RealmSummary; global: RealmSummary }
  workBuddyOnly?: { filters: ReactNode; accounts: Account[]; clear: () => void; groupPanel: ReactNode }
}) {
  const isDesktop = useMediaQuery('(min-width: 1024px)')
  const groupsData = useGroups().data
  const groupNames = useMemo(() => new Map((groupsData ?? []).map((g) => [g.id, g.name])), [groupsData])
  const [localStatus, setLocalStatus] = useState<StatusFilter>('all')
  const status = controlledStatus ?? localStatus
  const setStatus = onStatusChange ?? setLocalStatus
  const [sort, setSort] = useState<SortDescriptor | undefined>()
  const [view, setView] = useStoredChoice('wb2api.accountsView', VIEWS, 'cards')
  const cards = !isDesktop || view === 'cards'
  const [detail, setDetail] = useState<string | null>(null)
  const [tasksOf, setTasksOf] = useState<string | null>(null)
  const [livenessOf, setLivenessOf] = useState<string | null>(null)
  const [reloginOf, setReloginOf] = useState<string | null>(null)
  const [bindUids, setBindUids] = useState<string[] | null>(null)
  const { busy, run, confirmEl } = useAccountActions(setTasksOf, setLivenessOf, setReloginOf)

  const px = data.proxies
  const proxiesInUse = !!px && (px.pools > 0 || px.proxies > 0 || px.require_bound)
  const proxyOf = useCallback((uid: string): ProxyAccount | undefined => px?.accounts?.[uid], [px])
  const onBind = proxiesInUse ? (uids: string[]) => setBindUids(uids) : undefined

  const accounts = useMemo(() => data.accounts || [], [data.accounts])
  const accountByUid = useMemo(() => new Map(accounts.map((a) => [a.uid, a])), [accounts])
  const visibleAccounts = workBuddyOnly?.accounts ?? accounts
  const summaryAccounts = workBuddyOnly ? visibleAccounts : accounts
  const summaryCounts = useMemo(() => {
    if (!workBuddyOnly || visibleAccounts === accounts) {
      return {
        total: data.total,
        healthy: data.healthy,
        cooling: data.cooling,
        disabled: data.disabled,
        paused: data.paused,
        blocked: data.proxy_blocked ?? 0,
      }
    }
    return summarizeAccountStates(visibleAccounts, fetchedAt)
  }, [workBuddyOnly, visibleAccounts, accounts, data, fetchedAt])
  const pool = useMemo(() => poolCredits(summaryAccounts), [summaryAccounts])
  const disabledCount = summaryCounts.disabled
  const poolMax = pool.max
  const rows = useMemo(
    () => sortAccounts(filterAccounts(visibleAccounts, fetchedAt, status, ''), (sort?.column as AccountSortKey) ?? null, sort?.direction === 'descending'),
    [visibleAccounts, fetchedAt, status, sort],
  )
  const paged = usePagedList(rows, 'wb2api.accountsPageSize', JSON.stringify([filterKey, status, sort]))
  const pageRows = paged.items
  const pageHealth = useMemo(() => pageRows.map((a) => accountHealth(a, fetchedAt)), [pageRows, fetchedAt])

  const detailAcct = detail ? accountByUid.get(detail) ?? null : null
  const detailHealth = useMemo(() => (detailAcct ? accountHealth(detailAcct, fetchedAt) : null), [detailAcct, fetchedAt])
  const needsSecondTick = useMemo(() => {
    if ((data.model_locks?.length ?? 0) > 0) return true
    if (detailHealth?.coolEnd != null || (detailAcct && activeRateLimits(detailAcct).some((m) => m.kind !== 'model_unavailable'))) return true
    for (let i = 0; i < pageRows.length; i++) {
      if (pageHealth[i].coolEnd != null) return true
      if (activeRateLimits(pageRows[i]).some((m) => m.kind !== 'model_unavailable')) return true
    }
    return false
  }, [data.model_locks, detailHealth, detailAcct, pageRows, pageHealth])
  const now = useNow(needsSecondTick ? 1000 : 30_000)

  // 多选：仅作用于当前筛选后的账号，分页下跨页保留已选项，避免每次切页丢失勾选
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set())
  const selectedAccounts = useMemo(
    () => rows.filter((a) => selectedIds.has(a.uid)),
    [rows, selectedIds],
  )
  const selected = useMemo(
    () => selectedAccounts.map((a) => a.uid),
    [selectedAccounts],
  )
  const allLivenessAccounts = useMemo(
    () => accounts.filter((a) => !a.proxy_blocked && (!a.disabled || a.disabled_reason !== MANUAL_DISABLE_REASON)),
    [accounts],
  )
  const pageSelection = useMemo<Selection>(
    () => new Set(pageRows.filter((a) => selectedIds.has(a.uid)).map((a) => a.uid)),
    [pageRows, selectedIds],
  )
  const pageSelectedCount = pageSelection instanceof Set ? pageSelection.size : pageRows.length
  const toggleUid = useCallback((uid: string, on: boolean) => {
    setSelectedIds((prev) => {
      const next = new Set(prev)
      if (on) next.add(uid)
      else next.delete(uid)
      return next
    })
  }, [])
  const onTableSelect = useCallback((keys: Selection) => {
    setSelectedIds((prev) => {
      const next = new Set(prev)
      if (keys === 'all') {
        for (const a of pageRows) next.add(a.uid)
      } else {
        for (const a of pageRows) {
          if (keys.has(a.uid)) next.add(a.uid)
          else next.delete(a.uid)
        }
      }
      return next
    })
  }, [pageRows])
  const clearSelection = useCallback(() => setSelectedIds(new Set()), [])
  const nameOf = useCallback((uid: string) => {
    const a = accountByUid.get(uid)
    return a ? accountName(a) : uid.slice(0, 8)
  }, [accountByUid])
  const tasksAcct = tasksOf ? accountByUid.get(tasksOf) ?? null : null
  const livenessAcct = livenessOf ? accountByUid.get(livenessOf) ?? null : null
  const reloginAcct = reloginOf ? accountByUid.get(reloginOf) ?? null : null
  const closeRelogin = useCallback(() => setReloginOf(null), [])

  const tiles: { id: StatusFilter; label: string; value: number; color?: string }[] = [
    { id: 'all', label: workBuddyOnly ? '全部账号' : '全部', value: summaryCounts.total },
    { id: 'ok', label: '可用', value: summaryCounts.healthy, color: 'text-success' },
    { id: 'cooling', label: '冷却中', value: summaryCounts.cooling, color: summaryCounts.cooling > 0 ? 'text-warning' : 'text-muted' },
    { id: 'disabled', label: '已禁用', value: summaryCounts.disabled, color: summaryCounts.disabled > 0 ? 'text-danger' : 'text-muted' },
    { id: 'paused', label: '暂停选号', value: summaryCounts.paused },
  ]
  if (proxiesInUse || summaryCounts.blocked) {
    tiles.push({ id: 'blocked', label: '因代理暂停', value: summaryCounts.blocked, color: summaryCounts.blocked > 0 ? 'text-warning' : 'text-muted' })
  }
  const creditSum = pool.total > 0 ? `${pool.remain.toFixed(2)} / ${pool.total.toFixed(2)}` : pool.remain.toFixed(2)
  const creditNotes = [
    pool.unlimited > 0 ? `+${pool.unlimited} 企业不限` : '',
    disabledCount > 0 ? '不含已禁用' : '',
  ].filter(Boolean)

  const loadNotice = data.in_flight_full ? `${data.in_flight_full} 个账号满载（在途、RPM 或 TPM 达上限）` : ''
  const description = loadNotice || (!workBuddyOnly ? '全部签到同时覆盖 Trae 国内版，全部保活同时覆盖商汤小浣熊；其余批量任务作用于全部 WorkBuddy 账号。' : undefined)

  return (
    <>
      {/* 紧凑状态与积分摘要条：沿用 HeroUI 浮起白卡 + 柔灰/淡蓝筛选瓦片；国内外混池时附分域统计 */}
      <Card aria-label="WorkBuddy 状态与积分" className="gap-2.5 px-4 py-2.5">
        <div className="flex flex-col gap-2.5 lg:flex-row lg:items-center lg:justify-between">
          <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="按状态筛选">
            {tiles.map((t) => {
              const active = status === t.id
              return (
                <button
                  key={t.id}
                  type="button"
                  aria-pressed={active}
                  onClick={() => { setStatus(t.id) }}
                  className={`inline-flex cursor-pointer items-baseline gap-1.5 rounded-xl px-2.5 py-1.5 text-left transition-colors ${
                    active
                      ? 'bg-accent-soft text-accent-soft-foreground'
                      : 'bg-surface-secondary text-foreground hover:bg-default'
                  }`}
                >
                  <span className={`text-xs ${active ? 'text-accent-soft-foreground/85' : 'text-muted'}`}>{t.label}</span>
                  <span className={`text-sm font-semibold tabular-nums ${active ? 'text-accent-soft-foreground' : t.color ?? 'text-foreground'}`}>
                    {t.value}
                  </span>
                </button>
              )
            })}
          </div>

          <div className="flex flex-wrap items-center gap-x-5 gap-y-1 border-t border-separator/70 pt-2 text-xs text-muted lg:border-t-0 lg:border-l lg:pl-4 lg:pt-0">
            <div className="flex items-center gap-1.5">
              <span className="flex size-6 shrink-0 items-center justify-center rounded-lg bg-default text-muted" aria-hidden="true">
                <CreditCard className="size-3.5" />
              </span>
              <span>积分</span>
              <span className="font-mono text-sm font-semibold tabular-nums text-foreground">{creditSum}</span>
              {creditNotes.length > 0 && <span className="text-muted">（{creditNotes.join('，')}）</span>}
            </div>
            <div className="flex items-center gap-1.5">
              <span className="flex size-6 shrink-0 items-center justify-center rounded-lg bg-default text-muted" aria-hidden="true">
                <Pulse className="size-3.5" />
              </span>
              <span>粘性会话</span>
              <span className="font-mono text-sm font-semibold tabular-nums text-foreground">{data.sticky_sessions}</span>
            </div>
          </div>
        </div>

        {realmSummary && (
          <div className="flex flex-wrap items-center gap-2 border-t border-separator/70 pt-2 text-xs" role="group" aria-label="国内版与国际版分开统计">
            <span className="text-muted">分域统计</span>
            {([
              { id: 'cn' as const, label: '国内版', stat: realmSummary.cn },
              { id: 'global' as const, label: '国际版', stat: realmSummary.global },
            ]).map(({ id, label, stat }) => {
              const active = region === id
              const quota = stat.creditsTotal > 0 ? `${fmtCredits2(stat.remain)} / ${fmtCredits2(stat.creditsTotal)}` : fmtCredits2(stat.remain)
              return (
                <button
                  key={id}
                  type="button"
                  aria-pressed={active}
                  onClick={() => { onRegionChange?.(active ? 'all' : id) }}
                  className={`inline-flex cursor-pointer flex-wrap items-baseline gap-x-2 gap-y-0.5 rounded-xl px-2.5 py-1 text-left transition-colors tabular-nums ${
                    active
                      ? 'bg-accent-soft text-accent-soft-foreground'
                      : 'bg-surface-secondary text-foreground hover:bg-default'
                  }`}
                >
                  <span className="font-medium">{label}</span>
                  <span className={active ? 'text-accent-soft-foreground/85' : 'text-muted'}>
                    可用 <span className={active ? 'font-semibold text-accent-soft-foreground' : 'font-semibold text-success'}>{stat.healthy}</span>/{stat.total}
                  </span>
                  <span className={active ? 'text-accent-soft-foreground/85' : 'text-muted'}>
                    积分 <span className={`font-mono font-semibold ${active ? 'text-accent-soft-foreground' : 'text-foreground'}`}>{quota}</span>
                    {stat.unlimited > 0 && ` (+${stat.unlimited} 不限)`}
                  </span>
                </button>
              )
            })}
            {region !== 'all' && onRegionChange && (
              <Button size="sm" variant="ghost" className="h-6 min-w-0 px-2 text-xs text-muted" onPress={() => { onRegionChange('all') }}>
                查看全部地区
              </Button>
            )}
          </div>
        )}
      </Card>

      <ProxyReminder warnings={px?.warnings} />
      <ExpiryReminder filterKey={filterKey} accounts={summaryAccounts} />

      <Panel
        title={
          <span className="inline-flex flex-wrap items-center gap-2">
            <span>{workBuddyOnly ? '账号池' : 'WorkBuddy 账号'}</span>
            <span className="text-xs font-normal text-muted tabular-nums">
              {rows.length === visibleAccounts.length ? `${rows.length} 个` : `显示 ${rows.length} / ${visibleAccounts.length} 个`}
            </span>
          </span>
        }
        desc={description}
        actions={<BatchButtons livenessAccounts={allLivenessAccounts} />}
        contentClassName="flex flex-col gap-3"
      >
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex flex-wrap items-center gap-2.5">
            {workBuddyOnly && <div className="flex w-full flex-wrap items-center gap-2.5 sm:w-auto">{workBuddyOnly.filters}</div>}
            {status !== 'all' && (
              <span className="inline-flex items-center gap-1">
                <Chip size="sm" variant="soft" color="accent">状态：{STATUS_LABELS[status]}</Chip>
                <Button
                  isIconOnly
                  size="sm"
                  variant="ghost"
                  aria-label="清除状态筛选"
                  className="size-6 min-w-6 text-muted"
                  onPress={() => { setStatus('all') }}
                >
                  <Xmark className="size-3.5" />
                </Button>
              </span>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2.5">
            {cards && rows.length > 0 && (
              <SelectionCheckbox
                label={paged.totalPages > 1 ? '全选本页' : '全选'}
                isSelected={pageRows.length > 0 && pageSelectedCount === pageRows.length}
                isIndeterminate={pageSelectedCount > 0 && pageSelectedCount < pageRows.length}
                onChange={(v) => {
                  setSelectedIds((prev) => {
                    const next = new Set(prev)
                    for (const a of pageRows) {
                      if (v) next.add(a.uid)
                      else next.delete(a.uid)
                    }
                    return next
                  })
                }}
              >
                <span className="text-sm">{paged.totalPages > 1 ? '全选本页' : '全选'}</span>
              </SelectionCheckbox>
            )}
            {paged.totalPages > 1 && pageSelectedCount === pageRows.length && selected.length < rows.length && (
              <Button size="sm" variant="ghost" className="h-7 px-2 text-xs text-accent" onPress={() => setSelectedIds(new Set(rows.map((a) => a.uid)))}>
                选择全部 {rows.length} 个
              </Button>
            )}
            {cards && (
              <Select aria-label="排序" value={cardSortKey(sort)} onChange={(k) => { if (k != null) { setSort(parseCardSort(String(k))) } }} className="w-36">
                <Label className="sr-only">排序</Label>
                <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
                <Select.Popover>
                  <ListBox>
                    {CARD_SORT_OPTIONS.map((o) => <ListBox.Item key={o.id} id={o.id} textValue={o.label}>{o.label}<ListBox.ItemIndicator /></ListBox.Item>)}
                  </ListBox>
                </Select.Popover>
              </Select>
            )}
            {isDesktop && (
              <ToggleButtonGroup
                aria-label="显示方式"
                size="sm"
                selectionMode="single"
                disallowEmptySelection
                selectedKeys={[view]}
                onSelectionChange={(keys) => { const k = [...keys][0]; if (k === 'cards' || k === 'table') setView(k) }}
              >
                <ToggleButton id="cards">卡片</ToggleButton>
                <ToggleButton id="table">表格</ToggleButton>
              </ToggleButtonGroup>
            )}
          </div>
        </div>
        {accounts.length === 0 && !realmSummary ? (
          <Empty title="账号池是空的">点击右上角「添加账号」，选择产品与地区后完成授权或导入。</Empty>
        ) : accounts.length === 0 ? (
          <Empty title="当前筛选下没有 WorkBuddy 账号" />
        ) : rows.length === 0 ? (
          <Empty title="没有符合条件的账号" action={<Button size="sm" variant="secondary" onPress={() => { setStatus('all'); workBuddyOnly?.clear() }}>{workBuddyOnly ? '清除筛选' : '清除状态筛选'}</Button>} />
        ) : !cards ? (
          <AccountTable
            rows={pageRows} healths={pageHealth} groupNames={groupNames} now={now} poolMax={poolMax} sort={sort} onSort={(s) => { setSort(s) }} selection={pageSelection} onSelect={onTableSelect}
            busy={busy} run={run} onOpen={setDetail} proxyOf={proxyOf}
          />
        ) : (
          <div className="grid gap-3 [grid-template-columns:repeat(auto-fill,minmax(min(100%,340px),1fr))]">
            {pageRows.map((a, i) => (
              <AccountCard
                key={a.uid}
                a={a}
                health={pageHealth[i]}
                proxy={proxyOf(a.uid)}
                groupNames={groupNames}
                now={now}
                poolMax={poolMax}
                selected={selectedIds.has(a.uid)}
                onSelectUid={toggleUid}
                onOpenUid={setDetail}
                busy={busy?.startsWith(a.uid + ':') ? busy : null}
                run={run}
              />
            ))}
          </div>
        )}
        <Pagination {...paged.controls} label="个账号" />
        <FloatingActionBar open={selected.length > 0} ariaLabel="账号批量操作">
          <ExportActions selected={selected} selectedAccounts={selectedAccounts} onClear={clearSelection} onBind={onBind && (() => onBind(selected))} nameOf={nameOf} />
        </FloatingActionBar>
      </Panel>

      {workBuddyOnly?.groupPanel}
      <ModelLocks rows={data.model_locks || []} now={now} />

      <AccountDrawer
        account={detailAcct}
        health={detailHealth}
        proxy={detailAcct ? proxyOf(detailAcct.uid) : undefined}
        now={now}
        busy={busy}
        run={run}
        onBind={onBind && ((uid) => onBind([uid]))}
        onClose={() => setDetail(null)}
      />
      <TasksModal uid={tasksOf} name={tasksAcct ? accountName(tasksAcct) : tasksOf?.slice(0, 16) || ''} onClose={() => setTasksOf(null)} />
      <LivenessModal account={livenessAcct} onClose={() => setLivenessOf(null)} />
      <AddAccountModal open={!!reloginAcct} mode="relogin" account={reloginAcct ?? undefined} onClose={closeRelogin} />
      <BindProxyModal uids={bindUids} onClose={() => setBindUids(null)} />
      {confirmEl}
    </>
  )
}

const SelectBox = ({ label }: { label: string }) => (
  <Checkbox aria-label={label} slot="selection" variant="secondary">
    <Checkbox.Content>
      <Checkbox.Control>
        <Checkbox.Indicator />
      </Checkbox.Control>
    </Checkbox.Content>
  </Checkbox>
)

function AccountTable({ rows, healths, groupNames, now, poolMax, sort, onSort, selection, onSelect, busy, run, onOpen, proxyOf }: {
  rows: Account[]
  healths: ReturnType<typeof accountHealth>[]
  groupNames: ReadonlyMap<string, string>
  now: number
  poolMax: number
  sort: SortDescriptor | undefined
  onSort: (s: SortDescriptor) => void
  selection: Selection
  onSelect: (s: Selection) => void
  busy: string | null
  run: ReturnType<typeof useAccountActions>['run']
  onOpen: (uid: string) => void
  proxyOf: (uid: string) => ProxyAccount | undefined
}) {
  const sortable = (id: AccountSortKey, label: string) => (
    <Table.Column id={id} allowsSorting className="whitespace-nowrap">
      {({ sortDirection }) => <Table.SortableColumnHeader sortDirection={sortDirection}>{label}</Table.SortableColumnHeader>}
    </Table.Column>
  )
  return (
    <Table variant="secondary">
      <Table.ScrollContainer>
        <Table.Content
          aria-label="账号池"
          className="w-full min-w-[920px]"
          sortDescriptor={sort}
          onSortChange={onSort}
          selectionMode="multiple"
          selectedKeys={selection}
          onSelectionChange={onSelect}
          onRowAction={(key) => onOpen(String(key))}
        >
          <Table.Header>
            <Table.Column id="select" className="w-9 pe-0"><SelectBox label="全选" /></Table.Column>
            <Table.Column id="name" isRowHeader allowsSorting className="whitespace-nowrap">
              {({ sortDirection }) => <Table.SortableColumnHeader sortDirection={sortDirection}>账号</Table.SortableColumnHeader>}
            </Table.Column>
            <Table.Column id="status" className="whitespace-nowrap">状态</Table.Column>
            {sortable('priority', '优先级')}
            {sortable('credits', '积分')}
            {sortable('errors', '成功 / 失败')}
            <Table.Column id="usage" className="whitespace-nowrap">用量</Table.Column>
            {sortable('last_success', '最近成功')}
            <Table.Column id="actions" className="w-32 text-right">操作</Table.Column>
          </Table.Header>
          <Table.Body>
            {rows.map((a, i) => {
              const health = healths[i]
              const prio = a.priority ?? 0
              return (
                <Table.Row key={a.uid} id={a.uid} className="cursor-pointer">
                  <Table.Cell className="pe-0"><SelectBox label={'选择 ' + accountName(a)} /></Table.Cell>
                  <Table.Cell><div className="flex max-w-52 flex-col"><AccountName a={a} /><GroupLine a={a} groupNames={groupNames} /></div></Table.Cell>
                  <Table.Cell><StatusCell a={a} health={health} now={now} proxy={proxyOf(a.uid)} /></Table.Cell>
                  <Table.Cell className="whitespace-nowrap font-mono text-xs tabular-nums">
                    <span className={prio < 0 ? 'font-semibold text-accent' : prio > 0 ? 'text-muted' : 'text-foreground'}>{prio}</span>
                  </Table.Cell>
                  <Table.Cell><CreditsCell a={a} poolMax={poolMax} now={now} /></Table.Cell>
                  <Table.Cell className="whitespace-nowrap">
                    <div className="font-mono text-sm tabular-nums">
                      {a.success_count || 0} <span className="text-muted">/</span> <span className={a.err_total ? 'text-danger' : 'text-muted'}>{a.err_total || 0}</span>
                    </div>
                    <div className="text-xs text-muted">在途 {a.in_flight || 0}</div>
                  </Table.Cell>
                  <Table.Cell><div className="max-w-44"><UsageChips a={a} inline /></div></Table.Cell>
                  <Table.Cell className="whitespace-nowrap text-xs text-muted">{ago(a.last_success, now)}</Table.Cell>
                  <Table.Cell><AccountButtons a={a} health={health} busy={busy?.startsWith(a.uid + ':') ? busy : null} run={run} nowrap /></Table.Cell>
                </Table.Row>
              )
            })}
          </Table.Body>
        </Table.Content>
      </Table.ScrollContainer>
    </Table>
  )
}

function BatchButtons({ livenessAccounts }: { livenessAccounts: readonly Account[] }) {
  const started = useStartedToast()
  const [busy, setBusy] = useState<string | null>(null)
  const [livenessAllOpen, setLivenessAllOpen] = useState(false)
  const fire = async (b: { path: string; done: string }) => {
    setBusy(b.path)
    try {
      await post(b.path)
      started(b.done)
    } catch (e) {
      toastError(e)
    } finally {
      setBusy(null)
    }
  }
  const fireLivenessAll = async (model: string) => {
    setBusy('liveness_all')
    try {
      const r = await post<{ total: number; model?: string }>('liveness_all', model ? { model } : {})
      const via = r.model || model
      setLivenessAllOpen(false)
      started(via ? `全部测活已开始（${r.total} 个号，模型 ${via}），结果会显示在各号卡片上` : `全部测活已开始（${r.total} 个号），结果会显示在各号卡片上`)
    } catch (e) {
      toastError(e)
    } finally {
      setBusy(null)
    }
  }
  const allMoreBusy = MORE_BATCH.some((b) => busy === b.path)
  return (
    <>
      {PRIMARY_BATCH.map((b) => (
        <Button key={b.path} size="sm" variant="secondary" isPending={busy === b.path} onPress={() => void fire(b)}>{b.label}</Button>
      ))}
      <Button size="sm" variant="secondary" isPending={busy === 'liveness_all'} onPress={() => setLivenessAllOpen(true)}>全部测活</Button>
      <Dropdown>
        <Button size="sm" variant="secondary" isPending={allMoreBusy}>
          更多批量任务
          <ChevronDown className="size-3.5" />
        </Button>
        <Dropdown.Popover placement="bottom end">
          <Dropdown.Menu onAction={(k) => { const found = MORE_BATCH.find((b) => b.path === String(k)); if (found) void fire(found) }}>
            {MORE_BATCH.map((b) => (
              <Dropdown.Item key={b.path} id={b.path} textValue={b.label}>
                <Label>{b.label}</Label>
              </Dropdown.Item>
            ))}
          </Dropdown.Menu>
        </Dropdown.Popover>
      </Dropdown>
      <BatchLivenessModal
        open={livenessAllOpen}
        mode="all"
        accounts={livenessAccounts}
        busy={busy === 'liveness_all'}
        onClose={() => setLivenessAllOpen(false)}
        onSubmit={(model) => void fireLivenessAll(model)}
      />
    </>
  )
}
