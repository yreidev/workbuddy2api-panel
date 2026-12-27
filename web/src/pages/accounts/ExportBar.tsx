// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 凭证导出：账号表多选后的操作（已选 N 个 / 导出凭证 / 绑定代理 / 批量操作 / 取消选择）、勾选框，以及详情抽屉里的单个导出按钮。
// 多选后的批量操作统一由底部悬浮操作栏（FloatingActionBar）承载，滚到任意位置都可直接触发。
import { useState, type ReactNode } from 'react'
import { Button, Checkbox, Description, Label, Radio, RadioGroup } from '@heroui/react'
import { Confirm } from '../../components/Feedback'
import type { CredentialFormat } from '../../lib/credentials'
import type { Account } from '../../lib/types'
import { BatchMenu } from './BatchMenu'
import { useExportCredentials } from './useExportCredentials'

/** 详情抽屉里导出单个账号 */
export function ExportOneButton({ uid }: { uid: string }) {
  return <ExportButton uids={[uid]} variant="ghost" />
}

function ExportButton({ uids, variant }: { uids: string[]; variant: 'ghost' | 'secondary' }) {
  const { busy, run } = useExportCredentials()
  const [format, setFormat] = useState<CredentialFormat | null>(null)
  return (
    <>
      <Button size="sm" variant={variant} isPending={busy} isDisabled={!uids.length} onPress={() => setFormat('gateway')}>导出凭证</Button>
      <Confirm
        open={format !== null}
        onClose={() => setFormat(null)}
        title={`导出 ${uids.length} 个账号的凭证？`}
        body={
          <>
            <RadioGroup value={format ?? 'gateway'} onChange={(v) => setFormat(v as CredentialFormat)}>
              <Label>文件格式</Label>
              <Radio value="gateway">
                <Radio.Content><Radio.Control><Radio.Indicator /></Radio.Control>网关备份（原格式）</Radio.Content>
                <Description>保留设备凭证和代理配置，可能包含代理密码。</Description>
              </Radio>
              <Radio value="cockpit">
                <Radio.Content><Radio.Control><Radio.Indicator /></Radio.Control>Cockpit（WorkBuddy）</Radio.Content>
                <Description>合为一个 JSON 数组文件，不含设备凭证和代理配置。</Description>
              </Radio>
            </RadioGroup>
            <p className="mt-3">文件含可直接登录的明文凭证，请妥善保管，不要发给别人。</p>
          </>
        }
        confirmLabel="确认导出"
        danger={false}
        onConfirm={() => { if (format) void run(uids, format) }}
      />
    </>
  )
}

export function SelectionCheckbox({ label, isSelected, isIndeterminate, onChange, children }: {
  label: string
  isSelected: boolean
  isIndeterminate?: boolean
  onChange: (v: boolean) => void
  children?: ReactNode
}) {
  return (
    <Checkbox aria-label={children ? undefined : label} isSelected={isSelected} isIndeterminate={isIndeterminate} onChange={onChange}>
      <Checkbox.Content>
        <Checkbox.Control>
          <Checkbox.Indicator />
        </Checkbox.Control>
        {children}
      </Checkbox.Content>
    </Checkbox>
  )
}

/** 已选并且在当前筛选结果里的 uid 的操作；onBind 打开绑定代理的弹窗（没用代理池时不给）；nameOf 给批量操作的结果提示用 */
export function ExportActions({ selected, selectedAccounts, onClear, onBind, nameOf }: { selected: string[]; selectedAccounts?: readonly Account[]; onClear: () => void; onBind?: () => void; nameOf: (uid: string) => string }) {
  return (
    <>
      <span className="text-sm text-muted">已选 {selected.length} 个</span>
      <ExportButton uids={selected} variant="secondary" />
      {onBind && <Button size="sm" variant="secondary" onPress={onBind}>绑定代理</Button>}
      <BatchMenu selected={selected} selectedAccounts={selectedAccounts} nameOf={nameOf} onRemoved={onClear} />
      <Button size="sm" variant="tertiary" onPress={onClear}>取消选择</Button>
    </>
  )
}
