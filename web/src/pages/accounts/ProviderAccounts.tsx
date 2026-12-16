// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { useCallback, useMemo, useState } from 'react'
import { Button, Checkbox, CheckboxGroup, Description, Input, Label, Modal, Table, Tag, TagGroup, TextField, toast } from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { post } from '../../lib/api'
import { batchSummary, isProviderAccountModelBlocked, normalizeTraeDeviceIdInput, supportsProviderCheckin, type BatchResp } from '../../lib/accounts'
import { toastError, useNow, usePagedList } from '../../lib/hooks'
import { providerCardUsage } from '../../lib/accountPool'
import { providerChargeText } from '../../lib/billing'
import { USAGE_KEY_ADMIN, USAGE_KEY_NONE } from '../../lib/keys'
import { blockedFromConfig, hiddenFromConfig, hiddenModelSet } from '../../lib/models'
import { qk, useAccountNames, useConfig, useGroups, useKeys, useProxies } from '../../lib/queries'
import type { ProviderAccount, ProviderUsage } from '../../lib/types'
import { BusyButton, Confirm } from '../../components/Feedback'
import { Pagination } from '../../components/Pagination'
import { Panel } from '../../components/Panel'
import { TargetSelect } from '../../components/TargetSelect'
import { ProviderAccountCard } from './ProviderAccountCard'
import { ProviderLivenessModal } from './ProviderLivenessModal'
import { BatchMenu, PriorityField } from './BatchMenu'
import { download, stamp } from '../../lib/credentials'
import { ModelPatternInput } from '../../components/ModelPatternInput'
import { ModelComboBox } from '../../components/ModelComboBox'

export function ProviderAccounts({ accounts, usage, fetchedAt, filterKey }: { filterKey: string; accounts: ProviderAccount[]; usage: ProviderUsage[]; fetchedAt: number }) {
  const qc = useQueryClient()
  const groupsData = useGroups().data
  const groups = useMemo(() => groupsData ?? [], [groupsData])
  const groupNames = useMemo(() => new Map(groups.map((g) => [g.id, g.name])), [groups])
  const config = useConfig()
  const channelBlocked = useMemo(() => (config.data ? blockedFromConfig(config.data.config) : []), [config.data])
  const hidden = useMemo(() => hiddenModelSet(config.data ? hiddenFromConfig(config.data.config) : []), [config.data])
  const proxyAccounts = useProxies().data?.accounts ?? {}
  const usageByAccount = useMemo(() => providerCardUsage(usage), [usage])
  const [busy, setBusy] = useState(false)
  const [checkingInAll, setCheckingInAll] = useState(false)
  const [exporting, setExporting] = useState(false)
  const [editing, setEditing] = useState<ProviderAccount | null>(null)
  const [removing, setRemoving] = useState<ProviderAccount | null>(null)
  const [testing, setTesting] = useState<ProviderAccount | null>(null)
  const paged = usePagedList(accounts, 'wb2api.providerPageSize', filterKey)
  const hasCooling = useMemo(
    () => paged.items.some((a) => !!a.cool_until && Date.parse(a.cool_until) > fetchedAt),
    [paged.items, fetchedAt],
  )
  const now = useNow(hasCooling ? 1000 : 30_000)

  const [selection, setSelection] = useState<string[]>([])
  const accountById = useMemo(() => new Map(accounts.map((a) => [a.account_id, a])), [accounts])
  const selected = useMemo(() => selection.filter((id) => accountById.has(id)), [selection, accountById])
  const selectedSet = useMemo(() => new Set(selected), [selected])
  const pageSelectedCount = useMemo(
    () => paged.items.filter((a) => selectedSet.has(a.account_id)).length,
    [paged.items, selectedSet],
  )
  const allSelected = accounts.length > 0 && selected.length === accounts.length
  const allPageSelected = paged.items.length > 0 && pageSelectedCount === paged.items.length
  const togglePageSelection = () => {
    if (allSelected) {
      setSelection([])
      return
    }
    setSelection((prev) => {
      const next = new Set(prev)
      for (const a of paged.items) {
        if (allPageSelected) next.delete(a.account_id)
        else next.add(a.account_id)
      }
      return [...next]
    })
  }
  const checkinIds = useMemo(
    () => accounts.filter((a) => supportsProviderCheckin(a.targets) && !a.disabled).map((a) => a.account_id),
    [accounts],
  )
  const nameOf = useCallback((id: string) => accountById.get(id)?.name ?? id, [accountById])
  const refresh = useCallback(() => {
    void qc.invalidateQueries({ queryKey: qk.providers })
    void qc.invalidateQueries({ queryKey: qk.groups })
    void qc.invalidateQueries({ queryKey: qk.models })
    void qc.invalidateQueries({ queryKey: qk.proxies })
  }, [qc])
  const checkinAll = async () => {
    if (!checkinIds.length) return
    setCheckingInAll(true)
    try {
      const r = await post<BatchResp>('providers/batch', { ids: checkinIds, action: 'checkin' })
      const { title, lines } = batchSummary('Trae 签到', r, nameOf)
      if (lines.length === 0) toast.success(title)
      else toast.warning(title, { description: lines.map((l) => <div key={l}>{l}</div>), timeout: 8000 })
    } catch (e) {
      toastError(e, 'Trae 签到失败：')
    } finally {
      setCheckingInAll(false)
      void qc.invalidateQueries({ queryKey: qk.providers })
      for (const id of checkinIds) void qc.invalidateQueries({ queryKey: qk.providerQuota(id) })
    }
  }
  const action = useCallback(async (fn: () => Promise<unknown>) => {
    setBusy(true)
    try { await fn(); refresh() } catch (e) { toastError(e) } finally { setBusy(false) }
  }, [refresh])
  const handleSelectId = useCallback((id: string, value: boolean) => {
    setSelection((prev) => (value ? (prev.includes(id) ? prev : [...prev, id]) : prev.filter((x) => x !== id)))
  }, [])
  const handleRefreshModels = useCallback(
    (accountId: string, target: string) => void action(() => post(`providers/accounts/${accountId}/models`, { target })),
    [action],
  )
  const exportSelected = async () => {
    setExporting(true)
    try {
      const out = await post<{ accounts: unknown[] }>('providers/export', { ids: selected })
      download({ name: `platform-accounts-${stamp(new Date())}.json`, text: JSON.stringify(out.accounts, null, 2) + '\n' })
    } catch (e) { toastError(e) } finally { setExporting(false) }
  }
  return <>
    {accounts.length > 0 && <Panel title="Trae / Qoder / 商汤小浣熊 账号" actions={<>
      {checkinIds.length > 0 && <BusyButton size="sm" variant="secondary" busy={checkingInAll} onPress={() => void checkinAll()}>Trae 一键签到</BusyButton>}
      <Button size="sm" variant="ghost" onPress={togglePageSelection}>
        {allSelected ? '取消全选' : allPageSelected ? '取消本页' : paged.totalPages > 1 ? '全选本页' : '全选'}
      </Button>
      {paged.totalPages > 1 && allPageSelected && !allSelected && (
        <Button size="sm" variant="ghost" className="text-accent" onPress={() => setSelection(accounts.map((a) => a.account_id))}>
          选择全部 {accounts.length} 个
        </Button>
      )}
      {selected.length > 0 && <><span className="text-sm text-muted">已选 {selected.length} 个</span><BatchMenu provider selected={selected} nameOf={nameOf} onRemoved={() => setSelection([])} />
      <BusyButton size="sm" variant="secondary" busy={exporting} onPress={() => void exportSelected()}>导出凭证</BusyButton></>}
    </>} contentClassName="flex flex-col gap-3">
      <div className="grid gap-3 [grid-template-columns:repeat(auto-fill,minmax(min(100%,340px),1fr))]">
        {paged.items.map((a) => <ProviderAccountCard key={a.account_id} account={a} now={now} usage={usageByAccount.get(a.account_id)}
          proxy={proxyAccounts[a.account_id]} groups={groups} groupNames={groupNames} channelBlocked={channelBlocked} hidden={hidden} busy={busy} selected={selectedSet.has(a.account_id)}
          onSelectId={handleSelectId}
          onEditAccount={setEditing} onTestAccount={setTesting} onRemoveAccount={setRemoving}
          onRefreshModels={handleRefreshModels} />)}
      </div>
      <Pagination {...paged.controls} label="个平台账号" />
    </Panel>}
    <AccountEditor account={editing} onClose={() => setEditing(null)} onSaved={refresh} />
    <ProviderLivenessModal account={testing} onClose={() => setTesting(null)} />
    <Confirm open={removing != null} onClose={() => setRemoving(null)} title="移除平台账号" body={`移除「${removing?.name}」的本地凭证和全部产品通道；历史用量保留。`} onConfirm={() => {
      if (!removing) return
      const id = removing.account_id
      void action(async () => {
        await post(`providers/accounts/${id}/delete`)
        qc.removeQueries({ queryKey: qk.providerQuota(id) })
      })
    }} />
  </>
}

export function ProviderUsagePanel({ usage, filterKey }: { usage: ProviderUsage[]; filterKey: string }) {
  const paged = usePagedList(usage, 'wb2api.providerUsagePageSize', filterKey)
  const names = useAccountNames()
  const keys = useKeys().data?.keys
  const keyMap = useMemo(() => new Map((keys ?? []).map((k) => [k.id, k.name])), [keys])
  const showKey = usage.some((u) => !!u.key_id)
  const keyLabel = (id?: string) => {
    if (!id || id === USAGE_KEY_NONE) return '未区分'
    if (id === USAGE_KEY_ADMIN) return '管理员'
    if (id === 'liveness') return '测活'
    return keyMap.get(id) || id
  }
  return <Panel title="Trae / Qoder / 商汤小浣熊 历史累计" desc="全部历史累计，包含接入时序账本之前的记录，不受时间范围筛选影响。按当前上游、密钥或账号筛选；未知的 token 和费用不补零，也不折算 WorkBuddy 积分。" contentClassName="overflow-x-auto">
    <Table variant="secondary">
      <Table.ScrollContainer>
        <Table.Content aria-label="Trae / Qoder / 商汤小浣熊 历史累计" className="min-w-[760px]">
          <Table.Header>
            <Table.Column isRowHeader>上游 / 模型</Table.Column>
            <Table.Column>账号</Table.Column>
            {showKey ? <Table.Column>密钥</Table.Column> : null}
            <Table.Column className="text-right">请求 / 失败</Table.Column>
            <Table.Column className="text-right">输入 / 输出 token</Table.Column>
            <Table.Column className="text-right">费用</Table.Column>
          </Table.Header>
          <Table.Body>
            {paged.items.map((u) => {
              const id = JSON.stringify([u.target, u.account_id, u.model, u.key_id ?? '', u.unit ?? ''])
              const accName = names.name(u.account_id)
              return <Table.Row key={id} id={id}>
                <Table.Cell className="break-all font-mono text-xs">{u.target}:{u.model}</Table.Cell>
                <Table.Cell>
                  <div className="flex flex-col">
                    <span className="font-medium">{accName}</span>
                    {accName !== u.account_id && <span className="font-mono text-xs text-muted">{u.account_id}</span>}
                  </div>
                </Table.Cell>
                {showKey ? <Table.Cell className="whitespace-nowrap">{keyLabel(u.key_id)}</Table.Cell> : null}
                <Table.Cell className="text-right tabular-nums">{u.requests} / {u.failed}</Table.Cell>
                <Table.Cell className="text-right tabular-nums">{u.tokens_known ? `${u.prompt_tokens} / ${u.completion_tokens}（${u.tokens_known}/${u.requests} 次已知）` : '未知'}</Table.Cell>
                <Table.Cell className="text-right tabular-nums">{providerChargeText(u)}</Table.Cell>
              </Table.Row>
            })}
          </Table.Body>
        </Table.Content>
      </Table.ScrollContainer>
    </Table>
    <Pagination {...paged.controls} label="条历史记录" />
  </Panel>
}

function AccountEditor({ account, onClose, onSaved }: { account: ProviderAccount | null; onClose: () => void; onSaved: () => void }) {
  return <Modal.Backdrop isOpen={account != null} onOpenChange={(v) => { if (!v) onClose() }}><Modal.Container><Modal.Dialog><Modal.CloseTrigger /><Modal.Header><Modal.Heading>平台账号设置</Modal.Heading></Modal.Header>{account && <AccountForm key={account.account_id} account={account} onClose={onClose} onSaved={onSaved} />}</Modal.Dialog></Modal.Container></Modal.Backdrop>
}
function AccountForm({ account, onClose, onSaved }: { account: ProviderAccount; onClose: () => void; onSaved: () => void }) {
  const groupsData = useGroups().data
  const groups = groupsData ?? []
  const config = useConfig()
  const channelBlocked = useMemo(() => (config.data ? blockedFromConfig(config.data.config) : []), [config.data])
  const hidden = useMemo(() => hiddenModelSet(config.data ? hiddenFromConfig(config.data.config) : []), [config.data])
  const proxies = useProxies().data?.view.proxies ?? []
  const modelIds = useMemo(() => [...new Set(account.models.map((m) => m.id))], [account.models])
  const [proxyID, setProxyID] = useState(account.proxy_id || '')
  const [name, setName] = useState(account.name)
  const [selected, setSelected] = useState(account.groups)
  const [priority, setPriority] = useState(account.priority)
  const [disabled, setDisabled] = useState(account.manual_disabled ?? account.disabled)
  const [paused, setPaused] = useState(account.paused ?? false)
  const [blockedModels, setBlockedModels] = useState(account.blocked_models ?? [])
  const [autoBlockedModels, setAutoBlockedModels] = useState(account.auto_blocked_models ?? [])
  const livenessCandidates = useMemo(
    () => modelIds.filter((id) => !isProviderAccountModelBlocked(
      id,
      { groups: selected, blocked_models: blockedModels, auto_blocked_models: autoBlockedModels },
      { channelBlocked, hidden, groups: groupsData, includeAuto: true },
    )),
    [modelIds, selected, blockedModels, autoBlockedModels, channelBlocked, hidden, groupsData],
  )
  const autoBlockedIds = useMemo(() => autoBlockedModels.map((b) => b.model), [autoBlockedModels])
  const [livenessModel, setLivenessModel] = useState(account.liveness_model ?? '')
  const [checkinDeviceID, setCheckinDeviceID] = useState(account.checkin_device_id ?? '')
  const [busy, setBusy] = useState(false)
  const canCheckin = supportsProviderCheckin(account.targets)
  const save = async () => { setBusy(true); try { await post(`providers/accounts/${account.account_id}`, { name, groups: selected, priority, disabled, paused, blocked_models: blockedModels, auto_blocked_models: autoBlockedModels, liveness_model: livenessModel.trim(), checkin_device_id: canCheckin ? normalizeTraeDeviceIdInput(checkinDeviceID).trim() : '', proxy_id: proxyID }); onSaved(); onClose() } catch (e) { toastError(e) } finally { setBusy(false) } }
  return <><Modal.Body className="flex flex-col gap-4">
    <TextField value={name} onChange={setName}><Label>名称</Label><Input /></TextField>
    <PriorityField value={priority} onChange={setPriority} />
    <TargetSelect label="出站代理" value={proxyID || 'default'} onChange={(v) => setProxyID(v === 'default' ? '' : v)} targets={[{ id: 'default', name: '默认线路' }, ...proxies.map((p) => ({ id: p.id, name: p.name }))]} />
    {canCheckin && (
      <TextField value={checkinDeviceID} onChange={(v) => setCheckinDeviceID(v.includes('iCubeAuthInfo://icube-dc:') ? normalizeTraeDeviceIdInput(v) : v)}>
        <Label>Trae 签到设备 ID（did）</Label>
        <Input placeholder="官方客户端 15～16 位数字 did；留空使用账号默认设备 ID" />
        <Description>可直接粘贴本地 Trae CN / TRAE SOLO CN 的 User/globalStorage/storage.json（或 iCubeAuthInfo://icube-dc:&lt;did&gt;）；修改此项不会影响已保存凭证的刷新密钥。</Description>
      </TextField>
    )}
    <Checkbox isSelected={disabled} onChange={setDisabled}><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>停止派发</Checkbox.Content></Checkbox>
    <Checkbox isSelected={paused} onChange={setPaused}><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>暂停选号</Checkbox.Content></Checkbox>
    <ModelComboBox label="批量与定时测活模型" ids={livenessCandidates} inputValue={livenessModel} onInputChange={setLivenessModel} placeholder="选择完整模型名；留空不参与批量和定时测活" />
    <p className="text-xs text-muted">保存明确模型后，批量测活使用它；启用全局定时测活时，仅探测临时冷却过的账号。测试可能消耗额度。</p>
    <div className="flex flex-col gap-2"><Label>不接的模型</Label>
      <TagGroup aria-label="账号不接的模型" onRemove={(keys) => setBlockedModels(blockedModels.filter((m) => !keys.has(m)))}><TagGroup.List items={blockedModels.map((id) => ({ id }))}>{(m) => <Tag id={m.id} textValue={m.id}>{m.id}</Tag>}</TagGroup.List></TagGroup>
      <ModelPatternInput value={blockedModels} onChange={setBlockedModels} providerOnly allowedTargets={account.targets} extraIds={modelIds} accountGroups={selected} extraExcludedPatterns={autoBlockedIds} />
      <p className="text-xs text-muted">按完整产品／地区模型名匹配，支持 * 通配。</p>
      {autoBlockedModels.length > 0 && (
        <div className="mt-1 flex flex-col gap-1.5">
          <span className="text-xs text-warning">上游拒绝自动屏蔽（点 × 解除，或用该模型单号测活通过自动解除）：</span>
          <TagGroup aria-label="上游拒绝自动屏蔽的模型" onRemove={(keys) => setAutoBlockedModels(autoBlockedModels.filter((b) => !keys.has(b.model)))}>
            <TagGroup.List items={autoBlockedModels.map((b) => ({ id: b.model, reason: b.reason }))}>
              {(b) => <Tag id={b.id} textValue={b.id} className="font-mono">{b.id}{b.reason ? ` (${b.reason})` : ''}</Tag>}
            </TagGroup.List>
          </TagGroup>
        </div>
      )}
    </div>
    <CheckboxGroup value={selected} onChange={setSelected}><Label>账号分组（空 = 不分组）</Label>{groups.map((g) => <Checkbox key={g.id} value={g.id}><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{g.name}</Checkbox.Content></Checkbox>)}</CheckboxGroup>
  </Modal.Body><Modal.Footer><Button variant="tertiary" onPress={onClose}>取消</Button><BusyButton busy={busy} onPress={() => void save()}>保存</BusyButton></Modal.Footer></>
}
