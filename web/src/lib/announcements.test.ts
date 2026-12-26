// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  ALLOWED_CONFIG_TABS,
  MAX_STORED_ANNOUNCEMENTS,
  READ_ANNOUNCEMENTS_KEY,
  SESSION_DISMISSED_ANNOUNCEMENTS_KEY,
  announcementKey,
  announcementSourceLabel,
  dismissAnnouncementForSession,
  getUnreadAnnouncements,
  highestAnnouncementLevel,
  markAnnouncementRead,
  markAnnouncementsRead,
  parseMarkdownBlocks,
  parseMarkdownInlines,
  pickAutoAnnouncements,
  readAnnouncementKeys,
  readSessionDismissedKeys,
  safeHttpsUrl,
  safePanelRoute,
} from './announcements'
import { CONFIG_TAB_IDS } from './config'
import type { AnnouncementItem } from './types'

function createMemoryStorage(): Storage {
  const map = new Map<string, string>()
  return {
    get length() {
      return map.size
    },
    clear() {
      map.clear()
    },
    getItem(key: string) {
      return map.has(key) ? map.get(key)! : null
    },
    key(index: number) {
      return Array.from(map.keys())[index] ?? null
    },
    removeItem(key: string) {
      map.delete(key)
    },
    setItem(key: string, value: string) {
      map.set(key, String(value))
    },
  }
}

function createThrowingStorage(): Storage {
  return {
    length: 0,
    clear() {
      throw new Error('blocked')
    },
    getItem() {
      throw new Error('blocked')
    },
    key() {
      throw new Error('blocked')
    },
    removeItem() {
      throw new Error('blocked')
    },
    setItem() {
      throw new Error('blocked')
    },
  }
}

const makeItem = (over: Partial<AnnouncementItem> = {}): AnnouncementItem => ({
  id: 'a1',
  revision: 1,
  title: '测试公告',
  level: 'info',
  ...over,
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('announcementKey', () => {
  it('按 id@revision 生成键，缺失、0 或负数修订号按 1 处理', () => {
    expect(announcementKey({ id: 'notice-1', revision: 1 })).toBe('notice-1@1')
    expect(announcementKey({ id: 'notice-1', revision: 3 })).toBe('notice-1@3')
    expect(announcementKey({ id: 'notice-1', revision: 0 })).toBe('notice-1@1')
    expect(announcementKey({ id: 'notice-1', revision: -2 })).toBe('notice-1@1')
  })
})

describe('公告存储读写', () => {
  it('localStorage 已读记录支持去重、移至末尾、过滤空白与超长键、上限截断和损坏容错', () => {
    const local = createMemoryStorage()
    const setSpy = vi.spyOn(local, 'setItem')
    vi.stubGlobal('localStorage', local)

    expect(readAnnouncementKeys()).toEqual([])
    expect(markAnnouncementsRead([])).toEqual([])
    expect(setSpy).not.toHaveBeenCalled()

    expect(markAnnouncementRead('a@1')).toEqual(['a@1'])
    expect(setSpy).toHaveBeenCalledTimes(1)
    // 已在末尾时跳过重复写入
    expect(markAnnouncementRead('a@1')).toEqual(['a@1'])
    expect(setSpy).toHaveBeenCalledTimes(1)

    const overlong = 'k'.repeat(201)
    expect(markAnnouncementsRead(['b@1', 'a@1', '', '   ', overlong, 'c@2'])).toEqual(['b@1', 'a@1', 'c@2'])
    expect(markAnnouncementsRead([])).toEqual(['b@1', 'a@1', 'c@2'])
    expect(setSpy).toHaveBeenCalledTimes(2)

    // 非法 JSON、非数组、非字符串、空白与超长元素都被安全忽略
    local.setItem(READ_ANNOUNCEMENTS_KEY, '{broken')
    expect(readAnnouncementKeys()).toEqual([])
    local.setItem(READ_ANNOUNCEMENTS_KEY, JSON.stringify({ not: 'array' }))
    expect(readAnnouncementKeys()).toEqual([])
    local.setItem(READ_ANNOUNCEMENTS_KEY, JSON.stringify([123, null, '', ' \t ', overlong, 'x@1', 'y@1', 'x@1']))
    expect(readAnnouncementKeys()).toEqual(['y@1', 'x@1'])

    // 超过 MAX_STORED_ANNOUNCEMENTS 时仅保留最近条目
    const many = Array.from({ length: MAX_STORED_ANNOUNCEMENTS + 25 }, (_, i) => `n${i}@1`)
    const stored = markAnnouncementsRead(many)
    expect(stored).toHaveLength(MAX_STORED_ANNOUNCEMENTS)
    expect(stored[0]).toBe('n25@1')
    expect(stored[stored.length - 1]).toBe(`n${MAX_STORED_ANNOUNCEMENTS + 24}@1`)
  })

  it('sessionStorage 暂关记录支持去重、上限截断与损坏容错', () => {
    const session = createMemoryStorage()
    vi.stubGlobal('sessionStorage', session)

    expect(readSessionDismissedKeys()).toEqual([])
    expect(dismissAnnouncementForSession('u1@1')).toEqual(['u1@1'])
    expect(dismissAnnouncementForSession('u2@1')).toEqual(['u1@1', 'u2@1'])
    expect(dismissAnnouncementForSession('u1@1')).toEqual(['u2@1', 'u1@1'])

    session.setItem(SESSION_DISMISSED_ANNOUNCEMENTS_KEY, 'not-json')
    expect(readSessionDismissedKeys()).toEqual([])

    const many = Array.from({ length: MAX_STORED_ANNOUNCEMENTS + 5 }, (_, i) => `s${i}@1`)
    session.setItem(SESSION_DISMISSED_ANNOUNCEMENTS_KEY, JSON.stringify(many))
    const parsed = readSessionDismissedKeys()
    expect(parsed).toHaveLength(MAX_STORED_ANNOUNCEMENTS)
    expect(parsed[0]).toBe('s5@1')
  })

  it('存储缺失或抛错时不崩溃', () => {
    vi.stubGlobal('localStorage', undefined)
    vi.stubGlobal('sessionStorage', undefined)
    expect(readAnnouncementKeys()).toEqual([])
    expect(markAnnouncementRead('a@1')).toEqual(['a@1'])
    expect(readSessionDismissedKeys()).toEqual([])
    expect(dismissAnnouncementForSession('u@1')).toEqual(['u@1'])

    vi.stubGlobal('localStorage', createThrowingStorage())
    vi.stubGlobal('sessionStorage', createThrowingStorage())
    expect(readAnnouncementKeys()).toEqual([])
    expect(markAnnouncementsRead(['a@1', 'b@1'])).toEqual(['a@1', 'b@1'])
    expect(readSessionDismissedKeys()).toEqual([])
    expect(dismissAnnouncementForSession('u@1')).toEqual(['u@1'])
  })
})

describe('pickAutoAnnouncements 与 getUnreadAnnouncements', () => {
  const normal = makeItem({ id: 'n1', revision: 1, level: 'info' })
  const urgent = makeItem({ id: 'u1', revision: 1, level: 'danger', urgent: true })
  const revised = makeItem({ id: 'n1', revision: 2, level: 'warning' })

  it('普通公告仅按已读过滤，紧急公告还受会话暂关影响', () => {
    expect(pickAutoAnnouncements([normal, urgent], [], []).map((x) => x.id)).toEqual(['n1', 'u1'])
    expect(pickAutoAnnouncements([normal, urgent], [], ['u1@1', 'n1@1']).map((x) => x.id)).toEqual(['n1'])
    expect(pickAutoAnnouncements([normal, urgent], ['n1@1'], []).map((x) => x.id)).toEqual(['u1'])
    expect(pickAutoAnnouncements([normal, urgent], ['u1@1'], []).map((x) => x.id)).toEqual(['n1'])
    expect(pickAutoAnnouncements([normal, urgent], ['n1@1', 'u1@1'], [])).toEqual([])
  })

  it('修订号升级后重新弹出', () => {
    expect(pickAutoAnnouncements([revised], ['n1@1'], []).map(announcementKey)).toEqual(['n1@2'])
    expect(pickAutoAnnouncements([makeItem({ id: 'u1', revision: 2, urgent: true })], [], ['u1@1']).map(announcementKey)).toEqual(['u1@2'])
  })

  it('空或 undefined 列表返回空数组', () => {
    expect(pickAutoAnnouncements(undefined, [], [])).toEqual([])
    expect(pickAutoAnnouncements(null, [], [])).toEqual([])
    expect(getUnreadAnnouncements(undefined, [])).toEqual([])
    expect(getUnreadAnnouncements(null, [])).toEqual([])
  })

  it('getUnreadAnnouncements 只排除已读，不排除会话暂关', () => {
    expect(getUnreadAnnouncements([normal, urgent], ['n1@1']).map((x) => x.id)).toEqual(['u1'])
  })
})

describe('highestAnnouncementLevel 与 announcementSourceLabel', () => {
  it('按 danger > warning > info 返回最高级别', () => {
    expect(highestAnnouncementLevel([])).toBeNull()
    expect(highestAnnouncementLevel([makeItem({ level: 'info' })])).toBe('info')
    expect(highestAnnouncementLevel([makeItem({ level: 'info' }), makeItem({ level: 'warning' })])).toBe('warning')
    expect(
      highestAnnouncementLevel([
        makeItem({ level: 'warning' }),
        makeItem({ level: 'danger' }),
        makeItem({ level: 'info' }),
      ]),
    ).toBe('danger')
  })

  it('转换来源展示文案', () => {
    expect(announcementSourceLabel('github')).toBe('GitHub')
    expect(announcementSourceLabel('jsdelivr')).toBe('jsDelivr 镜像')
    expect(announcementSourceLabel('')).toBe('—')
    expect(announcementSourceLabel(undefined)).toBe('—')
    expect(announcementSourceLabel('custom-mirror')).toBe('custom-mirror')
  })
})

describe('safeHttpsUrl', () => {
  it('仅放行无控制字符、无反斜杠、无 userinfo 且带主机名的 https 地址', () => {
    expect(safeHttpsUrl('https://example.com/path?a=1')).toBe('https://example.com/path?a=1')
    expect(safeHttpsUrl('  https://github.com/yreidev/workbuddy2api-panel  ')).toBe(
      'https://github.com/yreidev/workbuddy2api-panel',
    )
    expect(safeHttpsUrl('http://example.com')).toBeNull()
    expect(safeHttpsUrl('https:///foo')).toBeNull()
    expect(safeHttpsUrl('https://github.com@evil.com')).toBeNull()
    expect(safeHttpsUrl('https://user:pass@evil.com')).toBeNull()
    expect(safeHttpsUrl('https://example.com\\evil')).toBeNull()
    expect(safeHttpsUrl('https://example.com/\x00foo')).toBeNull()
    expect(safeHttpsUrl('https://example.com/\nfoo')).toBeNull()
    expect(safeHttpsUrl('javascript:alert(1)')).toBeNull()
    expect(safeHttpsUrl('data:text/html,<script>alert(1)</script>')).toBeNull()
    expect(safeHttpsUrl('not-a-url')).toBeNull()
    expect(safeHttpsUrl('')).toBeNull()
    expect(safeHttpsUrl(undefined)).toBeNull()
  })
})

describe('safePanelRoute', () => {
  it('ALLOWED_CONFIG_TABS 与 CONFIG_TAB_IDS 保持一致', () => {
    expect(Array.from(ALLOWED_CONFIG_TABS)).toEqual(Array.from(CONFIG_TAB_IDS))
  })

  it('放行白名单路由、去除首尾空格并忽略空白查询键值', () => {
    expect(safePanelRoute('/accounts')).toEqual({ to: '/accounts' })
    expect(safePanelRoute('  /accounts?  ')).toEqual({ to: '/accounts' })
    expect(safePanelRoute('  /config?tab=upstream  ')).toEqual({ to: '/config', search: { tab: 'upstream' } })
    expect(safePanelRoute('/requests?status=500&empty=&blank=%20&%20=x')).toEqual({
      to: '/requests',
      search: { status: '500' },
    })
  })

  it('拦截外部跳转、未知路由、无效或重复配置标签页、空白、反斜杠、控制字符与片段', () => {
    expect(safePanelRoute('//evil.com')).toBeNull()
    expect(safePanelRoute('https://evil.com')).toBeNull()
    expect(safePanelRoute('/unknown')).toBeNull()
    expect(safePanelRoute('/config?tab=invalid')).toBeNull()
    expect(safePanelRoute('/config?tab=')).toBeNull()
    expect(safePanelRoute('/config?tab=%20')).toBeNull()
    expect(safePanelRoute('/config?tab=bad&tab=upstream')).toBeNull()
    expect(safePanelRoute('/config?tab=upstream&tab=upstream')).toBeNull()
    expect(safePanelRoute('/accounts foo')).toBeNull()
    expect(safePanelRoute('/accounts\\evil')).toBeNull()
    expect(safePanelRoute('/accounts\x00')).toBeNull()
    expect(safePanelRoute('/accounts\n')).toBeNull()
    expect(safePanelRoute('/config?tab=upstream#x')).toBeNull()
    expect(safePanelRoute('')).toBeNull()
    expect(safePanelRoute(undefined)).toBeNull()
  })
})

describe('parseMarkdownInlines', () => {
  it('解析加粗、行内代码与安全 https 链接', () => {
    expect(parseMarkdownInlines('请 **务必** 检查 `upstream` 并查看[说明](https://example.com/doc)。')).toEqual([
      { kind: 'text', text: '请 ' },
      { kind: 'bold', children: [{ kind: 'text', text: '务必' }] },
      { kind: 'text', text: ' 检查 ' },
      { kind: 'code', text: 'upstream' },
      { kind: 'text', text: ' 并查看' },
      { kind: 'link', text: '说明', href: 'https://example.com/doc' },
      { kind: 'text', text: '。' },
    ])
  })

  it('支持双反引号行内代码以及加粗内嵌代码和链接', () => {
    expect(parseMarkdownInlines('`` `foo` ``')).toEqual([{ kind: 'code', text: '`foo`' }])
    expect(parseMarkdownInlines('``   ``')).toEqual([{ kind: 'code', text: '   ' }])
    expect(parseMarkdownInlines('**`foo`**')).toEqual([
      { kind: 'bold', children: [{ kind: 'code', text: 'foo' }] },
    ])
    expect(parseMarkdownInlines('**[link](https://example.com)**')).toEqual([
      { kind: 'bold', children: [{ kind: 'link', text: 'link', href: 'https://example.com/' }] },
    ])
    expect(parseMarkdownInlines('**前置 `a**b` 后置**')).toEqual([
      {
        kind: 'bold',
        children: [
          { kind: 'text', text: '前置 ' },
          { kind: 'code', text: 'a**b' },
          { kind: 'text', text: ' 后置' },
        ],
      },
    ])
  })

  it('将非 https 链接降级为纯文本', () => {
    expect(parseMarkdownInlines('[点我](javascript:alert(1))')).toEqual([{ kind: 'text', text: '点我' }])
    expect(parseMarkdownInlines('[明文](http://example.com)')).toEqual([{ kind: 'text', text: '明文' }])
    expect(parseMarkdownInlines('[数据](data:text/plain,hi)')).toEqual([{ kind: 'text', text: '数据' }])
    expect(parseMarkdownInlines('[百科](https://example.com/a_(b))')).toEqual([
      { kind: 'link', text: '百科', href: 'https://example.com/a_(b)' },
    ])
  })

  it('行内代码内部不再解析加粗或链接', () => {
    expect(parseMarkdownInlines('`**bold** [a](https://example.com)`')).toEqual([
      { kind: 'code', text: '**bold** [a](https://example.com)' },
    ])
  })

  it('处理空文本与未闭合标记', () => {
    expect(parseMarkdownInlines('')).toEqual([])
    expect(parseMarkdownInlines('未闭合 **加粗 与 `代码')).toEqual([{ kind: 'text', text: '未闭合 **加粗 与 `代码' }])
    expect(parseMarkdownInlines('``未匹配`')).toEqual([{ kind: 'text', text: '``未匹配`' }])
  })

  it('重复 "[a]((" 输入在 250ms 内完成（无 O(n²) 阻塞）', () => {
    const evil = '[a](('.repeat(8000)
    const start = performance.now()
    const nodes = parseMarkdownInlines(evil)
    const elapsed = performance.now() - start
    expect(elapsed).toBeLessThan(250)
    expect(nodes).toEqual([{ kind: 'text', text: evil }])
  })
})

describe('parseMarkdownBlocks', () => {
  it('解析标题、段落、列表、引用、围栏代码块并规范化 CRLF', () => {
    const md = [
      '# 一级标题归一化',
      '### 三级标题',
      '#### 四级标题',
      '',
      '第一行 **重点**',
      '第二行 `code`',
      '',
      '- 无序一',
      '* 无序二 [外链](https://example.com)',
      '',
      '1. 有序一',
      '2. 有序二 [危险](javascript:void(0))',
      '',
      '3. 起始为三',
      '4. 第四项',
      '',
      '> 引用第一行',
      '> 引用第二行',
      '',
      '```bash',
      'echo "hello"',
      '```',
    ].join('\r\n')

    expect(parseMarkdownBlocks(md)).toEqual([
      { kind: 'heading', level: 2, children: [{ kind: 'text', text: '一级标题归一化' }] },
      { kind: 'heading', level: 3, children: [{ kind: 'text', text: '三级标题' }] },
      { kind: 'heading', level: 3, children: [{ kind: 'text', text: '四级标题' }] },
      {
        kind: 'paragraph',
        children: [
          { kind: 'text', text: '第一行 ' },
          { kind: 'bold', children: [{ kind: 'text', text: '重点' }] },
          { kind: 'text', text: '\n第二行 ' },
          { kind: 'code', text: 'code' },
        ],
      },
      {
        kind: 'list',
        ordered: false,
        items: [
          [{ kind: 'text', text: '无序一' }],
          [
            { kind: 'text', text: '无序二 ' },
            { kind: 'link', text: '外链', href: 'https://example.com/' },
          ],
        ],
      },
      {
        kind: 'list',
        ordered: true,
        items: [
          [{ kind: 'text', text: '有序一' }],
          [
            { kind: 'text', text: '有序二 ' },
            { kind: 'text', text: '危险' },
          ],
        ],
      },
      {
        kind: 'list',
        ordered: true,
        start: 3,
        items: [
          [{ kind: 'text', text: '起始为三' }],
          [{ kind: 'text', text: '第四项' }],
        ],
      },
      { kind: 'quote', children: [{ kind: 'text', text: '引用第一行\n引用第二行' }] },
      { kind: 'code', lang: 'bash', code: 'echo "hello"' },
    ])
  })

  it('支持 4 反引号、波浪号及 0-3 空格缩进围栏代码块', () => {
    const md = [
      '````md',
      '```js',
      'console.log(1)',
      '```',
      '````',
      '',
      '   ~~~yaml',
      '```',
      'key: value',
      '   ~~~~~   ',
    ].join('\n')

    expect(parseMarkdownBlocks(md)).toEqual([
      { kind: 'code', lang: 'md', code: '```js\nconsole.log(1)\n```' },
      { kind: 'code', lang: 'yaml', code: '```\nkey: value' },
    ])
  })

  it('未闭合的代码围栏一直读取到文末', () => {
    const md = '```json\n{"a": 1}\n{"b": 2}'
    expect(parseMarkdownBlocks(md)).toEqual([
      { kind: 'code', lang: 'json', code: '{"a": 1}\n{"b": 2}' },
    ])
  })

  it('无语言围栏省略 lang 字段，空白输入返回空数组', () => {
    expect(parseMarkdownBlocks('```\nplain\n```')).toEqual([{ kind: 'code', code: 'plain' }])
    expect(parseMarkdownBlocks('   \r\n\n  ')).toEqual([])
  })
})
