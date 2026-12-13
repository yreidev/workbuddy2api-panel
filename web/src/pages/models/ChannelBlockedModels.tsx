// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 渠道级禁用的模型（config.json 的 models.blocked）：指定渠道下所有存量及新导入账号均不接匹配模型。
// 支持 * 通配、不区分大小写；加一项、删一项立即保存并热生效。
import { useMemo, useState } from 'react'
import { Button, Tag, TagGroup, toast } from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { post } from '../../lib/api'
import { toastError } from '../../lib/hooks'
import { addModelPattern } from '../../lib/keys'
import { blockedFromConfig, isChannelBlockedModel } from '../../lib/models'
import { qk, useConfig, useModels } from '../../lib/queries'
import { parseModelTarget, publicModelId, TARGETS } from '../../lib/targets'
import type { SaveConfigResp } from '../../lib/types'
import { Loaded } from '../../components/Feedback'
import { ModelComboBox } from '../../components/ModelComboBox'
import { InfoTip, Panel } from '../../components/Panel'
import { TargetSelect } from '../../components/TargetSelect'

export function ChannelBlockedModels() {
  const query = useConfig()
  return (
    <Panel
      title={
        <span className="inline-flex items-center gap-1">
          渠道级禁用的模型
          <InfoTip label="匹配与调度规则">
            {'支持 * 通配（任意长度），不区分大小写，例如 global:gpt-* 或 traework:cn:glm-5.4。\n与「对外隐藏的模型」不同：开启跨域负载均衡时，不带前缀的裸模型请求会自动避开被禁用的域而走另一可用域；若该渠道下所有模型调用被禁，/v1/models 也不再列出该渠道条目。\n加一项、删一项都立即保存生效。'}
          </InfoTip>
        </span>
      }
      desc="在指定渠道维度禁止承接匹配的模型，对该渠道下所有存量及新导入账号自动生效。"
      contentClassName="flex flex-col gap-3"
    >
      <Loaded query={query} rows={1}>
        {(d) => <BlockedForm saved={blockedFromConfig(d.config)} />}
      </Loaded>
    </Panel>
  )
}

function BlockedForm({ saved }: { saved: string[] }) {
  const qc = useQueryClient()
  const models = useModels()
  const [target, setTarget] = useState('workbuddy:global')
  const [list, setList] = useState(saved)
  const [text, setText] = useState('')
  const [hint, setHint] = useState('')
  const [saving, setSaving] = useState(false)

  const candidates = useMemo(() => {
    const out: string[] = []
    for (const m of models.data?.models || []) {
      const parsed = parseModelTarget(m.id)
      if (parsed.target === target && parsed.native && !isChannelBlockedModel(m.id, list)) {
        out.push(parsed.native)
      }
    }
    return [...new Set(out)].sort()
  }, [models.data, target, list])

  const save = async (next: string[]) => {
    setSaving(true)
    try {
      await post<SaveConfigResp>('config', { models: { blocked: next } })
      toast.success(next.length ? `已保存，${next.length} 项渠道级禁用` : '已清空渠道级禁用名单')
      setList(next)
      setText('')
      setHint('')
      void qc.invalidateQueries({ queryKey: qk.config })
    } catch (e) {
      toastError(e, '保存失败：')
    } finally {
      setSaving(false)
    }
  }

  const add = (raw: string) => {
    const trimmed = raw.trim()
    if (!trimmed) return
    const parsed = parseModelTarget(trimmed)
    const full = parsed.target ? trimmed : publicModelId(target, trimmed)
    const next = addModelPattern(list, full, { requireTargetPrefix: true })
    if (typeof next === 'string') {
      setHint(next)
      return
    }
    setHint('')
    if (next !== list) void save(next)
  }

  return (
    <>
      {list.length === 0 ? (
        <p className="text-sm text-muted">没有渠道级禁用的模型：各渠道账号按自身目录与单号／分组名单接单。</p>
      ) : (
        <TagGroup
          aria-label="渠道级禁用的模型"
          disabledKeys={saving ? list : []}
          onRemove={(keys) => void save(list.filter((m) => !keys.has(m)))}
        >
          <TagGroup.List items={list.map((m) => ({ id: m }))}>
            {(m) => <Tag id={m.id} textValue={m.id} className="font-mono">{m.id}</Tag>}
          </TagGroup.List>
        </TagGroup>
      )}
      <div className="flex flex-wrap items-end gap-2">
        <TargetSelect
          label="目标渠道"
          value={target}
          onChange={(v) => { setTarget(v); setHint('') }}
          targets={TARGETS}
          compact
        />
        <ModelComboBox
          aria-label="要禁用的模型或通配"
          ids={candidates}
          inputValue={text}
          onInputChange={(v) => { setText(v); setHint('') }}
          placeholder="从该渠道目录选，或手填 gpt-*"
          value={null}
          onChange={(k) => { if (k != null) add(String(k)) }}
          isDisabled={saving}
          className="min-w-56 flex-1 sm:max-w-96"
        />
        <Button size="sm" variant="secondary" isDisabled={!text.trim() || saving} onPress={() => add(text)} className="mb-0.5">禁用</Button>
      </div>
      {hint && <span className="text-xs text-danger">{hint}</span>}
    </>
  )
}
