// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 模型路由：客户端发来的模型名不在上游目录里时（Claude Code、Codex 的默认模型名），按规则改用目标模型。
// 规则存 config.json 的 model_routes，保存即热生效；匹配口径与网关一致（lib/routes.ts）。
import { useMemo, useState } from 'react'
import { ArrowDown, ArrowUp, Plus, TrashBin } from '@gravity-ui/icons'
import { Button, Input, Label, Switch, TextField, toast } from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { useBlocker } from '@tanstack/react-router'
import { post } from '../../lib/api'
import { toastError } from '../../lib/hooks'
import { blockedFromConfig, hiddenFromConfig, hiddenModelSet, isChannelBlockedModel } from '../../lib/models'
import { qk, useConfig, useModels } from '../../lib/queries'
import {
  CLAUDE_TIERS, MAX_ROUTE_TARGETS, cleanRoutes, countStars, explainRoute,
  hasRouteDraftChanges, isMatchInDefaultCatalog, routeTargets, routesFromConfig,
  shadowedBy, validateRoutes, type ModelRoute, type RouteVerdict,
} from '../../lib/routes'
import type { SaveConfigResp } from '../../lib/types'
import { BusyButton, Confirm, Loaded } from '../../components/Feedback'
import { ModelComboBox } from '../../components/ModelComboBox'
import { InfoTip, Panel } from '../../components/Panel'

interface TargetSlot {
  key: number
  value: string
}

interface EditableRoute {
  key: number
  match: string
  slots: TargetSlot[]
  override_catalog?: boolean
}

let seq = 1
const nextKey = () => seq++

function toEditable(routes: ModelRoute[]): EditableRoute[] {
  return routes.map((r) => ({
    key: nextKey(),
    match: r.match,
    slots: routeTargets(r).map((value) => ({ key: nextKey(), value })),
    ...(r.override_catalog ? { override_catalog: true } : {}),
  }))
}

function fromEditable(rows: EditableRoute[]): ModelRoute[] {
  return rows.map((r) => {
    const vals = r.slots.map((s) => s.value)
    const override = r.override_catalog ? { override_catalog: true } : {}
    return vals.length <= 1
      ? { match: r.match, target: vals[0] ?? '', ...override }
      : { match: r.match, targets: vals, ...override }
  })
}

export function ModelRoutes() {
  const query = useConfig()
  return (
    <Panel
      title={
        <span className="inline-flex items-center gap-1">
          模型路由
          <InfoTip label="匹配规则">
            {'只认 * 通配（任意长度），不区分大小写。\n当匹配中恰含 1 个 * 时（如 trae:*），目标也可写 1 个 * 自动带入匹配到的模型名（如 traecode:cn:* 或 *）。\n带已注册渠道前缀（如 cn:、global:、traecode:cn:）的请求仅在规则「匹配」也显式写了前缀时才生效，普通裸规则不会改写。\n每条规则可点「+ 备选」添加多个有序候选：优先挑选当前有空闲健康账号的候选，首包发出前遇到限额或无权限自动顺延下一备选。\n不含 * 通配的精确规则只要任一候选可见，也会同步列出到 /v1/models。保存后立即生效。'}
          </InfoTip>
        </span>
      }
      desc="把客户端发来的模型名映射到单个目标或按顺序兜底的候选池（支持跨渠道与同号免费转收费）；开启「覆盖目录模型」后，上游目录已有的同名模型也会按本条调度。"
      contentClassName="flex flex-col gap-3"
    >
      <Loaded query={query} rows={3}>
        {(d) => (
          <RoutesForm
            saved={routesFromConfig(d.config)}
            channelBlocked={blockedFromConfig(d.config)}
            hidden={hiddenModelSet(hiddenFromConfig(d.config))}
          />
        )}
      </Loaded>
    </Panel>
  )
}

function RoutesForm({ saved, channelBlocked, hidden }: { saved: ModelRoute[]; channelBlocked: string[]; hidden: ReadonlySet<string> }) {
  const qc = useQueryClient()
  const models = useModels()
  const ids = useMemo(
    () => (models.data?.models || []).map((m) => m.id).filter((id) => !hidden.has(id) && !isChannelBlockedModel(id, channelBlocked)),
    [models.data, hidden, channelBlocked],
  )
  const savedEditable = useMemo(() => toEditable(saved), [saved])
  const [draft, setDraft] = useState<EditableRoute[] | null>(null)
  const editRows = draft ?? savedEditable
  const rows = useMemo(() => fromEditable(editRows), [editRows])

  const [probe, setProbe] = useState('')
  const [saving, setSaving] = useState(false)
  const dirty = draft !== null && hasRouteDraftChanges(rows, saved)
  const error = validateRoutes(rows)
  const shadow = shadowedBy(rows)

  const blocker = useBlocker({ shouldBlockFn: () => dirty, withResolver: true, enableBeforeUnload: () => dirty })

  const mutate = (fn: (cur: EditableRoute[]) => EditableRoute[]) => {
    setDraft((cur) => fn(cur ?? savedEditable))
  }
  const setRow = (i: number, patch: Partial<Pick<EditableRoute, 'match' | 'override_catalog'>>) => {
    mutate((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)))
  }
  const updateTarget = (i: number, k: number, value: string) => {
    mutate((rs) => rs.map((r, j) => (
      j === i ? { ...r, slots: r.slots.map((s, idx) => (idx === k ? { ...s, value } : s)) } : r
    )))
  }
  const addFallbackTarget = (i: number) => {
    mutate((rs) => rs.map((r, j) => (
      j === i && r.slots.length < MAX_ROUTE_TARGETS
        ? { ...r, slots: [...r.slots, { key: nextKey(), value: '' }] }
        : r
    )))
  }
  const moveTarget = (i: number, k: number, d: -1 | 1) => {
    mutate((rs) => rs.map((r, j) => {
      if (j !== i) return r
      const next = k + d
      if (next < 0 || next >= r.slots.length) return r
      const slots = [...r.slots]
      ;[slots[k], slots[next]] = [slots[next], slots[k]]
      return { ...r, slots }
    }))
  }
  const removeTarget = (i: number, k: number) => {
    mutate((rs) => rs.map((r, j) => (
      j === i && r.slots.length > 1
        ? { ...r, slots: r.slots.filter((_, idx) => idx !== k) }
        : r
    )))
  }

  const move = (i: number, d: -1 | 1) => mutate((rs) => {
    const next = [...rs]
    ;[next[i], next[i + d]] = [next[i + d], next[i]]
    return next
  })
  const remove = (i: number) => mutate((rs) => rs.filter((_, j) => j !== i))
  const addRule = () => mutate((rs) => [...rs, { key: nextKey(), match: '', slots: [{ key: nextKey(), value: '' }] }])
  const addTiers = () => mutate((rs) => [
    ...toEditable(CLAUDE_TIERS.filter((t) => !rs.some((r) => r.match.trim() === t.match))),
    ...rs,
  ])

  const save = async () => {
    if (error) {
      toast.danger(error)
      return
    }
    setSaving(true)
    try {
      const routes = cleanRoutes(rows)
      await post<SaveConfigResp>('config', { model_routes: routes })
      toast.success(routes.length ? '模型路由已保存并立即生效' : '已清空模型路由')
      await qc.invalidateQueries({ queryKey: qk.config })
      setDraft(null)
    } catch (e) {
      toastError(e, '保存失败：')
    } finally {
      setSaving(false)
    }
  }

  return (
    <>
      {editRows.length === 0 ? (
        <p className="text-sm text-muted">
          还没有规则：目录里没有的模型名会直接报「模型不存在」。可以先加 Claude Code 三档，或添加多目标兜底候选池。
        </p>
      ) : (
        <ol className="flex flex-col gap-2.5">
          {editRows.map((r, i) => {
            const cands = r.slots
            const singleStar = countStars(r.match.trim()) === 1
            const targetPlaceholder = singleStar ? '从目录选，或填 traecode:cn:* / *' : '从目录选，或手填'
            const needsOverrideHint = !r.override_catalog && isMatchInDefaultCatalog(r.match, ids)
            return (
              <li key={r.key} className="flex flex-col gap-2.5 rounded-xl bg-surface-secondary/55 p-3">
                {/* 规则头栏：把「整条规则」的排序/删除与「覆盖目录模型」收敛在顶部，与下方候选目标操作彻底区分 */}
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-separator/70 pb-2">
                  <div className="flex flex-wrap items-center gap-3">
                    <span className="text-xs font-medium text-muted tabular-nums">规则 {i + 1}</span>
                    <Switch
                      isSelected={!!r.override_catalog}
                      onChange={(v) => setRow(i, { override_catalog: v || undefined })}
                      size="sm"
                    >
                      <Switch.Content className="text-xs text-muted">
                        <Switch.Control><Switch.Thumb /></Switch.Control>
                        覆盖目录模型
                      </Switch.Content>
                    </Switch>
                  </div>
                  <div className="flex items-center gap-1">
                    <Button isIconOnly size="sm" variant="ghost" aria-label={`规则 ${i + 1} 上移`} className="size-7 min-w-7 text-muted" isDisabled={i === 0} onPress={() => move(i, -1)}><ArrowUp className="size-3.5" /></Button>
                    <Button isIconOnly size="sm" variant="ghost" aria-label={`规则 ${i + 1} 下移`} className="size-7 min-w-7 text-muted" isDisabled={i === editRows.length - 1} onPress={() => move(i, 1)}><ArrowDown className="size-3.5" /></Button>
                    <Button size="sm" variant="ghost" className="h-7 px-2 text-xs text-danger" onPress={() => remove(i)}>删除规则</Button>
                  </div>
                </div>

                {/* 主匹配与首选目标 */}
                <div className="flex flex-col gap-2 sm:flex-row sm:items-end">
                  <TextField value={r.match} onChange={(v) => setRow(i, { match: v })} autoComplete="off" className="min-w-0 flex-1 sm:max-w-xs">
                    <Label>匹配</Label>
                    <Input placeholder="deepseek-v4.1-flash 或 trae:*" />
                  </TextField>
                  <span className="hidden pb-2 text-muted sm:inline" aria-hidden="true">→</span>
                  <div className="flex min-w-0 flex-1 items-end gap-1.5">
                    <ModelComboBox
                      label={cands.length > 1 ? '首选目标' : '目标模型'}
                      ids={ids}
                      inputValue={cands[0]?.value ?? ''}
                      onInputChange={(v) => updateTarget(i, 0, v)}
                      placeholder={targetPlaceholder}
                      className="min-w-0 flex-1"
                    />
                    {cands.length > 1 ? (
                      <div className="flex shrink-0 gap-0.5 pb-0.5">
                        <Button isIconOnly size="sm" variant="ghost" aria-label="首选目标下移" className="size-8 min-w-8 text-muted" onPress={() => moveTarget(i, 0, 1)}><ArrowDown className="size-3.5" /></Button>
                        <Button isIconOnly size="sm" variant="ghost" aria-label="移除首选目标" className="size-8 min-w-8 text-muted hover:text-danger" onPress={() => removeTarget(i, 0)}><TrashBin className="size-3.5" /></Button>
                      </div>
                    ) : (
                      <Button
                        size="sm"
                        variant="ghost"
                        className="mb-0.5 shrink-0"
                        aria-label="添加备选目标"
                        onPress={() => addFallbackTarget(i)}
                      >
                        <Plus />备选
                      </Button>
                    )}
                  </div>
                </div>

                {/* 备选目标列表 */}
                {cands.length > 1 && (
                  <div className="flex flex-col gap-1.5 border-l-2 border-separator pl-3 sm:ml-4">
                    {cands.slice(1).map((slot, offset) => {
                      const k = offset + 1
                      return (
                        <div key={slot.key} className="flex flex-col gap-1 sm:flex-row sm:items-center sm:gap-1.5">
                          <div className="flex items-center justify-between sm:w-12 sm:shrink-0">
                            <span className="text-xs text-muted tabular-nums">备选 {k}</span>
                            <div className="flex shrink-0 gap-0.5 sm:hidden">
                              <Button isIconOnly size="sm" variant="ghost" aria-label={`备选 ${k} 上移`} className="size-7 min-w-7 text-muted" onPress={() => moveTarget(i, k, -1)}><ArrowUp className="size-3.5" /></Button>
                              <Button isIconOnly size="sm" variant="ghost" aria-label={`备选 ${k} 下移`} className="size-7 min-w-7 text-muted" isDisabled={k === cands.length - 1} onPress={() => moveTarget(i, k, 1)}><ArrowDown className="size-3.5" /></Button>
                              <Button isIconOnly size="sm" variant="ghost" aria-label={`移除备选 ${k}`} className="size-7 min-w-7 text-muted hover:text-danger" onPress={() => removeTarget(i, k)}><TrashBin className="size-3.5" /></Button>
                            </div>
                          </div>
                          <ModelComboBox
                            aria-label={`第 ${i + 1} 条备选 ${k}`}
                            ids={ids}
                            inputValue={slot.value}
                            onInputChange={(v) => updateTarget(i, k, v)}
                            placeholder={targetPlaceholder}
                            className="min-w-0 flex-1"
                          />
                          <div className="hidden shrink-0 gap-0.5 sm:flex">
                            <Button isIconOnly size="sm" variant="ghost" aria-label={`备选 ${k} 上移`} className="size-8 min-w-8 text-muted" onPress={() => moveTarget(i, k, -1)}><ArrowUp className="size-3.5" /></Button>
                            <Button isIconOnly size="sm" variant="ghost" aria-label={`备选 ${k} 下移`} className="size-8 min-w-8 text-muted" isDisabled={k === cands.length - 1} onPress={() => moveTarget(i, k, 1)}><ArrowDown className="size-3.5" /></Button>
                            <Button isIconOnly size="sm" variant="ghost" aria-label={`移除备选 ${k}`} className="size-8 min-w-8 text-muted hover:text-danger" onPress={() => removeTarget(i, k)}><TrashBin className="size-3.5" /></Button>
                          </div>
                        </div>
                      )
                    })}
                    {cands.length < MAX_ROUTE_TARGETS && (
                      <div>
                        <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" onPress={() => addFallbackTarget(i)}>
                          <Plus className="size-3.5" />添加备选目标
                        </Button>
                      </div>
                    )}
                  </div>
                )}

                <ShadowNote by={shadow[i]} />
                {needsOverrideHint && (
                  <div className="flex flex-wrap items-center gap-2 text-xs leading-5 text-warning">
                    <span>上游默认目录已有同名模型，未开启「覆盖目录模型」时本条规则不会生效。</span>
                    <Button size="sm" variant="ghost" className="h-6 px-2 text-xs" onPress={() => setRow(i, { override_catalog: true })}>
                      立即开启
                    </Button>
                  </div>
                )}
              </li>
            )
          })}
        </ol>
      )}

      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" variant="secondary" onPress={addRule}><Plus />添加规则</Button>
        <Button size="sm" variant="ghost" onPress={addTiers}>添加 Claude Code 三档</Button>
        {dirty && error && <span className="text-sm text-danger">{error}</span>}
        <div className="ml-auto flex gap-2">
          {dirty && <Button size="sm" variant="ghost" onPress={() => setDraft(null)}>放弃修改</Button>}
          <BusyButton size="sm" variant="primary" busy={saving} isDisabled={!dirty} onPress={save}>保存规则</BusyButton>
        </div>
      </div>

      <TextField value={probe} onChange={setProbe} autoComplete="off" className="w-full max-w-lg">
        <Label>试一下</Label>
        <Input placeholder="输入客户端模型名，如 deepseek-v4.1-flash 或 trae:xxx" />
      </TextField>
      <Verdict v={explainRoute(rows, probe, ids)} catalogReady={ids.length > 0} />

      <Confirm
        open={blocker.status === 'blocked'}
        onClose={() => blocker.reset?.()}
        title="模型路由还没保存"
        body="离开后这次的修改会丢掉。"
        confirmLabel="不保存，离开"
        onConfirm={() => blocker.proceed?.()}
      />
    </>
  )
}

/** 规则被前面更宽的规则挡住时的提示（by 是挡住它的那条的下标） */
function ShadowNote({ by }: { by: number | null }) {
  if (by === null) return null
  return <p className="text-xs leading-5 text-danger">被第 {by + 1} 条挡住，永远轮不到它：把它移到第 {by + 1} 条前面</p>
}

/** 「试一下」的结论：按当前编辑中的规则算，不必先保存 */
function Verdict({ v, catalogReady }: { v: RouteVerdict; catalogReady: boolean }) {
  if (v.kind === 'empty') return null
  const text = (() => {
    switch (v.kind) {
      case 'prefixed': return '带产品／地区前缀且未命中显式前缀规则，原样发给指定上游。'
      case 'catalog': return '上游目录里有这个模型，直通（如需锁定指定渠道或配多目标兜底池，可勾上「覆盖目录模型」）。'
      case 'route': {
        const tag = v.override ? '（覆盖目录模型）' : ''
        if (v.targets.length <= 1) {
          return `命中第 ${v.index + 1} 条${tag}，改用 ${v.target || '（目标还没填）'}。`
        }
        const chain = v.targets.map((t, idx) => `${idx + 1}. ${t}`).join(' → ')
        return `命中第 ${v.index + 1} 条${tag}，按顺序尝试：${chain}。`
      }
      case 'none': return catalogReady ? '目录里没有，也没有规则命中：会报「模型不存在」。' : '模型目录还没取到，判断不了是否在目录里；没有规则命中。'
    }
  })()
  const tone = v.kind === 'none' ? 'text-warning' : v.kind === 'route' ? 'text-success' : 'text-muted'
  return <p className={`-mt-1 text-sm ${tone}`}>{text}</p>
}
