// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// 官方公告：顶栏入口红点、自动弹窗（普通公告可关闭并记住已读；紧急公告禁止直接关闭、倒计时后确认且默认仅本次会话暂关）
// 与公告中心弹窗（查看全部生效公告、拉取来源与状态、手动立即检查、标记已读）。
// 正文经受限 Markdown 解析为 AST 后由 React 安全渲染，不使用 dangerouslySetInnerHTML。
import { Fragment, useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import {
  ArrowUpRightFromSquare, CircleExclamationFill, CircleInfoFill, Megaphone, TriangleExclamationFill,
} from '@gravity-ui/icons'
import {
  Alert, Button, buttonVariants, Checkbox, Chip, Link, Modal, Surface, Tooltip, toast, Typography,
} from '@heroui/react'
import { useQueryClient } from '@tanstack/react-query'
import { AUTH_EVENT, ApiError, post } from '../lib/api'
import {
  READ_ANNOUNCEMENTS_KEY, announcementKey, announcementSourceLabel, dismissAnnouncementForSession,
  getUnreadAnnouncements, highestAnnouncementLevel, markAnnouncementRead, markAnnouncementsRead,
  parseMarkdownBlocks, pickAutoAnnouncements, readAnnouncementKeys, readSessionDismissedKeys,
  safeHttpsUrl, safePanelRoute, type MdBlock, type MdInline, type PanelRouteTarget,
} from '../lib/announcements'
import { dateTime, timeMs } from '../lib/format'
import { toastError, useLast } from '../lib/hooks'
import { qk, useAnnouncements } from '../lib/queries'
import type { AnnouncementAction, AnnouncementItem, AnnouncementLevel, AnnouncementsResp } from '../lib/types'
import { BusyButton, Empty, ErrorBox, Loading } from './Feedback'

const READ_SYNC_EVENT = 'wb2api:announcements-read-change'
const URGENT_COUNTDOWN_SEC = 3

const LEVEL_META: Record<AnnouncementLevel, {
  label: string
  color: 'accent' | 'warning' | 'danger'
  dotClass: string
  iconClass: string
  Icon: typeof CircleInfoFill
}> = {
  info: {
    label: '通知',
    color: 'accent',
    dotClass: 'bg-accent',
    iconClass: 'text-accent',
    Icon: CircleInfoFill,
  },
  warning: {
    label: '提醒',
    color: 'warning',
    dotClass: 'bg-warning',
    iconClass: 'text-warning',
    Icon: TriangleExclamationFill,
  },
  danger: {
    label: '紧急',
    color: 'danger',
    dotClass: 'bg-danger',
    iconClass: 'text-danger',
    Icon: CircleExclamationFill,
  },
}

const TEXT_LINK = 'wrap-break-word text-sm underline decoration-muted/50 underline-offset-2'

function emitReadSync() {
  window.dispatchEvent(new Event(READ_SYNC_EVENT))
}

/** 同步同一标签页与其他标签页里的公告已读记录 */
function useReadAnnouncementKeys() {
  const [readKeys, setReadKeys] = useState<string[]>(() => readAnnouncementKeys())

  useEffect(() => {
    const sync = () => setReadKeys(readAnnouncementKeys())
    const onStorage = (e: StorageEvent) => {
      if (e.key === READ_ANNOUNCEMENTS_KEY || e.key === null) sync()
    }
    window.addEventListener(READ_SYNC_EVENT, sync)
    window.addEventListener('storage', onStorage)
    return () => {
      window.removeEventListener(READ_SYNC_EVENT, sync)
      window.removeEventListener('storage', onStorage)
    }
  }, [])

  const markOne = useCallback((key: string) => {
    const next = markAnnouncementRead(key)
    setReadKeys(next)
    emitReadSync()
  }, [])

  const markMany = useCallback((keys: readonly string[]) => {
    if (keys.length === 0) return
    const next = markAnnouncementsRead(keys)
    setReadKeys(next)
    emitReadSync()
  }, [])

  return { readKeys, markOne, markMany }
}

/** 顶栏公告入口：有未读时在右上角显示按最高级别着色的提示圆点 */
export function AnnouncementBadge({ onPress }: { onPress: () => void }) {
  const { data } = useAnnouncements()
  const { readKeys } = useReadAnnouncementKeys()
  const unread = useMemo(() => getUnreadAnnouncements(data?.items, readKeys), [data?.items, readKeys])
  const level = highestAnnouncementLevel(unread)
  const label = unread.length > 0 ? `系统公告（${unread.length} 条未读）` : '系统公告'
  const dotClass = (level && LEVEL_META[level]?.dotClass) || 'bg-accent'

  return (
    <Tooltip delay={0}>
      <Button
        isIconOnly
        aria-label={label}
        variant="ghost"
        className="relative"
        onPress={onPress}
      >
        <Megaphone />
        {unread.length > 0 && (
          <span
            aria-hidden="true"
            className={`pointer-events-none absolute right-1.5 top-1.5 size-2 rounded-full ring-2 ring-background ${dotClass}`}
          />
        )}
      </Button>
      <Tooltip.Content><p>{label}</p></Tooltip.Content>
    </Tooltip>
  )
}

export interface AnnouncementNoticeProps {
  openCenter: boolean
  onOpenCenterChange: (open: boolean) => void
  suppressAuto?: boolean
  onAutoOpenChange?: (open: boolean) => void
  onOpenUpdate: () => void
  onNavigate: (target: PanelRouteTarget) => void
}

export function AnnouncementNotice({
  openCenter,
  onOpenCenterChange,
  suppressAuto = false,
  onAutoOpenChange,
  onOpenUpdate,
  onNavigate,
}: AnnouncementNoticeProps) {
  const { data, error, isLoading, isSuccess, dataUpdatedAt } = useAnnouncements()
  const { readKeys, markOne, markMany } = useReadAnnouncementKeys()
  const [sessionDismissed, setSessionDismissed] = useState<string[]>(() => readSessionDismissedKeys())
  // 点击公告内跳转或打开更新后，暂缓其余待自动弹出的公告，避免压在目标页面或更新弹窗之上；仍保留在公告中心未读中
  const [deferredKeys, setDeferredKeys] = useState<string[]>([])
  const [blockedAt, setBlockedAt] = useState<number | null>(null)

  useEffect(() => {
    const onAuth = () => setBlockedAt(Date.now())
    window.addEventListener(AUTH_EVENT, onAuth)
    return () => window.removeEventListener(AUTH_EVENT, onAuth)
  }, [])

  const is401 = error instanceof ApiError && error.status === 401
  const authBlocked = is401 || (blockedAt !== null && !(isSuccess && dataUpdatedAt > blockedAt))

  const items = useMemo(() => data?.items ?? [], [data?.items])
  const unread = useMemo(() => getUnreadAnnouncements(items, readKeys), [items, readKeys])
  const autoQueue = useMemo(() => {
    const picked = pickAutoAnnouncements(items, readKeys, sessionDismissed)
    if (deferredKeys.length === 0) return picked
    const deferredSet = new Set(deferredKeys)
    return picked.filter((item) => !deferredSet.has(announcementKey(item)))
  }, [items, readKeys, sessionDismissed, deferredKeys])

  const autoOpen = !suppressAuto && !openCenter && !authBlocked && autoQueue.length > 0
  useEffect(() => {
    onAutoOpenChange?.(autoOpen)
  }, [onAutoOpenChange, autoOpen])

  const dismissForSession = useCallback((key: string) => {
    setSessionDismissed(dismissAnnouncementForSession(key))
  }, [])

  const deferKeys = useCallback((keys: readonly string[]) => {
    if (keys.length === 0) return
    setDeferredKeys((prev) => {
      const next = new Set(prev)
      for (const k of keys) next.add(k)
      return [...next]
    })
  }, [])

  const exitAnnouncementAction = useCallback((itemKey?: string) => {
    if (!itemKey) return
    const target = items.find((x) => announcementKey(x) === itemKey)
    if (target?.urgent) {
      dismissForSession(itemKey)
    } else {
      markOne(itemKey)
    }
    deferKeys(autoQueue.map(announcementKey).filter((k) => k !== itemKey))
  }, [items, autoQueue, dismissForSession, markOne, deferKeys])

  return (
    <>
      <AnnouncementAutoModal
        open={autoOpen}
        queue={autoQueue}
        onMarkRead={markOne}
        onMarkManyRead={markMany}
        onDismissSession={dismissForSession}
        onDeferKeys={deferKeys}
        onOpenUpdate={onOpenUpdate}
        onNavigate={onNavigate}
      />
      <AnnouncementCenterModal
        open={openCenter && !authBlocked}
        onClose={() => onOpenCenterChange(false)}
        data={data}
        error={error}
        isLoading={isLoading}
        items={items}
        readKeys={readKeys}
        unreadCount={unread.length}
        onMarkRead={markOne}
        onMarkAllRead={() => markMany(unread.map(announcementKey))}
        onOpenUpdate={(itemKey) => {
          exitAnnouncementAction(itemKey)
          onOpenCenterChange(false)
          onOpenUpdate()
        }}
        onNavigate={(target, itemKey) => {
          exitAnnouncementAction(itemKey)
          onOpenCenterChange(false)
          onNavigate(target)
        }}
      />
    </>
  )
}

function AnnouncementAutoModal({
  open,
  queue,
  onMarkRead,
  onMarkManyRead,
  onDismissSession,
  onDeferKeys,
  onOpenUpdate,
  onNavigate,
}: {
  open: boolean
  queue: AnnouncementItem[]
  onMarkRead: (key: string) => void
  onMarkManyRead: (keys: readonly string[]) => void
  onDismissSession: (key: string) => void
  onDeferKeys: (keys: readonly string[]) => void
  onOpenUpdate: () => void
  onNavigate: (target: PanelRouteTarget) => void
}) {
  const [activeKey, setActiveKey] = useState<string | null>(null)
  // 按公告 key 记住紧急倒计时完成状态与勾选状态，切换队列前后不丢失
  const [urgentDoneKeys, setUrgentDoneKeys] = useState<Record<string, true>>({})
  const [urgentDontShowMap, setUrgentDontShowMap] = useState<Record<string, boolean>>({})

  const markUrgentDone = useCallback((key: string) => {
    setUrgentDoneKeys((prev) => (prev[key] ? prev : { ...prev, [key]: true }))
  }, [])

  const setUrgentDontShow = useCallback((key: string, value: boolean) => {
    setUrgentDontShowMap((prev) => (prev[key] === value ? prev : { ...prev, [key]: value }))
  }, [])

  const foundIndex = activeKey ? queue.findIndex((x) => announcementKey(x) === activeKey) : -1
  const currentIndex = foundIndex >= 0 ? foundIndex : 0
  const hasCurrent = open && queue.length > 0
  const currentItem = hasCurrent ? queue[currentIndex] : null
  // 分别缓存稳定引用与原始数字，避免每次渲染创建新对象导致 useLast 无限重渲染
  const shownItem = useLast(currentItem)
  const shownIndex = useLast(hasCurrent ? currentIndex : null) ?? 0
  const shownTotal = useLast(hasCurrent ? queue.length : null) ?? 0
  const hasUrgentInQueue = queue.some((x) => x.urgent)

  const handleDismissAllNormal = () => {
    // 队列含紧急公告时禁止批量关闭，避免误把未读普通公告标为已读后跳回紧急弹窗
    if (hasUrgentInQueue) return
    const normalKeys = queue.filter((x) => !x.urgent).map(announcementKey)
    if (normalKeys.length > 0) {
      onMarkManyRead(normalKeys)
    } else if (shownItem) {
      onMarkRead(announcementKey(shownItem))
    }
  }

  const handleBackdropChange = (nextOpen: boolean) => {
    if (nextOpen || hasUrgentInQueue) return
    handleDismissAllNormal()
  }

  const prevItem = open && shownItem ? queue[shownIndex - 1] : undefined
  const nextItem = open && shownItem ? queue[shownIndex + 1] : undefined
  const shownKey = shownItem ? announcementKey(shownItem) : ''

  return (
    <Modal.Backdrop
      isOpen={open && !!shownItem}
      isDismissable={!hasUrgentInQueue}
      isKeyboardDismissDisabled={hasUrgentInQueue}
      onOpenChange={handleBackdropChange}
    >
      <Modal.Container size="lg" scroll="inside" placement="auto">
        <Modal.Dialog className="sm:max-w-xl">
          {shownItem && (
            <AutoDialogContent
              key={shownKey}
              itemKey={shownKey}
              item={shownItem}
              index={shownIndex}
              total={shownTotal}
              canDismiss={!hasUrgentInQueue}
              urgentDone={!!urgentDoneKeys[shownKey]}
              dontShowAgain={!!urgentDontShowMap[shownKey]}
              onDontShowAgainChange={(checked) => setUrgentDontShow(shownKey, checked)}
              onUrgentDone={markUrgentDone}
              onPrev={prevItem ? () => setActiveKey(announcementKey(prevItem)) : undefined}
              onNext={nextItem ? () => setActiveKey(announcementKey(nextItem)) : undefined}
              onDismissAllNormal={!hasUrgentInQueue && shownTotal > 1 ? handleDismissAllNormal : undefined}
              onAcknowledge={(persistRead) => {
                if (nextItem) setActiveKey(announcementKey(nextItem))
                if (shownItem.urgent && !persistRead) {
                  onDismissSession(shownKey)
                } else {
                  onMarkRead(shownKey)
                }
              }}
              onOpenUpdate={(persistRead) => {
                if (shownItem.urgent && !persistRead) onDismissSession(shownKey)
                else onMarkRead(shownKey)
                onDeferKeys(queue.map(announcementKey).filter((k) => k !== shownKey))
                onOpenUpdate()
              }}
              onNavigate={(target, persistRead) => {
                if (shownItem.urgent && !persistRead) onDismissSession(shownKey)
                else onMarkRead(shownKey)
                onDeferKeys(queue.map(announcementKey).filter((k) => k !== shownKey))
                onNavigate(target)
              }}
            />
          )}
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

function AutoDialogContent({
  itemKey,
  item,
  index,
  total,
  canDismiss,
  urgentDone,
  dontShowAgain,
  onDontShowAgainChange,
  onUrgentDone,
  onPrev,
  onNext,
  onDismissAllNormal,
  onAcknowledge,
  onOpenUpdate,
  onNavigate,
}: {
  itemKey: string
  item: AnnouncementItem
  index: number
  total: number
  canDismiss: boolean
  urgentDone: boolean
  dontShowAgain: boolean
  onDontShowAgainChange: (checked: boolean) => void
  onUrgentDone: (key: string) => void
  onPrev?: () => void
  onNext?: () => void
  onDismissAllNormal?: () => void
  onAcknowledge: (persistRead: boolean) => void
  onOpenUpdate: (persistRead: boolean) => void
  onNavigate: (target: PanelRouteTarget, persistRead: boolean) => void
}) {
  const [countdown, setCountdown] = useState(item.urgent && !urgentDone ? URGENT_COUNTDOWN_SEC : 0)

  useEffect(() => {
    if (!item.urgent || countdown <= 0) return
    const timer = window.setTimeout(() => {
      const next = Math.max(0, countdown - 1)
      setCountdown(next)
      if (next === 0) onUrgentDone(itemKey)
    }, 1000)
    return () => window.clearTimeout(timer)
  }, [item.urgent, itemKey, countdown, onUrgentDone])

  const meta = LEVEL_META[item.level] ?? LEVEL_META.info
  const LevelIcon = meta.Icon
  const published = timeMs(item.published_at)
  const persistRead = item.urgent ? dontShowAgain : true
  const actionDisabled = !!item.urgent && countdown > 0
  const ackLabel = item.urgent
    ? (countdown > 0 ? `我知道了 (${countdown}s)` : '我知道了')
    : (onNext ? '知道了，看下一条' : '知道了')

  return (
    <>
      {canDismiss && <Modal.CloseTrigger aria-label="关闭" />}
      <Modal.Header>
        <div className="flex flex-wrap items-center gap-2 pr-6">
          <LevelIcon aria-hidden="true" className={`size-5 shrink-0 ${meta.iconClass}`} />
          <Chip size="sm" variant="soft" color={meta.color}>{meta.label}</Chip>
          {item.urgent && <Chip size="sm" variant="soft" color="danger">强提醒</Chip>}
          {item.pinned && <Chip size="sm" variant="soft" color="default">置顶</Chip>}
          {published != null && (
            <span className="text-xs text-muted tabular-nums">{dateTime(published)}</span>
          )}
        </div>
        <Modal.Heading className="mt-2 wrap-break-word">{item.title}</Modal.Heading>
        {item.summary && <p className="mt-1.5 wrap-break-word text-sm text-muted">{item.summary}</p>}
      </Modal.Header>
      <Modal.Body className="flex flex-col gap-3">
        {item.body && <AnnouncementMarkdown body={item.body} baseHeadingLevel={3} />}
      </Modal.Body>
      <Modal.Footer className="flex-col items-stretch gap-3">
        {(total > 1 || item.urgent) && (
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-separator/70 pb-2.5 text-xs text-muted">
            {item.urgent ? (
              <Checkbox isSelected={dontShowAgain} onChange={onDontShowAgainChange}>
                <Checkbox.Content>
                  <Checkbox.Control>
                    <Checkbox.Indicator />
                  </Checkbox.Control>
                  <span className="text-sm text-muted">不再自动弹出此公告</span>
                </Checkbox.Content>
              </Checkbox>
            ) : (
              <span className="tabular-nums">共 {total} 条待读公告（第 {index + 1} 条）</span>
            )}
            {total > 1 && (
              <div className="ml-auto flex items-center gap-1">
                {item.urgent && (
                  <span className="mr-1 tabular-nums">{index + 1} / {total}</span>
                )}
                <Button size="sm" variant="ghost" isDisabled={!onPrev} onPress={onPrev}>上一条</Button>
                <Button size="sm" variant="ghost" isDisabled={!onNext} onPress={onNext}>下一条</Button>
              </div>
            )}
          </div>
        )}
        <div className="flex flex-wrap items-center justify-end gap-2">
          <AnnouncementActions
            actions={item.actions}
            disabled={actionDisabled}
            onOpenUpdate={() => onOpenUpdate(persistRead)}
            onNavigate={(target) => onNavigate(target, persistRead)}
          />
          {onDismissAllNormal && (
            <Button variant="secondary" onPress={onDismissAllNormal}>
              全部知道了
            </Button>
          )}
          <Button
            variant="primary"
            isDisabled={actionDisabled}
            onPress={() => onAcknowledge(persistRead)}
          >
            {ackLabel}
          </Button>
        </div>
      </Modal.Footer>
    </>
  )
}

function AnnouncementCenterModal({
  open,
  onClose,
  data,
  error,
  isLoading,
  items,
  readKeys,
  unreadCount,
  onMarkRead,
  onMarkAllRead,
  onOpenUpdate,
  onNavigate,
}: {
  open: boolean
  onClose: () => void
  data?: AnnouncementsResp
  error: unknown
  isLoading: boolean
  items: AnnouncementItem[]
  readKeys: string[]
  unreadCount: number
  onMarkRead: (key: string) => void
  onMarkAllRead: () => void
  onOpenUpdate: (itemKey?: string) => void
  onNavigate: (target: PanelRouteTarget, itemKey?: string) => void
}) {
  const qc = useQueryClient()
  const [checking, setChecking] = useState(false)
  const readSet = useMemo(() => new Set(readKeys), [readKeys])

  const checkedText = data?.checked_at ? dateTime(timeMs(data.checked_at)) : '—'
  const sourceText = announcementSourceLabel(data?.source)
  const statusText = !data ? (error ? '读取失败' : '读取中')
    : !data.enabled ? '已关闭'
    : data.check_error ? '拉取异常'
    : '正常'

  const checkNow = async () => {
    setChecking(true)
    try {
      const r = await post<AnnouncementsResp>('announcements/check')
      qc.setQueryData<AnnouncementsResp>(qk.announcements, r)
      if (r.check_error) {
        toast.danger('检查公告失败：' + r.check_error)
      } else {
        const count = r.items?.length ?? 0
        toast.success(count > 0 ? `已刷新，当前共 ${count} 条生效公告` : '检查完成，当前没有生效中的官方公告')
      }
      await qc.invalidateQueries({ queryKey: qk.announcements })
    } catch (e) {
      toastError(e, '检查公告失败：')
    } finally {
      setChecking(false)
    }
  }

  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(v) => { if (!v) onClose() }}>
      <Modal.Container size="lg" scroll="inside" placement="auto">
        <Modal.Dialog className="sm:max-w-2xl">
          <Modal.CloseTrigger aria-label="关闭" />
          <Modal.Header>
            <Modal.Heading>系统公告</Modal.Heading>
            <p className="mt-1.5 text-sm text-muted">
              上次检查：{checkedText} · 来源：{sourceText} · 状态：{statusText}
            </p>
          </Modal.Header>
          <Modal.Body className="flex flex-col gap-3">
            {data?.enabled === false && (
              <Alert status="default">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>已关闭接收官方公告</Alert.Title>
                  <Alert.Description>开启后网关会定时从官方仓库同步重要变更与故障提醒。</Alert.Description>
                  <Button
                    className="mt-2"
                    size="sm"
                    variant="secondary"
                    onPress={() => onNavigate({ to: '/config', search: { tab: 'service' } })}
                  >
                    前往配置
                  </Button>
                </Alert.Content>
              </Alert>
            )}
            {data?.check_error && (
              <Alert status="warning">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>最近一次检查失败</Alert.Title>
                  <Alert.Description className="wrap-break-word">
                    {data.check_error}
                    {items.length > 0 && '（以下仍展示最近一次缓存的公告。）'}
                  </Alert.Description>
                </Alert.Content>
              </Alert>
            )}
            {!data && isLoading ? (
              <Loading rows={3} />
            ) : !data && error ? (
              <ErrorBox error={error} onRetry={() => void qc.invalidateQueries({ queryKey: qk.announcements })} />
            ) : items.length === 0 ? (
              <Empty title="当前没有生效中的官方公告">
                重要变更、故障提醒或版本通知会显示在这里。
              </Empty>
            ) : (
              <div className="flex flex-col gap-3">
                {items.map((item) => {
                  const key = announcementKey(item)
                  const isRead = readSet.has(key)
                  const meta = LEVEL_META[item.level] ?? LEVEL_META.info
                  const LevelIcon = meta.Icon
                  const published = timeMs(item.published_at)
                  return (
                    <Surface
                      key={key}
                      variant="default"
                      className="flex flex-col gap-2.5 rounded-xl border border-separator p-4"
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        <LevelIcon aria-hidden="true" className={`size-4 shrink-0 ${meta.iconClass}`} />
                        <Chip size="sm" variant="soft" color={isRead ? 'default' : 'accent'}>
                          {isRead ? '已读' : '未读'}
                        </Chip>
                        <Chip size="sm" variant="soft" color={meta.color}>{meta.label}</Chip>
                        {item.urgent && <Chip size="sm" variant="soft" color="danger">强提醒</Chip>}
                        {item.pinned && <Chip size="sm" variant="soft" color="default">置顶</Chip>}
                        {published != null && (
                          <span className="ml-auto text-xs text-muted tabular-nums">{dateTime(published)}</span>
                        )}
                      </div>
                      <div>
                        <h3 className="wrap-break-word text-sm font-semibold text-foreground">{item.title}</h3>
                        {item.summary && <p className="mt-1 wrap-break-word text-sm text-muted">{item.summary}</p>}
                      </div>
                      {item.body && <AnnouncementMarkdown body={item.body} baseHeadingLevel={4} />}
                      {(item.actions?.length || !isRead) && (
                        <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
                          <AnnouncementActions
                            actions={item.actions}
                            size="sm"
                            itemKey={key}
                            onOpenUpdate={onOpenUpdate}
                            onNavigate={onNavigate}
                          />
                          {!isRead && (
                            <Button size="sm" variant="secondary" onPress={() => onMarkRead(key)}>
                              标为已读
                            </Button>
                          )}
                        </div>
                      )}
                    </Surface>
                  )
                })}
              </div>
            )}
          </Modal.Body>
          <Modal.Footer className="flex-wrap gap-2">
            <BusyButton
              variant="secondary"
              busy={checking}
              isDisabled={!data?.enabled}
              onPress={() => void checkNow()}
            >
              立即检查
            </BusyButton>
            {unreadCount > 0 && (
              <Button variant="secondary" onPress={onMarkAllRead}>
                全部标为已读
              </Button>
            )}
            <Button variant="primary" slot="close">关闭</Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

function AnnouncementActions({
  actions,
  size = 'md',
  disabled = false,
  itemKey,
  onOpenUpdate,
  onNavigate,
}: {
  actions?: AnnouncementAction[] | null
  size?: 'sm' | 'md'
  disabled?: boolean
  itemKey?: string
  onOpenUpdate: (itemKey?: string) => void
  onNavigate: (target: PanelRouteTarget, itemKey?: string) => void
}) {
  if (!actions?.length) return null
  const wrapClass = size === 'sm'
    ? 'h-auto min-h-8 py-1.5 whitespace-normal text-center'
    : 'h-auto min-h-10 py-1.5 whitespace-normal text-center md:min-h-9'
  return (
    <>
      {actions.map((action, idx) => {
        const variant = 'secondary' as const
        const emphasisClass = action.primary
          ? 'bg-accent-soft text-accent-soft-foreground hover:bg-accent-soft-hover'
          : undefined
        const actionClass = [wrapClass, emphasisClass].filter(Boolean).join(' ')
        if (action.kind === 'url') {
          const href = safeHttpsUrl(action.target)
          if (!href) return null
          return (
            <a
              key={`${action.kind}:${idx}`}
              href={href}
              target="_blank"
              rel="noopener noreferrer"
              className={buttonVariants({ variant, size, className: actionClass })}
            >
              {action.label}
              <span className="sr-only">（在新标签页打开）</span>
              <ArrowUpRightFromSquare aria-hidden="true" className="size-3.5 shrink-0" />
            </a>
          )
        }
        if (action.kind === 'route') {
          const parsed = safePanelRoute(action.target)
          if (!parsed) return null
          return (
            <Button
              key={`${action.kind}:${idx}`}
              size={size}
              variant={variant}
              className={actionClass}
              isDisabled={disabled}
              onPress={() => onNavigate(parsed, itemKey)}
            >
              {action.label}
            </Button>
          )
        }
        if (action.kind === 'open_update') {
          return (
            <Button
              key={`${action.kind}:${idx}`}
              size={size}
              variant={variant}
              className={actionClass}
              isDisabled={disabled}
              onPress={() => onOpenUpdate(itemKey)}
            >
              {action.label}
            </Button>
          )
        }
        return null
      })}
    </>
  )
}

function AnnouncementMarkdown({ body, baseHeadingLevel = 3 }: { body: string; baseHeadingLevel?: 3 | 4 }) {
  const blocks = useMemo(() => parseMarkdownBlocks(body), [body])
  if (blocks.length === 0) return null
  return (
    <div className="flex flex-col gap-2.5 wrap-break-word text-sm leading-6 text-foreground">
      {blocks.map((block, i) => renderBlock(block, i, baseHeadingLevel))}
    </div>
  )
}

function renderBlock(block: MdBlock, index: number, baseHeadingLevel: 3 | 4): ReactNode {
  switch (block.kind) {
    case 'heading': {
      const headingClass = baseHeadingLevel === 4 || block.level === 3
        ? 'wrap-break-word text-sm font-semibold text-foreground'
        : 'wrap-break-word text-base font-semibold text-foreground'
      const children = renderInlines(block.children, `h${block.level}-${index}`)
      if (baseHeadingLevel === 4) {
        return block.level === 2
          ? <h4 key={index} className={headingClass}>{children}</h4>
          : <h5 key={index} className={headingClass}>{children}</h5>
      }
      return block.level === 2
        ? <h3 key={index} className={headingClass}>{children}</h3>
        : <h4 key={index} className={headingClass}>{children}</h4>
    }
    case 'paragraph':
      return <p key={index} className="wrap-break-word text-sm leading-6 text-foreground">{renderInlines(block.children, `p-${index}`)}</p>
    case 'list':
      return block.ordered ? (
        <ol key={index} start={block.start} className="flex list-decimal flex-col gap-1 pl-5 text-sm leading-6 text-foreground">
          {block.items.map((item, j) => <li key={j} className="wrap-break-word">{renderInlines(item, `ol-${index}-${j}`)}</li>)}
        </ol>
      ) : (
        <ul key={index} className="flex list-disc flex-col gap-1 pl-5 text-sm leading-6 text-foreground">
          {block.items.map((item, j) => <li key={j} className="wrap-break-word">{renderInlines(item, `ul-${index}-${j}`)}</li>)}
        </ul>
      )
    case 'quote':
      return (
        <blockquote key={index} className="wrap-break-word rounded-r-lg border-l-2 border-separator bg-surface-secondary/60 px-3 py-2 text-sm leading-6 text-muted">
          {renderInlines(block.children, `q-${index}`)}
        </blockquote>
      )
    case 'code':
      return (
        <pre key={index} className="overflow-x-auto rounded-xl border border-separator bg-surface-secondary p-3 text-xs leading-5 text-foreground">
          <code>{block.code}</code>
        </pre>
      )
  }
}

function renderInlines(nodes: readonly MdInline[], keyPrefix: string): ReactNode {
  return nodes.map((node, i) => {
    const k = `${keyPrefix}-${i}`
    switch (node.kind) {
      case 'text': {
        const lines = node.text.split('\n')
        if (lines.length === 1) return <Fragment key={k}>{node.text}</Fragment>
        return (
          <Fragment key={k}>
            {lines.map((line, j) => (
              <Fragment key={`${k}-${j}`}>
                {j > 0 && <br />}
                {line}
              </Fragment>
            ))}
          </Fragment>
        )
      }
      case 'bold':
        return <strong key={k} className="font-semibold text-foreground">{renderInlines(node.children, k)}</strong>
      case 'code':
        return (
          <Typography.Code key={k} className="wrap-break-word rounded px-1 text-[0.85em]">
            {node.text}
          </Typography.Code>
        )
      case 'link': {
        const href = safeHttpsUrl(node.href)
        if (!href) return <Fragment key={k}>{node.text}</Fragment>
        return (
          <Link key={k} href={href} target="_blank" rel="noopener noreferrer" className={TEXT_LINK}>
            {node.text}
            <span className="sr-only">（在新标签页打开）</span>
          </Link>
        )
      }
    }
  })
}
