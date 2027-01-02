// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 配置页「上游与高级」的外部设备令牌（X-Device-Token）对接状态与自检卡片：
// 展示脱敏来源、前缀、字节长度、覆盖账号数、最近更新与过期时间，支持立即重读检查、清空内存推送与复制推送示例。
import { useState } from 'react'
import { ArrowUpRightFromSquare, ArrowsRotateRight, Copy, TrashBin } from '@gravity-ui/icons'
import { Alert, Button, Card, Chip, Link, Skeleton, toast } from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { del, errorMessage, post } from '../../lib/api'
import { copyText } from '../../lib/clipboard'
import {
  DEVICE_TOKEN_DOC_URL, devicePlatformLabel, deviceProfileSummary, deviceTokenBadge,
  deviceTokenModeLabel, deviceTokenPushCurl, needsDevicePlatformHint,
} from '../../lib/deviceToken'
import { ago, dateTime, isZeroTime, timeMs } from '../../lib/format'
import { toastError } from '../../lib/hooks'
import { qk, useDeviceToken } from '../../lib/queries'
import type { DeviceTokenRefreshResp } from '../../lib/types'
import { useConfirm } from '../../components/useConfirm'

export function DeviceTokenCard({ active }: { active: boolean }) {
  const qc = useQueryClient()
  const { data, isLoading, isError, error, refetch } = useDeviceToken(active)
  const [refreshing, setRefreshing] = useState(false)
  const [clearing, setClearing] = useState(false)
  const [confirmEl, ask] = useConfirm()

  const refresh = async () => {
    setRefreshing(true)
    try {
      const res = await post<DeviceTokenRefreshResp>('device_token/refresh', {})
      if (res.status) qc.setQueryData(qk.deviceToken, res.status)
      void qc.invalidateQueries({ queryKey: ['account_device_token'] })
      if (res.ok && res.status?.ready) {
        toast.success(`外部设备令牌已就绪（${deviceTokenModeLabel(res.status)}）`)
      } else {
        toast.info(res.status?.hint || '当前未检测到可用的外部设备令牌')
      }
    } catch (e) {
      toastError(e, '检查失败：')
    } finally {
      setRefreshing(false)
    }
  }

  const clearPushed = async () => {
    setClearing(true)
    try {
      const res = await del<DeviceTokenRefreshResp>('device_token?all=1')
      if (res.status) qc.setQueryData(qk.deviceToken, res.status)
      void qc.invalidateQueries({ queryKey: ['account_device_token'] })
      toast.success('已清空内存中的推送令牌')
    } catch (e) {
      toastError(e, '清空失败：')
    } finally {
      setClearing(false)
    }
  }

  const copyCurl = () => {
    const origin = typeof window !== 'undefined' ? window.location.origin : 'http://127.0.0.1:7863'
    void copyText(deviceTokenPushCurl(origin)).then(
      () => toast.success('已复制推送示例命令（请替换 <你的api_key> 与令牌值）'),
      () => toast.danger('复制失败，请查看接入文档'),
    )
  }

  const badge = data ? deviceTokenBadge(data, 'global') : null
  const platformText = data ? devicePlatformLabel(data) : ''
  const profileSummary = data ? deviceProfileSummary(data) : ''
  const showPlatformHint = data ? needsDevicePlatformHint(data) : false
  const issuedMs = timeMs(data?.issued_at)
  const updatedMs = timeMs(data?.updated_at)
  const expiresMs = timeMs(data?.expires_at)
  const canClearPush = data?.source === 'push'

  return (
    <Card className="gap-4">
      <Card.Header className="flex flex-row flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <Card.Title>外部设备令牌（X-Device-Token）对接状态</Card.Title>
          {badge && <Chip size="sm" variant="soft" color={badge.color}>{badge.label}</Chip>}
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <Button size="sm" variant="secondary" isPending={refreshing} onPress={() => void refresh()}>
            <ArrowsRotateRight />立即检查
          </Button>
          {canClearPush && (
            <Button
              size="sm"
              variant="danger-soft"
              isPending={clearing}
              onPress={() => ask({
                title: '清空内存中的推送令牌？',
                body: '将同时清除通过面板 API 推送的全局与按号设备令牌（仅清除内存态，不影响文件或静态配置）。',
                confirmLabel: '清空',
                onConfirm: () => void clearPushed(),
              })}
            >
              <TrashBin />清空推送
            </Button>
          )}
        </div>
      </Card.Header>

      <Card.Content className="flex flex-col gap-3">
        {isLoading && !data ? (
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <Skeleton className="h-11 rounded-xl" />
            <Skeleton className="h-11 rounded-xl" />
            <Skeleton className="h-11 rounded-xl" />
            <Skeleton className="h-11 rounded-xl" />
          </div>
        ) : isError && !data ? (
          <Alert status="warning">
            <Alert.Indicator />
            <Alert.Content>
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0 flex-1">
                  <Alert.Title>无法读取设备令牌状态</Alert.Title>
                  <Alert.Description className="break-words text-xs">{errorMessage(error)}</Alert.Description>
                </div>
                <Button size="sm" variant="secondary" className="shrink-0" onPress={() => void refetch()}>重试</Button>
              </div>
            </Alert.Content>
          </Alert>
        ) : data ? (
          <>
            <dl className="grid gap-x-5 gap-y-3 text-sm sm:grid-cols-2 lg:grid-cols-4">
              <div className="flex flex-col gap-0.5">
                <dt className="text-xs text-muted">生效模式</dt>
                <dd className="font-medium">{deviceTokenModeLabel(data)}</dd>
              </div>
              <div className="flex flex-col gap-0.5">
                <dt className="text-xs text-muted">脱敏指纹 / 长度</dt>
                <dd className="truncate font-mono text-xs sm:text-sm">
                  {data.token_prefix
                    ? `${data.token_prefix}${data.token_len ? ` · ${data.token_len} B` : ''}`
                    : '—'}
                </dd>
              </div>
              <div className="flex flex-col gap-0.5">
                <dt className="text-xs text-muted">最近更新</dt>
                <dd className="tabular-nums">
                  {updatedMs != null && !isZeroTime(data.updated_at) ? (
                    <>
                      <span>{ago(data.updated_at)}</span>
                      <span className="ml-1.5 text-xs text-muted">{dateTime(updatedMs)}</span>
                    </>
                  ) : '—'}
                  {issuedMs != null && !isZeroTime(data.issued_at) && (
                    <div className="mt-0.5 text-xs text-muted">
                      签发于 {ago(data.issued_at)}（{dateTime(issuedMs)}）
                    </div>
                  )}
                </dd>
              </div>
              <div className="flex flex-col gap-0.5">
                <dt className="text-xs text-muted">
                  {data.active_accounts ? '覆盖账号数' : expiresMs != null ? 'TTL 到期时间' : '作用域'}
                </dt>
                <dd className="tabular-nums">
                  {data.active_accounts
                    ? `${data.active_accounts} 个账号`
                    : expiresMs != null
                      ? dateTime(expiresMs)
                      : data.ready
                        ? (data.mode === 'push_global' || data.mode === 'file' || data.mode === 'config' ? '国内版桌面端请求（国际版不混发）' : '按号独立匹配')
                        : '未启用（默认省略该头）'}
                </dd>
              </div>
            </dl>

            {(platformText || profileSummary) && (
              <div className="flex flex-col gap-1 text-xs text-muted">
                {platformText && (
                  <p>
                    当前出站设备画像：<span className="font-medium text-foreground">{platformText}</span>
                    {profileSummary && (
                      <span className="ml-2 font-mono text-muted">{profileSummary}</span>
                    )}
                  </p>
                )}
                {showPlatformHint && (
                  <p>
                    若外部供票来自 Windows 或 Linux Wine，请在下方「出站请求 → 默认出站设备画像」切为 Windows x64，或在推送请求（JSON <span className="font-mono">platform</span> / 请求头 <span className="font-mono">X-Device-Platform</span>）与 JSON 令牌文件中声明 <span className="font-mono">"platform": "windows"</span>，亦可一并附带实机 <span className="font-mono">device_id</span> / <span className="font-mono">device_name</span> / <span className="font-mono">platform_version</span> 等覆盖字段。
                  </p>
                )}
              </div>
            )}

            {data.ready && data.downgraded && (
              <Alert status="warning">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>外部令牌处于离线降级态</Alert.Title>
                  <Alert.Description className="text-xs">
                    检测到 v3 令牌外层首字节为离线降级标记（0x01），通常表示供票端当时无法连接图灵服务；建议检查供票机网络后重新采票。
                  </Alert.Description>
                </Alert.Content>
              </Alert>
            )}

            {data.ready && data.stale && (
              <Alert status="warning">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>令牌已超过 5 分钟未更新或签发超时</Alert.Title>
                  <Alert.Description className="text-xs">
                    当前外部令牌可能已失效（即使文件或推送刚重新写入，v3 令牌自身签发时刻超过 5 分钟也会触发提醒）；请检查供票端刷新逻辑后点右上角「立即检查」。
                  </Alert.Description>
                </Alert.Content>
              </Alert>
            )}

            {data.hint && (
              <Alert status={data.expired ? 'danger' : data.hint.includes('设备隔离') ? 'warning' : data.ready ? 'accent' : badge?.color === 'warning' ? 'warning' : 'accent'}>
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Description className="break-words text-xs">{data.hint}</Alert.Description>
                </Alert.Content>
              </Alert>
            )}

            {data.active_accounts && expiresMs != null ? (
              <p className="text-xs text-muted">最新一条按号推送 TTL 到期时间：{dateTime(expiresMs)}</p>
            ) : null}
          </>
        ) : null}
      </Card.Content>

      <Card.Footer className="flex flex-wrap items-center justify-between gap-2 border-t border-separator pt-3 text-xs text-muted">
        <span>网关不内置闭源组件、绝不回显令牌原文；单账号是否命中可在「账号池 → 点击账号详情」核对。</span>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" onPress={copyCurl}>
            <Copy />复制推送 curl
          </Button>
          <Link
            href={DEVICE_TOKEN_DOC_URL}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center gap-1 text-xs font-medium text-accent hover:underline"
          >
            接入文档<ArrowUpRightFromSquare className="size-3" />
          </Link>
        </div>
      </Card.Footer>
      {confirmEl}
    </Card>
  )
}
