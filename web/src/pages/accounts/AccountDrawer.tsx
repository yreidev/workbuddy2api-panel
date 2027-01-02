// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 账号详情抽屉：展示后端已有、账号表放不下的运维信息——模型级限额台账、成本台账、
// 最早到期批次、连败 / 熔断计数、最近一次请求、上次测活、代理。数据取自总览（随 5 秒轮询实时更新）。
// 账号备注、分组、优先级、不接的模型也在这里改（存在网关的号池状态里，备注各页的账号名都优先用它）。
import { useState, type ReactNode } from 'react'
import { ArrowsRotateRight, Copy, TrashBin } from '@gravity-ui/icons'
import {
  Button, Checkbox, CheckboxGroup, Chip, Description, Drawer, FieldError, Input, Label, NumberField, Separator, Spinner, Surface, Tag, TagGroup, TextField, toast, useMediaQuery,
} from '@heroui/react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { activeRateLimits, creditsText, livenessSummary, NOTE_MAX, rateLimitInfo, type Health } from '../../lib/accounts'
import { acct, del, errorMessage, post } from '../../lib/api'
import { chargeText } from '../../lib/billing'
import { copyText } from '../../lib/clipboard'
import {
  devicePlatformLabel, deviceProfileSummary, deviceTokenBadge, deviceTokenModeLabel, deviceTokenPushCurl, needsDevicePlatformHint,
} from '../../lib/deviceToken'
import { ago, dateTime, formatLatency, formatRate, formatTokenCount, fmtTok, isZeroTime, timeMs, untilBeijingDay } from '../../lib/format'
import { toastError } from '../../lib/hooks'
import { qk, useAccountDeviceToken, useGroups, useOverview } from '../../lib/queries'
import type { Account, BlockedModel, DeviceTokenRefreshResp, Overview, ProxyAccount, SessionStatusResp } from '../../lib/types'
import { ModelPatternInput } from '../../components/ModelPatternInput'
import { useConfirm } from '../../components/useConfirm'
import { AccountButtons } from './AccountButtons'
import { HealthChip, RealmChips } from './AccountCells'
import { PriorityField } from './BatchMenu'
import { ExportOneButton } from './ExportBar'
import type { AccountAction } from './useAccountActions'

function Row({ label, children }: { label: ReactNode; children: ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-4 py-1.5 text-sm">
      <span className="shrink-0 text-muted">{label}</span>
      <span className="min-w-0 text-right tabular-nums">{children}</span>
    </div>
  )
}

function Section({ title, children }: { title: ReactNode; children: ReactNode }) {
  return (
    <section className="flex flex-col">
      <h3 className="mb-1 text-sm font-semibold">{title}</h3>
      {children}
    </section>
  )
}

const when = (iso?: string) => {
  const t = timeMs(iso)
  return t == null ? '—' : dateTime(t)
}

export function AccountDrawer({ account: a, health, proxy, now, busy, run, onBind, onClose }: {
  account: Account | null
  health: Health | null
  /** 号的代理情况；没绑也没被拦时没有 */
  proxy?: ProxyAccount
  now: number
  busy: string | null
  run: (a: Account, action: AccountAction) => void
  /** 打开绑定代理的弹窗；没用代理池时不给（详情里也不显示代理一节） */
  onBind?: (uid: string) => void
  onClose: () => void
}) {
  const isWide = useMediaQuery('(min-width: 640px)')
  const [noteDirty, setNoteDirty] = useState(false)
  const [priorityDirty, setPriorityDirty] = useState(false)
  const [creditFloorDirty, setCreditFloorDirty] = useState(false)
  const [stickyLimitDirty, setStickyLimitDirty] = useState(false)
  const [confirmEl, ask] = useConfirm()
  const hasUnsaved = noteDirty || priorityDirty || creditFloorDirty || stickyLimitDirty

  const requestClose = () => {
    if (!hasUnsaved) {
      onClose()
      return
    }
    ask({
      title: '放弃未保存的更改？',
      body: '备注、优先级或单号限制有尚未点击「保存」的改动，关闭抽屉后这些改动将丢失。',
      confirmLabel: '放弃并关闭',
      danger: false,
      onConfirm: () => {
        setNoteDirty(false)
        setPriorityDirty(false)
        setCreditFloorDirty(false)
        setStickyLimitDirty(false)
        onClose()
      },
    })
  }

  return (
    <>
      <Drawer.Backdrop isOpen={!!a} onOpenChange={(v) => { if (!v) requestClose() }}>
        <Drawer.Content placement={isWide ? 'right' : 'bottom'}>
          <Drawer.Dialog className={isWide ? 'w-[440px] max-w-full' : 'max-h-[88dvh]'}>
            {isWide ? <Drawer.CloseTrigger /> : <Drawer.Handle />}
            {a && health && (
              <Body
                a={a}
                health={health}
                proxy={proxy}
                now={now}
                busy={busy}
                run={run}
                onBind={onBind}
                onNoteDirty={setNoteDirty}
                onPriorityDirty={setPriorityDirty}
                onCreditFloorDirty={setCreditFloorDirty}
                onStickyLimitDirty={setStickyLimitDirty}
              />
            )}
          </Drawer.Dialog>
        </Drawer.Content>
      </Drawer.Backdrop>
      {confirmEl}
    </>
  )
}

/** 改总览缓存里这个号的几个字段，不等下一次轮询 */
function usePatchAccount(uid: string) {
  const qc = useQueryClient()
  return (patch: Partial<Account>) =>
    qc.setQueryData<Overview>(qk.overview, (o) => o && { ...o, accounts: (o.accounts || []).map((x) => x.uid === uid ? { ...x, ...patch } : x) })
}

/** 改备注：改完点保存，清空再保存就是去掉备注。存好后直接改总览缓存，不等下一次轮询 */
function NoteEditor({ a, onDirtyChange }: { a: Account; onDirtyChange: (dirty: boolean) => void }) {
  const patch = usePatchAccount(a.uid)
  const [value, setValue] = useState(a.note || '')
  const note = value.trim()
  const tooLong = [...note].length > NOTE_MAX
  const update = (next: string) => {
    setValue(next)
    onDirtyChange(next.trim() !== (a.note || ''))
  }
  const save = useMutation({
    mutationFn: () => post<{ note: string }>(acct(a.uid, 'note'), { note }),
    onSuccess: (d) => {
      const saved = typeof d?.note === 'string' ? d.note : note
      patch({ note: saved })
      setValue(saved)
      onDirtyChange(false)
      toast.success(saved ? '备注已保存' : '备注已清除')
    },
    onError: toastError,
  })
  return (
    <div className="flex items-start gap-2">
      <TextField value={value} onChange={update} isInvalid={tooLong} autoComplete="off" className="min-w-0 flex-1">
        <Label>备注</Label>
        <Input placeholder="比如这个号是谁的、拿来做什么" />
        {tooLong ? <FieldError>最多 {NOTE_MAX} 个字</FieldError> : <Description>只在面板上显示，各页的账号名优先用它</Description>}
      </TextField>
      <Button size="sm" variant="secondary" className="mt-6" isDisabled={tooLong || note === (a.note || '')} isPending={save.isPending} onPress={() => save.mutate()}>
        保存
      </Button>
    </div>
  )
}

/** 不接的模型：加一项、点 × 删一项都马上保存（整份发给网关）。上游拒绝后自动加的标出来，删掉就是解除 */
function BlockedModelsEditor({ a }: { a: Account }) {
  const patch = usePatchAccount(a.uid)
  const list = a.blocked_models || []
  const names = list.map((b) => b.model)
  const save = useMutation({
    mutationFn: (models: string[]) => post<{ blocked_models?: BlockedModel[] }>(acct(a.uid, 'blocked_models'), { models }),
    onSuccess: (d) => {
      patch({ blocked_models: d.blocked_models })
      toast.success('不接的模型已保存')
    },
    onError: (e) => toastError(e),
  })
  return (
    <div className="flex flex-col gap-2">
      <p className="text-xs text-muted">
        选号时不把这些模型派给这个号。上游回 11158（这类账号不能用这个模型）时自动加上，标「上游拒绝」，一直屏蔽；点 × 解除。
        也可以手动加，按不带 cn: / global: 前缀的模型名匹配，支持 * 通配。
      </p>
      {list.length > 0 && (
        <TagGroup aria-label="不接的模型" onRemove={(keys) => save.mutate(names.filter((m) => !keys.has(m)))}>
          <TagGroup.List items={list.map((b) => ({ ...b, id: b.model }))}>
            {(b) => (
              <Tag id={b.id} textValue={b.model} className="font-mono">
                {b.model}
                {b.auto && <span className="font-sans text-muted" title={b.reason}>· 上游拒绝</span>}
              </Tag>
            )}
          </TagGroup.List>
        </TagGroup>
      )}
      <ModelPatternInput
        workbuddyOnly
        allowedTargets={[a.realm === 'global' ? 'workbuddy:global' : 'workbuddy:cn']}
        accountGroups={a.groups}
        value={names}
        onChange={(next) => save.mutate(next)}
        isDisabled={save.isPending}
      />
    </div>
  )
}

/** 号在哪些分组里：勾上、取消都马上保存（整份发给网关）。还没建分组时提示去账号池页下方建 */
function GroupsEditor({ a }: { a: Account }) {
  const qc = useQueryClient()
  const patch = usePatchAccount(a.uid)
  const groups = useGroups().data ?? []
  const save = useMutation({
    mutationFn: (ids: string[]) => post<{ groups: string[] }>(acct(a.uid, 'groups'), { groups: ids }),
    onSuccess: (d) => {
      patch({ groups: d.groups })
      void qc.invalidateQueries({ queryKey: qk.groups })
      toast.success('分组已保存')
    },
    onError: (e) => toastError(e),
  })
  if (groups.length === 0) return <p className="text-sm text-muted">还没有分组，在账号池页下方的「账号分组」里建。</p>
  return (
    <CheckboxGroup value={a.groups || []} onChange={(ids) => save.mutate(ids)} isDisabled={save.isPending}>
      <Label>分组</Label>
      <div className="flex flex-wrap gap-x-4 gap-y-2">
        {groups.map((g) => (
          <Checkbox key={g.id} value={g.id}>
            <Checkbox.Content>
              <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
              {g.name}
            </Checkbox.Content>
          </Checkbox>
        ))}
      </div>
      <Description>限定了分组的客户端密钥只用组里的号；分组本身不影响选号。</Description>
    </CheckboxGroup>
  )
}

/** 改优先级：改完点保存 */
function PriorityEditor({ a, onDirtyChange }: { a: Account; onDirtyChange: (dirty: boolean) => void }) {
  const patch = usePatchAccount(a.uid)
  const [value, setValue] = useState(a.priority ?? 0)
  const update = (next: number) => {
    setValue(next)
    onDirtyChange(next !== (a.priority ?? 0))
  }
  const save = useMutation({
    mutationFn: () => post<{ priority: number }>(acct(a.uid, 'priority'), { priority: value }),
    onSuccess: (d) => {
      const saved = typeof d?.priority === 'number' ? d.priority : value
      patch({ priority: saved })
      onDirtyChange(false)
      toast.success('优先级已保存')
    },
    onError: (e) => toastError(e),
  })
  return (
    <div className="flex items-start gap-2">
      <PriorityField value={value} onChange={update} className="min-w-0 flex-1" />
      <Button size="sm" variant="secondary" className="mt-6" isDisabled={value === (a.priority ?? 0)} isPending={save.isPending} onPress={() => save.mutate()}>
        保存
      </Button>
    </div>
  )
}

/** 单账号可选非负整数覆盖（跟随全局 = null；0 = 显式关闭/不限；>0 = 独立阈值） */
function OptionalOverrideEditor({
  label,
  followLabel,
  description,
  initial,
  defaultCustom,
  saving,
  onDirtyChange,
  onSave,
}: {
  label: string
  followLabel: string
  description: string
  initial: number | null
  defaultCustom: number
  saving: boolean
  onDirtyChange: (dirty: boolean) => void
  onSave: (val: number | null) => void
}) {
  const [followGlobal, setFollowGlobal] = useState(initial == null)
  const [customVal, setCustomVal] = useState(initial ?? defaultCustom)
  const current: number | null = followGlobal ? null : customVal
  const dirty = current !== initial

  const updateFollow = (nextFollow: boolean) => {
    setFollowGlobal(nextFollow)
    const nextVal = nextFollow ? null : customVal
    onDirtyChange(nextVal !== initial)
  }
  const updateCustom = (v: number) => {
    const clean = Number.isNaN(v) ? 0 : Math.max(0, Math.round(v))
    setCustomVal(clean)
    onDirtyChange((followGlobal ? null : clean) !== initial)
  }

  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center justify-between gap-2">
        <span className="text-sm font-medium">{label}</span>
        <Button size="sm" variant="secondary" isDisabled={!dirty} isPending={saving} onPress={() => onSave(current)}>
          保存
        </Button>
      </div>
      <Checkbox isSelected={followGlobal} onChange={updateFollow}>
        <Checkbox.Content>
          <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
          {followLabel}
        </Checkbox.Content>
      </Checkbox>
      {!followGlobal && (
        <NumberField
          value={customVal}
          onChange={updateCustom}
          minValue={0}
          formatOptions={{ maximumFractionDigits: 0 }}
        >
          <Label className="sr-only">{label}</Label>
          <NumberField.Group>
            <NumberField.DecrementButton />
            <NumberField.Input />
            <NumberField.IncrementButton />
          </NumberField.Group>
          <Description>{description}</Description>
        </NumberField>
      )}
    </div>
  )
}

function CreditFloorEditor({ a, globalFloor, onDirtyChange }: { a: Account; globalFloor: number; onDirtyChange: (dirty: boolean) => void }) {
  const patch = usePatchAccount(a.uid)
  const initial = a.credit_floor ?? null
  const save = useMutation({
    mutationFn: (val: number | null) => post<{ credit_floor: number | null }>(acct(a.uid, 'credit_floor'), { credit_floor: val }),
    onSuccess: (d, val) => {
      const saved = d && 'credit_floor' in d ? d.credit_floor : val
      patch({ credit_floor: saved })
      onDirtyChange(false)
      toast.success(saved == null ? '保底积分已恢复跟随全局' : saved === 0 ? '已为该号显式关闭保底积分' : `单号保底积分已设为 ${saved}`)
    },
    onError: (e) => toastError(e),
  })
  return (
    <OptionalOverrideEditor
      label="单号保底积分"
      followLabel={`跟随全局（当前 ${globalFloor > 0 ? globalFloor + ' 分' : '关闭'}）`}
      description="余额低于此值时该号不接实测收费模型；设为 0 表示显式关闭该号保底。"
      initial={initial}
      defaultCustom={globalFloor > 0 ? globalFloor : 100}
      saving={save.isPending}
      onDirtyChange={onDirtyChange}
      onSave={(val) => save.mutate(val)}
    />
  )
}

function StickyLimitEditor({ a, globalLimit, stickyEnabled, onDirtyChange }: { a: Account; globalLimit: number; stickyEnabled: boolean; onDirtyChange: (dirty: boolean) => void }) {
  const patch = usePatchAccount(a.uid)
  const initial = a.max_sticky_sessions ?? null
  const save = useMutation({
    mutationFn: (val: number | null) => post<{ max_sticky_sessions: number | null }>(acct(a.uid, 'sticky_limit'), { max_sticky_sessions: val }),
    onSuccess: (d, val) => {
      const saved = d && 'max_sticky_sessions' in d ? d.max_sticky_sessions : val
      patch({ max_sticky_sessions: saved })
      onDirtyChange(false)
      toast.success(saved == null ? '活跃粘性会话上限已恢复跟随全局' : saved === 0 ? '已为该号显式放开粘性会话上限' : `单号活跃粘性会话上限已设为 ${saved}`)
    },
    onError: (e) => toastError(e),
  })
  return (
    <OptionalOverrideEditor
      label="单号活跃粘性会话上限"
      followLabel={`跟随全局（当前 ${globalLimit > 0 ? globalLimit + ' 个' : '不限'}）`}
      description={stickyEnabled
        ? '同时绑定到该号的未过期粘性会话数上限（老会话 TTL 过期前不再接新会话）；设为 0 表示显式不限。'
        : '当前会话粘性路由未开启，开启 session_sticky.enabled 后生效；设为 0 表示显式不限。'}
      initial={initial}
      defaultCustom={globalLimit > 0 ? globalLimit : 1}
      saving={save.isPending}
      onDirtyChange={onDirtyChange}
      onSave={(val) => save.mutate(val)}
    />
  )
}

/** 单账号实际命中的外部设备令牌（X-Device-Token）脱敏状态：用于确认该账号是否吃到按号目录 / 按号推送 / 全局供票 */
function AccountDeviceTokenSection({ a, now }: { a: Account; now: number }) {
  const qc = useQueryClient()
  const { data, isLoading, isError, error, refetch } = useAccountDeviceToken(a.uid, true)
  const [refreshing, setRefreshing] = useState(false)
  const [clearing, setClearing] = useState(false)
  const [confirmEl, ask] = useConfirm()

  const refresh = async () => {
    setRefreshing(true)
    try {
      const res = await post<DeviceTokenRefreshResp>('device_token/refresh', {})
      if (res.status) qc.setQueryData(qk.deviceToken, res.status)
      const latest = await refetch()
      if (latest.data?.ready) {
        toast.success(`该账号已命中外部设备令牌（${deviceTokenModeLabel(latest.data)}）`)
      } else {
        toast.info(latest.data?.hint || '该账号当前未附带外部设备令牌')
      }
    } catch (e) {
      toastError(e, '检查失败：')
    } finally {
      setRefreshing(false)
    }
  }

  const clearAccountPush = async () => {
    setClearing(true)
    try {
      const res = await del<DeviceTokenRefreshResp>(acct(a.uid, 'device_token'))
      if (res.status) qc.setQueryData(qk.deviceToken, res.status)
      await qc.invalidateQueries({ queryKey: qk.accountDeviceToken(a.uid) })
      toast.success('已清除该账号的按号推送令牌')
    } catch (e) {
      toastError(e, '清除失败：')
    } finally {
      setClearing(false)
    }
  }

  const copyPushCurl = () => {
    const origin = typeof window !== 'undefined' ? window.location.origin : 'http://127.0.0.1:7863'
    void copyText(deviceTokenPushCurl(origin, a.uid)).then(
      () => toast.success('已复制该账号的按号推送 curl（请替换 <你的api_key> 与令牌值）'),
      () => toast.danger('复制失败，请手动查看接入文档'),
    )
  }

  const badge = data ? deviceTokenBadge(data, 'account') : null
  const platformText = data ? devicePlatformLabel(data) : ''
  const profileSummary = data ? deviceProfileSummary(data) : ''
  const showPlatformHint = data ? needsDevicePlatformHint(data) : false
  const issuedMs = timeMs(data?.issued_at)
  const updatedMs = timeMs(data?.updated_at)
  const expiresMs = timeMs(data?.expires_at)

  return (
    <Section title="外部设备令牌">
      {isLoading && !data ? (
        <p className="flex items-center gap-2 py-1 text-xs text-muted">
          <Spinner size="sm" />正在检查该账号的外部设备令牌状态…
        </p>
      ) : isError && !data ? (
        <div className="flex items-center justify-between gap-2 py-1 text-xs text-warning">
          <span className="break-words">{errorMessage(error)}</span>
          <Button size="sm" variant="secondary" className="shrink-0" onPress={() => void refetch()}>重试</Button>
        </div>
      ) : data ? (
        <>
          <Row label="命中状态">
            <span className="inline-flex flex-wrap items-center justify-end gap-1.5">
              {badge && <Chip size="sm" variant="soft" color={badge.color}>{badge.label}</Chip>}
              <span className="text-xs text-muted">{deviceTokenModeLabel(data)}</span>
            </span>
          </Row>
          {data.token_prefix && (
            <Row label="脱敏指纹">
              <span className="break-all font-mono text-xs">
                {data.token_prefix}{data.token_len ? ` · ${data.token_len} B` : ''}
              </span>
            </Row>
          )}
          {platformText && (
            <Row label="设备画像">
              <span className="text-xs">{platformText}</span>
            </Row>
          )}
          {profileSummary && (
            <Row label="实机覆盖">
              <span className="break-all font-mono text-xs">{profileSummary}</span>
            </Row>
          )}
          {issuedMs != null && !isZeroTime(data.issued_at) && (
            <Row label="令牌签发">{ago(data.issued_at, now)}（{dateTime(issuedMs)}）</Row>
          )}
          {updatedMs != null && !isZeroTime(data.updated_at) && (
            <Row label="最近更新">{ago(data.updated_at, now)}（{dateTime(updatedMs)}）</Row>
          )}
          {expiresMs != null && (
            <Row label="TTL 到期">{dateTime(expiresMs)}</Row>
          )}
          {data.ready && data.downgraded && (
            <p className="mt-1 text-xs text-warning">检测到该 v3 令牌外层为离线降级态（0x01），通常表示供票端当时无法连上图灵服务，建议检查网络后重采。</p>
          )}
          {data.ready && data.stale && (
            <p className="mt-1 text-xs text-warning">该令牌签发或更新时间已超过 5 分钟，建议检查外部供票是否正常刷新。</p>
          )}
          {showPlatformHint && (
            <p className="mt-1 text-xs text-muted">若供票来自 Windows / Wine，可在配置页切换默认设备画像，或在推送/JSON 中声明 platform=windows。</p>
          )}
          {data.hint && (
            <p className={`mt-1 break-words text-xs ${data.expired ? 'text-danger' : 'text-muted'}`}>{data.hint}</p>
          )}
          <div className="flex flex-wrap items-center gap-1.5 pt-2">
            <Button size="sm" variant="secondary" isPending={refreshing} onPress={() => void refresh()}>
              <ArrowsRotateRight />立即检查
            </Button>
            <Button size="sm" variant="ghost" onPress={copyPushCurl}>
              <Copy />复制按号推送 curl
            </Button>
            {data.mode === 'push_per_account' && data.ready && (
              <Button
                size="sm"
                variant="danger-soft"
                isPending={clearing}
                onPress={() => ask({
                  title: '清除该账号的推送令牌？',
                  body: '将从内存移除该账号的按号推送令牌，不影响磁盘文件或全局配置。',
                  confirmLabel: '清除',
                  onConfirm: () => void clearAccountPush(),
                })}
              >
                <TrashBin />清除该号推送
              </Button>
            )}
          </div>
        </>
      ) : null}
      {confirmEl}
    </Section>
  )
}

/** 桌面端会话生命周期（sessions/report、sessions/heartbeat、sessions/status）观测与手动只读探测 */
function AccountSessionSection({ a, now }: { a: Account; now: number }) {
  const patch = usePatchAccount(a.uid)
  const [probing, setProbing] = useState(false)
  const sp = a.session_presence
  const revoked = a.session_revoked

  const probeStatus = async () => {
    setProbing(true)
    try {
      const res = await post<SessionStatusResp>(acct(a.uid, 'session_status'), {})
      if (res.status?.revoked) {
        patch({ session_revoked: res.session_revoked ?? { reason: res.status.reason || 'session_revoked', title: res.status.title, content: res.status.content, revoked_at: res.status.revoked_at, checked_at: new Date().toISOString() } })
        toast.warning(`服务端确认会话已吊销：${res.status.title || res.status.reason || 'session_revoked'}`)
      } else {
        patch({ session_revoked: undefined })
        toast.success(`服务端未报告吊销（HTTP ${res.status?.http_status ?? 200}）`)
      }
    } catch (e) {
      toastError(e, '会话状态探测失败：')
    } finally {
      setProbing(false)
    }
  }

  return (
    <Section title="会话生命周期">
      {revoked && (
        <Surface variant="secondary" className="mb-2 rounded-xl border border-danger/30 px-3 py-2 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="font-semibold text-danger">{revoked.title || '服务端确认会话已吊销'}</span>
            <Chip size="sm" variant="soft" color="danger">{revoked.reason || 'session_revoked'}</Chip>
          </div>
          {revoked.content && <p className="mt-1 break-words text-muted">{revoked.content}</p>}
          <div className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-muted">
            {revoked.revoked_at && !isZeroTime(revoked.revoked_at) && <span>吊销时间：{when(revoked.revoked_at)}</span>}
            {revoked.checked_at && !isZeroTime(revoked.checked_at) && <span>探测时间：{ago(revoked.checked_at, now)}</span>}
          </div>
        </Surface>
      )}
      {sp ? (
        <>
          <Row label="最近会话上报">{sp.last_report_at && !isZeroTime(sp.last_report_at) ? `${ago(sp.last_report_at, now)}（${when(sp.last_report_at)}）` : '尚未上报'}</Row>
          <Row label="最近心跳">{sp.last_heartbeat_at && !isZeroTime(sp.last_heartbeat_at) ? `${ago(sp.last_heartbeat_at, now)}（${when(sp.last_heartbeat_at)}）` : '尚未心跳'}</Row>
          {sp.next_heartbeat_at && !isZeroTime(sp.next_heartbeat_at) && (
            <Row label="计划下次心跳">{when(sp.next_heartbeat_at)}</Row>
          )}
          {sp.last_error && (
            <Row label="最近异常">
              <span className="break-all text-warning">
                {sp.last_error}
                {sp.last_error_at && !isZeroTime(sp.last_error_at) ? `（${ago(sp.last_error_at, now)}）` : ''}
              </span>
            </Row>
          )}
        </>
      ) : !revoked ? (
        <p className="text-xs text-muted">尚未记录会话上报或心跳；开启「配置 → 定时任务 → 桌面端会话心跳」后自动上报并定期心跳。</p>
      ) : null}
      <div className="flex flex-wrap items-center gap-1.5 pt-2">
        <Button size="sm" variant="secondary" isPending={probing} onPress={() => void probeStatus()}>
          <ArrowsRotateRight />探测会话状态
        </Button>
      </div>
    </Section>
  )
}

function Body({ a, health, proxy, now, busy, run, onBind, onNoteDirty, onPriorityDirty, onCreditFloorDirty, onStickyLimitDirty }: {
  a: Account
  health: Health
  proxy?: ProxyAccount
  now: number
  busy: string | null
  run: (a: Account, action: AccountAction) => void
  onBind?: (uid: string) => void
  onNoteDirty: (dirty: boolean) => void
  onPriorityDirty: (dirty: boolean) => void
  onCreditFloorDirty: (dirty: boolean) => void
  onStickyLimitDirty: (dirty: boolean) => void
}) {
  const overview = useOverview().data
  const globalFloor = overview?.credit_floor ?? 0
  const globalStickyLimit = overview?.sticky_max_per_account ?? 0
  const stickyEnabled = overview?.sticky_enabled ?? false
  const effectiveFloor = a.credit_floor != null ? a.credit_floor : globalFloor
  const effectiveStickyLimit = a.max_sticky_sessions != null ? a.max_sticky_sessions : globalStickyLimit
  const limited = activeRateLimits(a)
  const costs = (a.model_costs || []).filter((c) => c.model)
  const tu = a.token_usage || {}
  const earliest = timeMs(a.credits_earliest_expiry)
  const breaker = timeMs(a.breaker_until)
  const degrade = timeMs(a.degrade_until)
  const lv = a.last_liveness

  return (
    <>
      <Drawer.Header>
        <Drawer.Heading className="flex flex-wrap items-center gap-2">
          {a.note || a.nickname || '未命名'}
          {a.note && a.nickname && <span className="text-sm font-normal text-muted">{a.nickname}</span>}
          <RealmChips a={a} />
        </Drawer.Heading>
        <p className="select-all break-all font-mono text-xs text-muted">{a.uid}</p>
      </Drawer.Header>
      <Drawer.Body className="flex flex-col gap-5">
        <NoteEditor key={a.uid} a={a} onDirtyChange={onNoteDirty} />

        <Section title="状态">
          <Row label="当前"><HealthChip health={health} now={now} /></Row>
          {a.paused && <Row label="暂停选号">{a.enterprise ? '不参与选号，保活 / 刷新额度照常' : '不参与选号，签到 / 活跃上报 / 保活 / 刷新余额照常'}</Row>}
          {health.coolEnd != null && <Row label="恢复时间">{dateTime(health.coolEnd)}</Row>}
          {a.reason && <Row label={a.disabled ? '禁用原因' : '原因'}><span className="break-all">{a.reason}</span></Row>}
          <Row label="连续失败">{a.consecutive_fails}{degrade != null && degrade > now && <span className="text-warning">（降权至 {dateTime(degrade)}）</span>}</Row>
          <Row label="熔断计数">{a.breaker_fails}{breaker != null && breaker > now && <span className="text-warning">（熔断至 {dateTime(breaker)}）</span>}</Row>
          {!!a.soft_streak && <Row label="连续软冷却">{a.soft_streak} 次（退避指数）</Row>}
          <Row label="在途请求">{a.in_flight}</Row>
          {(stickyEnabled || !!a.sticky_sessions || a.max_sticky_sessions != null) && (
            <Row label="活跃粘性会话">
              {a.sticky_sessions ?? 0}
              {' / '}
              {effectiveStickyLimit > 0 ? effectiveStickyLimit : '不限'}
              {a.max_sticky_sessions != null && <span className="text-muted">（单号覆盖）</span>}
            </Row>
          )}
        </Section>

        {(onBind || proxy) && (
          <>
            <Separator />
            <Section title="代理">
              {proxy?.proxy ? (
                <>
                  <Row label="代理">{proxy.proxy_name || proxy.proxy}{proxy.manual && <span className="text-muted">（单独指定）</span>}</Row>
                  <Row label="池">{proxy.pool_name || '—'}</Row>
                  <Row label="出口"><span className="break-all">{proxy.exit_ip ? proxy.exit_ip + (proxy.exit_geo ? ' · ' + proxy.exit_geo : '') : '还没查到'}</span></Row>
                </>
              ) : proxy?.waiting ? (
                <Row label="池">{proxy.pool_name || proxy.pool}（池里没有空位，在等代理）</Row>
              ) : (
                <p className="text-sm text-muted">没绑代理，走服务器自己的网络（或环境变量里的全局代理）。</p>
              )}
              {a.proxy_blocked && <Row label="现在"><span className="break-all text-warning">{a.proxy_blocked}</span></Row>}
              {onBind && (
                <div className="pt-1">
                  <Button size="sm" variant="secondary" onPress={() => onBind(a.uid)}>{proxy?.proxy || proxy?.waiting ? '改绑代理' : '绑定代理'}</Button>
                </div>
              )}
            </Section>
          </>
        )}

        <Separator />
        <AccountDeviceTokenSection key={a.uid} a={a} now={now} />

        <Separator />
        <AccountSessionSection key={`sess-${a.uid}`} a={a} now={now} />

        <Separator />
        <Section title="分组与优先级">
          <div className="flex flex-col gap-4">
            <GroupsEditor a={a} />
            <PriorityEditor key={a.uid} a={a} onDirtyChange={onPriorityDirty} />
          </div>
        </Section>

        <Separator />
        <Section title="单号限制与保底">
          <div className="flex flex-col gap-4">
            <StickyLimitEditor
              key={`sticky-${a.uid}-${a.max_sticky_sessions ?? 'g'}`}
              a={a}
              globalLimit={globalStickyLimit}
              stickyEnabled={stickyEnabled}
              onDirtyChange={onStickyLimitDirty}
            />
            <CreditFloorEditor
              key={`floor-${a.uid}-${a.credit_floor ?? 'g'}`}
              a={a}
              globalFloor={globalFloor}
              onDirtyChange={onCreditFloorDirty}
            />
          </div>
        </Section>

        <Separator />
        <Section title={`模型限流与不可用${limited.length ? `（${limited.length}）` : ''}`}>
          {limited.length === 0 ? (
            <p className="text-sm text-muted">所有模型都可以用。</p>
          ) : (
            <ul className="flex flex-col gap-2">
              {limited.map((m) => {
                const info = rateLimitInfo(m, now)
                return (
                  <Surface<'li'> key={m.model} variant="secondary" render={(props) => <li {...props} />} className="rounded-xl px-3 py-2 text-sm">
                    <div className="flex items-center justify-between gap-2">
                      <span className="truncate font-medium">{info.model}</span>
                      <Chip size="sm" variant="soft" color={info.unavailable ? 'default' : 'warning'}>
                        {info.unavailable ? '模型不可用' : '限流'}
                      </Chip>
                    </div>
                    <div className="text-xs text-muted">{info.detail}</div>
                    {m.reason && <div className="mt-0.5 break-all text-xs text-muted">{m.reason}</div>}
                  </Surface>
                )
              })}
            </ul>
          )}
        </Section>

        <Separator />
        <Section title={`不接的模型${a.blocked_models?.length ? `（${a.blocked_models.length}）` : ''}`}>
          <BlockedModelsEditor a={a} />
        </Section>

        <Separator />
        <Section title="积分">
          <Row label={a.enterprise ? '剩余 / 分配额度' : '剩余 / 总额'}>{creditsText(a.credits, a.credits_total)}</Row>
          <Row label="生效保底">
            {effectiveFloor > 0 ? `${fmtTok(effectiveFloor)} 分` : '关闭'}
            <span className="text-muted">（{a.credit_floor != null ? '单号覆盖' : '跟随全局'}）</span>
          </Row>
          {a.enterprise && <p className="text-xs text-muted">企业版额度按周期重置，未用完即作废；这里只能看到分配给这个号的额度，企业池总额只有管理员可见。</p>}
          {earliest != null && earliest > now && (
            <Row label="最早到期">{fmtTok(a.credits_earliest_remaining)} 分 · {untilBeijingDay(earliest, now)}（{dateTime(earliest)}）</Row>
          )}
          {!!a.credits_expiring && <Row label="快过期窗口内">{fmtTok(a.credits_expiring)} 分</Row>}
        </Section>

        <Separator />
        <Section title="成本台账">
          {costs.length === 0 ? (
            <p className="text-sm text-muted">暂无实测单价（有效期内没有观测）。</p>
          ) : (
            costs.map((c) => (
              <Row key={c.model} label={<span className="break-all">{c.model}</span>}>
                {c.cost_per_1k <= 0 ? <span className="text-success">免费</span> : chargeText(Number(c.cost_per_1k.toPrecision(4))) + ' credits/1K'}
                <span className="block text-xs text-muted">{c.samples ? c.samples + ' 次样本 · ' : ''}{ago(c.last_seen, now)}</span>
              </Row>
            ))
          )}
        </Section>

        <Separator />
        <Section title="请求">
          <Row label="成功 / 失败">{a.success_count || 0} / <span className="text-danger">{a.err_total || 0}</span></Row>
          <Row label="最近成功">{ago(a.last_success, now)}</Row>
          <Row label="最近失败">{ago(a.last_err, now)}</Row>
          <Row label="累计请求">{tu.request_count || 0} 次</Row>
          <Row label="累计 token">{formatTokenCount(tu.total_tokens)}（输入 {formatTokenCount(tu.prompt_tokens)} · 输出 {formatTokenCount(tu.completion_tokens)}）</Row>
          <Row label="最近一次">{tu.last_model || '—'} · {formatLatency(tu.last_latency_ms)} · {formatRate(tu.last_tokens_per_second)}</Row>
          <Row label="最近使用">{when(tu.last_used_at)}</Row>
        </Section>

        <Separator />
        <Section title="上次测活">
          {lv ? (
            <>
              <Row label="结果"><span className={`break-all ${lv.ok ? 'text-success' : 'text-danger'}`}>{livenessSummary(lv)}</span></Row>
              <Row label="时间">{when(lv.at)}（{lv.scheduled ? '定时测活' : '手动测活'}）</Row>
              {lv.model && <Row label="模型"><span className="break-all">{lv.model}</span></Row>}
              {!!lv.credit && <Row label="扣积分">{chargeText(lv.credit)}</Row>}
              {lv.recovered && <Row label="恢复">测通后解除了冷却、熔断或网关自动加的禁用</Row>}
            </>
          ) : (
            <p className="text-sm text-muted">还没测过。点下面的「测活」给这个号发一条最短的对话。</p>
          )}
        </Section>
      </Drawer.Body>
      <Drawer.Footer>
        <AccountButtons a={a} health={health} busy={busy} run={run} extra={<ExportOneButton uid={a.uid} />} />
      </Drawer.Footer>
    </>
  )
}
