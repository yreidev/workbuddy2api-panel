// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { useMemo, useState } from 'react'
import { Ellipsis } from '@gravity-ui/icons'
import { Button, Chip, Disclosure, Drawer, Dropdown, Label, ProgressBar, Switch, toast, useMediaQuery } from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { BusyButton } from '../../components/Feedback'
import { ProviderQuotaDetails } from '../../components/ProviderQuota'
import type { ProviderCardUsage } from '../../lib/accountPool'
import { isProviderAccountModelBlocked, providerCheckinDoneToday, providerCheckinSummary, supportsProviderCheckin } from '../../lib/accounts'
import { post } from '../../lib/api'
import { fmtLocalDateTime, formatTokenCount } from '../../lib/format'
import { toastError } from '../../lib/hooks'
import { blockedFromConfig, hiddenFromConfig, hiddenModelSet } from '../../lib/models'
import { quotaNumber } from '../../lib/providerQuota'
import { qk, useConfig, useProviderQuota } from '../../lib/queries'
import { targetName } from '../../lib/targets'
import type { Group, ProviderAccount, ProviderCheckinStatus, ProxyAccount } from '../../lib/types'
import { AccountCardLayout } from './AccountCardLayout'
import { LivenessLine } from './AccountCells'

export function ProviderAccountCard({ account: a, usage, now, groups, proxy, selected, busy, onSelect, onEdit, onTest, onRemove, onRefreshModels }: {
  account: ProviderAccount
  usage?: ProviderCardUsage
  now: number
  groups: Group[]
  proxy?: ProxyAccount
  selected: boolean
  busy: boolean
  onSelect: (value: boolean) => void
  onEdit: () => void
  onTest: () => void
  onRemove: () => void
  onRefreshModels: (target: string) => void
}) {
  const [open, setOpen] = useState(false)
  const [showBlockedModels, setShowBlockedModels] = useState(false)
  const [checkingIn, setCheckingIn] = useState(false)
  const qc = useQueryClient()
  const wide = useMediaQuery('(min-width: 640px)')
  const config = useConfig()
  const channelBlocked = useMemo(() => (config.data ? blockedFromConfig(config.data.config) : []), [config.data])
  const hidden = useMemo(() => hiddenModelSet(config.data ? hiddenFromConfig(config.data.config) : []), [config.data])
  const visibleModels = useMemo(
    () => a.models.filter((m) => !isProviderAccountModelBlocked(m.id, a, { channelBlocked, hidden, groups, includeAuto: true })),
    [a, channelBlocked, hidden, groups],
  )
  const blockedModelCount = a.models.length - visibleModels.length
  const shownModels = showBlockedModels ? a.models : visibleModels
  const quota = useProviderQuota(a)
  const canCheckin = supportsProviderCheckin(a.targets)
  const doneToday = providerCheckinDoneToday(a.last_checkin, now)
  const runCheckin = async () => {
    setCheckingIn(true)
    try {
      const r = await post<{ checkin: ProviderCheckinStatus }>(`providers/accounts/${a.account_id}/checkin`, {})
      const msg = providerCheckinSummary(r.checkin)
      if (r.checkin.status === 'unavailable') toast.warning(msg)
      else if (r.checkin.quota_error) toast.warning(`${msg}（刷新额度失败：${r.checkin.quota_error}）`)
      else toast.success(msg)
    } catch (e) {
      toastError(e)
    } finally {
      setCheckingIn(false)
      void qc.invalidateQueries({ queryKey: qk.providers })
      void qc.invalidateQueries({ queryKey: qk.providerQuota(a.account_id) })
    }
  }
  const snapshot = quota.query.data?.snapshot
  const quotaError = quota.refresh.isError || quota.query.isError || !!quota.query.data?.error
  const balance = snapshot?.balance
  const total = snapshot?.total
  const cooling = !!a.cool_until && Date.parse(a.cool_until) > now
  const targets = a.targets.map(targetName).join(' / ')
  const status = a.disabled ? '已停止派发' : a.paused ? '暂停选号' : a.error ? '需要处理' : cooling ? '冷却中' : '可用'
  const color = a.disabled ? 'danger' : a.paused ? 'default' : a.error ? 'danger' : cooling ? 'warning' : 'success'
  const ring = color === 'danger' ? 'ring-1 ring-danger/45' : color === 'warning' || proxy?.blocked ? 'ring-1 ring-warning/45' : a.paused ? 'ring-1 ring-border' : ''
  const requests = usage?.requests ?? 0
  const failed = usage?.failed ?? 0
  const tokens = usage?.tokensKnown ? formatTokenCount(usage.tokens) + ' tok' : 'Token 未知'
  const groupNames = a.groups.map((id) => groups.find((g) => g.id === id)?.name ?? id).join('、')

  return <>
    <AccountCardLayout name={a.name} ring={ring} selected={selected} onSelect={onSelect} onOpen={() => setOpen(true)}
      heading={<div className="min-w-0 flex-1">
        <div className="truncate text-sm font-medium leading-5">{a.name}</div>
        <div className="mt-0.5 truncate text-xs leading-4.5 text-muted">{targets}</div>
      </div>}
      status={color === 'success'
        ? <span className="shrink-0 px-1.5 text-xs font-medium text-success">{status}</span>
        : <Chip size="sm" variant="soft" color={color}>{status}</Chip>}
      actions={<div className="flex items-center justify-between gap-1">
        <div className="flex flex-wrap items-center gap-0.5">
          {canCheckin && <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" isPending={checkingIn} onPress={() => void runCheckin()}>{doneToday ? '已签' : '签到'}</Button>}
          <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" aria-label="刷新额度" isPending={quota.query.isFetching || quota.refresh.isPending} onPress={() => quota.refresh.mutate()}>额度</Button>
          <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" onPress={onEdit}>编辑</Button>
          <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" onPress={onTest}>测活</Button>
        </div>
        <Dropdown>
          <Button isIconOnly size="sm" variant="ghost" aria-label="更多操作" className="size-7 min-w-7 text-muted">
            <Ellipsis className="size-4" />
          </Button>
          <Dropdown.Popover placement="bottom end">
            <Dropdown.Menu onAction={(k) => { if (k === 'remove') onRemove() }}>
              <Dropdown.Item id="remove" textValue="移除账号" variant="danger">
                <Label>移除账号</Label>
              </Dropdown.Item>
            </Dropdown.Menu>
          </Dropdown.Popover>
        </Dropdown>
      </div>}>
      {(a.error || proxy?.blocked) && <div className={`flex flex-col gap-1 rounded-xl px-2.5 py-2 ${a.error ? 'bg-danger-soft/55' : 'bg-warning-soft/55'}`}>
        {a.error && <span className="line-clamp-2 break-all text-xs leading-5 text-danger">{a.error}</span>}
        {proxy?.blocked && <span className="line-clamp-2 break-all text-xs leading-5 text-warning">{proxy.blocked}</span>}
      </div>}
      <div className="grid grid-cols-2 gap-3 text-sm">
        <div className="flex min-w-0 flex-col gap-1">
          <span className="break-words font-mono text-sm tabular-nums" aria-label="官方剩余额度与总额">
            {quotaNumber(balance)}{total != null && <span className="text-xs text-muted">/{quotaNumber(total)}</span>}
          </span>
          {balance != null && total != null && total > 0 && <ProgressBar aria-label="剩余额度占总额" value={Math.max(0, Math.min(100, balance / total * 100))} size="sm" className="max-w-28">
            <ProgressBar.Track><ProgressBar.Fill /></ProgressBar.Track>
          </ProgressBar>}
          <span className="text-xs text-muted">{snapshot ? snapshot.unit || '单位未确认' : quota.query.isFetching ? '正在查询额度' : '额度未获取'}</span>
          {snapshot?.exceeded && <span className="text-xs text-warning">已超额度</span>}
          {quotaError && <span className="text-xs text-warning">{snapshot ? '刷新失败 · 显示上次额度' : '额度查询失败'}</span>}
        </div>
        <div className="flex flex-col gap-0.5 text-xs text-muted">
          <span>成功 <span className="tabular-nums text-foreground">{requests - failed}</span> · 失败 <span className="tabular-nums text-danger">{failed}</span></span>
          <span>在途 {a.in_flight} · 优先级 {a.priority}</span>
          <span>模型 {visibleModels.length}{blockedModelCount > 0 ? `/${a.models.length}` : ''} 个</span>
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 rounded-lg bg-surface-secondary/70 px-2 py-1 text-xs leading-4.5 tabular-nums text-foreground/85">
        <span>{requests} 次</span>
        <span className="text-border" aria-hidden="true">·</span>
        <span>{!!usage?.tokensKnown && usage.tokensKnown < requests && '已知 '}{tokens}</span>
      </div>
      {groupNames && <p className="text-xs text-muted">分组：{groupNames}</p>}
      {a.proxy_id && <p className="break-all text-xs text-muted">代理：{proxy?.proxy_name || a.proxy_id}</p>}
      <LivenessLine a={a} now={now} />
      {canCheckin && a.last_checkin && (
        <p className={a.last_checkin.status === 'failed' ? 'line-clamp-1 break-all text-xs text-danger' : a.last_checkin.status === 'unavailable' ? 'line-clamp-1 break-all text-xs text-warning' : 'line-clamp-1 text-xs text-muted'}>
          签到：{providerCheckinSummary(a.last_checkin)}
        </p>
      )}
    </AccountCardLayout>

    <Drawer.Backdrop isOpen={open} onOpenChange={setOpen}>
      <Drawer.Content placement={wide ? 'right' : 'bottom'}>
        <Drawer.Dialog className={wide ? 'w-[440px] max-w-full' : 'max-h-[88dvh]'}>
          {wide ? <Drawer.CloseTrigger /> : <Drawer.Handle />}
          <Drawer.Header>
            <Drawer.Heading>{a.name}</Drawer.Heading>
            <p className="text-xs text-muted">{targets}</p>
            <p className="select-all break-all font-mono text-xs text-muted">{a.account_id}</p>
          </Drawer.Header>
          <Drawer.Body className="flex flex-col gap-5">
            {a.error && <p className="break-all text-sm text-danger">{a.error}</p>}
            {proxy?.blocked && <p className="break-all text-sm text-warning">{proxy.blocked}</p>}
            {cooling && <p className="text-sm text-warning">冷却至 {fmtLocalDateTime(Date.parse(a.cool_until!))}</p>}
            {canCheckin && (
              <section className="flex flex-wrap items-center justify-between gap-2 text-sm">
                <div className="flex flex-col gap-0.5">
                  <span className="font-medium">每日签到</span>
                  {a.last_checkin ? (
                    <span className={a.last_checkin.status === 'failed' ? 'break-all text-xs text-danger' : 'text-xs text-muted'}>
                      {providerCheckinSummary(a.last_checkin)} · {fmtLocalDateTime(Date.parse(a.last_checkin.checked_at))}
                    </span>
                  ) : (
                    <span className="text-xs text-muted">尚未执行过签到</span>
                  )}
                  {a.checkin_device_id && <span className="font-mono text-xs text-muted">签到 did：{a.checkin_device_id}</span>}
                  {a.last_checkin?.quota_error && <span className="break-all text-xs text-warning">刷新额度：{a.last_checkin.quota_error}</span>}
                </div>
                <BusyButton size="sm" variant="secondary" busy={checkingIn} onPress={() => void runCheckin()}>{doneToday ? '重新检查签到' : '立即签到'}</BusyButton>
              </section>
            )}
            <ProviderQuotaDetails account={a} quota={quota} />
            <section className="flex flex-col gap-2">
              <Disclosure>
                <Disclosure.Heading><Disclosure.Trigger className="inline-flex items-center gap-1 text-sm font-medium">模型目录（{visibleModels.length}{blockedModelCount > 0 ? ` / ${a.models.length}` : ''}）<Disclosure.Indicator /></Disclosure.Trigger></Disclosure.Heading>
                <Disclosure.Content className="flex flex-col gap-2 pt-1">
                  {blockedModelCount > 0 && (
                    <Switch isSelected={showBlockedModels} onChange={setShowBlockedModels}>
                      <Switch.Content className="text-xs">
                        <Switch.Control><Switch.Thumb /></Switch.Control>
                        显示已屏蔽（{blockedModelCount}）
                      </Switch.Content>
                    </Switch>
                  )}
                  {shownModels.length ? <ul className="space-y-1 text-xs">{shownModels.map((m) => {
                    const blocked = isProviderAccountModelBlocked(m.id, a, { channelBlocked, hidden, groups, includeAuto: true })
                    return <li key={m.id} className={`break-all font-mono ${blocked ? 'text-muted line-through' : ''}`}>{m.id} {m.tools ? '· 支持工具协议' : '· 文本对话'}</li>
                  })}</ul> : <p className="text-sm text-muted">{blockedModelCount > 0 ? '可用模型为空（该账号目录中的模型均已屏蔽）' : '暂无可用模型'}</p>}
                </Disclosure.Content>
              </Disclosure>
              {!!a.blocked_models?.length && <p className="break-all text-xs text-muted">不接的模型：{a.blocked_models.join('、')}</p>}
              {!!a.auto_blocked_models?.length && (
                <p className="break-all text-xs text-warning">
                  上游拒绝自动屏蔽：{a.auto_blocked_models.map((b) => b.reason ? `${b.model} (${b.reason})` : b.model).join('、')}
                </p>
              )}
              <div className="flex flex-wrap gap-1">
                {a.targets.map((t) => <BusyButton key={t} size="sm" variant="secondary" busy={busy} onPress={() => onRefreshModels(t)}>刷新 {targetName(t)} 模型</BusyButton>)}
              </div>
            </section>
          </Drawer.Body>
          <Drawer.Footer><Button size="sm" variant="secondary" onPress={() => setOpen(false)}>关闭</Button></Drawer.Footer>
        </Drawer.Dialog>
      </Drawer.Content>
    </Drawer.Backdrop>
  </>
}
