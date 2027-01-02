// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 外部设备令牌（X-Device-Token）的脱敏展示辅助：供配置页状态卡、添加账号弹窗与账号详情抽屉共用。
import { ago, dateTime, isZeroTime, timeMs } from './format'
import type { DeviceTokenStatus } from './types'

/** 外部设备令牌接入文档地址 */
export const DEVICE_TOKEN_DOC_URL = 'https://github.com/yreidev/workbuddy2api-panel/blob/main/docs/device-token.md'

/** 返回当前生效来源模式的人类可读中文标签 */
export function deviceTokenModeLabel(d: Pick<DeviceTokenStatus, 'mode'>): string {
  switch (d.mode) {
    case 'push_per_account':
      return '按号推送 API'
    case 'push_global':
      return '全局推送 API'
    case 'dir':
      return '外部按号目录'
    case 'file':
      return '外部实时文件'
    case 'account_file':
      return '账号凭证缓存'
    case 'config':
      return '静态配置兜底'
    default:
      return '未配置'
  }
}

export interface DeviceTokenBadge {
  label: string
  color: 'success' | 'warning' | 'danger' | 'default'
}

/** 计算对接状态胶囊文案与语义色（scope='account' 用于单账号详情，'global' 用于全局配置） */
export function deviceTokenBadge(
  d: Pick<DeviceTokenStatus, 'ready' | 'stale' | 'expired' | 'downgraded' | 'mode' | 'source' | 'hint'>,
  scope: 'global' | 'account' = 'global',
): DeviceTokenBadge {
  if (d.ready) {
    if (d.downgraded) return { label: '离线降级', color: 'warning' }
    if (d.stale) return { label: '待更新', color: 'warning' }
    return { label: scope === 'account' ? '已附带' : '已对接就绪', color: 'success' }
  }
  if (d.expired) {
    return { label: '已超期停发', color: 'danger' }
  }
  const hasConfiguredMissing = d.source !== 'none' || (d.mode && d.mode !== 'none') ||
    (!!d.hint && d.hint.includes('已配置'))
  if (hasConfiguredMissing) {
    return { label: scope === 'account' ? '未命中' : '未就绪', color: 'warning' }
  }
  return { label: scope === 'account' ? '未附带' : '未配置', color: 'default' }
}

/** 返回设备画像平台的人类可读标签（含外部实机画像覆盖或平台声明） */
export function devicePlatformLabel(
  d: Pick<DeviceTokenStatus, 'platform' | 'effective_platform' | 'device_profile_overridden' | 'arch'>,
): string {
  const eff = d.effective_platform || d.platform
  const arch = d.arch || (eff === 'windows' ? 'x64' : eff === 'macos' ? 'arm64' : '')
  const base = eff === 'windows' ? `Windows ${arch}` : eff === 'macos' ? `macOS ${arch}` : ''
  if (!base) return ''
  if (d.device_profile_overridden) return `${base}（实机画像覆盖）`
  return d.platform ? `${base}（供票声明）` : base
}

/** 拼出脱敏后的实机设备画像覆盖摘要（不暴露完整 device_id） */
export function deviceProfileSummary(
  d: Pick<DeviceTokenStatus, 'device_profile_overridden' | 'device_id_prefix' | 'device_name' | 'platform_version' | 'arch'>,
): string {
  if (!d.device_profile_overridden) return ''
  const parts: string[] = []
  if (d.device_id_prefix) parts.push(`ID ${d.device_id_prefix}`)
  if (d.device_name) parts.push(d.device_name)
  if (d.platform_version) parts.push(d.platform_version)
  if (d.arch) parts.push(d.arch)
  return parts.join(' · ') || '已覆盖实机硬件参数'
}

/** 判断是否需要提醒 Windows / Wine 供票用户核对设备画像（已对接、令牌未声明 platform 且当前仍走 macOS 默认画像） */
export function needsDevicePlatformHint(
  d: Pick<DeviceTokenStatus, 'ready' | 'platform' | 'effective_platform'>,
): boolean {
  return !!d.ready && !d.platform && (!d.effective_platform || d.effective_platform === 'macos')
}

/** 拼出脱敏元数据段：覆盖账号数、前缀、字节长度、实机画像覆盖、超期/降级态、签发/更新时间与 TTL 过期时间 */
export function deviceTokenMetaParts(d: DeviceTokenStatus, now = Date.now()): string[] {
  const parts: string[] = []
  if (d.active_accounts) parts.push(`覆盖 ${d.active_accounts} 个账号`)
  if (d.token_prefix) {
    parts.push(`前缀 ${d.token_prefix}${d.token_len ? `（${d.token_len} B）` : ''}`)
  } else if (d.token_len) {
    parts.push(`${d.token_len} B`)
  }
  const profileSummary = deviceProfileSummary(d)
  if (profileSummary) parts.push(`实机画像 ${profileSummary}`)
  if (d.expired) parts.push('已超期停发')
  if (d.downgraded) parts.push('离线降级')
  if (!isZeroTime(d.issued_at)) parts.push(`签发于 ${ago(d.issued_at, now)}`)
  if (!isZeroTime(d.updated_at)) parts.push(`更新于 ${ago(d.updated_at, now)}`)
  const expMs = timeMs(d.expires_at)
  if (expMs != null) parts.push(`到期 ${dateTime(expMs)}`)
  return parts
}

/** 生成不含明文密钥的外部推送示例 curl 命令（使用占位符，方便外部供票脚本直接对照接入） */
export function deviceTokenPushCurl(origin: string, uid?: string): string {
  const base = origin.replace(/\/+$/, '') || 'http://127.0.0.1:7863'
  const path = uid
    ? `/panel/api/accounts/${encodeURIComponent(uid)}/device_token`
    : '/panel/api/device_token'
  return [
    `curl -fsS -X PUT "${base}${path}" \\`,
    '  -H "Authorization: Bearer <你的api_key>" \\',
    '  -H "Content-Type: application/json" \\',
    '  -d \'{"token":"<外部设备令牌>","ttl_seconds":600}\'',
  ].join('\n')
}
