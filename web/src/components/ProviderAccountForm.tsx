// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { useCallback, useEffect, useRef, useState } from 'react'
import { ArrowUpRightFromSquare, Copy } from '@gravity-ui/icons'
import { Button, Description, Input, Label, ListBox, Select, Tabs, TextArea, TextField, toast, Typography } from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { encode } from 'uqr'
import { errorMessage, post } from '../lib/api'
import { normalizeRaccoonCredentialInput, normalizeTraeDeviceIdInput, supportsProviderCheckin } from '../lib/accounts'
import { copyText } from '../lib/clipboard'
import { toastError } from '../lib/hooks'
import { qk, useProxies } from '../lib/queries'
import { targetName } from '../lib/targets'
import type { RaccoonRewardStatus } from '../lib/types'
import { BusyButton } from './Feedback'

interface Login {
  state: string
  url: string
  target: string
  mode?: string
  pending: boolean
  account_id?: string
  local_callback?: boolean
  desktop_reward?: RaccoonRewardStatus
}

function LoginQrSvg({ text }: { text: string }) {
  const { data } = encode(text, { border: 4 })
  const n = data.length
  let d = ''
  data.forEach((row, y) => row.forEach((on, x) => { if (on) d += `M${x} ${y}h1v1h-1z` }))
  return (
    <svg viewBox={`0 0 ${n} ${n}`} width={176} height={176} shapeRendering="crispEdges" role="img" aria-label="微信扫码登录二维码" className="rounded-md bg-white">
      <path d={d} fill="#000" />
    </svg>
  )
}

/** 顶栏添加账号弹窗中的授权、凭证导入表单；切换目标时由父组件重置。 */
export function ProviderAccountForm({ target }: { target: string }) {
  const qc = useQueryClient()
  const proxyView = useProxies().data?.view
  const proxies = proxyView?.proxies ?? []
  const requireBound = !!proxyView?.settings.require_bound
  const [credential, setCredential] = useState('')
  const [name, setName] = useState('')
  const [proxyID, setProxyID] = useState('')
  const [deviceID, setDeviceID] = useState('')
  const [login, setLogin] = useState<Login | null>(null)
  const [callback, setCallback] = useState('')
  const [busy, setBusy] = useState(false)
  const canCheckin = supportsProviderCheckin([target])
  const isRaccoon = target.startsWith('raccoon:')
  const invalidateMutated = useCallback(() => {
    void qc.invalidateQueries({ queryKey: qk.providers })
    void qc.invalidateQueries({ queryKey: qk.models })
    void qc.invalidateQueries({ queryKey: qk.groups })
    void qc.invalidateQueries({ queryKey: qk.proxies })
  }, [qc])
  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true)
    try {
      await fn()
    } catch (e) { toastError(e) } finally { setBusy(false) }
  }
  const importAccount = () => run(async () => {
    const value: unknown = target.startsWith('qoder:') && !credential.trim().startsWith('[') && !credential.trim().startsWith('{') ? { pat: credential.trim() } : JSON.parse(credential)
    const items = Array.isArray(value) ? value : [value]
    if (!items.length) throw new Error('导入文件没有账号')
    let imported = 0
    const errors: string[] = []
    for (const [index, item] of items.entries()) {
      try {
        if (item == null || typeof item !== 'object' || Array.isArray(item)) throw new Error('必须是凭证或导出记录对象')
        const record = item as Record<string, unknown>
        const payload = record.credential
          ? record
          : { target, name, proxy_id: proxyID, credential: isRaccoon ? normalizeRaccoonCredentialInput(record) : record }
        await post('providers/import', payload)
        imported++
      } catch (e) { errors.push(`第 ${index + 1} 项：${e instanceof Error ? e.message : String(e)}`) }
    }
    if (imported > 0) invalidateMutated()
    if (errors.length) toast.warning(`导入 ${imported} 个通道成功，${errors.length} 项失败`, { description: errors.join('；'), timeout: 8000 })
    else { setCredential(''); toast.success(`已导入 ${imported} 个通道，可在「账号池」查看`) }
  })
  const finishLoginSuccess = useCallback((result: Login) => {
    invalidateMutated()
    setLogin(null)
    setCallback('')
    if (result.desktop_reward?.status === 'granted' && (result.desktop_reward.points ?? 0) > 0) {
      toast.success(`授权成功，已自动领取桌面端登录奖励 +${result.desktop_reward.points} 积分`)
    } else {
      toast.success('授权成功，账号已保存')
    }
  }, [invalidateMutated])
  const completingRef = useRef(false)
  const complete = () => run(async () => {
    if (!login || completingRef.current) return
    completingRef.current = true
    try {
      const result = await post<Login>('providers/login/complete', { state: login.state, callback })
      if (result.pending) {
        toast.info(login.mode === 'qr' ? '等待微信扫码确认中，请完成确认后再检查' : '授权尚未完成，请在浏览器完成后再检查')
      } else {
        finishLoginSuccess(result)
      }
    } finally {
      completingRef.current = false
    }
  })
  useEffect(() => {
    if (!login || login.mode !== 'qr' || !login.pending) return
    let stopped = false
    const timer = window.setInterval(() => {
      if (stopped || completingRef.current) return
      completingRef.current = true
      void post<Login>('providers/login/complete', { state: login.state, callback: '' })
        .then((result) => {
          if (stopped || result.pending) return
          finishLoginSuccess(result)
        })
        .catch((e) => {
          if (stopped) return
          const msg = errorMessage(e)
          // 仅在会话明确取消、过期或不存在时清空二维码，临时网络/代理抖动保留二维码以便自动续轮询或手动重试。
          if (msg.includes('已取消') || msg.includes('已过期') || msg.includes('不存在')) {
            setLogin(null)
            toastError(e)
          }
        })
        .finally(() => {
          completingRef.current = false
        })
    }, 2500)
    return () => {
      stopped = true
      window.clearInterval(timer)
    }
  }, [login, finishLoginSuccess])
  const defaultProxyLabel = requireBound ? '默认线路（开着「只许走号的代理」，须选一个代理）' : '默认线路'
  const proxyPicker = (
    <Select value={proxyID || 'default'} onChange={(v) => { if (v != null) setProxyID(v === 'default' ? '' : String(v)) }}>
      <Label>账号出站代理（登录后保留）</Label>
      <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
      <Select.Popover>
        <ListBox>
          <ListBox.Item id="default" textValue={defaultProxyLabel} isDisabled={requireBound}>
            {defaultProxyLabel}<ListBox.ItemIndicator />
          </ListBox.Item>
          {proxies.map((p) => (
            <ListBox.Item key={p.id} id={p.id} textValue={p.name}>{p.name}<ListBox.ItemIndicator /></ListBox.Item>
          ))}
        </ListBox>
      </Select.Popover>
      {requireBound && !proxyID && (
        <Description className="text-warning">
          {proxies.length ? '当前开启了「只许走号的代理」，请选择一个出站代理。' : '当前开启了「只许走号的代理」，且代理池暂无代理，请先到代理页添加。'}
        </Description>
      )}
    </Select>
  )
  return (
    <Tabs>
      <Tabs.ListContainer><Tabs.List aria-label="添加方式">
        <Tabs.Tab id="login">浏览器登录<Tabs.Indicator /></Tabs.Tab>
        <Tabs.Tab id="import">导入凭证<Tabs.Indicator /></Tabs.Tab>
      </Tabs.List></Tabs.ListContainer>
      <Tabs.Panel id="login" className="pt-4">
        <div className="flex flex-col gap-4">
          {proxyPicker}
          {canCheckin && (
            <TextField value={deviceID} onChange={(v) => setDeviceID(v.includes('iCubeAuthInfo://icube-dc:') ? normalizeTraeDeviceIdInput(v) : v)}>
              <Label>Trae 设备 ID（did，可选）</Label>
              <Input placeholder="留空自动生成；签到需官方客户端 15～16 位数字 did" />
              <Description>可粘贴本地 Trae CN 客户端 User/globalStorage/storage.json 中的 iCubeAuthInfo://icube-dc:&lt;did&gt; 或整份文件内容；每台设备每日限签 1 个账号。</Description>
            </TextField>
          )}
          <div className="flex flex-wrap gap-2">
            <BusyButton busy={busy} isDisabled={requireBound && !proxyID} onPress={() => void run(async () => { setLogin(await post<Login>('providers/login', { target, proxy_id: proxyID, device_id: canCheckin ? normalizeTraeDeviceIdInput(deviceID).trim() : '', mode: isRaccoon ? 'loopback' : '' })); setCallback('') })}>网页授权登录</BusyButton>
            {isRaccoon && (
              <BusyButton busy={busy} variant="secondary" isDisabled={requireBound && !proxyID} onPress={() => void run(async () => { setLogin(await post<Login>('providers/login', { target, proxy_id: proxyID, mode: 'qr' })); setCallback('') })}>微信扫码登录</BusyButton>
            )}
          </div>
          {login && <div className="flex flex-col gap-3 rounded-lg border border-separator p-3">
            {login.mode === 'qr' ? (
              <>
                <p className="text-sm">使用微信扫描下方二维码完成 {targetName(login.target)} 登录（自动轮询状态）：</p>
                <div className="flex justify-center py-1"><LoginQrSvg text={login.url} /></div>
                <Typography.Code className="select-all break-all rounded-xl bg-surface-secondary px-3 py-2 text-xs text-accent">{login.url}</Typography.Code>
                <div className="flex flex-wrap gap-2">
                  <BusyButton busy={busy} onPress={() => void complete()}>检查扫码状态</BusyButton>
                  <Button variant="secondary" onPress={() => void copyText(login.url).then(() => toast.success('链接已复制'), () => toast.danger('复制失败，请手动选择复制'))}>
                    <Copy />复制链接
                  </Button>
                </div>
              </>
            ) : (
              <>
                <p className="text-sm">在浏览器打开 {targetName(login.target)} 官方授权页并完成登录：</p>
                <Typography.Code className="select-all break-all rounded-xl bg-surface-secondary px-3 py-2.5 text-xs text-accent">{login.url}</Typography.Code>
                <div className="flex flex-wrap gap-2">
                  <Button variant="primary" onPress={() => window.open(login.url, '_blank', 'noopener')}>
                    <ArrowUpRightFromSquare />打开官方授权页
                  </Button>
                  <Button variant="secondary" onPress={() => void copyText(login.url).then(() => toast.success('链接已复制'), () => toast.danger('复制失败，请手动选择复制'))}>
                    <Copy />复制链接
                  </Button>
                </div>
                {!login.target.startsWith('qoder:') && <TextField value={callback} onChange={setCallback}><Label>完成授权后的回调地址</Label><TextArea rows={3} placeholder={login.target.startsWith('raccoon:') ? '复制浏览器地址栏中的完整 127.0.0.1:<端口>/auth/callback 地址' : '复制浏览器地址栏中的完整 127.0.0.1:1024/authorize 地址'} /><p className="text-xs text-muted">直接在本机运行可自动接收回调。容器或远程部署时，若回调页面无法打开，复制地址栏的完整地址粘贴到这里，再点击检查。</p></TextField>}
                <BusyButton busy={busy} isDisabled={!login.target.startsWith('qoder:') && !callback.trim() && !login.local_callback} onPress={() => void complete()}>检查并保存授权</BusyButton>
              </>
            )}
            {login.target.startsWith('raccoon:') && (
              <p className="text-xs text-muted">授权完成后将自动绑定可信设备并领取首次桌面端登录奖励（+3000 积分，已领过的号自动跳过）；移动端奖励可在账号池卡片手动领取。</p>
            )}
          </div>}
        </div>
      </Tabs.Panel>
      <Tabs.Panel id="import" className="pt-4">
        <div className="flex flex-col gap-4">
          <TextField value={name} onChange={setName}><Label>备注名称（导入时使用）</Label><Input /></TextField>
          {proxyPicker}
          <TextField value={credential} onChange={setCredential}><Label>{target.startsWith('qoder:') ? 'Qoder PAT 或完整凭证 JSON' : isRaccoon ? '商汤小浣熊凭证 JSON（兼容官方 auth.json）' : 'Trae 完整凭证 JSON'}</Label><TextArea rows={4} placeholder={target.startsWith('qoder:') ? '粘贴 PAT' : isRaccoon ? '{"access_token":"…","refresh_token":"…","device_id":"…"}' : '{"access_token":"…","refresh_token":"…","uid":"…","expires_at":…,"device_id":"…","machine_id":"…","device_key":"…"}'} /></TextField>
          <BusyButton busy={busy} isDisabled={!credential.trim()} onPress={() => void importAccount()}>导入账号</BusyButton>
          <p className="text-xs text-muted">支持粘贴本面板导出的 JSON 数组，按文件中的产品与地区逐项导入；失败项会单独报告。相同地区和 UID 合并为同一账号，已有设置保留。Trae 两个通道分别添加，TraeWork 首期仅提供文本对话。</p>
        </div>
      </Tabs.Panel>
    </Tabs>
  )
}
