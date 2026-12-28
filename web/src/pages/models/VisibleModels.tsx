// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 全局 /v1/models 对外展示白名单（config.json 的 models.visible_mode / models.visible）：
// 仅控制 GET /v1/models 列表对外展示范围，不拦截点名调用或模型路由转发。
// 切换模式、加一项、删一项立即保存并热生效。
import { useMemo, useState } from 'react'
import { Button, Tag, TagGroup, ToggleButton, ToggleButtonGroup, toast } from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { post } from '../../lib/api'
import { toastError } from '../../lib/hooks'
import {
  addVisibleModel, blockedFromConfig, crossRealmEnabledFromConfig, hiddenFromConfig, hiddenModelSet,
  isChannelBlockedModel, visibleFromConfig, visibleModeFromConfig, type VisibleMode,
} from '../../lib/models'
import { qk, useConfig, useModels } from '../../lib/queries'
import { routesFromConfig } from '../../lib/routes'
import { parseModelTarget } from '../../lib/targets'
import type { SaveConfigResp } from '../../lib/types'
import { Loaded } from '../../components/Feedback'
import { ModelComboBox } from '../../components/ModelComboBox'
import { InfoTip, Panel } from '../../components/Panel'

export function VisibleModels() {
  const query = useConfig()
  const savedMode = query.data ? visibleModeFromConfig(query.data.config) : 'all'
  const savedList = useMemo(() => (query.data ? visibleFromConfig(query.data.config) : []), [query.data])
  const qc = useQueryClient()
  const [savingMode, setSavingMode] = useState(false)

  const switchMode = async (nextMode: VisibleMode) => {
    if (nextMode === savedMode || savingMode) return
    setSavingMode(true)
    try {
      await post<SaveConfigResp>('config', { models: { visible_mode: nextMode } })
      toast.success(
        nextMode === 'whitelist'
          ? (savedList.length ? `已切换为白名单展示（${savedList.length} 条规则）` : '已切换为白名单展示（当前名单为空，/v1/models 将返回空列表）')
          : '已切换为全部展示模式',
      )
      await qc.invalidateQueries({ queryKey: qk.config })
    } catch (e) {
      toastError(e, '保存失败：')
    } finally {
      setSavingMode(false)
    }
  }

  return (
    <Panel
      title={
        <span className="inline-flex items-center gap-1">
          对外展示列表（/v1/models）
          <InfoTip label="展示规则">
            {'全部展示（默认）：目录里可用且未被隐藏／禁用的模型都会列在 /v1/models。\n仅展示白名单：/v1/models 只输出命中下方名单的最终对外 ID，支持 * 通配（不区分大小写），可填精确路由别名、跨域裸名或带渠道前缀的模型名。\n仅控制列表展示，不拦截手动点名或模型路由调用；客户端密钥自带的白名单继续在其之上取交集。\n白名单模式下名单为空时，/v1/models 返回空列表。切换模式、增删条目都立即保存生效。'}
          </InfoTip>
        </span>
      }
      desc="控制 GET /v1/models 全局对外展示哪些模型，不拦截实际对话调用；适合对配置切换工具只露出精选模型或路由别名。"
      actions={query.data ? (
        <ToggleButtonGroup
          aria-label="对外展示模式"
          size="sm"
          selectionMode="single"
          disallowEmptySelection
          isDisabled={savingMode}
          selectedKeys={[savedMode]}
          onSelectionChange={(keys) => {
            const next = [...keys][0] as VisibleMode | undefined
            if (next) void switchMode(next)
          }}
        >
          <ToggleButton id="all">全部展示</ToggleButton>
          <ToggleButton id="whitelist"><ToggleButtonGroup.Separator />仅展示白名单</ToggleButton>
        </ToggleButtonGroup>
      ) : null}
      contentClassName="flex flex-col gap-3"
    >
      <Loaded query={query} rows={1}>
        {(d) => (
          <VisibleForm
            mode={visibleModeFromConfig(d.config)}
            saved={visibleFromConfig(d.config)}
            config={d.config}
          />
        )}
      </Loaded>
    </Panel>
  )
}

function VisibleForm({ mode, saved, config }: { mode: VisibleMode; saved: string[]; config: Record<string, unknown> }) {
  const qc = useQueryClient()
  const models = useModels()
  const [pending, setPending] = useState<string[] | null>(null)
  const list = pending ?? saved
  const [text, setText] = useState('')
  const [hint, setHint] = useState('')
  const [saving, setSaving] = useState(false)

  const ids = useMemo(() => {
    const hiddenSet = hiddenModelSet(hiddenFromConfig(config))
    const channelBlocked = blockedFromConfig(config)
    const crossRealm = crossRealmEnabledFromConfig(config)
    const existing = new Set(list.map((x) => x.toLowerCase()))
    const out: string[] = []
    const push = (id: string) => {
      const trimmed = id.trim()
      if (!trimmed) return
      const key = trimmed.toLowerCase()
      if (existing.has(key)) return
      existing.add(key)
      out.push(trimmed)
    }
    // 精确路由别名排在最前，方便只对外暴露自定义路由名。
    for (const rt of routesFromConfig(config)) {
      if (rt.match && !rt.match.includes('*')) push(rt.match)
    }
    const visibleCatalog = (models.data?.models || [])
      .map((m) => m.id)
      .filter((id) => !hiddenSet.has(id) && !isChannelBlockedModel(id, channelBlocked))
    if (crossRealm) {
      for (const id of visibleCatalog) {
        const parsed = parseModelTarget(id)
        if (parsed.product === 'workbuddy' && parsed.native) push(parsed.native)
      }
    }
    for (const id of visibleCatalog) push(id)
    return out
  }, [config, list, models.data])

  const save = async (next: string[]) => {
    setSaving(true)
    setPending(next)
    try {
      await post<SaveConfigResp>('config', { models: { visible: next } })
      toast.success(next.length ? `已保存，${next.length} 条展示白名单规则` : '已清空展示白名单')
      setText('')
      setHint('')
      await qc.invalidateQueries({ queryKey: qk.config })
    } catch (e) {
      toastError(e, '保存失败：')
    } finally {
      setPending(null)
      setSaving(false)
    }
  }

  const add = (raw: string) => {
    const next = addVisibleModel(list, raw)
    if (typeof next === 'string') {
      setHint(next)
      return
    }
    setHint('')
    if (next !== list) void save(next)
  }

  if (mode !== 'whitelist') {
    return (
      <p className="text-sm text-muted">
        当前为全部展示模式：所有可用且未被隐藏／禁用的模型都会列在 /v1/models 中。
        {list.length > 0 && `（已保留 ${list.length} 条白名单规则，切换至「仅展示白名单」后立即生效）`}
      </p>
    )
  }

  return (
    <>
      {list.length === 0 ? (
        <p className="text-sm text-warning">白名单当前为空：/v1/models 将返回空列表（不影响手动点名或路由调用）。</p>
      ) : (
        <TagGroup
          aria-label="对外展示白名单"
          disabledKeys={saving ? list : []}
          onRemove={(keys) => void save(list.filter((m) => !keys.has(m)))}
        >
          <TagGroup.List items={list.map((m) => ({ id: m }))}>
            {(m) => <Tag id={m.id} textValue={m.id} className="font-mono">{m.id}</Tag>}
          </TagGroup.List>
        </TagGroup>
      )}
      <div className="flex flex-wrap items-end gap-2">
        <ModelComboBox
          aria-label="添加要对外展示的模型或通配"
          ids={ids}
          inputValue={text}
          onInputChange={(v) => { setText(v); setHint('') }}
          placeholder="选路由别名／完整模型 ID，或手填 cn:deepseek-*"
          value={null}
          onChange={(k) => { if (k != null) add(String(k)) }}
          isDisabled={saving}
          className="min-w-56 flex-1 sm:max-w-96"
        />
        <Button size="sm" variant="secondary" isDisabled={!text.trim() || saving} onPress={() => add(text)} className="mb-0.5">添加</Button>
      </div>
      {hint && <span className="text-xs text-danger">{hint}</span>}
    </>
  )
}
