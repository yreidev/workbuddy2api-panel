// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 单个账号的运维动作（签到 / 刷新余额 / 查看任务 / 测活 / 解冻 / 暂停与恢复选号 / 禁用 / 移除），账号表、手机卡片、详情抽屉共用。
import { useCallback, useState } from 'react'
import { toast } from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { accountName, checkinNotice, creditsText, type CheckinResp } from '../../lib/accounts'
import { acct, post } from '../../lib/api'
import { toastError } from '../../lib/hooks'
import { qk } from '../../lib/queries'
import type { Account } from '../../lib/types'
import { useConfirm } from '../../components/useConfirm'

export type AccountAction = 'checkin' | 'balance' | 'tasks' | 'liveness' | 'relogin' | 'revive' | 'pause' | 'resume' | 'disable' | 'remove'

/** openTasks、openLiveness、openRelogin 打开任务、测活、重新登录弹窗（三个弹窗由账号页统一管） */
export function useAccountActions(
  openTasks: (uid: string) => void,
  openLiveness: (uid: string) => void,
  openRelogin: (uid: string) => void,
) {
  const qc = useQueryClient()
  const [busy, setBusy] = useState<string | null>(null)
  const [confirmEl, ask] = useConfirm()

  const exec = useCallback(async (uid: string, action: Exclude<AccountAction, 'tasks' | 'liveness' | 'relogin'>, enterprise = false) => {
    setBusy(uid + ':' + action)
    try {
      if (action === 'checkin') {
        const r = await post<CheckinResp>(acct(uid, 'checkin'))
        const notice = checkinNotice(r)
        toast[notice.level](notice.text)
      } else if (action === 'balance') {
        const r = await post<Pick<Account, 'credits' | 'credits_total'>>(acct(uid, 'balance'))
        toast.success((enterprise ? '额度已更新：' : '余额已更新：') + creditsText(r.credits, r.credits_total))
      } else if (action === 'revive') {
        await post(acct(uid, 'revive'))
        toast.success('已解冻')
      } else if (action === 'pause') {
        await post(acct(uid, 'pause'))
        toast.success(enterprise ? '已暂停选号（保活照常）' : '已暂停选号（签到 / 保活照常）')
      } else if (action === 'resume') {
        await post(acct(uid, 'resume'))
        toast.success('已恢复选号')
      } else if (action === 'disable') {
        await post(acct(uid, 'disable'))
        toast.success('已禁用')
      } else {
        const r = await post<{ file_error?: string }>(acct(uid, 'remove'))
        toast.success(r.file_error ? '已移除（凭证文件删除失败：' + r.file_error + '）' : '已移除')
      }
    } catch (e) {
      toastError(e)
    } finally {
      setBusy(null)
      void qc.invalidateQueries({ queryKey: qk.overview })
      if (action === 'revive') void qc.invalidateQueries({ queryKey: qk.packages, refetchType: 'none' })
    }
  }, [qc])

  const run = useCallback((a: Account, action: AccountAction) => {
    if (action === 'tasks') return openTasks(a.uid)
    if (action === 'liveness') return openLiveness(a.uid)
    if (action === 'relogin') return openRelogin(a.uid)
    if (action === 'remove') {
      return ask({
        title: '移除账号「' + accountName(a) + '」？',
        body: '移除账号将删除池状态与 auths/ 下的凭证文件，且不可恢复。',
        confirmLabel: '移除',
        onConfirm: () => void exec(a.uid, 'remove'),
      })
    }
    if (action === 'disable') {
      return ask({
        title: '禁用账号「' + accountName(a) + '」？',
        body: '禁用后该账号不再参与选号（保号任务默认也跳过），需手动解冻才能恢复。若只是想临时让位、仍要保号，请改用「暂停选号」。',
        confirmLabel: '禁用',
        onConfirm: () => void exec(a.uid, 'disable'),
      })
    }
    void exec(a.uid, action, !!a.enterprise)
  }, [ask, exec, openTasks, openLiveness, openRelogin])

  return { busy, run, confirmEl }
}
