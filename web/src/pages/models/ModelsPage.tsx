// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 模型与档位：上方是模型路由规则和对外隐藏的模型；下方实时查询上游模型目录（国内版、国际版两个域），展示积分倍率、思考档位、上下文与输出上限。
// 输出上限列若有 scripts/probe_max_tokens.py 的实测结果，标注钳制情况；没有则显示上游声称值。
import { useMemo, useState, type ReactNode } from 'react'
import {
  Button, Card, Chip, Label, ListBox, SearchField, Select, Switch, Table, ToggleButton, ToggleButtonGroup, useMediaQuery,
} from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { dateTime, fmtK, timeMs } from '../../lib/format'
import {
  blockedFromConfig, EMPTY_MODEL_FILTER, filterModels, hiddenFromConfig, hiddenModelSet, isModelVisible,
  modelAvailability, modelBlockState, probeFor, visibleFromConfig, visibleModeFromConfig,
  type Capability, type EffortFilter, type ModelAvailability, type ModelBlockState, type ModelFilter, type ModelSort, type PromoFilter, type RealmFilter,
} from '../../lib/models'
import { qk, useConfig, useGroups, useModels, useOverview, useProbes, useProviders, useRecentRequests } from '../../lib/queries'
import type { Model, Probe } from '../../lib/types'
import { parseModelTarget, targetName } from '../../lib/targets'
import { BusyButton, Empty, Loaded } from '../../components/Feedback'
import { Hint } from '../../components/Hint'
import { InfoTip, Panel } from '../../components/Panel'
import { ChannelBlockedModels } from './ChannelBlockedModels'
import { HiddenModels } from './HiddenModels'
import { ModelRoutes } from './ModelRoutes'
import { PaidOnRateLimit } from './PaidOnRateLimit'
import { VisibleModels } from './VisibleModels'
import { TargetSelect } from '../../components/TargetSelect'

function probeDays(ts?: string): number | null {
  if (!ts) return null
  const d = (Date.now() - new Date(String(ts).replace(' ', 'T')).getTime()) / 86400000
  return Number.isNaN(d) ? null : Math.floor(d)
}

/** 最大输出：有实测按实测标注（钳制 ⚠ / 达标 ✓ / 至少 ≥ / 未测出 ?），没有就显示上游声称值 */
function OutputCell({ m, pr }: { m: Model; pr?: Probe }) {
  if (!pr) return <span className="tabular-nums">{m.max_output_tokens ? fmtK(m.max_output_tokens) : '—'}</span>
  const tip = [
    '声称 ' + (pr.claimed ? fmtK(pr.claimed) : '?') + ' · 实测 ' + (pr.measured ? fmtK(pr.measured) : '?'),
    pr.note, pr.tested_at && '探测于 ' + pr.tested_at,
  ].filter(Boolean).join('\n')
  const days = probeDays(pr.tested_at)
  const stale = days !== null && days > 30 ? ' · ' + days + ' 天前' : ''
  let body: ReactNode
  if (pr.verdict === 'clamped' && pr.measured) {
    if (pr.claimed && pr.measured < pr.claimed) {
      const x = pr.claimed / pr.measured
      body = (
        <span className="flex flex-col">
          <span className="font-semibold text-warning">{fmtK(pr.measured)} ⚠</span>
          <span className="text-xs text-muted">钳制 {x >= 10 ? Math.round(x) : Math.round(x * 10) / 10}×{stale}</span>
        </span>
      )
    } else {
      body = <span className="text-success">{fmtK(pr.measured)}{pr.claimed && pr.measured > pr.claimed ? ' ↑' : ' ✓'}</span>
    }
  } else if (pr.verdict === 'at_least' && pr.measured) {
    body = <span className="text-muted">≥{fmtK(pr.measured)}</span>
  } else {
    body = <span className="flex flex-col"><span className="text-muted">?</span><span className="text-xs text-muted">未测出{stale}</span></span>
  }
  return <span className="flex items-center gap-1 tabular-nums">{body}<InfoTip label="实测详情">{tip}</InfoTip></span>
}

/** 积分倍率：上游 credits 是牌价，promo_* 是当前生效折扣（WorkBuddy 客户端显示的是生效价） */
function RateCell({ m }: { m: Model }) {
  const note = m.promo_note ? <InfoTip label="优惠说明">{m.promo_note}</InfoTip> : null
  if (m.promo_factor != null && m.promo_credits) {
    return (
      <span className="flex flex-wrap items-center gap-1">
        <b>{m.promo_credits}</b>
        {m.promo_label && <Chip size="sm" variant="soft" color="success">{m.promo_label}</Chip>}
        {m.credits && <s className="text-xs text-muted">{m.credits}</s>}
        {note}
      </span>
    )
  }
  if (m.promo_label) {
    return (
      <span className="flex flex-wrap items-center gap-1">
        {m.credits || '—'}<Chip size="sm" variant="soft" color="warning">{m.promo_label}</Chip>{note}
      </span>
    )
  }
  return <span>{m.credits || '—'}</span>
}

/** 状态：模型锁和最近一次真实请求合成，悬停看依据和时间 */
function AvailabilityCell({ av }: { av: ModelAvailability | null }) {
  if (!av) return <span className="text-muted">—</span>
  return (
    <Hint tip={av.tip} className="inline-flex">
      <Chip size="sm" variant="soft" color={av.color}>{av.label}</Chip>
    </Hint>
  )
}

const fmtEventTime = (iso: string) => dateTime(timeMs(iso))

function Efforts({ m }: { m: Model }) {
  if (parseModelTarget(m.id).product !== 'workbuddy' && m.supports_reasoning == null) return <span className="text-muted">未确认</span>
  const eff = [...(m.supported_efforts || [])]
  if (m.can_disable_thinking && eff.length && !eff.includes('off')) eff.push('off（可关）')
  if (!eff.length) {
    return <span className="text-sm text-muted">{m.supports_reasoning ? '固定档 · 默认 ' + (m.default_effort || '?') : '不支持思考'}</span>
  }
  return <span className="flex flex-wrap gap-1">{eff.map((e) => <Chip key={e} size="sm" variant="soft" color="warning">{e}</Chip>)}</span>
}

function ModelName({ m, block, unlisted, showTarget }: { m: Model; block: ModelBlockState; unlisted?: boolean; showTarget: boolean }) {
  const caps: [string, 'success' | 'warning' | 'accent' | 'danger' | 'default'][] = []
  if (block.hidden) caps.push(['对外隐藏', 'danger'])
  if (block.channelBlocked) caps.push(['渠道禁用', 'danger'])
  else if (block.poolBlocked) caps.push(['全池屏蔽', 'danger'])
  else if (!block.hidden && unlisted) caps.push(['白名单外', 'default'])
  if (m.enterprise_only) caps.push(['企业专属', 'accent'])
  if (m.is_default) caps.push(['默认', 'success'])
  if (m.supports_tool_call) caps.push([parseModelTarget(m.id).product === 'workbuddy' ? '工具' : '工具协议', 'warning'])
  if (m.supports_images) caps.push(['视觉', 'warning'])
  if (m.supports_reasoning && !m.can_disable_thinking) caps.push(['思考常开', 'warning'])
  return (
    <div className="flex min-w-0 flex-col gap-1">
      {showTarget && <span className="text-xs text-muted">{targetName(parseModelTarget(m.id).target)}</span>}
      <span className="flex items-center gap-1">
        <span className="break-all font-medium">{m.id}</span>
        {m.description && <InfoTip label="模型说明">{m.description}</InfoTip>}
      </span>
      {(m.name || m.vendor) && <span className="text-xs text-muted">{[m.name, m.vendor].filter(Boolean).join(' · ')}</span>}
      {caps.length > 0 && (
        <span className="flex flex-wrap gap-1">{caps.map(([l, c]) => <Chip key={l} size="sm" variant="soft" color={c}>{l}</Chip>)}</span>
      )}
    </div>
  )
}

const EFFORTS: { id: EffortFilter; label: string }[] = [
  { id: '', label: '全部档位' },
  { id: 'any', label: '可调档位' },
  { id: 'off', label: '可关闭思考' },
  ...(['low', 'medium', 'high', 'xhigh', 'max'] as const).map((id) => ({ id, label: id })),
]
const PROMOS: { id: PromoFilter; label: string }[] = [
  { id: '', label: '全部价格' },
  { id: 'promo', label: '有折扣 / 限时免费' },
  { id: 'free', label: '限时免费' },
  { id: 'discount', label: '打折（非免费）' },
]
const SORTS: { id: ModelSort; label: string }[] = [
  { id: 'default', label: '上游默认顺序' },
  { id: 'rate', label: '积分倍率 低 → 高' },
  { id: 'context', label: '上下文 大 → 小' },
  { id: 'output', label: '最大输出 大 → 小' },
  { id: 'name', label: '模型 ID A → Z' },
]

/** 下拉筛选（选项 id 可能是空串：「全部」） */
function Pick<T extends string>({ label, value, options, onChange, className }: {
  label: string
  value: T
  options: { id: T; label: string }[]
  onChange: (v: T) => void
  className?: string
}) {
  return (
    <Select aria-label={label} value={value} onChange={(k) => k != null && onChange(k as T)} className={className}>
      <Label className="sr-only">{label}</Label>
      <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
      <Select.Popover>
        <ListBox>
          {options.map((o) => <ListBox.Item key={o.id} id={o.id} textValue={o.label}>{o.label}<ListBox.ItemIndicator /></ListBox.Item>)}
        </ListBox>
      </Select.Popover>
    </Select>
  )
}

const ctx = (m: Model) => (m.context_length ? Math.round(m.context_length / 1000) + 'K' : '—')

export function ModelsPage() {
  const qc = useQueryClient()
  const models = useModels()
  const probes = useProbes()
  const config = useConfig()
  const hidden = useMemo(() => hiddenModelSet(config.data ? hiddenFromConfig(config.data.config) : []), [config.data])
  const channelBlockedList = useMemo(() => (config.data ? blockedFromConfig(config.data.config) : []), [config.data])
  const visibleMode = config.data ? visibleModeFromConfig(config.data.config) : 'all'
  const visibleList = useMemo(() => (config.data ? visibleFromConfig(config.data.config) : []), [config.data])
  const overview = useOverview()
  const providers = useProviders()
  const groups = useGroups()
  const recent = useRecentRequests()
  const isDesktop = useMediaQuery('(min-width: 1024px)')
  const [filter, setFilter] = useState<ModelFilter>(EMPTY_MODEL_FILTER)
  const [sort, setSort] = useState<ModelSort>('default')
  const set = <K extends keyof ModelFilter>(k: K, v: ModelFilter[K]) => setFilter((f) => ({ ...f, [k]: v }))
  const filtered = JSON.stringify(filter) !== JSON.stringify(EMPTY_MODEL_FILTER)

  const list = useMemo(() => models.data?.models || [], [models.data])
  const blockMap = useMemo(
    () => new Map(list.map((m) => [
      m.id,
      modelBlockState(m, {
        hidden,
        channelBlocked: channelBlockedList,
        wbAccounts: overview.data?.accounts,
        providerAccounts: providers.data?.accounts,
        groups: groups.data,
      }),
    ])),
    [list, hidden, channelBlockedList, overview.data?.accounts, providers.data?.accounts, groups.data],
  )
  const blockOf = (m: Model): ModelBlockState => blockMap.get(m.id) ?? { hidden: false, channelBlocked: false, poolBlocked: false, blocked: false }
  const isUnlisted = (m: Model) => visibleMode === 'whitelist' && !isModelVisible(m.id, visibleMode, visibleList)
  const avail = (m: Model) => modelAvailability(m.id, overview.data?.model_locks || [], recent.data || [], fmtEventTime, blockOf(m))
  const blockedCount = useMemo(() => list.filter((m) => blockMap.get(m.id)?.blocked).length, [list, blockMap])
  const unblockedCount = list.length - blockedCount
  const baseCount = filter.showBlocked ? list.length : unblockedCount
  const multiProduct = list.some((m) => {
    const { product } = parseModelTarget(m.id)
    return !!product && product !== 'workbuddy'
  })
  const shown = useMemo(() => filterModels(list, filter, sort, (m) => !!blockMap.get(m.id)?.blocked), [list, filter, sort, blockMap])
  const pr = probes.data?.probes || {}
  const hit = list.filter((m) => probeFor(pr, m.id)).length

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: qk.models })
    void qc.invalidateQueries({ queryKey: qk.probes })
  }

  return (
    <div className="flex flex-col gap-4">
      <ModelRoutes />
      <VisibleModels />
      <ChannelBlockedModels />
      <HiddenModels />
      <PaidOnRateLimit />
      <Panel
        title="模型能力"
        desc={
          <>
            汇总已启用账号的模型目录；未提供的价格、思考档位与输出上限显示未知，目录存在不代表实际可用。
            {list.length > 0 && <> {unblockedCount} 个可用{blockedCount > 0 ? `（另 ${blockedCount} 个已屏蔽）` : ''} · 已刷新降级缓存{hit ? ' · ' + hit + ' 个有实测上限' : ''}</>}
          </>
        }
        actions={<BusyButton size="sm" variant="secondary" busy={models.isFetching} onPress={refresh}>重新获取</BusyButton>}
        contentClassName="flex flex-col gap-3"
      >
        {!!models.data?.warnings?.length && <div role="status" className="rounded-xl bg-warning/10 p-3 text-sm text-warning">部分目录获取失败，其余模型仍可使用：{models.data.warnings.map((warning, i) => <p key={`${i}:${warning}`} className="break-all">{warning}</p>)}</div>}
        <div className="flex flex-wrap items-center gap-3">
          <SearchField aria-label="搜索模型" value={filter.q} onChange={(v) => set('q', v)} className="w-full sm:w-72">
            <SearchField.Group>
              <SearchField.SearchIcon />
              <SearchField.Input placeholder="搜索 ID / 名称 / 厂商 / 描述" />
              <SearchField.ClearButton />
            </SearchField.Group>
          </SearchField>
          {(multiProduct || filter.product) && <TargetSelect compact label="按产品筛选" value={filter.product || 'all'} onChange={(v) => set('product', v === 'all' ? undefined : v)} targets={[{ id: 'all', name: '全部产品' }, { id: 'workbuddy', name: 'WorkBuddy' }, { id: 'traework', name: 'TraeWork' }, { id: 'traecode', name: 'Trae Code' }, { id: 'qoder', name: 'Qoder' }, { id: 'raccoon', name: '商汤小浣熊' }]} />}
          <ToggleButtonGroup aria-label="按域筛选" size="sm" selectionMode="single" disallowEmptySelection
            selectedKeys={[filter.realm]} onSelectionChange={(k) => set('realm', ([...k][0] as RealmFilter) ?? 'all')}>
            <ToggleButton id="all">全部</ToggleButton>
            <ToggleButton id="cn"><ToggleButtonGroup.Separator />国内版</ToggleButton>
            <ToggleButton id="global"><ToggleButtonGroup.Separator />国际版</ToggleButton>
          </ToggleButtonGroup>
          <ToggleButtonGroup aria-label="按能力筛选" size="sm" selectionMode="multiple"
            selectedKeys={filter.caps} onSelectionChange={(k) => set('caps', [...k] as Capability[])}>
            <ToggleButton id="tools">工具调用</ToggleButton>
            <ToggleButton id="vision"><ToggleButtonGroup.Separator />视觉</ToggleButton>
            <ToggleButton id="reasoning"><ToggleButtonGroup.Separator />思考</ToggleButton>
            <ToggleButton id="default"><ToggleButtonGroup.Separator />默认模型</ToggleButton>
          </ToggleButtonGroup>
          <Pick label="按思考档位筛选" value={filter.effort} options={EFFORTS} onChange={(v) => set('effort', v)} className="w-32" />
          <Pick label="按价格筛选" value={filter.promo} options={PROMOS} onChange={(v) => set('promo', v)} className="w-40" />
          <Pick label="排序" value={sort} options={SORTS} onChange={setSort} className="w-40" />
          <Switch
            aria-label="显示已屏蔽模型"
            isSelected={!!filter.showBlocked}
            onChange={(v) => set('showBlocked', v)}
            className="shrink-0"
          >
            <Switch.Content className="text-sm">
              <Switch.Control><Switch.Thumb /></Switch.Control>
              显示已屏蔽{blockedCount > 0 ? `（${blockedCount}）` : ''}
            </Switch.Content>
          </Switch>
          {list.length > 0 && (
            <span className={`text-sm sm:ml-auto ${shown.length !== baseCount ? 'text-warning' : 'text-muted'}`}>
              {shown.length !== baseCount ? `命中 ${shown.length} / ${baseCount} 个模型` : `${baseCount} 个模型`}
            </span>
          )}
          {(filtered || sort !== 'default') && (
            <Button size="sm" variant="ghost" onPress={() => { setFilter(EMPTY_MODEL_FILTER); setSort('default') }}>重置</Button>
          )}
        </div>
        <Loaded query={models} rows={8}>
          {() => shown.length === 0 ? (
            !filter.showBlocked && blockedCount > 0 && baseCount === 0 ? (
              <Empty
                title={`目录中的 ${blockedCount} 个模型均已屏蔽`}
                action={<Button size="sm" variant="secondary" onPress={() => set('showBlocked', true)}>显示已屏蔽模型</Button>}
              />
            ) : (
              <Empty title={list.length ? '没有符合条件的模型' : '上游未返回模型'} />
            )
          ) : isDesktop ? (
            <Table variant="secondary">
              <Table.ScrollContainer>
                <Table.Content aria-label="模型能力" className="min-w-[960px]">
                  <Table.Header>
                    <Table.Column isRowHeader>模型</Table.Column>
                    <Table.Column>状态</Table.Column>
                    <Table.Column>积分倍率</Table.Column>
                    <Table.Column>默认档</Table.Column>
                    <Table.Column>支持的思考档位</Table.Column>
                    <Table.Column>上下文长度</Table.Column>
                    <Table.Column>最大输出</Table.Column>
                  </Table.Header>
                  <Table.Body>
                    {shown.map((m) => (
                      <Table.Row key={m.id} id={m.id}>
                        <Table.Cell><div className="max-w-72"><ModelName m={m} block={blockOf(m)} unlisted={isUnlisted(m)} showTarget={multiProduct} /></div></Table.Cell>
                        <Table.Cell><AvailabilityCell av={avail(m)} /></Table.Cell>
                        <Table.Cell><RateCell m={m} /></Table.Cell>
                        <Table.Cell>{m.default_effort ? <Chip size="sm" variant="soft" color="success">{m.default_effort}</Chip> : <span className="text-muted">—</span>}</Table.Cell>
                        <Table.Cell><div className="max-w-56"><Efforts m={m} /></div></Table.Cell>
                        <Table.Cell className="tabular-nums">{ctx(m)}</Table.Cell>
                        <Table.Cell><OutputCell m={m} pr={probeFor(pr, m.id)} /></Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table.Content>
              </Table.ScrollContainer>
            </Table>
          ) : (
            <div className="flex flex-col gap-3">
              {shown.map((m) => (
                <Card key={m.id} variant="secondary" className="gap-3 p-4">
                  <ModelName m={m} block={blockOf(m)} unlisted={isUnlisted(m)} showTarget={multiProduct} />
                  <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
                    <dt className="text-muted">状态</dt><dd><AvailabilityCell av={avail(m)} /></dd>
                    <dt className="text-muted">积分倍率</dt><dd><RateCell m={m} /></dd>
                    <dt className="text-muted">默认档</dt><dd>{m.default_effort || '—'}</dd>
                    <dt className="text-muted">思考档位</dt><dd><Efforts m={m} /></dd>
                    <dt className="text-muted">上下文</dt><dd className="tabular-nums">{ctx(m)}</dd>
                    <dt className="text-muted">最大输出</dt><dd><OutputCell m={m} pr={probeFor(pr, m.id)} /></dd>
                  </dl>
                </Card>
              ))}
            </div>
          )}
        </Loaded>
      </Panel>
    </div>
  )
}
