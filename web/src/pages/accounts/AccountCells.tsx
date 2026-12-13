// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 账号的各个展示单元（名称、状态、积分、用量），账号表、账号卡片、详情抽屉共用。
import { Chip, ProgressBar } from '@heroui/react'
import { activeRateLimits, creditPercent, groupLine, isUnlimited, livenessSummary, rateLimitInfo, type Health } from '../../lib/accounts'
import { chargeText } from '../../lib/billing'
import { ago, dateTime, dur, formatLatency, formatRate, formatTokenCount, fmtTok, timeMs, until } from '../../lib/format'
import { useGroups } from '../../lib/queries'
import type { Account, ProxyAccount } from '../../lib/types'
import { Hint } from '../../components/Hint'

/** 账号名：主名独占首行避免截断；次行紧凑展示昵称、域/企业标记与 UID */
export function AccountName({ a }: { a: Account }) {
  const name = a.note || a.nickname
  const uidShort = a.uid.length > 16 ? a.uid.slice(0, 16) + '…' : a.uid
  const tag = [a.realm === 'global' ? '国际版' : '', a.enterprise ? '企业版' : ''].filter(Boolean).join(' · ')
  return (
    <div className="min-w-0 flex-1">
      <div className={`truncate text-sm font-medium leading-5 ${name ? 'text-foreground' : 'text-muted'}`}>{name || '未命名'}</div>
      <div className="mt-0.5 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs leading-4.5 text-muted">
        {a.note && a.nickname && <span className="truncate">{a.nickname}</span>}
        {tag && <span className="shrink-0 font-medium text-accent-soft-foreground">{tag}</span>}
        <span className="truncate font-mono">{uidShort}</span>
      </div>
    </div>
  )
}

/** 国际版 / 企业版标签（详情抽屉标题用） */
export function RealmChips({ a }: { a: Account }) {
  return (
    <>
      {a.realm === 'global' && <Chip size="sm" variant="soft" color="accent">国际版</Chip>}
      {a.enterprise && <Chip size="sm" variant="soft" color="default">企业版</Chip>}
    </>
  )
}

/** 状态表达：常规「可用」保持安静中性文字，仅异常状态（冷却/代理阻断/禁用/暂停）启用标签高亮 */
export function HealthChip({ health, now }: { health: Health; now: number }) {
  if (health.state === 'disabled') return <Chip size="sm" variant="soft" color="danger">已禁用</Chip>
  const cooling = health.coolEnd != null && (
    <Chip size="sm" variant="soft" color="warning">{health.kind} · {dur((health.coolEnd - now) / 1000)}</Chip>
  )
  // 被代理拦着（等代理、代理不通…）：不接请求，换了代理或代理恢复才好
  const proxy = health.proxy && <Chip size="sm" variant="soft" color="warning">{health.proxy}</Chip>
  if (health.state === 'paused' || health.state === 'blocked') {
    return (
      <span className="inline-flex flex-wrap gap-1">
        {health.state === 'paused' && <Chip size="sm" variant="soft" color="default">已暂停选号</Chip>}
        {proxy}
        {cooling}
      </span>
    )
  }
  return cooling || <span className="shrink-0 px-1.5 text-xs font-medium text-success">可用</span>
}

/** 号的分组和优先级：「分组 主力、备用 · 优先级 3」；没分组、优先级是 0 时不显示 */
export function GroupLine({ a, className = '' }: { a: Account; className?: string }) {
  const groups = useGroups().data
  const text = groupLine(a, (id) => groups?.find((g) => g.id === id)?.name)
  return text ? <span className={`truncate text-xs leading-5 text-muted ${className}`}>{text}</span> : null
}

/**
 * 号的代理：「代理 乙 · 203.0.113.7」，悬停看池、是不是单独指定的、出口地区。
 */
export function ProxyLine({ v, className = '' }: { v?: ProxyAccount; className?: string }) {
  if (!v?.proxy) return null
  const tip = [
    v.pool_name && '池「' + v.pool_name + '」' + (v.manual ? '（单独指定的代理）' : ''),
    v.exit_ip && '出口 ' + v.exit_ip + (v.exit_geo ? ' · ' + v.exit_geo : ''),
  ].filter(Boolean).join('\n')
  return (
    <Hint tip={tip} className={`truncate text-xs leading-5 ${v.blocked ? 'text-warning' : 'text-muted'} ${className}`}>
      代理 {v.proxy_name || v.proxy}{v.exit_ip && ' · ' + v.exit_ip}
    </Hint>
  )
}

export function StatusCell({ a, health, now, proxy }: { a: Account; health: Health; now: number; proxy?: ProxyAccount }) {
  const limited = activeRateLimits(a)
  const showReason = !!a.reason && health.state !== 'ok'
  return (
    <div className="flex min-w-36 flex-col items-start gap-1">
      <HealthChip health={health} now={now} />
      {a.proxy_blocked && <span className="line-clamp-2 max-w-44 text-xs leading-5 text-warning">{a.proxy_blocked}</span>}
      {showReason && <span className="line-clamp-2 max-w-44 text-xs leading-5 text-muted">{a.reason}</span>}
      {health.state === 'ok' && limited.length > 0 && <span className="text-xs leading-5 text-warning">单模型限流：</span>}
      <RateLimitList a={a} now={now} />
      <ProxyLine v={proxy} className="max-w-44" />
      <LivenessLine a={a} now={now} className="max-w-44" />
    </div>
  )
}

/** 上次测活：「测活 3 分钟前 · 通 · 首字 1.2s · 共 2.3s」，不通标红；悬停看模型、时间和完整原因。没测过不显示 */
export function LivenessLine({ a, now, className = '' }: { a: Pick<Account, 'last_liveness'>; now: number; className?: string }) {
  const r = a.last_liveness
  const at = timeMs(r?.at)
  if (!r || at == null) return null
  const tip = [
    (r.scheduled ? '定时测活' : '手动测活') + ' · ' + dateTime(at),
    r.model && '模型 ' + r.model,
    !!r.credit && '扣了 ' + chargeText(r.credit) + (r.credit_unit ? ' ' + r.credit_unit : ' 积分'),
    r.recovered && '测通后解除了冷却、熔断或网关自动加的禁用',
    !r.ok && r.error,
  ].filter(Boolean).join('\n')
  return (
    <Hint tip={tip} className={`line-clamp-2 wrap-anywhere text-xs leading-5 ${r.ok ? 'text-muted' : 'text-danger'} ${className}`}>
      测活 {ago(r.at, now)} · {livenessSummary(r)}
    </Hint>
  )
}

/**
 * 暂时不能用的模型，每个一行：模型名 + 多久后解封（限流）或「不可用」。
 */
export function RateLimitList({ a, now }: { a: Account; now: number }) {
  const rows = activeRateLimits(a)
  if (!rows.length) return null
  return (
    <ul className="flex max-w-56 flex-col gap-0.5 text-xs leading-5" aria-label="暂时不能用的模型">
      {rows.map((row) => {
        const info = rateLimitInfo(row, now)
        return (
          <li key={row.model}>
            <Hint tip={info.model + '\n' + info.detail} className="flex flex-wrap items-baseline gap-x-1.5">
              <span className="break-all font-mono text-foreground">{info.model}</span>
              <span className={`whitespace-nowrap ${info.unavailable ? 'text-muted' : 'text-warning'}`}>{info.short}</span>
            </Hint>
          </li>
        )
      })}
    </ul>
  )
}

/** 最早到期的一批积分：「3 天后到期 120 分」 */
export function EarliestExpiry({ a, now }: { a: Account; now: number }) {
  const at = timeMs(a.credits_earliest_expiry)
  if (at == null || at <= now || !a.credits_earliest_remaining) return null
  return <span className="text-xs leading-5 text-muted">{until(at, now)}到期 {fmtTok(a.credits_earliest_remaining)} 分</span>
}

export function CreditsCell({ a, poolMax, now }: { a: Account; poolMax: number; now: number }) {
  const unlimited = isUnlimited(a)
  if (a.credits == null && !unlimited) return <span className="text-muted">—</span>
  const pct = creditPercent(a, poolMax)
  const tip = unlimited ? '企业版不限量' : a.enterprise ? '企业版：剩余额度 / 分配额度（按周期重置）' : undefined
  return (
    <Hint tip={tip} className="flex min-w-28 flex-col gap-1">
      <span className="font-mono text-sm font-medium tabular-nums">
        {unlimited ? '不限' : a.credits}
        {!unlimited && !!a.credits_total && <span className="text-xs font-normal text-muted">/{a.credits_total}</span>}
      </span>
      <ProgressBar aria-label={unlimited ? '不限量' : a.credits_total ? `剩余 ${pct}%` : '积分（相对池内最高）'} value={pct} size="sm" className="max-w-28">
        <ProgressBar.Track><ProgressBar.Fill /></ProgressBar.Track>
      </ProgressBar>
      <EarliestExpiry a={a} now={now} />
    </Hint>
  )
}

/** 最近一次请求的用量：改为紧凑中性等宽纯文本（消除满屏彩色胶囊堆叠；无数据时不再铺空胶囊） */
export function UsageChips({ a, inline = false }: { a: Account; inline?: boolean }) {
  const tu = a.token_usage || {}
  const req = tu.request_count || 0
  const total = formatTokenCount(tu.total_tokens)
  const lat = formatLatency(tu.last_latency_ms)
  const rate = formatRate(tu.last_tokens_per_second)
  if (!req && total === '—' && lat === '—' && rate === '—') {
    return <span className="text-xs text-muted">暂无调用记录</span>
  }
  const parts = [
    `${req} 次`,
    total !== '—' ? `${total} tok` : null,
    lat !== '—' ? lat : null,
    rate !== '—' ? rate : null,
  ].filter(Boolean)
  return (
    <div className={`flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs leading-4.5 tabular-nums text-foreground/85 ${inline ? '' : 'rounded-lg bg-surface/80 px-2 py-1'}`}>
      {parts.map((part, i) => (
        <span key={part} className="inline-flex items-center gap-1.5 whitespace-nowrap">
          {i > 0 && <span className="text-border" aria-hidden="true">·</span>}
          <span>{part}</span>
        </span>
      ))}
    </div>
  )
}
