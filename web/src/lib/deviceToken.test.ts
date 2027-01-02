// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { describe, expect, it } from 'vitest'
import {
  devicePlatformLabel, deviceProfileSummary, deviceTokenBadge, deviceTokenMetaParts, deviceTokenModeLabel,
  deviceTokenPushCurl, needsDevicePlatformHint,
} from './deviceToken'

describe('外部设备令牌脱敏展示工具', () => {
  it('按生效模式返回准确中文标签', () => {
    expect(deviceTokenModeLabel({ mode: 'push_per_account' })).toBe('按号推送 API')
    expect(deviceTokenModeLabel({ mode: 'push_global' })).toBe('全局推送 API')
    expect(deviceTokenModeLabel({ mode: 'dir' })).toBe('外部按号目录')
    expect(deviceTokenModeLabel({ mode: 'file' })).toBe('外部实时文件')
    expect(deviceTokenModeLabel({ mode: 'account_file' })).toBe('账号凭证缓存')
    expect(deviceTokenModeLabel({ mode: 'config' })).toBe('静态配置兜底')
    expect(deviceTokenModeLabel({ mode: 'none' })).toBe('未配置')
  })

  it('区分全局与单账号的就绪、陈旧、未命中与未配置状态胶囊', () => {
    expect(deviceTokenBadge({ ready: true, source: 'push', mode: 'push_global' }, 'global'))
      .toEqual({ label: '已对接就绪', color: 'success' })
    expect(deviceTokenBadge({ ready: true, source: 'push', mode: 'push_per_account' }, 'account'))
      .toEqual({ label: '已附带', color: 'success' })
    expect(deviceTokenBadge({ ready: true, stale: true, source: 'file', mode: 'file' }, 'global'))
      .toEqual({ label: '待更新', color: 'warning' })
    expect(deviceTokenBadge({ ready: true, downgraded: true, source: 'push', mode: 'push_global' }, 'global'))
      .toEqual({ label: '离线降级', color: 'warning' })
    expect(deviceTokenBadge({ ready: false, expired: true, source: 'file', mode: 'file' }, 'global'))
      .toEqual({ label: '已超期停发', color: 'danger' })
    expect(deviceTokenBadge({ ready: false, source: 'file', mode: 'dir' }, 'account'))
      .toEqual({ label: '未命中', color: 'warning' })
    expect(deviceTokenBadge({ ready: false, source: 'none', mode: 'none', hint: '已配置 upstream.device_token_file，但文件不存在' }, 'global'))
      .toEqual({ label: '未就绪', color: 'warning' })
    expect(deviceTokenBadge({ ready: false, source: 'none', mode: 'none' }, 'global'))
      .toEqual({ label: '未配置', color: 'default' })
    expect(deviceTokenBadge({ ready: false, source: 'none', mode: 'none' }, 'account'))
      .toEqual({ label: '未附带', color: 'default' })
  })

  it('拼出脱敏元数据段且不包含任何原始密钥', () => {
    const now = Date.parse('2026-12-27T04:10:00Z')
    const parts = deviceTokenMetaParts({
      source: 'push',
      mode: 'push_per_account',
      ready: true,
      active_accounts: 3,
      token_prefix: 'v3:a1b2c3d4…',
      token_len: 1064,
      updated_at: '2026-12-27T04:08:00Z',
    }, now)
    expect(parts).toEqual(['覆盖 3 个账号', '前缀 v3:a1b2c3d4…（1064 B）', '更新于 2 分钟前'])

    const envelopeParts = deviceTokenMetaParts({
      source: 'push',
      mode: 'push_global',
      ready: false,
      expired: true,
      downgraded: true,
      token_prefix: 'v3:AQAA…',
      token_len: 1120,
      issued_at: '2026-12-27T04:04:00Z',
      updated_at: '2026-12-27T04:09:00Z',
    }, now)
    expect(envelopeParts).toEqual(['前缀 v3:AQAA…（1120 B）', '已超期停发', '离线降级', '签发于 6 分钟前', '更新于 1 分钟前'])
  })

  it('生成带占位符的全局与按号推送 curl 示例', () => {
    const globalCmd = deviceTokenPushCurl('https://gw.example.com/')
    expect(globalCmd).toContain('PUT "https://gw.example.com/panel/api/device_token"')
    expect(globalCmd).toContain('<你的api_key>')
    expect(globalCmd).toContain('<外部设备令牌>')

    const acctCmd = deviceTokenPushCurl('https://gw.example.com', 'u-1/a')
    expect(acctCmd).toContain('PUT "https://gw.example.com/panel/api/accounts/u-1%2Fa/device_token"')
  })

  it('按生效平台与供票声明生成可读设备画像标签，并仅在未声明且默认 macOS 时提示核对', () => {
    expect(devicePlatformLabel({ effective_platform: 'macos' })).toBe('macOS arm64')
    expect(devicePlatformLabel({ effective_platform: 'windows' })).toBe('Windows x64')
    expect(devicePlatformLabel({ platform: 'windows', effective_platform: 'windows' })).toBe('Windows x64（供票声明）')
    expect(devicePlatformLabel({ platform: 'windows', effective_platform: 'windows', arch: 'arm64', device_profile_overridden: true }))
      .toBe('Windows arm64（实机画像覆盖）')
    expect(devicePlatformLabel({ effective_platform: 'macos', arch: 'x64', device_profile_overridden: true }))
      .toBe('macOS x64（实机画像覆盖）')
    expect(devicePlatformLabel({})).toBe('')

    expect(deviceProfileSummary({ device_profile_overridden: false })).toBe('')
    expect(deviceProfileSummary({
      device_profile_overridden: true,
      device_id_prefix: '11223344…',
      device_name: 'MY-PC',
      platform_version: 'windows/11',
      arch: 'x64',
    })).toBe('ID 11223344… · MY-PC · windows/11 · x64')
    expect(deviceProfileSummary({ device_profile_overridden: true })).toBe('已覆盖实机硬件参数')

    const overrideMeta = deviceTokenMetaParts({
      source: 'push',
      mode: 'push_per_account',
      ready: true,
      token_prefix: 'v3:a1b2…',
      token_len: 1024,
      device_profile_overridden: true,
      device_id_prefix: '11223344…',
      device_name: 'MY-PC',
    })
    expect(overrideMeta).toContain('实机画像 ID 11223344… · MY-PC')

    expect(needsDevicePlatformHint({ ready: true, effective_platform: 'macos' })).toBe(true)
    expect(needsDevicePlatformHint({ ready: true, platform: '', effective_platform: '' })).toBe(true)
    expect(needsDevicePlatformHint({ ready: true, platform: 'macos', effective_platform: 'macos' })).toBe(false)
    expect(needsDevicePlatformHint({ ready: true, effective_platform: 'windows' })).toBe(false)
    expect(needsDevicePlatformHint({ ready: false, effective_platform: 'macos' })).toBe(false)
  })
})
