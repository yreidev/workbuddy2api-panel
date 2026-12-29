// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 配置：直接改 config.json。能热生效的字段保存即生效，装配期字段（监听地址、超时等）标「需重启」。
// 写入是深合并 + 原子替换，表单只提交它管理的键，未知键原样保留。
// 「日志留存」分组每类一张卡片，页脚显示这类日志现在的占用并能清空（见 StoreFooter）。
import { useMemo, useState } from 'react'
import { Eye, EyeSlash, ShieldCheck } from '@gravity-ui/icons'
import {
  Button, Card, Chip, Description, FieldError, Input, InputGroup, Label, ListBox, NumberField, Select, Switch, Tabs,
  TextField, toast,
} from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { getRouteApi, useBlocker, useNavigate } from '@tanstack/react-router'
import { post, setKey } from '../../lib/api'
import {
  ALL_FIELDS, CONFIG_TABS, changedFields, fromForm, tabOfField, toForm, validateField, type ConfigTabId, type FieldDef, type FormValues,
} from '../../lib/config'
import { toastError } from '../../lib/hooks'
import { useHasProviderData, qk, useConfig, useLogStorage } from '../../lib/queries'
import type { SaveConfigResp } from '../../lib/types'
import { BusyButton, Confirm, Loaded } from '../../components/Feedback'
import { FloatingActionBar } from '../../components/FloatingActionBar'
import { InfoTip } from '../../components/Panel'
import { AntiRiskPresetModal } from './AntiRiskPresetModal'
import { DeviceTokenCard } from './DeviceTokenCard'
import { StoreFooter } from './StoreFooter'

const configRouteApi = getRouteApi('/config')

export function ConfigPage() {
  const query = useConfig()
  return (
    <Loaded query={query} rows={8}>
      {(d) => <ConfigForm path={d.path} config={d.config} />}
    </Loaded>
  )
}

function ConfigForm({ path, config }: { path?: string; config: Record<string, unknown> }) {
  const multiPlatform = useHasProviderData()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const base = useMemo(() => toForm(config), [config])
  const { tab: searchTab } = configRouteApi.useSearch()
  const tab: ConfigTabId = searchTab ?? 'service'
  const [edits, setEdits] = useState<FormValues>({})
  const [saving, setSaving] = useState(false)
  const [presetOpen, setPresetOpen] = useState(false)
  const storage = useLogStorage(tab === 'logs')
  const values = { ...base, ...edits }
  const changed = changedFields(base, values)
  const errors = Object.fromEntries(ALL_FIELDS.map((f) => [f.name, validateField(f, values[f.name])]))
  const set = (name: string, v: string | boolean) => setEdits((e) => ({ ...e, [name]: v }))

  // 有没保存的改动时离开配置页，先问一句；同页切换配置标签不算离开
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => {
      if (changed.length === 0) return false
      const isTabSwitch = current.routeId === '/config' && next.routeId === '/config' && current.search?.tab !== next.search?.tab
      return !isTabSwitch
    },
    withResolver: true,
    enableBeforeUnload: () => changed.length > 0,
  })

  const save = async () => {
    const bad = ALL_FIELDS.find((f) => errors[f.name])
    if (bad) {
      const badTab = tabOfField(bad.name)
      if (badTab && badTab !== tab) {
        void navigate({ to: '/config', search: { tab: badTab }, replace: true })
      }
      toast.danger('「' + bad.label + '」' + errors[bad.name])
      return
    }
    setSaving(true)
    try {
      const r = await post<SaveConfigResp>('config', fromForm(values))
      const n = (r.restart_required || []).length
      toast.success(n ? '配置已保存，其中 ' + n + ' 项需重启进程生效' : '配置已保存并立即生效')
      // 密钥可能改了：本页后续请求沿用新值，避免下一次轮询被 401
      const k = String(values.api_key ?? '').trim()
      if (k) setKey(k)
      setEdits({})
      void qc.invalidateQueries({ queryKey: qk.config })
      void qc.invalidateQueries({ queryKey: qk.overview })
      void qc.invalidateQueries({ queryKey: qk.keys })
      // 改了保留天数或容量上限，网关保存时就清理一次：占用跟着变
      void qc.invalidateQueries({ queryKey: qk.logStorage })
      // 改了检查更新开关或更新通道，侧栏提醒和版本信息弹窗跟着变
      void qc.invalidateQueries({ queryKey: qk.version })
      // 改了官方公告开关，顶栏角标与公告弹窗跟着变
      void qc.invalidateQueries({ queryKey: qk.announcements })
      // 改了外部设备令牌路径，状态卡与账号详情跟着重读
      void qc.invalidateQueries({ queryKey: qk.deviceToken })
      void qc.invalidateQueries({ queryKey: ['account_device_token'] })
    } catch (e) {
      toastError(e, '保存失败：')
    } finally {
      setSaving(false)
    }
  }

  const changedByTab = (id: string) => changed.filter((n) => tabOfField(n) === id).length
  const restartChanged = changed.filter((n) => ALL_FIELDS.find((f) => f.name === n)?.restart).length

  return (
    <form className="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void save() }}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1">
          {path && <p className="break-all text-sm text-muted">配置文件：<span className="font-mono">{path}</span></p>}
          {multiPlatform && <InfoTip label="配置适用范围">服务、鉴权、日志和客户端密钥适用于全部平台；签到排程同时覆盖 WorkBuddy 与 Trae 国内版，保活排程同时覆盖 WorkBuddy 与商汤小浣熊。积分保底、成长任务与跨域成本策略为 WorkBuddy 专属。Trae／Qoder／商汤小浣熊的暂停、分组、优先级、代理、模型限制及测活模型在账号设置中修改。</InfoTip>}
        </div>
        <Button size="sm" variant="secondary" onPress={() => setPresetOpen(true)}>
          <ShieldCheck />防风控保守预设
        </Button>
      </div>
      <Tabs selectedKey={tab} onSelectionChange={(k) => void navigate({ to: '/config', search: { tab: k as ConfigTabId }, replace: true })}>
        <Tabs.ListContainer>
          <Tabs.List aria-label="配置分组">
            {CONFIG_TABS.map((t) => (
              <Tabs.Tab key={t.id} id={t.id} className="whitespace-nowrap">
                {t.label}
                {changedByTab(t.id) > 0 && <Chip size="sm" variant="soft" color="accent" className="ml-1.5">{changedByTab(t.id)}</Chip>}
                <Tabs.Indicator />
              </Tabs.Tab>
            ))}
          </Tabs.List>
        </Tabs.ListContainer>
        {CONFIG_TABS.map((t) => {
          // 定时任务、日志留存的卡片小：两张一排，卡片里一列；同一排矮的那张各项靠上，不被拉开
          const twoUp = t.id === 'schedule' || t.id === 'logs'
          return (
            <Tabs.Panel key={t.id} id={t.id} className="pt-4">
              <div className={`grid gap-4 ${twoUp ? 'md:grid-cols-2' : ''}`}>
                {t.id === 'upstream' && <DeviceTokenCard active={tab === 'upstream'} />}
                {t.sections.map((s, i) => (
                  <Card key={s.title ?? i} className="gap-4">
                    {s.title && <Card.Header><Card.Title>{s.title}</Card.Title></Card.Header>}
                    <Card.Content className={`grid gap-x-5 gap-y-4 ${twoUp ? 'content-start' : 'md:grid-cols-2 xl:grid-cols-3'}`}>
                      {s.fields.map((f) => (
                        <Field key={f.name} f={f} value={values[f.name]} error={errors[f.name]} onChange={(v) => set(f.name, v)} />
                      ))}
                    </Card.Content>
                    {s.store && <StoreFooter kind={s.store} storage={storage.data} loading={storage.isLoading} />}
                  </Card>
                ))}
              </div>
              {t.id === 'upstream' && (
                <p className="mt-3 text-sm text-muted">Upstash Redis 镜像、凭证目录与状态文件路径需手工编辑配置文件（判为重启项）。</p>
              )}
              {t.id === 'logs' && (
                <p className="mt-3 text-sm text-muted">
                  {'都写在状态文件所在的目录：请求记录在 request-logs/，任务和系统日志在 runtime-logs/，用量统计是 usage.json。'
                    + '保存即生效，超期、超容量的文件当场清理一次，之后定期清理。'}
                </p>
              )}
            </Tabs.Panel>
          )
        })}
      </Tabs>

      <FloatingActionBar open={changed.length > 0 || saving} ariaLabel="保存配置">
        <span className="text-sm text-muted">
          改了 {changed.length} 项
          {restartChanged > 0 && <span className="text-warning">，其中 {restartChanged} 项需重启进程生效</span>}
        </span>
        <Button size="sm" variant="secondary" isDisabled={changed.length === 0 || saving} onPress={() => setEdits({})}>放弃修改</Button>
        <BusyButton type="submit" size="sm" variant="primary" busy={saving} isDisabled={changed.length === 0}>保存配置</BusyButton>
      </FloatingActionBar>

      <AntiRiskPresetModal
        open={presetOpen}
        values={values}
        onClose={() => setPresetOpen(false)}
        onApply={(patch, count) => {
          setEdits((e) => ({ ...e, ...patch }))
          toast.info(`已将 ${count} 项防风控保守预设填入草稿，可在各标签页核对微调后点击底部「保存配置」`)
        }}
      />

      <Confirm
        open={blocker.status === 'blocked'}
        onClose={() => blocker.reset?.()}
        title="有未保存的配置改动"
        body={`改了 ${changed.length} 项还没保存，离开后这些改动会丢失。`}
        confirmLabel="放弃改动并离开"
        onConfirm={() => blocker.proceed?.()}
      />
    </form>
  )
}

function FieldLabel({ f }: { f: FieldDef }) {
  return (
    <Label className="flex items-center gap-1.5">
      {f.label}
      {f.restart && <Chip size="sm" variant="soft" color="warning">需重启</Chip>}
    </Label>
  )
}

function Field({ f, value, error, onChange }: {
  f: FieldDef
  value: string | boolean
  error: string | null
  onChange: (v: string | boolean) => void
}) {
  const [reveal, setReveal] = useState(false)

  if (f.kind === 'switch') {
    return (
      <Switch isSelected={!!value} onChange={onChange}>
        <Switch.Content>
          <Switch.Control><Switch.Thumb /></Switch.Control>
          <FieldLabel f={f} />
        </Switch.Content>
        {f.hint && <Description>{f.hint}</Description>}
      </Switch>
    )
  }

  const text = String(value ?? '')

  if (f.kind === 'select') {
    return (
      <Select value={text || null} onChange={(v) => v != null && onChange(String(v))} className="w-full">
        <FieldLabel f={f} />
        <Select.Trigger>
          <Select.Value />
          <Select.Indicator />
        </Select.Trigger>
        {f.hint && <Description>{f.hint}</Description>}
        <Select.Popover>
          <ListBox>
            {f.options!.map((o) => (
              <ListBox.Item key={o.id} id={o.id} textValue={o.label}>{o.label}<ListBox.ItemIndicator /></ListBox.Item>
            ))}
          </ListBox>
        </Select.Popover>
      </Select>
    )
  }

  if (f.kind === 'number') {
    return (
      <NumberField
        value={text === '' ? Number.NaN : Number(text)}
        onChange={(n) => onChange(Number.isNaN(n) ? '' : String(n))}
        minValue={f.min}
        step={f.step}
        isInvalid={!!error}
        className="w-full"
      >
        <FieldLabel f={f} />
        <NumberField.Group>
          <NumberField.DecrementButton />
          <NumberField.Input placeholder={f.placeholder} />
          <NumberField.IncrementButton />
        </NumberField.Group>
        {f.hint && !error && <Description>{f.hint}</Description>}
        <FieldError>{error}</FieldError>
      </NumberField>
    )
  }

  return (
    <TextField
      value={text}
      onChange={onChange}
      isInvalid={!!error}
      type={f.kind === 'password' && !reveal ? 'password' : 'text'}
      autoComplete="off"
      className="w-full"
    >
      <FieldLabel f={f} />
      {f.kind === 'password' ? (
        <InputGroup>
          <InputGroup.Input placeholder={f.placeholder} />
          <InputGroup.Suffix>
            <Button isIconOnly size="sm" variant="ghost" aria-label={reveal ? '隐藏' : '显示'} onPress={() => setReveal(!reveal)}>
              {reveal ? <EyeSlash /> : <Eye />}
            </Button>
          </InputGroup.Suffix>
        </InputGroup>
      ) : (
        <Input placeholder={f.placeholder} />
      )}
      {(f.hint || f.kind === 'hours') && !error && (
        <Description>{f.kind === 'hours' ? '整点小时（0–23），逗号分隔' + (f.hint ? '；' + f.hint : '') : f.hint}</Description>
      )}
      <FieldError>{error}</FieldError>
    </TextField>
  )
}
