// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { useCallback } from 'react'
import { Button, Card, Label, SearchField } from '@heroui/react'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { accountHealth, NO_GROUP, type StatusFilter } from '../../lib/accounts'
import { filterAccountPool, matchesPoolTarget } from '../../lib/accountPool'
import { hasProviderData, useGroups, useOverview, useProviders } from '../../lib/queries'
import type { Group, Overview, ProvidersResp } from '../../lib/types'
import { Empty, Loaded } from '../../components/Feedback'
import { TargetSelect } from '../../components/TargetSelect'
import { GroupsPanel } from './GroupsPanel'
import { ProviderAccounts, ProviderUsagePanel } from './ProviderAccounts'
import { WorkBuddyAccounts } from './WorkBuddyAccounts'

const PRODUCTS = [
  { id: 'all', name: '全部产品' }, { id: 'workbuddy', name: 'WorkBuddy' },
  { id: 'traework', name: 'TraeWork' }, { id: 'traecode', name: 'Trae Code' }, { id: 'qoder', name: 'Qoder' },
  { id: 'raccoon', name: '商汤小浣熊' },
]
const REGIONS = [{ id: 'all', name: '全部地区' }, { id: 'cn', name: '国内' }, { id: 'global', name: '国际' }]

export function AccountsPage() {
  const overview = useOverview(5000)
  const providers = useProviders(5000)
  const groups = useGroups()
  return <Loaded query={overview} rows={6}>{(data) => (
    <Loaded query={providers}>{(platforms) => (
      <Loaded query={groups}>{(g) => <AccountPool data={data} platforms={platforms} groups={g} fetchedAt={overview.dataUpdatedAt} />}</Loaded>
    )}</Loaded>
  )}</Loaded>
}

function AccountPool({ data, platforms, groups, fetchedAt }: { data: Overview; platforms: ProvidersResp; groups: Group[]; fetchedAt: number }) {
  const navigate = useNavigate({ from: '/accounts' })
  const search = useSearch({ from: '/accounts' })
  const product = search.product ?? 'all'
  const region = search.region ?? 'all'
  const query = search.q ?? ''
  const groupPick = search.group ?? ''
  const status: StatusFilter = search.status ?? 'all'

  // 所有筛选条件写入 URL 查询参数，跨页跳转（如去代理页后返回）不丢失上下文
  const setSearchPatch = useCallback((patch: Partial<{ q?: string; product?: string; region?: string; group?: string; status?: StatusFilter }>) => {
    void navigate({
      search: (prev) => {
        const next = { ...prev, ...patch }
        return {
          q: next.q || undefined,
          product: next.product && next.product !== 'all' ? next.product : undefined,
          region: next.region && next.region !== 'all' ? next.region : undefined,
          group: next.group || undefined,
          status: next.status && next.status !== 'all' ? next.status : undefined,
        }
      },
      replace: true,
    })
  }, [navigate])

  const setProduct = (v: string) => setSearchPatch({ product: v })
  const setRegion = (v: string) => setSearchPatch({ region: v })
  const setQuery = (v: string) => setSearchPatch({ q: v })
  const setGroup = (v: string) => setSearchPatch({ group: v })
  const setStatus = (v: StatusFilter) => setSearchPatch({ status: v })

  const group = groupPick === NO_GROUP || groups.some((g) => g.id === groupPick) ? groupPick : ''
  const workBuddyOnly = !hasProviderData(platforms)
  const filter = { product: workBuddyOnly ? 'all' : product, region, query, group }
  const allWorkBuddy = data.accounts ?? []
  const shown = filterAccountPool(allWorkBuddy, platforms.accounts, filter)
  const clear = () => setSearchPatch({ product: 'all', region: 'all', q: '', group: '', status: 'all' })
  const hasAnyFilter = !!(query.trim() || product !== 'all' || region !== 'all' || group || status !== 'all')
  const showRegion = !workBuddyOnly || region !== 'all' || new Set(allWorkBuddy.map((a) => a.realm || 'cn')).size > 1
  const showGroup = !workBuddyOnly || groups.length > 0 || group !== ''
  const filters = <>
    <SearchField className="w-full sm:w-64" value={query} onChange={setQuery}>
      <Label className="sr-only">搜索账号</Label>
      <SearchField.Group><SearchField.SearchIcon /><SearchField.Input placeholder={workBuddyOnly ? '搜索昵称、备注或 UID' : '搜索名称、备注或账号 ID'} /><SearchField.ClearButton /></SearchField.Group>
    </SearchField>
    {!workBuddyOnly && <TargetSelect compact label="产品" value={product} onChange={setProduct} targets={PRODUCTS} />}
    {showRegion && <TargetSelect compact label="地区" value={region} onChange={setRegion} targets={REGIONS} />}
    {showGroup && <TargetSelect compact label="账号分组" value={group || 'all'} onChange={(v) => setGroup(v === 'all' ? '' : v)} targets={[
      { id: 'all', name: '全部分组' }, { id: NO_GROUP, name: '没分组的号' }, ...groups.map((g) => ({ id: g.id, name: g.name })),
    ]} />}
  </>
  const groupPanel = <GroupsPanel groups={groups} onFilter={(id) => setSearchPatch({ group: id, product: 'all', region: 'all', q: '', status: 'all' })} />
  if (workBuddyOnly) {
    return (
      <WorkBuddyAccounts
        data={data}
        fetchedAt={fetchedAt}
        status={status}
        onStatusChange={setStatus}
        workBuddyOnly={{ filters, accounts: shown.workbuddy, clear, groupPanel }}
      />
    )
  }
  const total = allWorkBuddy.length + platforms.accounts.length
  const visible = shown.workbuddy.length + shown.providers.length
  const health = shown.workbuddy.map((a) => accountHealth(a, fetchedAt).state)
  const wb: Overview = {
    ...data, accounts: shown.workbuddy, total: shown.workbuddy.length,
    healthy: health.filter((s) => s === 'ok').length, cooling: health.filter((s) => s === 'cooling').length,
    disabled: health.filter((s) => s === 'disabled').length, paused: health.filter((s) => s === 'paused').length,
    proxy_blocked: health.filter((s) => s === 'blocked').length,
  }
  const traeCount = platforms.accounts.filter((a) => a.targets.some((t) => t.startsWith('trae'))).length
  const qoderCount = platforms.accounts.filter((a) => a.targets.some((t) => t.startsWith('qoder:'))).length
  const raccoonCount = platforms.accounts.filter((a) => a.targets.some((t) => t.startsWith('raccoon:'))).length
  const providerIDs = new Set(shown.providers.map((a) => a.account_id))
  // 未按名称或分组筛号时保留已移除账号的历史用量。
  const byAccount = !!(query.trim() || group)
  const usage = platforms.usage.filter((u) => (!byAccount || providerIDs.has(u.account_id)) && matchesPoolTarget(u.target, filter))
  return <>
    {/* 紧凑跨平台汇总 + 筛选合一顶栏：沿用 HeroUI 原版浮起白卡质感，同时把首屏空间留给账号列表 */}
    <Card aria-label="跨平台汇总与筛选" className="gap-3 px-4 py-3">
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1.5 text-xs">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 tabular-nums">
          <span className="font-medium text-foreground">全部平台 <span className="text-sm font-semibold">{total}</span></span>
          <span className="text-muted">WorkBuddy <span className="font-medium text-foreground">{allWorkBuddy.length}</span></span>
          {traeCount > 0 && <span className="text-muted">Trae <span className="font-medium text-foreground">{traeCount}</span></span>}
          {qoderCount > 0 && <span className="text-muted">Qoder <span className="font-medium text-foreground">{qoderCount}</span></span>}
          {raccoonCount > 0 && <span className="text-muted">商汤小浣熊 <span className="font-medium text-foreground">{raccoonCount}</span></span>}
        </div>
        <div className="flex items-center gap-2 text-muted tabular-nums">
          <span>符合筛选 {visible} / {total}</span>
          {hasAnyFilter && (
            <Button size="sm" variant="ghost" className="h-6 min-w-0 px-2 text-xs text-accent" onPress={clear}>
              重置筛选
            </Button>
          )}
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-2.5">
        {filters}
      </div>
    </Card>

    {!total ? <Empty title="账号池是空的">点击右上角「添加账号」，选择产品与地区后完成授权或导入。</Empty>
      : !visible && <Empty title="没有符合条件的账号" action={<Button size="sm" variant="secondary" onPress={clear}>清除筛选</Button>} />}
    {shown.workbuddy.length > 0 && (
      <WorkBuddyAccounts
        data={wb}
        fetchedAt={fetchedAt}
        status={status}
        onStatusChange={setStatus}
      />
    )}
    <ProviderAccounts accounts={shown.providers} usage={usage} />
    {usage.length > 0 && <ProviderUsagePanel usage={usage} />}
    {groupPanel}
  </>
}
