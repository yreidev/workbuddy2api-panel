// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 账号表多选后的「批量操作」菜单：测活（后台跑）、暂停与恢复选号、加进或退出分组（先选分组）、设优先级（先填数）、
// 加或删不接的模型（先填模型名）、解冻、禁用、移除；禁用和移除先确认。逐号执行，结果汇总成一条提示，有号失败时
// 列出是哪个号、为什么。还没建分组时不给加进、退出分组。
import { useState } from 'react'
import { Button, Checkbox, Description, Dropdown, Label, ListBox, Modal, NumberField, Select, Tag, TagGroup, toast } from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { BATCH_ACTIONS, MAX_PRIORITY, MIN_PRIORITY, batchParam, batchSummary, type BatchAction, type BatchResp } from '../../lib/accounts'
import { post } from '../../lib/api'
import { toastError, useLast, useStartedToast } from '../../lib/hooks'
import { qk, useGroups, useProxies } from '../../lib/queries'
import { TargetSelect } from '../../components/TargetSelect'
import type { Account, Group } from '../../lib/types'
import { ModelPatternInput } from '../../components/ModelPatternInput'
import { useConfirm } from '../../components/useConfirm'
import { BatchLivenessModal } from './LivenessModal'

/** 要先填参数的批量操作填好的参数，原样放进请求体 */
interface BatchParams { model?: string; models?: string[]; group?: string; priority?: number; credit_floor?: number | null; max_sticky_sessions?: number | null }

/** selected 已选并且在当前筛选结果里的 uid；onRemoved 移除完成后调用（清掉选择） */
export function BatchMenu({ selected, selectedAccounts, nameOf, onRemoved, provider = false }: { selected: string[]; selectedAccounts?: readonly Account[]; nameOf: (uid: string) => string; onRemoved: () => void; provider?: boolean }) {
  const qc = useQueryClient()
  const started = useStartedToast()
  const groups = useGroups().data ?? []
  const proxies = useProxies().data?.view.proxies ?? []
  const [binding, setBinding] = useState(false)
  const [proxyID, setProxyID] = useState('default')
  const [busy, setBusy] = useState(false)
  const [paramAction, setParamAction] = useState<BatchAction | null>(null)
  const [livenessOpen, setLivenessOpen] = useState(false)
  const [confirmEl, ask] = useConfirm()
  const baseActions: { id: BatchAction; label: string }[] = provider
    ? [{ id: 'checkin', label: '签到' }, ...BATCH_ACTIONS.filter((a) => a.id !== 'credit_floor' && a.id !== 'sticky_limit')]
    : BATCH_ACTIONS
  const actions = groups.length ? baseActions : baseActions.filter((a) => batchParam(a.id) !== 'group')

  const actionLabel = (id: BatchAction) => {
    if (id === 'checkin') return '签到'
    return provider && id === 'disable' ? '停止派发' : BATCH_ACTIONS.find((a) => a.id === id)!.label
  }

  const exec = async (action: BatchAction, params?: BatchParams) => {
    let label = actionLabel(action)
    if (params?.group) label += '「' + (groups.find((g) => g.id === params.group)?.name ?? params.group) + '」'
    setBusy(true)
    try {
      if (action === 'liveness' && !provider) {
        const payload: { action: BatchAction; uids: string[]; model?: string } = { action, uids: selected }
        if (params?.model) payload.model = params.model
        const r = await post<{ total: number; model?: string }>('accounts/batch', payload)
        const via = r.model || params?.model
        started(via ? `已开始测活 ${r.total} 个号（模型 ${via}），结果会显示在各号卡片上` : `已开始测活 ${r.total} 个号，结果会显示在各号卡片上`)
        return
      }
      const r = await post<BatchResp>(provider ? 'providers/batch' : 'accounts/batch', { action, ...(provider ? { ids: selected } : { uids: selected }), ...params })
      const { title, lines } = batchSummary(label, r, nameOf)
      if (lines.length === 0) toast.success(title)
      else toast.warning(title, { description: lines.map((l) => <div key={l}>{l}</div>), timeout: 8000 })
      if (action === 'remove') onRemoved()
    } catch (e) {
      toastError(e, label + '失败：')
    } finally {
      setBusy(false)
      void qc.invalidateQueries({ queryKey: qk.overview })
      if (!provider && action === 'revive') void qc.invalidateQueries({ queryKey: qk.packages, refetchType: 'none' })
      if (provider) {
        void qc.invalidateQueries({ queryKey: qk.providers })
        if (action === 'checkin') {
          for (const id of selected) void qc.invalidateQueries({ queryKey: qk.providerQuota(id) })
        }
        if (action === 'remove') {
          for (const id of selected) qc.removeQueries({ queryKey: qk.providerQuota(id) })
        }
        if (action === 'remove' || action === 'disable' || action === 'revive' || action === 'pause' || action === 'resume') {
          void qc.invalidateQueries({ queryKey: qk.proxies })
          void qc.invalidateQueries({ queryKey: qk.models })
        }
      }
      if (batchParam(action) === 'group' || action === 'remove') void qc.invalidateQueries({ queryKey: qk.groups })
    }
  }

  const onAction = (action: BatchAction) => {
    const n = selected.length
    if (action === 'liveness' && !provider) return setLivenessOpen(true)
    if (batchParam(action)) return setParamAction(action)
    if (action === 'remove') {
      return ask({
        title: `移除选中的 ${n} 个账号？`,
        body: provider ? '移除账号会删除其本地凭证与全部产品通道，历史用量保留。' : '移除账号将删除池状态与 auths/ 下的凭证文件，且不可恢复。',
        confirmLabel: '移除',
        onConfirm: () => void exec(action),
      })
    }
    if (action === 'disable') {
      return ask({
        title: provider ? `停止派发选中的 ${n} 个平台账号？` : `禁用选中的 ${n} 个账号？`,
        body: provider
          ? '停止派发后这些账号不再参与选号，需手动解冻后才能恢复使用。若只是临时让位，请改用「暂停选号」。'
          : '禁用后这些账号不再参与选号（保号任务默认也跳过），需手动解冻才能恢复。若只是想临时让位、仍要保号，请改用「暂停选号」。',
        confirmLabel: provider ? '停止派发' : '禁用',
        onConfirm: () => void exec(action),
      })
    }
    void exec(action)
  }

  return (
    <>
      {provider && <Button size="sm" variant="secondary" onPress={() => setBinding(true)}>绑定代理</Button>}
      <Dropdown>
        <Button size="sm" variant="secondary" isPending={busy}>批量操作</Button>
        <Dropdown.Popover placement="bottom end">
          <Dropdown.Menu onAction={(id) => onAction(id as BatchAction)}>
            {actions.map((a) => {
              const label = actionLabel(a.id)
              return (
                <Dropdown.Item key={a.id} id={a.id} textValue={label} variant={a.id === 'remove' || a.id === 'disable' ? 'danger' : undefined}>
                  <Label>{label}</Label>
                </Dropdown.Item>
              )
            })}
          </Dropdown.Menu>
        </Dropdown.Popover>
      </Dropdown>
      {confirmEl}
      <Modal.Backdrop isOpen={binding} onOpenChange={setBinding}><Modal.Container><Modal.Dialog><Modal.CloseTrigger /><Modal.Header><Modal.Heading>为 {selected.length} 个平台账号绑定代理</Modal.Heading></Modal.Header><Modal.Body><TargetSelect label="出站代理" value={proxyID} onChange={setProxyID} targets={[{ id: 'default', name: '默认线路' }, ...proxies.map((p) => ({ id: p.id, name: p.name }))]} /></Modal.Body><Modal.Footer><Button variant="tertiary" onPress={() => setBinding(false)}>取消</Button><Button onPress={() => { setBinding(false); setBusy(true); void post<BatchResp>('providers/batch', { ids: selected, action: 'proxy', proxy_id: proxyID === 'default' ? '' : proxyID }).then((r) => { const result = batchSummary('绑定代理', r, nameOf); if (result.lines.length) toast.warning(result.title, { description: result.lines.join('；'), timeout: 8000 }); else toast.success(result.title) }).catch((e: unknown) => toastError(e)).finally(() => { setBusy(false); void qc.invalidateQueries({ queryKey: qk.providers }); void qc.invalidateQueries({ queryKey: qk.proxies }) }) }}>保存</Button></Modal.Footer></Modal.Dialog></Modal.Container></Modal.Backdrop>
      <ParamModal
        provider={provider}
        action={paramAction}
        n={selected.length}
        groups={groups}
        onClose={() => setParamAction(null)}
        onSubmit={(action, params) => {
          setParamAction(null)
          void exec(action, params)
        }}
      />
      {!provider && (
        <BatchLivenessModal
          open={livenessOpen}
          mode="batch"
          accounts={selectedAccounts ?? []}
          busy={busy}
          onClose={() => setLivenessOpen(false)}
          onSubmit={(model) => {
            setLivenessOpen(false)
            void exec('liveness', model ? { model } : undefined)
          }}
        />
      )}
    </>
  )
}

const PARAM_TITLE: Partial<Record<BatchAction, (n: number) => string>> = {
  join_group: (n) => `把 ${n} 个号加进分组`,
  leave_group: (n) => `让 ${n} 个号退出分组`,
  priority: (n) => `设 ${n} 个号的优先级`,
  credit_floor: (n) => `设 ${n} 个号的保底积分`,
  sticky_limit: (n) => `设 ${n} 个号的活跃粘性会话上限`,
  block_models: (n) => `给 ${n} 个号加不接的模型`,
  unblock_models: (n) => `从 ${n} 个号删不接的模型`,
}

/** 要先填参数的批量操作：选分组、填优先级或模型名，再执行 */
function ParamModal({ action, n, groups, onClose, onSubmit, provider }: {
  provider: boolean
  action: BatchAction | null
  n: number
  groups: Group[]
  onClose: () => void
  onSubmit: (action: BatchAction, params: BatchParams) => void
}) {
  const shown = useLast(action)
  const kind = shown && batchParam(shown)
  return (
    <Modal.Backdrop isOpen={action != null} onOpenChange={(v) => { if (!v) onClose() }}>
      <Modal.Container size="md" placement="auto">
        <Modal.Dialog>
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Heading>{shown && PARAM_TITLE[shown]?.(n)}</Modal.Heading>
          </Modal.Header>
          {/* 每次打开都从空的开始填：关闭时卸载内容 */}
          {action != null && kind === 'models' && (
            <ModelsForm provider={provider} adding={action === 'block_models'} onClose={onClose} onSubmit={(models) => onSubmit(action, { models })} />
          )}
          {action != null && kind === 'group' && (
            <GroupForm leaving={action === 'leave_group'} groups={groups} onClose={onClose} onSubmit={(group) => onSubmit(action, { group })} />
          )}
          {action != null && kind === 'priority' && <PriorityForm onClose={onClose} onSubmit={(priority) => onSubmit(action, { priority })} />}
          {action != null && kind === 'credit_floor' && (
            <OptionalLimitForm
              label="单号保底积分"
              description="余额低于此值时该号不再接实测收费模型；填 0 表示显式关闭该号保底（即使全局开启）。"
              defaultValue={100}
              onClose={onClose}
              onSubmit={(credit_floor) => onSubmit(action, { credit_floor })}
            />
          )}
          {action != null && kind === 'sticky_limit' && (
            <OptionalLimitForm
              label="单号活跃粘性会话上限"
              description="同一账号同时允许绑定的未过期粘性会话数上限（老会话 TTL 过期前不再接新会话）；填 0 表示显式不限制。"
              defaultValue={1}
              onClose={onClose}
              onSubmit={(max_sticky_sessions) => onSubmit(action, { max_sticky_sessions })}
            />
          )}
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

function ModelsForm({ adding, onClose, onSubmit, provider }: { adding: boolean; onClose: () => void; onSubmit: (models: string[]) => void; provider: boolean }) {
  const [models, setModels] = useState<string[]>([])
  return (
    <>
      <Modal.Body className="flex flex-col gap-2">
        <p className="text-sm text-muted">
          {provider ? '按完整产品／地区模型名匹配，支持 * 通配，例如 qoder:cn:gpt-*。删除时按名单原文精确删除。' : adding
            ? '选号时不再把这些模型派给选中的号。按不带 cn: / global: 前缀的模型名匹配，支持 * 通配。'
            : '从选中的号的名单里删掉同名的项，上游拒绝后自动加的也一样删（以后会再试这个模型）。要和名单里写的一字不差，比如删 gpt-* 不会删掉 gpt-5。'}
        </p>
        {models.length > 0 && (
          <TagGroup aria-label="要处理的模型" onRemove={(keys) => setModels(models.filter((m) => !keys.has(m)))}>
            <TagGroup.List items={models.map((m) => ({ id: m }))}>
              {(m) => <Tag id={m.id} textValue={m.id} className="font-mono">{m.id}</Tag>}
            </TagGroup.List>
          </TagGroup>
        )}
        <ModelPatternInput value={models} onChange={setModels} workbuddyOnly={!provider} providerOnly={provider} excludeDisabled={adding} />
      </Modal.Body>
      <Modal.Footer>
        <Button variant="tertiary" onPress={onClose}>取消</Button>
        <Button isDisabled={models.length === 0} onPress={() => onSubmit(models)}>{adding ? '加上' : '删掉'}</Button>
      </Modal.Footer>
    </>
  )
}

function GroupForm({ leaving, groups, onClose, onSubmit }: { leaving: boolean; groups: Group[]; onClose: () => void; onSubmit: (group: string) => void }) {
  const [group, setGroup] = useState<string | null>(null)
  return (
    <>
      <Modal.Body>
        <Select value={group} onChange={(k) => setGroup(k == null ? null : String(k))} placeholder="选一个分组">
          <Label>分组</Label>
          <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
          <Select.Popover>
            <ListBox>
              {groups.map((g) => <ListBox.Item key={g.id} id={g.id} textValue={g.name}>{g.name}<ListBox.ItemIndicator /></ListBox.Item>)}
            </ListBox>
          </Select.Popover>
          <Description>
            {leaving ? '不在这个组里的号不动，其余分组也不动。' : '已经在这个组里的号不动；一个号可以同时在好几个组里，原来的分组照旧。'}
          </Description>
        </Select>
      </Modal.Body>
      <Modal.Footer>
        <Button variant="tertiary" onPress={onClose}>取消</Button>
        <Button isDisabled={group == null} onPress={() => group != null && onSubmit(group)}>{leaving ? '退出' : '加进去'}</Button>
      </Modal.Footer>
    </>
  )
}

function OptionalLimitForm({ label, description, defaultValue, onClose, onSubmit }: {
  label: string
  description: string
  defaultValue: number
  onClose: () => void
  onSubmit: (v: number | null) => void
}) {
  const [followGlobal, setFollowGlobal] = useState(false)
  const [n, setN] = useState(defaultValue)
  return (
    <>
      <Modal.Body className="flex flex-col gap-3">
        <Checkbox isSelected={followGlobal} onChange={setFollowGlobal}>
          <Checkbox.Content>
            <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
            恢复跟随全局配置（清除单号覆盖）
          </Checkbox.Content>
        </Checkbox>
        {!followGlobal && (
          <NumberField
            value={n}
            onChange={(v) => setN(Number.isNaN(v) ? 0 : Math.max(0, Math.round(v)))}
            minValue={0}
            formatOptions={{ maximumFractionDigits: 0 }}
          >
            <Label>{label}</Label>
            <NumberField.Group>
              <NumberField.DecrementButton />
              <NumberField.Input />
              <NumberField.IncrementButton />
            </NumberField.Group>
            <Description>{description}</Description>
          </NumberField>
        )}
      </Modal.Body>
      <Modal.Footer>
        <Button variant="tertiary" onPress={onClose}>取消</Button>
        <Button onPress={() => onSubmit(followGlobal ? null : n)}>{followGlobal ? '清除覆盖' : '设好'}</Button>
      </Modal.Footer>
    </>
  )
}

function PriorityForm({ onClose, onSubmit }: { onClose: () => void; onSubmit: (priority: number) => void }) {
  const [n, setN] = useState(0)
  return (
    <>
      <Modal.Body>
        <PriorityField value={n} onChange={setN} />
      </Modal.Body>
      <Modal.Footer>
        <Button variant="tertiary" onPress={onClose}>取消</Button>
        <Button onPress={() => onSubmit(n)}>设好</Button>
      </Modal.Footer>
    </>
  )
}

const PRIORITY_PRESETS = [
  { value: MIN_PRIORITY, label: `置顶 ${MIN_PRIORITY}` },
  { value: -1, label: '高优先 -1' },
  { value: 0, label: '默认 0' },
  { value: 10, label: '备用 +10' },
]

/** 优先级输入（-99～99 的整数，清空当 0）：批量设和账号详情共用，提供快捷提权/降权预设 */
export function PriorityField({ value, onChange, className }: { value: number; onChange: (n: number) => void; className?: string }) {
  return (
    <div className={`flex flex-col gap-2 ${className ?? ''}`}>
      <NumberField
        value={value}
        onChange={(v) => onChange(Number.isNaN(v) ? 0 : Math.min(MAX_PRIORITY, Math.max(MIN_PRIORITY, Math.round(v))))}
        minValue={MIN_PRIORITY}
        maxValue={MAX_PRIORITY}
        formatOptions={{ maximumFractionDigits: 0 }}
      >
        <Label>优先级</Label>
        <NumberField.Group>
          <NumberField.DecrementButton />
          <NumberField.Input />
          <NumberField.IncrementButton />
        </NumberField.Group>
        <Description>{MIN_PRIORITY}～{MAX_PRIORITY}，越小越先用，默认 0。想单独提升某个号，直接设为负数（如 -1）即可，无需改动其余默认号；选号只在最小那一层里挑，该层都接不了才轮到下一层。</Description>
      </NumberField>
      <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="快捷优先级">
        {PRIORITY_PRESETS.map((p) => (
          <Button
            key={p.value}
            size="sm"
            variant={value === p.value ? 'secondary' : 'ghost'}
            className="h-7 px-2 text-xs tabular-nums"
            onPress={() => onChange(p.value)}
          >
            {p.label}
          </Button>
        ))}
      </div>
    </div>
  )
}
