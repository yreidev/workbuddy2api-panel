// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 国内版防风控保守预设预览弹窗：仅展示差异并填入表单草稿，不直接保存；
// 全部预设字段均为热生效，不修改国际版、单号最大在途、密钥、代理或设备画像。
import { Alert, Button, Chip, Modal } from '@heroui/react'
import {
  buildAntiRiskPreset, formatPresetValue, isDynamicDeviceTokenMode, presetDraftPatch,
  type FormValues,
} from '../../lib/config'
import { useDeviceToken } from '../../lib/queries'

export function AntiRiskPresetModal({ open, values, onClose, onApply }: {
  open: boolean
  values: FormValues
  onClose: () => void
  onApply: (patch: FormValues, count: number) => void
}) {
  const dt = useDeviceToken(open)
  const dynamicDeviceToken = isDynamicDeviceTokenMode(dt.data?.mode)
  const items = buildAntiRiskPreset(values, { dynamicDeviceToken })
  const patch = presetDraftPatch(items)
  const applyCount = Object.keys(patch).length
  const skippedCount = items.filter((item) => !!item.skippedReason).length

  const apply = () => {
    if (applyCount === 0) return
    onApply(patch, applyCount)
    onClose()
  }

  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(v) => { if (!v) onClose() }}>
      <Modal.Container size="lg" scroll="inside" placement="auto">
        <Modal.Dialog className="sm:max-w-xl">
          <Modal.CloseTrigger aria-label="关闭" />
          <Modal.Header>
            <Modal.Heading>国内版防风控保守预设</Modal.Heading>
            <p className="mt-1 text-xs leading-5 text-muted">
              仅填入表单草稿、不直接保存；全部为热生效项，不改动单号最大在途（保持 3）、国际版限频、密钥、代理或设备画像。
            </p>
          </Modal.Header>
          <Modal.Body className="flex flex-col gap-3">
            {applyCount === 0 && (
              <Alert status="success">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>当前参数已满足全部可套用的保守项</Alert.Title>
                  <Alert.Description className="text-xs">
                    {skippedCount > 0
                      ? '无需额外修改草稿；若后续接入动态外部设备令牌，可再将「外部令牌超期硬作废」设为 5m。'
                      : '当前配置已与该保守预设一致，如需更严格限频（如 50+ 大号池），可直接手动调大任务间隔。'}
                  </Alert.Description>
                </Alert.Content>
              </Alert>
            )}

            <ul className="flex flex-col divide-y divide-border rounded-xl border border-border">
              {items.map((item) => {
                const statusColor = item.skippedReason
                  ? 'default'
                  : item.changed
                    ? 'accent'
                    : 'success'
                const statusText = item.skippedReason
                  ? '已跳过'
                  : item.changed
                    ? '将修改'
                    : '已对齐'
                return (
                  <li key={item.name} className="flex flex-col gap-1.5 px-3.5 py-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-sm font-medium">{item.label}</span>
                        <Chip size="sm" variant="soft">{item.tabLabel}</Chip>
                      </div>
                      <Chip size="sm" variant="soft" color={statusColor}>{statusText}</Chip>
                    </div>
                    <div className="flex flex-wrap items-center gap-1.5 font-mono text-xs">
                      <span className="text-muted">{formatPresetValue(item.name, item.current)}</span>
                      <span aria-hidden="true" className="text-muted">→</span>
                      <span className={item.changed ? 'font-medium text-accent' : 'text-muted'}>
                        {item.skippedReason ? '保持不变' : formatPresetValue(item.name, item.target)}
                      </span>
                    </div>
                    <p className="text-xs leading-5 text-muted">
                      {item.skippedReason ?? item.reason}
                    </p>
                  </li>
                )
              })}
            </ul>
          </Modal.Body>
          <Modal.Footer>
            <Button variant="tertiary" onPress={onClose}>取消</Button>
            <Button variant="primary" isDisabled={applyCount === 0} onPress={apply}>
              {applyCount > 0 ? `填入草稿（${applyCount} 项）` : '已全部对齐'}
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}
