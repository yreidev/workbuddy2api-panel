// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 限流时用积分（config.json 的 models.paid_on_rate_limit）：模型级限流（6004 等）后
// 自动给模型名加 -paid 后缀再试一次（cn:deepseek-v4.1-flash → cn:deepseek-v4.1-flash-paid），
// 消耗账号积分继续使用该模型；国内版与国际版同一规则。默认关闭，热生效。
import { useState } from 'react'
import { Switch, toast } from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { post } from '../../lib/api'
import { toastError } from '../../lib/hooks'
import { paidOnRateLimitFromConfig } from '../../lib/models'
import { qk, useConfig } from '../../lib/queries'
import type { SaveConfigResp } from '../../lib/types'
import { Loaded } from '../../components/Feedback'
import { InfoTip, Panel } from '../../components/Panel'

export function PaidOnRateLimit() {
  const query = useConfig()
  return (
    <Panel
      title={
        <span className="inline-flex items-center gap-1">
          限流时用积分（-paid）
          <InfoTip label="限流时用积分">
            {'开启后：请求某模型遇到模型级限流（6000–6008 / 14024）时，网关自动给模型名加 -paid 后缀再试一次（如 cn:deepseek-v4.1-flash → cn:deepseek-v4.1-flash-paid），消耗账号积分继续使用该模型。\n国内版与国际版同一规则（cn: / global: 前缀原样保留）。\n只对模型级限流生效；上下文超限、内容拦截等不会触发。\n隐藏模型、渠道禁用与客户端密钥白名单照常按 -paid 名判定（白名单需覆盖，如 deepseek-v4.1-flash*）。\n默认关闭。'}
          </InfoTip>
        </span>
      }
      desc="到达模型级限流时自动用积分继续：给模型名加 -paid 后缀再试一次。"
      contentClassName="flex flex-col gap-3"
    >
      <Loaded query={query} rows={1}>
        {(d) => <PaidOnRateLimitSwitch on={paidOnRateLimitFromConfig(d.config)} />}
      </Loaded>
    </Panel>
  )
}

function PaidOnRateLimitSwitch({ on }: { on: boolean }) {
  const qc = useQueryClient()
  const [saving, setSaving] = useState(false)
  const toggle = async (next: boolean) => {
    if (next === on || saving) return
    setSaving(true)
    try {
      await post<SaveConfigResp>('config', { models: { paid_on_rate_limit: next } })
      toast.success(next ? '已开启：限流时自动用积分继续（-paid）' : '已关闭：限流时用积分')
      await qc.invalidateQueries({ queryKey: qk.config })
    } catch (e) {
      toastError(e, '保存失败：')
    } finally {
      setSaving(false)
    }
  }
  return (
    <Switch isSelected={on} isDisabled={saving} onChange={(v) => void toggle(v)}>
      <Switch.Content>
        <Switch.Control><Switch.Thumb /></Switch.Control>
        限流时用积分
      </Switch.Content>
    </Switch>
  )
}
