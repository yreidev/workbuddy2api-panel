// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 单号测活：给这个号发一条「hi」，看它现在能不能用。默认挑这个号能接的最便宜的模型，可以临时换；
// 测完显示结果和上游回了什么。关掉弹窗网关也会测完，结果照样记进卡片上的「上次测活」。
import { useMemo, useState, type ReactNode } from 'react'
import { Alert, Button, Description, Label, ListBox, Modal, Select, Surface } from '@heroui/react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { accountName, batchLivenessModels, livenessModels } from '../../lib/accounts'
import { acct, post } from '../../lib/api'
import { chargeText } from '../../lib/billing'
import { formatLatency } from '../../lib/format'
import { toastError } from '../../lib/hooks'
import { blockedFromConfig, hiddenFromConfig, hiddenModelSet } from '../../lib/models'
import { qk, useConfig, useGroups, useModels } from '../../lib/queries'
import type { Account, LivenessResp } from '../../lib/types'
import { BusyButton } from '../../components/Feedback'

/** 下拉框里「自动挑」那一项的 id（真实模型名不会是这个） */
const AUTO = '__auto__'

export function LivenessModal({ account, onClose }: { account: Account | null; onClose: () => void }) {
  return (
    <Modal.Backdrop isOpen={!!account} onOpenChange={(v) => { if (!v) onClose() }}>
      <Modal.Container scroll="inside">
        <Modal.Dialog className="sm:max-w-lg">
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Heading>测活 <span className="text-sm font-normal text-muted">{account ? accountName(account) : ''}</span></Modal.Heading>
            <p className="mt-1.5 text-sm text-muted">
              给这个号发一条「hi」，走和真实请求同一条路径。测通会解除冷却、熔断和网关自动加的禁用（人工禁用、暂停选号不动）；
              失败照真实请求处理。会记进请求记录（密钥一列写「测活」），可能扣一点积分。
            </p>
          </Modal.Header>
          {account && <Body key={account.uid} a={account} onClose={onClose} />}
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

function Body({ a, onClose }: { a: Account; onClose: () => void }) {
  const qc = useQueryClient()
  const models = useModels()
  const config = useConfig()
  const groups = useGroups()
  const channelBlocked = useMemo(() => (config.data ? blockedFromConfig(config.data.config) : []), [config.data])
  const hidden = useMemo(() => hiddenModelSet(config.data ? hiddenFromConfig(config.data.config) : []), [config.data])
  const [model, setModel] = useState(AUTO)
  const options = useMemo(
    () => livenessModels(models.data?.models || [], a, { channelBlocked, hidden, groups: groups.data }),
    [models.data, a, channelBlocked, hidden, groups.data],
  )
  const selected = model !== AUTO && options.includes(model) ? model : AUTO
  const test = useMutation({
    mutationFn: () => post<LivenessResp>(acct(a.uid, 'liveness'), selected === AUTO ? {} : { model: selected }),
    onSuccess: (d) => { if (d.result.recovered) void qc.invalidateQueries({ queryKey: qk.packages, refetchType: 'none' }) },
    onError: (e) => toastError(e),
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.overview }),
  })
  const hint = models.isPending ? '正在拉模型目录…' : models.isError ? '模型目录拉不到，只能自动挑' : '自动挑：按积分倍率选这个号目录里最便宜的可用模型（已过滤禁用的模型）'

  return (
    <>
      <Modal.Body className="flex flex-col gap-4">
        <Select value={selected} onChange={(k) => k != null && setModel(String(k))} isDisabled={test.isPending} className="w-full">
          <Label>模型</Label>
          <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
          <Description>{hint}</Description>
          <Select.Popover>
            <ListBox>
              <ListBox.Item id={AUTO} textValue="自动（最便宜）">自动（最便宜）<ListBox.ItemIndicator /></ListBox.Item>
              {options.map((m) => <ListBox.Item key={m} id={m} textValue={m}>{m}<ListBox.ItemIndicator /></ListBox.Item>)}
            </ListBox>
          </Select.Popover>
        </Select>
        {test.data && <LivenessResultView data={test.data} />}
      </Modal.Body>
      <Modal.Footer>
        <Button variant="tertiary" onPress={onClose}>关闭</Button>
        <BusyButton variant="primary" busy={test.isPending} onPress={() => test.mutate()}>
          {test.isPending ? '测活中…' : test.data ? '再测一次' : '开始测活'}
        </BusyButton>
      </Modal.Footer>
    </>
  )
}

function Line({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex gap-3 text-sm">
      <span className="w-14 shrink-0 text-muted">{label}</span>
      <span className="min-w-0 break-all tabular-nums">{children}</span>
    </div>
  )
}

export function LivenessResultView({ data: { result: r, reply } }: { data: LivenessResp }) {
  return (
    <div className="flex flex-col gap-3">
      <Alert status={r.ok ? 'success' : 'danger'}>
        <Alert.Indicator />
        <Alert.Content className="min-w-0">
          <Alert.Title>{r.ok ? (r.recovered ? '通了，已解除冷却 / 熔断 / 自动禁用' : '通了') : '不通'}</Alert.Title>
          {!r.ok && r.error && <Alert.Description className="break-all">{r.error}</Alert.Description>}
        </Alert.Content>
      </Alert>
      <div className="flex flex-col gap-1.5">
        {r.model && <Line label="模型">{r.model}</Line>}
        {!!r.status && <Line label="状态码">{r.status}</Line>}
        <Line label="耗时">首字 {formatLatency(r.ttfb_ms)} · 共 {formatLatency(r.duration_ms)}</Line>
        {(r.credit_known !== undefined || r.credit != null) && <Line label="扣积分">{r.credit_known === false ? '未知' : `${chargeText(r.credit ?? 0)} ${r.credit_unit || 'credit'}`}</Line>}
        {r.tokens_known !== undefined && <Line label="token">{r.tokens_known ? `输入 ${r.prompt_tokens} · 输出 ${r.completion_tokens}` : '上游未返回，未知'}</Line>}
      </div>
      {reply && (
        <div className="flex flex-col gap-1">
          <span className="text-sm text-muted">上游回复</span>
          <Surface variant="secondary" className="max-h-48 overflow-y-auto whitespace-pre-wrap break-all rounded-xl px-3 py-2 text-sm">{reply}</Surface>
        </div>
      )}
    </div>
  )
}

/** 批量测活 / 全部测活弹窗：可选「自动（最便宜）」或指定统一测活模型后后台启动 */
export function BatchLivenessModal({ open, mode, accounts, busy = false, onClose, onSubmit }: {
  open: boolean
  mode: 'all' | 'batch'
  accounts: readonly Account[]
  busy?: boolean
  onClose: () => void
  onSubmit: (model: string) => void
}) {
  const title = mode === 'all' ? '全部测活' : '批量测活'
  const countLabel = mode === 'all' ? (accounts.length > 0 ? `${accounts.length} 个号` : '') : `已选 ${accounts.length} 个号`
  const subtitle = mode === 'all'
    ? '后台逐个串行错峰测活，测所有未人工禁用且未被代理池拦着的账号，发一条简短对话并显示在各号卡片上（可能扣一点积分；国内版大号池频繁全量测活易触发风控，建议按需单测）。'
    : '后台逐个串行错峰测活，测选中的账号（人工禁用的也会测，被代理池拦着的跳过），发一条简短对话并显示在各号卡片上（可能扣一点积分）。'

  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(v) => { if (!v && !busy) onClose() }}>
      <Modal.Container scroll="inside">
        <Modal.Dialog className="sm:max-w-lg">
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Heading>
              {title}
              {countLabel && <span className="ml-2 text-sm font-normal text-muted">{countLabel}</span>}
            </Modal.Heading>
            <p className="mt-1.5 text-sm text-muted">{subtitle}</p>
          </Modal.Header>
          {open && <BatchLivenessBody accounts={accounts} busy={busy} onClose={onClose} onSubmit={onSubmit} />}
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

function BatchLivenessBody({ accounts, busy, onClose, onSubmit }: {
  accounts: readonly Account[]
  busy: boolean
  onClose: () => void
  onSubmit: (model: string) => void
}) {
  const models = useModels()
  const config = useConfig()
  const groups = useGroups()
  const channelBlocked = useMemo(() => (config.data ? blockedFromConfig(config.data.config) : []), [config.data])
  const hidden = useMemo(() => hiddenModelSet(config.data ? hiddenFromConfig(config.data.config) : []), [config.data])
  const [model, setModel] = useState(AUTO)
  const options = useMemo(
    () => batchLivenessModels(models.data?.models || [], accounts, { channelBlocked, hidden, groups: groups.data }),
    [models.data, accounts, channelBlocked, hidden, groups.data],
  )
  const hasMixedRealms = useMemo(() => {
    let hasCN = false
    let hasGlobal = false
    for (const a of accounts) {
      if (a.realm === 'global') hasGlobal = true
      else hasCN = true
    }
    return hasCN && hasGlobal
  }, [accounts])
  const selected = model !== AUTO && options.some((o) => o.id === model) ? model : AUTO
  const hint = models.isPending
    ? '正在拉模型目录…'
    : models.isError
      ? '模型目录拉不到，只能按各号自动挑最便宜模型'
      : hasMixedRealms
        ? '自动挑：按积分倍率选每个号目录里最便宜的可用模型；当前包含国内版与国际版账号，指定单域模型时另一域会记为不通'
        : '自动挑：按积分倍率选每个号目录里最便宜的可用模型（已过滤禁用的模型）；也可指定本批统一使用的测活模型'

  return (
    <>
      <Modal.Body className="flex flex-col gap-4">
        <Select value={selected} onChange={(k) => k != null && setModel(String(k))} isDisabled={busy} className="w-full">
          <Label>测活模型</Label>
          <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
          <Description>{hint}</Description>
          <Select.Popover>
            <ListBox>
              <ListBox.Item id={AUTO} textValue="自动（最便宜）">自动（最便宜）<ListBox.ItemIndicator /></ListBox.Item>
              {options.map((o) => {
                const label = hasMixedRealms && o.realms.length === 1
                  ? `${o.id}（仅${o.realms[0] === 'global' ? '国际版' : '国内版'}）`
                  : o.id
                return <ListBox.Item key={o.id} id={o.id} textValue={label}>{label}<ListBox.ItemIndicator /></ListBox.Item>
              })}
            </ListBox>
          </Select.Popover>
        </Select>
      </Modal.Body>
      <Modal.Footer>
        <Button variant="tertiary" isDisabled={busy} onPress={onClose}>取消</Button>
        <BusyButton variant="primary" busy={busy} onPress={() => onSubmit(selected === AUTO ? '' : selected)}>
          {busy ? '启动中…' : '开始测活'}
        </BusyButton>
      </Modal.Footer>
    </>
  )
}
