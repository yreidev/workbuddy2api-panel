// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 添加账号：先选产品与地区，再使用对应的授权或导入表单。
// 建过代理池时两种方式都能选池：登录请求走池里分到的代理，新号绑在它上面；导入的号放进选的池（规则见 docs/proxy.md）。
import { useEffect, useRef, useState } from 'react'
import { ArrowUpRightFromSquare, ArrowsRotateRight, Copy } from '@gravity-ui/icons'
import {
  Alert, Button, Description, Label, ListBox, Modal, Select, Spinner, Tabs, toast, Typography,
} from '@heroui/react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { accountName, creditsText, MANUAL_DISABLE_REASON } from '../lib/accounts'
import { api, errorMessage, post, upload } from '../lib/api'
import { accountImportForm, annotateImportMessage } from '../lib/importAccounts'
import { copyText } from '../lib/clipboard'
import { deviceTokenMetaParts, deviceTokenModeLabel } from '../lib/deviceToken'
import { defaultPoolOf, poolSummary } from '../lib/proxies'
import { qk, useAccountDeviceToken, useDeviceToken, useProxies } from '../lib/queries'
import { TARGETS } from '../lib/targets'
import type { DeviceTokenRefreshResp, ImportResp, LoginPoll, LoginStart } from '../lib/types'
import { BusyButton } from './Feedback'
import { FileDropZone } from './FileDropZone'
import { ProviderAccountForm } from './ProviderAccountForm'
import { TargetSelect } from './TargetSelect'

/** 选池的两个特殊项：默认池（发给网关是空串）、不绑代理（同 internal/proxies 的 NoPool） */
const DEFAULT_POOL = 'default'
const NO_POOL = '-'
const poolParam = (v: string) => (v === DEFAULT_POOL ? '' : v)

/**
 * 登录、导入账号时选代理池：默认池 / 某个池 / 不绑代理。没建过池时不显示。
 * realm 是登录的版本（默认池按它找）；导入时不给，各号按自己的版本放进默认池。
 */
function PoolPicker({ value, onChange, realm, description }: { value: string; onChange: (v: string) => void; realm?: string; description: string }) {
  const query = useProxies()
  const view = query.data?.view
  if (!view || view.pools.length === 0) return null
  const def = realm ? defaultPoolOf(view.pools, realm) : undefined
  const required = view.settings.require_bound
  const defaultLabel = !realm ? '各版本的默认池' : def ? `默认池「${def.name}」` : required ? '默认池（这个版本还没设，要选一个池）' : '默认池（这个版本还没设，不绑代理）'
  return (
    <Select value={value} onChange={(k) => k != null && onChange(String(k))}>
      <Label>代理池</Label>
      <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
      <Select.Popover>
        <ListBox>
          <ListBox.Item id={DEFAULT_POOL} textValue={defaultLabel}>{defaultLabel}<ListBox.ItemIndicator /></ListBox.Item>
          {view.pools.map((p) => (
            <ListBox.Item key={p.id} id={p.id} textValue={p.name}>
              <div className="flex flex-col">
                <Label>{p.name}</Label>
                <Description>{poolSummary(p)}</Description>
              </div>
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
          <ListBox.Item id={NO_POOL} textValue="不绑代理" isDisabled={required}>
            {required ? '不绑代理（开着「只许走号的代理」，不能选）' : '不绑代理'}
            <ListBox.ItemIndicator />
          </ListBox.Item>
        </ListBox>
      </Select.Popover>
      <Description>{description}</Description>
    </Select>
  )
}

export interface ReloginTarget {
  uid: string
  nickname?: string
  note?: string
  realm?: string
}

/** 登录完成后要告诉用户的代理情况、签到结果和禁用保留说明；没有返回空数组 */
function loginNotes(d: LoginPoll, relogin: boolean): string[] {
  const p = d.proxy
  const proxy = relogin
    ? (p?.blocked || '')
    : d.proxy_kept
      ? (p?.proxy_name ? `原来就在号池里，沿用原来的代理「${p.proxy_name}」` : p?.pool ? `原来就在号池里，沿用原来的池「${p.pool_name || p.pool}」` : '')
      : p?.proxy_name ? `绑在代理「${p.proxy_name}」上（池「${p.pool_name || p.pool}」）`
      : p?.waiting ? `在等代理：池「${p.pool_name || p.pool}」里没有空位，加了代理或调高上限后自动补上`
      : ''
  const disabled = !d.still_disabled
    ? ''
    : d.disabled_reason === MANUAL_DISABLE_REASON
      ? '原账号处于手动禁用状态，已保留禁用；如需恢复选号，请手动点「解冻」'
      : `原账号仍处于禁用状态${d.disabled_reason ? `（${d.disabled_reason}）` : ''}，未自动恢复选号`
  return [proxy, d.checkin_message, disabled].filter((s): s is string => !!s)
}

export function AddAccountModal({ open, onClose, account, mode }: { account?: ReloginTarget; mode?: 'add' | 'relogin'; open: boolean; onClose: () => void }) {
  const relogin = mode === 'relogin' || !!account
  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(v) => { if (!v) onClose() }}>
      <Modal.Container size="md" placement="auto">
        <Modal.Dialog>
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Heading>{relogin ? '重新登录' : '添加账号'}</Modal.Heading>
          </Modal.Header>
          {/* 每次打开都是新的一轮：关闭时卸载内容，登录轮询随之停止 */}
          {open && (account ? (
            <Modal.Body className="flex flex-col gap-4">
              <LoginPanel realm={account.realm || 'cn'} account={account} onClose={onClose} />
            </Modal.Body>
          ) : (
            <AddAccountBody onClose={onClose} />
          ))}
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

function AddAccountBody({ onClose }: { onClose: () => void }) {
  const [target, setTarget] = useState('workbuddy:cn')
  return (
    <Modal.Body className="flex flex-col gap-4">
      <TargetSelect label="产品与地区" value={target} onChange={setTarget} targets={TARGETS} />
      {target.startsWith('workbuddy:') ? <Tabs key={target}>
        <Tabs.ListContainer>
          <Tabs.List aria-label="添加方式">
            <Tabs.Tab id="login">浏览器登录<Tabs.Indicator /></Tabs.Tab>
            <Tabs.Tab id="import">导入 JSON<Tabs.Indicator /></Tabs.Tab>
          </Tabs.List>
        </Tabs.ListContainer>
        <Tabs.Panel id="login" className="pt-4"><LoginPanel realm={target === 'workbuddy:global' ? 'global' : 'cn'} onClose={onClose} /></Tabs.Panel>
        <Tabs.Panel id="import" className="pt-4"><ImportPanel /></Tabs.Panel>
      </Tabs> : <>
        <p className="text-sm text-muted">当前为实验接入，各通道与模型的实测进度见多平台说明文档（docs/multi-platform.md）。添加后统一在「账号池」管理。</p>
        <ProviderAccountForm key={target} target={target} />
      </>}
    </Modal.Body>
  )
}

/** 国内版添加/重新登录账号时展示外部 X-Device-Token 脱敏健康状态（重登时按目标账号 UID 核对），支持手动刷新 */
function DeviceTokenBanner({ uid }: { uid?: string }) {
  const qc = useQueryClient()
  const globalQ = useDeviceToken(!uid)
  const acctQ = useAccountDeviceToken(uid ?? null, !!uid)
  const { data, isLoading, isError, error, refetch } = uid ? acctQ : globalQ
  const [refreshing, setRefreshing] = useState(false)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])

  const refresh = async () => {
    setRefreshing(true)
    try {
      const res = await post<DeviceTokenRefreshResp>('device_token/refresh', {})
      if (res.status) qc.setQueryData(qk.deviceToken, res.status)
      let latest = res.status
      if (uid) {
        const next = await acctQ.refetch()
        if (next.data) latest = next.data
      }
      if (!mountedRef.current) return
      if (res.ok && latest?.ready) {
        toast.success(`设备令牌状态已刷新（${deviceTokenModeLabel(latest)}）`)
      } else {
        toast.info(latest?.hint || '当前未检测到外部设备令牌')
      }
    } catch (e) {
      if (mountedRef.current) toast.danger('刷新状态失败：' + errorMessage(e))
    } finally {
      if (mountedRef.current) setRefreshing(false)
    }
  }

  if (isLoading && !data) {
    return (
      <p className="flex items-center gap-2 text-xs text-muted">
        <Spinner size="sm" />正在检查外部设备令牌（X-Device-Token）状态…
      </p>
    )
  }
  if (isError && !data) {
    return (
      <Alert status="warning">
        <Alert.Indicator />
        <Alert.Content>
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0 flex-1">
              <Alert.Title>无法读取设备令牌状态</Alert.Title>
              <Alert.Description className="break-words text-xs">{errorMessage(error)}</Alert.Description>
            </div>
            <Button size="sm" variant="secondary" className="shrink-0" onPress={() => void refetch()}>
              <ArrowsRotateRight />重试
            </Button>
          </div>
        </Alert.Content>
      </Alert>
    )
  }
  if (!data) return null

  const metaParts = deviceTokenMetaParts(data)

  if (data.ready) {
    const status = data.downgraded || data.stale ? 'warning' : 'success'
    const title = data.downgraded
      ? `外部设备令牌离线降级 · ${deviceTokenModeLabel(data)}`
      : data.stale
        ? `外部设备令牌待更新 · ${deviceTokenModeLabel(data)}`
        : `外部设备令牌已就绪 · ${deviceTokenModeLabel(data)}`
    return (
      <Alert status={status}>
        <Alert.Indicator />
        <Alert.Content>
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0 flex-1">
              <Alert.Title>{title}</Alert.Title>
              <Alert.Description className="break-words text-xs">
                {metaParts.join(' · ') || '已配置静态设备令牌'}
                {data.downgraded ? '（检测到 v3 令牌外层为离线降级态，建议检查供票端网络）' : ''}
                {data.stale ? '（签发或更新时间已超过 5 分钟，建议检查外部同步）' : ''}
                {data.hint ? ` · ${data.hint}` : ''}
              </Alert.Description>
            </div>
            <Button size="sm" variant="secondary" className="shrink-0" isDisabled={refreshing} onPress={() => void refresh()}>
              <ArrowsRotateRight />刷新
            </Button>
          </div>
        </Alert.Content>
      </Alert>
    )
  }

  if (data.expired) {
    return (
      <Alert status="danger">
        <Alert.Indicator />
        <Alert.Content>
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0 flex-1">
              <Alert.Title>外部设备令牌已超期停发 · {deviceTokenModeLabel(data)}</Alert.Title>
              <Alert.Description className="break-words text-xs">
                {[metaParts.join(' · '), data.hint].filter(Boolean).join(' · ')}
              </Alert.Description>
            </div>
            <Button size="sm" variant="secondary" className="shrink-0" isDisabled={refreshing} onPress={() => void refresh()}>
              <ArrowsRotateRight />刷新
            </Button>
          </div>
        </Alert.Content>
      </Alert>
    )
  }

  const missingConfigured = data.source !== 'none' || (!!data.mode && data.mode !== 'none')
  return (
    <Alert status={missingConfigured ? 'warning' : 'accent'}>
      <Alert.Indicator />
      <Alert.Content>
        <div className="flex items-start justify-between gap-2">
          <div className="min-w-0 flex-1">
            <Alert.Title>
              {missingConfigured
                ? `${uid ? '该账号未命中外部设备令牌' : '外部设备令牌未就绪'} · ${deviceTokenModeLabel(data)}`
                : '未配置外部设备令牌（可选）'}
            </Alert.Title>
            <Alert.Description className="break-words text-xs">
              {data.hint || '如需附加 X-Device-Token，可配置 upstream.device_token_file（单文件或按号目录）或调用面板推送 API（PUT /panel/api/device_token）。'}
            </Alert.Description>
          </div>
          <Button size="sm" variant="secondary" className="shrink-0" isDisabled={refreshing} onPress={() => void refresh()}>
            <ArrowsRotateRight />检查
          </Button>
        </div>
      </Alert.Content>
    </Alert>
  )
}

function LoginPanel({ realm, onClose, account }: { account?: ReloginTarget; realm: string; onClose: () => void }) {
  const qc = useQueryClient()
  const [pool, setPool] = useState(DEFAULT_POOL)
  const [session, setSession] = useState<LoginStart | null>(null)
  const [starting, setStarting] = useState(false)
  const [startError, setStartError] = useState('')

  // 授权完成前每 3 秒查一次；完成或出错后停
  const poll = useQuery({
    queryKey: ['login-poll', session?.state],
    queryFn: () => api<LoginPoll>('login/poll?state=' + encodeURIComponent(session!.state)),
    enabled: !!session,
    retry: false,
    refetchInterval: (q) => (q.state.data?.done || q.state.error ? false : 3000),
  })
  const done = poll.data?.done ? poll.data : null
  const notes = done ? loginNotes(done, !!account) : []

  // 稳定 onClose 引用，避免父组件因总览刷新重渲染时重置自动关闭定时器或重复失效查询
  const onCloseRef = useRef(onClose)
  useEffect(() => { onCloseRef.current = onClose }, [onClose])

  // 登录完成后自动关；有代理、签到或保留禁用的说明要看时不自动关
  const autoClose = !!done && notes.length === 0
  useEffect(() => {
    if (!done) return
    void qc.invalidateQueries({ queryKey: qk.overview })
    void qc.invalidateQueries({ queryKey: qk.proxies })
    void qc.invalidateQueries({ queryKey: qk.packages, refetchType: 'none' })
    if (!autoClose) return
    const t = setTimeout(() => onCloseRef.current(), 1600)
    return () => clearTimeout(t)
  }, [done, autoClose, qc])

  const start = async () => {
    setStarting(true)
    setStartError('')
    try {
      setSession(await post<LoginStart>(
        account ? `accounts/${encodeURIComponent(account.uid)}/relogin` : 'login/start',
        account ? {} : { realm, pool: poolParam(pool) },
      ))
    } catch (e) {
      setStartError(errorMessage(e))
    } finally {
      setStarting(false)
    }
  }

  if (done) {
    const credits = done.credits != null && done.credits >= 0 ? ' · 积分 ' + creditsText(done.credits, done.credits_total) : ''
    const summary = account
      ? (done.still_disabled ? '凭证已更新（账号仍处于禁用状态）' : '凭证已更新')
      : '账号已载入池中'
    const displayName = account ? accountName({ ...account, nickname: done.nickname || account.nickname }) : (done.nickname || done.uid)
    return (
      <Alert status="success">
        <Alert.Indicator />
        <Alert.Content>
          <Alert.Title>{account ? '已重新登录' : '已添加'} {displayName}{done.realm === 'global' ? '（国际版）' : ''}</Alert.Title>
          <Alert.Description>
            {summary}{credits}
            {notes.map((n) => <span key={n} className="block break-all">{n}</span>)}
          </Alert.Description>
        </Alert.Content>
      </Alert>
    )
  }

  if (session) {
    return (
      <div className="flex flex-col gap-3">
        <p className="text-sm">在浏览器打开以下链接并登录：</p>
        <Typography.Code className="select-all break-all rounded-xl bg-surface-secondary px-3 py-2.5 text-xs text-accent">{session.url}</Typography.Code>
        <div className="flex flex-wrap gap-2">
          <Button variant="primary" onPress={() => window.open(session.url, '_blank', 'noopener')}>
            <ArrowUpRightFromSquare />在浏览器打开
          </Button>
          <Button variant="secondary" onPress={() => copyText(session.url).then(() => toast.success('链接已复制'), () => toast.danger('复制失败，请手动选择复制'))}>
            <Copy />复制链接
          </Button>
        </div>
        {poll.error ? (
          <Alert status="danger">
            <Alert.Indicator />
            <Alert.Content>
              <Alert.Title>授权失败</Alert.Title>
              <Alert.Description>{errorMessage(poll.error)}（请关闭后重试）</Alert.Description>
            </Alert.Content>
          </Alert>
        ) : (
          <p className="flex items-center gap-2 text-sm text-muted"><Spinner size="sm" />等待授权完成，自动检测中…</p>
        )}
      </div>
    )
  }

  return (
    <div className="flex flex-col gap-4">
      {realm === 'cn' && <DeviceTokenBanner uid={account?.uid} />}
      {account && <p className="text-sm">请用原账号「{accountName(account)}」（{realm === 'global' ? '国际版' : '国内版'}）授权。登录其他账号不会覆盖原记录。</p>}
      {!account && realm === 'global' && <p className="text-sm text-muted">国际版登录后，网关自动完成注册地区、激活与试用额度领取（如开启「添加后立即签到」也会同步尝试签到）。</p>}
      {!account && <PoolPicker
        value={pool}
        onChange={setPool}
        realm={realm}
        description="登录请求就走池里分到的代理，登录成功后新号绑在它上面；原来就在号池里的号沿用原来的绑定。"
      />}
      {startError && <p className="text-sm text-danger">{startError}</p>}
      <div>
        <BusyButton variant="primary" busy={starting} onPress={() => void start()}>获取授权链接</BusyButton>
      </div>
    </div>
  )
}

function ImportPanel() {
  const qc = useQueryClient()
  const [busy, setBusy] = useState(false)
  const [pool, setPool] = useState(DEFAULT_POOL)
  const [result, setResult] = useState<ImportResp | null>(null)
  const [fileNames, setFileNames] = useState<string[]>([])
  const [error, setError] = useState('')

  const onFiles = async (files: File[]) => {
    setResult(null)
    setError('')
    if (!files.length) return
    const names = files.map((f) => f.name)
    setFileNames(names)
    setBusy(true)
    try {
      const fd = accountImportForm(files, poolParam(pool))
      const r = await upload<ImportResp>('import', fd)
      setResult(r)
      void qc.invalidateQueries({ queryKey: qk.overview })
      void qc.invalidateQueries({ queryKey: qk.proxies })
      if (r.imported > 0) void qc.invalidateQueries({ queryKey: qk.packages, refetchType: 'none' })
    } catch (e) {
      setError('导入失败：' + annotateImportMessage(errorMessage(e), names))
    } finally {
      setBusy(false)
    }
  }

  const errors = result?.errors ?? []
  const notes = result?.notes ?? []
  const failed = result ? Math.max(0, result.skipped - (result.duplicates ?? 0)) : 0
  return (
    <div className="flex flex-col gap-3">
      <p className="text-sm text-muted">选择账号池「导出凭证」得到的 JSON 文件（单个或批量都行），或 cockpit tools 导出的账号数组。网关导出的文件会原样保留企业版、国际版等信息；cockpit tools 的文件没有这些，按域名判断国内版 / 国际版。</p>
      <PoolPicker
        value={pool}
        onChange={setPool}
        description={pool === DEFAULT_POOL
          ? '凭证里带了代理的照凭证（网关导出的文件带 proxy_url），原来就在号池里的号沿用原来的绑定，其余放进各版本的默认池。'
          : pool === NO_POOL ? '不放进池；凭证里带了代理的照样认出来，原来就在号池里的号沿用原来的绑定。' : '号都放进这个池；凭证里带了代理的认出那个代理单独指定（新建的代理也建在这个池里）。'}
      />
      <FileDropZone
        accept=".json,application/json"
        title="拖拽 JSON 凭证文件到这里"
        hint="可按 ⌘ 或 Shift 多选，也可拖入多个文件。支持单对象、嵌套或连续数组。每批合计 ≤ 32 MiB；相同 UID 只保存首个成功项。"
        buttonLabel="选择 JSON 文件（可多选）"
        busy={busy}
        onFiles={onFiles}
      />
      {error && <p className="text-sm text-danger">{error}</p>}
      {result && (
        <Alert status={errors.length || notes.length ? 'warning' : 'success'}>
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Title>
              {result.imported ? '导入完成' : '未导入账号'}：成功 {result.imported} 项
              {failed > 0 && `，失败 ${failed} 项`}
              {result.duplicates > 0 && `，跳过重复 ${result.duplicates} 项`}
              {result.failed_files > 0 && `，另有 ${result.failed_files} 个文件无法读取或解析`}
            </Alert.Title>
            {(errors.length > 0 || notes.length > 0) && (
              <Alert.Description>
                <ul className="mt-1 max-h-48 overflow-auto list-disc space-y-0.5 pl-4 text-xs">
                  {errors.map((e, i) => <li key={'e' + i} className="break-all">{annotateImportMessage(e, fileNames)}</li>)}
                  {notes.map((n, i) => <li key={'n' + i} className="break-all">{annotateImportMessage(n, fileNames)}</li>)}
                </ul>
              </Alert.Description>
            )}
          </Alert.Content>
        </Alert>
      )}
    </div>
  )
}
