// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 凭证导出：后端按 uid 返回与数据目录 workbuddy-<uid>.json 同形的凭证文档，这里拼成要下载的文件。
// 单个账号 → workbuddy-<uid>.json（一个对象，和数据目录里的文件一模一样）；多个 → 一个数组文件。
// 以上为默认网关格式；Cockpit 格式只保留其 WorkBuddy 导入需要的字段，单个也用数组。
import { post } from './api'

export interface CredentialFile {
  name: string
  text: string
}

const pad = (n: number) => String(n).padStart(2, '0')

/** 本地时间 20261019-1530，批量文件名用 */
export const stamp = (d: Date) => `${d.getFullYear()}${pad(d.getMonth() + 1)}${pad(d.getDate())}-${pad(d.getHours())}${pad(d.getMinutes())}`

export type CredentialFormat = 'gateway' | 'cockpit'

function optionalText(value: unknown) {
  const trimmed = typeof value === 'string' ? value.trim() : ''
  return trimmed || undefined
}

// 只投影导入端识别的字段，不能把代理地址、设备凭证或其他原始数据透传出去。
function cockpitAccount(doc: unknown, index: number) {
  const { auth, account } = (doc ?? {}) as {
    auth?: { accessToken?: unknown; refreshToken?: unknown; domain?: unknown; expiresAt?: unknown }
    account?: { uid?: unknown; nickname?: unknown; enterpriseId?: unknown }
  }
  const uid = optionalText(account?.uid)
  const token = optionalText(auth?.accessToken)
  if (!uid || !token) throw new Error(`第 ${index + 1} 个账号缺少 UID 或访问令牌，未导出文件`)
  // 网关以 Unix 秒保存，Cockpit 写给 WorkBuddy 的时间戳用毫秒。
  const seconds = auth?.expiresAt
  const millis = typeof seconds === 'number' && seconds > 0 ? seconds * 1000 : undefined
  return {
    uid,
    nickname: optionalText(account?.nickname),
    enterprise_id: optionalText(account?.enterpriseId),
    access_token: token,
    refresh_token: optionalText(auth?.refreshToken),
    domain: optionalText(auth?.domain),
    expires_at: Number.isSafeInteger(millis) ? millis : undefined,
  }
}

export function credentialFile(docs: unknown[], now: Date, format: CredentialFormat = 'gateway'): CredentialFile {
  if (format === 'cockpit') {
    if (!docs.length) throw new Error('没有可导出的账号')
    return {
      name: `workbuddy-cockpit-${stamp(now)}-${docs.length}.json`,
      text: JSON.stringify(docs.map(cockpitAccount), null, 2) + '\n',
    }
  }
  if (docs.length === 1) {
    const uid = (docs[0] as { account?: { uid?: string } }).account?.uid || 'account'
    return { name: `workbuddy-${uid}.json`, text: JSON.stringify(docs[0], null, 2) + '\n' }
  }
  return { name: `workbuddy-accounts-${stamp(now)}-${docs.length}.json`, text: JSON.stringify(docs, null, 2) + '\n' }
}

/** 把一段文本存成文件下载（凭证、代理导出共用） */
export function download({ name, text }: CredentialFile, type = 'application/json') {
  const url = URL.createObjectURL(new Blob([text], { type }))
  const a = document.createElement('a')
  a.href = url
  a.download = name
  document.body.appendChild(a)
  a.click()
  a.remove()
  // 立刻 revoke 个别浏览器会来不及开始下载
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

/** 导出这些账号的凭证并触发下载，返回导出的账号数 */
export async function exportCredentials(uids: string[], format: CredentialFormat = 'gateway'): Promise<number> {
  const { accounts } = await post<{ accounts: unknown[] }>('accounts/export', { uids })
  download(credentialFile(accounts, new Date(), format))
  return accounts.length
}
