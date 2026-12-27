// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { useState, type ReactNode } from 'react'
import { AddAccountModal } from '../../components/AddAccountModal'
import { Ellipsis } from '@gravity-ui/icons'
import { Button, Dropdown, Label, Separator, Tooltip } from '@heroui/react'
import { isFrozen, type Health } from '../../lib/accounts'
import type { Account } from '../../lib/types'
import type { AccountAction } from './useAccountActions'

/**
 * 账号操作按钮组：
 * - 表格（nowrap）：仅内联保留「恢复类动作（解冻/恢复选号）+ 测活」，其余收纳进「更多 ···」下拉菜单，
 *   彻底解决 1440px 宽屏下右侧操作列被裁切的问题，并隔离高危「移除」。
 * - 卡片（compact）：常用运维按钮（签到/余额/任务/测活 + 恢复）平铺，低频与破坏性操作（暂停选号/禁用/移除）
 *   收纳到右侧「更多 ···」菜单，避免与主按钮视觉打架或误点移除。
 * - 抽屉底栏（默认）：完整展示所有操作（含导出凭证），高危「移除」置于最末。
 */
export function AccountButtons({ a, health, busy, run, nowrap, compact, extra }: {
  a: Account
  health: Health
  /** 表格模式：一行紧凑展示，低频项收进更多菜单 */
  nowrap?: boolean
  /** 卡片模式：常用按钮内联，破坏性操作收进更多菜单 */
  compact?: boolean
  /** 额外按钮（如抽屉里的「导出凭证」），放在「移除」之前 */
  extra?: ReactNode
  busy: string | null
  run: (a: Account, action: AccountAction) => void
}) {
  const [loggingIn, setLoggingIn] = useState(false)
  const expired = a.disabled && ['12153 session dead', 'refresh session dead'].includes(a.disabled_reason ?? '')
  const loginButton = <Button size="sm" variant="secondary" onPress={() => setLoggingIn(true)}>重新登录</Button>
  const loginModal = loggingIn && <AddAccountModal open account={a} onClose={() => setLoggingIn(false)} />
  const frozen = isFrozen(health)
  const canCheckin = !a.enterprise
  const canGrowthTasks = !a.enterprise && a.realm !== 'global'
  const balanceLabel = a.enterprise ? '额度' : '余额'

  const btn = (
    action: AccountAction,
    label: string,
    opts: { variant?: 'ghost' | 'secondary'; className?: string; ariaLabel?: string } = {},
  ) => (
    <Button
      size="sm"
      variant={opts.variant ?? 'ghost'}
      aria-label={opts.ariaLabel}
      className={`h-7 ${nowrap || compact ? 'px-2 text-xs' : ''} ${opts.className ?? ''}`}
      isPending={busy === a.uid + ':' + action}
      onPress={() => run(a, action)}
    >
      {label}
    </Button>
  )

  const recoveryBtn = expired ? loginButton : frozen
    ? btn('revive', '解冻', { variant: 'secondary', className: 'bg-accent-soft text-accent-soft-foreground' })
    : a.paused
      ? btn('resume', '恢复选号', { variant: 'secondary', className: 'bg-accent-soft text-accent-soft-foreground' })
      : null

  const moreMenu = (includeQuick: boolean) => (
    <Dropdown>
      <Button
        isIconOnly
        size="sm"
        variant="ghost"
        aria-label="更多操作"
        className="size-7 min-w-7 text-muted"
      >
        <Ellipsis className="size-4" />
      </Button>
      <Dropdown.Popover placement="bottom end">
        <Dropdown.Menu onAction={(k) => k === 'relogin' ? setLoggingIn(true) : run(a, k as AccountAction)}>
          {!expired ? <Dropdown.Item id="relogin" textValue="重新登录"><Label>重新登录</Label></Dropdown.Item> : null}
          {includeQuick && canCheckin ? (
            <Dropdown.Item id="checkin" textValue={a.checkin_done ? '重新签到' : '签到'}>
              <Label>{a.checkin_done ? '重新签到（今日已签）' : '签到'}</Label>
            </Dropdown.Item>
          ) : null}
          {includeQuick ? (
            <Dropdown.Item id="balance" textValue={`刷新${balanceLabel}`}>
              <Label>刷新{balanceLabel}</Label>
            </Dropdown.Item>
          ) : null}
          {includeQuick && canGrowthTasks ? (
            <Dropdown.Item id="tasks" textValue="成长任务">
              <Label>成长任务</Label>
            </Dropdown.Item>
          ) : null}
          {!frozen && !a.paused ? (
            <Dropdown.Item id="pause" textValue="暂停选号">
              <Label>暂停选号</Label>
            </Dropdown.Item>
          ) : null}
          {!a.disabled ? (
            <Dropdown.Item id="disable" textValue="禁用">
              <Label>禁用</Label>
            </Dropdown.Item>
          ) : null}
          <Separator className="my-1" />
          <Dropdown.Item id="remove" textValue="移除" variant="danger">
            <Label>移除账号</Label>
          </Dropdown.Item>
        </Dropdown.Menu>
      </Dropdown.Popover>
    </Dropdown>
  )

  if (nowrap) {
    return (
      <div className="flex flex-nowrap items-center justify-end gap-0.5">
        {recoveryBtn}
        {btn('liveness', '测活', { ariaLabel: '测活：给这个号发一条最短的对话，看它现在能不能用' })}
        {moreMenu(true)}
        {loginModal}
      </div>
    )
  }

  if (compact) {
    return (
      <div className="flex items-center justify-between gap-1">
        <div className="flex flex-wrap items-center gap-0.5">
          {canCheckin && (a.checkin_done
            ? btn('checkin', '已签', { className: 'text-muted', ariaLabel: '今日已签到，点击重新签到并刷新余额' })
            : btn('checkin', '签到'))}
          {btn('balance', balanceLabel, { ariaLabel: a.enterprise ? '刷新企业版分配额度' : '刷新余额' })}
          {canGrowthTasks && btn('tasks', '任务')}
          {btn('liveness', '测活', { ariaLabel: '测活：给这个号发一条最短的对话，看它现在能不能用' })}
          {recoveryBtn}
        </div>
        {moreMenu(false)}
        {loginModal}
      </div>
    )
  }

  return (
    <div className="flex flex-wrap items-center gap-1">
      {canCheckin && (a.checkin_done ? btn('checkin', '已签', { className: 'text-muted', ariaLabel: '今日已签到，点击重新签到并刷新余额' }) : btn('checkin', '签到'))}
      {btn('balance', balanceLabel, { ariaLabel: a.enterprise ? '刷新企业版分配额度' : '刷新余额' })}
      {canGrowthTasks && btn('tasks', '任务')}
      {btn('liveness', '测活', { ariaLabel: '测活：给这个号发一条最短的对话，看它现在能不能用' })}
      {recoveryBtn ?? (
        <Tooltip delay={300}>
          {btn('pause', '暂停选号')}
          <Tooltip.Content>{a.enterprise ? '退出选号，但照常保活 / 刷新额度' : '退出选号，但照常签到 / 活跃上报 / 保活 / 刷新余额'}</Tooltip.Content>
        </Tooltip>
      )}
      {!a.disabled && btn('disable', '禁用')}
      {!expired && loginButton}
      {loginModal}
      {extra}
      {btn('remove', '移除', { className: 'text-danger' })}
    </div>
  )
}
