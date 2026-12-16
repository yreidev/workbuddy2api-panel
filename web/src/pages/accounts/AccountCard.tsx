// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 账号卡片：宽屏的卡片网格和窄屏列表共用。边框按状态着色（冷却、被代理拦着橙，禁用红），右上角箭头看详情。
import { memo, useCallback } from 'react'
import { Surface } from '@heroui/react'
import { accountName, activeRateLimits, type Health } from '../../lib/accounts'
import { ago } from '../../lib/format'
import type { Account, ProxyAccount } from '../../lib/types'
import { AccountButtons } from './AccountButtons'
import { AccountName, CreditsCell, GroupLine, HealthChip, LivenessLine, ProxyLine, RateLimitList, UsageChips } from './AccountCells'
import { AccountCardLayout } from './AccountCardLayout'
import type { AccountAction } from './useAccountActions'

const BORDER_TONE: Record<Health['state'], string> = {
  ok: '',
  cooling: 'ring-1 ring-warning/60',
  paused: 'ring-1 ring-border',
  blocked: 'ring-1 ring-warning/60',
  disabled: 'ring-1 ring-danger/60',
}

/** 成功率（一位小数）；还没有请求时返回 null */
const successRate = (ok: number, fail: number) => (ok + fail > 0 ? Math.round((ok / (ok + fail)) * 1000) / 10 : null)

export const AccountCard = memo(function AccountCard({ a, health, proxy, groupNames, now, poolMax, selected, onSelectUid, onOpenUid, busy, run }: {
  a: Account
  health: Health
  /** 号的代理情况（总览里的 proxies.accounts）；没绑也没被拦时没有 */
  proxy?: ProxyAccount
  groupNames: ReadonlyMap<string, string>
  now: number
  poolMax: number
  selected: boolean
  onSelectUid: (uid: string, on: boolean) => void
  onOpenUid: (uid: string) => void
  busy: string | null
  run: (a: Account, action: AccountAction) => void
}) {
  const onSelect = useCallback((on: boolean) => onSelectUid(a.uid, on), [onSelectUid, a.uid])
  const onOpen = useCallback(() => onOpenUid(a.uid), [onOpenUid, a.uid])
  const ok = a.success_count || 0
  const fail = a.err_total || 0
  const rate = successRate(ok, fail)
  const limited = activeRateLimits(a)
  // 整号已恢复可用时不再展示历史冷却 reason，避免解冻后残留整号冷却提示造成误判
  const showReason = !!a.reason && health.state !== 'ok'
  const hasNotice = !!(a.proxy_blocked || showReason || limited.length > 0)

  return (
    <AccountCardLayout
      name={accountName(a)}
      heading={<AccountName a={a} />}
      status={<HealthChip health={health} now={now} />}
      ring={BORDER_TONE[health.state]}
      selected={selected}
      onSelect={onSelect}
      onOpen={onOpen}
      actions={<AccountButtons a={a} health={health} busy={busy} run={run} compact />}
    >
      {hasNotice && (
        <Surface className="flex flex-col gap-1 rounded-xl px-3 py-2">
          {a.proxy_blocked && <span className="line-clamp-2 break-all text-xs leading-5 text-warning">{a.proxy_blocked}</span>}
          {showReason && <span className="line-clamp-2 break-all text-xs leading-5 text-muted">{a.reason}</span>}
          {health.state === 'ok' && limited.length > 0 && (
            <span className="text-xs leading-5 text-warning">账号已可用，仅以下单模型仍在限流：</span>
          )}
          <RateLimitList a={a} now={now} />
        </Surface>
      )}

      <div className="grid grid-cols-2 gap-3 text-sm">
        <CreditsCell a={a} poolMax={poolMax} now={now} />
        <div className="flex flex-col gap-0.5 text-xs leading-5 text-muted">
          <span>
            成功 <span className="tabular-nums text-foreground">{ok}</span> · 失败 <span className={`tabular-nums ${fail > 0 ? 'text-danger' : 'text-foreground'}`}>{fail}</span>
            {rate != null && <>（{rate}%）</>}
          </span>
          <span>在途 {a.in_flight || 0}</span>
          <span>最近成功 {ago(a.last_success, now)}</span>
        </div>
      </div>

      <UsageChips a={a} />
      <GroupLine a={a} groupNames={groupNames} />
      <ProxyLine v={proxy} />
      <LivenessLine a={a} now={now} />
    </AccountCardLayout>
  )
})
