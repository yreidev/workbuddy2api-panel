// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

export const TARGETS = [
  { id: 'workbuddy:cn', name: 'WorkBuddy 国内' },
  { id: 'workbuddy:global', name: 'WorkBuddy 国际' },
  { id: 'traework:cn', name: 'TraeWork 国内' },
  { id: 'traecode:cn', name: 'Trae Code 国内' },
  { id: 'qoder:cn', name: 'Qoder 国内' },
  { id: 'qoder:global', name: 'Qoder 国际' },
  { id: 'raccoon:cn', name: '商汤小浣熊 国内' },
]
export const WORKBUDDY_TARGETS = ['workbuddy:cn', 'workbuddy:global']

/** 与后端 targets.Parse 一致，旧 cn/global 前缀始终属于 WorkBuddy。 */
export function parseModelTarget(id: string) {
  const target = TARGETS.find((t) => id.startsWith(t.id + ':'))?.id
    ?? (id.startsWith('cn:') ? 'workbuddy:cn' : id.startsWith('global:') ? 'workbuddy:global' : '')
  const prefix = target.startsWith('workbuddy:') && !id.startsWith('workbuddy:') ? target.slice(10) : target
  return { target, product: target.split(':')[0], region: target.split(':')[1] ?? '', native: target ? id.slice(prefix.length + 1) : id }
}

export const targetName = (target: string) => TARGETS.find((t) => t.id === target)?.name ?? target

/** 与后端 targets.Public 一致：WorkBuddy 用 cn:/global: 短前缀，其他平台用完整 target: 前缀 */
export function publicModelId(target: string, native: string): string {
  if (WORKBUDDY_TARGETS.includes(target)) {
    return target.slice('workbuddy:'.length) + ':' + native
  }
  return target + ':' + native
}

/** 与后端 targets.ParseFold 一致：不区分大小写识别已注册渠道前缀，保留原生模型名的原始大小写 */
export function parseModelTargetFold(id: string) {
  const lower = id.toLowerCase()
  const target = TARGETS.find((t) => lower.startsWith(t.id + ':'))?.id
    ?? (lower.startsWith('cn:') ? 'workbuddy:cn' : lower.startsWith('global:') ? 'workbuddy:global' : '')
  const prefixLen = target.startsWith('workbuddy:') && !lower.startsWith('workbuddy:') ? target.length - 10 : target.length
  return {
    target,
    product: target.split(':')[0],
    region: target.split(':')[1] ?? '',
    native: target ? id.slice(prefixLen + 1) : id,
  }
}
