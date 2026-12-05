// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

'use strict'

const test = require('node:test')
const assert = require('node:assert/strict')
const { execFileSync } = require('node:child_process')
const { mkdtempSync, readFileSync, rmSync, writeFileSync } = require('node:fs')
const { tmpdir } = require('node:os')
const { join } = require('node:path')

test('版本发布、滚动标签、只读事件和重跑使用同一策略', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'release-policy-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const origin = join(dir, 'origin')
  const clone = join(dir, 'clone')
  const git = (args, input) => execFileSync('git', args, { encoding: 'utf8', input }).trim()
  git(['init', '--bare', '-q', origin])
  const tree = git(['-C', origin, 'hash-object', '-w', '-t', 'tree', '--stdin'], '')
  const identity = 'Fixture <fixture@example.invalid> 1000000000 +0000'
  const commit = (parent, message) => git(['-C', origin, 'hash-object', '-w', '-t', 'commit', '--stdin'],
    'tree ' + tree + '\n' + (parent ? 'parent ' + parent + '\n' : '') +
    'author ' + identity + '\ncommitter ' + identity + '\n\n' + message + '\n')
  const first = commit(null, 'first')
  const second = commit(first, 'second')
  const third = commit(second, 'third')
  const ref = (name, sha) => git(['-C', origin, 'update-ref', name, sha])
  ref('refs/heads/main', third)
  git(['clone', '-q', '-b', 'main', origin, clone])
  function check(version, sha, expected, event = 'push', branch = 'refs/heads/main', attempt = '1') {
    const output = join(dir, 'output')
    writeFileSync(output, '')
    execFileSync('bash', [join(__dirname, 'release-policy.sh'), version], {
      cwd: clone, stdio: ['ignore', 'pipe', 'pipe'],
      env: { ...process.env, GITHUB_OUTPUT: output, GITHUB_EVENT_NAME: event, GITHUB_REF: branch, GITHUB_SHA: sha, GITHUB_RUN_ATTEMPT: attempt },
    })
    const result = Object.fromEntries(readFileSync(output, 'utf8').trim().split('\n').map((line) => line.split('=')))
    assert.deepEqual(result, { versioned: String(expected[0]), rolling: String(expected[1]), prerelease: String(version.includes('-')) }, [version, event, branch, attempt].join(' '))
  }
  check('1.14.0', first, [true, true])
  for (const v of ['1.14.0-alpha.1', '1.14.0-beta.2', '1.14.0-rc.1']) check(v, second, [true, false])
  for (const event of ['pull_request', 'workflow_dispatch']) {
    for (const v of ['1.14.0', '1.14.0-rc.1']) check(v, third, [false, false], event)
  }
  check('1.14.0', third, [false, false], 'push', 'refs/heads/topic')
  ref('refs/tags/latest', second)
  ref('refs/tags/v1.13.2', first)
  ref('refs/tags/v1.14.0-rc.1', second)
  check('1.13.2', first, [true, false])
  check('1.13.2', third, [false, true])
  check('1.14.0-rc.1', second, [true, false], 'push', 'refs/heads/main', '2')
  check('1.14.0-rc.1', third, [false, false])
  check('1.14.0', second, [true, false], 'push', 'refs/heads/main', '2')
  check('1.14.0', third, [true, true], 'push', 'refs/heads/main', '2')
  ref('refs/heads/main', first)
  check('1.14.0', third, [false, false])
})

test('模拟 gh 确认首发、重跑、草稿恢复和错误退出', (t) => {
  const { mkdirSync } = require('node:fs')
  const dir = mkdtempSync(join(tmpdir(), 'publish-version-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  mkdirSync(join(dir, 'dist'))
  for (const name of ['checksums.txt', 'package.zip']) writeFileSync(join(dir, 'dist', name), name)
  writeFileSync(join(dir, 'notes.md'), '测试')
  writeFileSync(join(dir, 'gh'), `#!/bin/sh
printf '%s\\n' "$*" >> "$CALLS"
case "$1 $2" in
  'api graphql') test "$STATE" != error || exit 22; echo "$STATE" ;;
  'release view') case "$*" in *targetCommitish*) echo "$TARGET";; *) printf '%s\\n' "$ASSETS";; esac ;;
esac
`, { mode: 0o700 })
  function run(state, { target = 'fixture', assets = 'checksums.txt\npackage.zip', pre = 'false', latest = 'true', ok = true } = {}) {
    const calls = join(dir, 'calls')
    writeFileSync(calls, '')
    const exec = () => execFileSync('bash', [join(__dirname, 'publish-version.sh'), pre === 'true' ? '1.14.0-rc.1' : '1.14.0', pre, latest], {
      cwd: dir, stdio: 'pipe',
      env: { ...process.env, PATH: dir + ':' + process.env.PATH, TARGET: target, STATE: state, ASSETS: assets,
        CALLS: calls, GITHUB_SHA: 'fixture', GITHUB_REPOSITORY: 'fixture/project' },
    })
    if (ok) exec(); else assert.throws(exec)
    return readFileSync(calls, 'utf8').split('\n').filter((line) => /^release (upload|edit|create) /.test(line))
  }
  assert.match(run('missing')[0], /release create v1\.14\.0 .*--prerelease=false --latest=true/)
  assert.match(run('missing', { pre: 'true', latest: 'false' })[0], /--prerelease=true --latest=false/)
  assert.deepEqual(run('published'), [])
  assert.match(run('published', { assets: 'checksums.txt' })[0], /release upload .*--clobber/)
  const draft = run('draft')
  assert.equal(draft.length, 2)
  assert.match(draft[0], /release upload .*--clobber/)
  assert.match(draft[1], /release edit .*--draft=false/)
  assert.deepEqual(run('draft', { target: 'other', ok: false }), [])
  assert.deepEqual(run('error', { ok: false }), [])
})

test('main 发布入口保留排队中的推送', () => {
  const workflow = readFileSync(join(__dirname, '../workflows/main-release.yml'), 'utf8')
  assert.match(workflow, /^  push:\n    branches: \[main\]$/m)
  assert.match(workflow, /^concurrency:\n  group: main-publications\n  queue: max$/m)
  assert.doesNotMatch(workflow, /cancel-in-progress: true/)
})

test('发布说明按合并的 PR 与关联 Issue @ 外部贡献者并附显式链接，不列所有者和机器人', (t) => {
  const { mkdirSync } = require('node:fs')
  const dir = mkdtempSync(join(tmpdir(), 'release-thanks-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const repo = join(dir, 'repo')
  const fixtures = join(dir, 'fixtures')
  const issueFixtures = join(dir, 'issues')
  mkdirSync(fixtures)
  mkdirSync(issueFixtures)
  const identity = { GIT_AUTHOR_NAME: 'Fixture', GIT_AUTHOR_EMAIL: 'fixture@example.invalid',
    GIT_COMMITTER_NAME: 'Fixture', GIT_COMMITTER_EMAIL: 'fixture@example.invalid' }
  const git = (...args) => execFileSync('git', ['-C', repo, '-c', 'commit.gpgsign=false', '-c', 'tag.gpgsign=false', '-c', 'core.hooksPath=/dev/null', ...args],
    { encoding: 'utf8', env: { ...process.env, ...identity } }).trim()
  execFileSync('git', ['init', '-q', '-b', 'main', repo])
  mkdirSync(join(repo, 'docs'))
  const commit = (message, changelogLine = '') => {
    if (changelogLine) {
      writeFileSync(join(repo, 'docs/CHANGELOG.md'), changelogLine + '\n', { flag: 'a' })
      git('add', 'docs/CHANGELOG.md')
    }
    git('commit', '-q', '--allow-empty', '-m', message)
    return git('rev-parse', 'HEAD')
  }
  commit('base', '# 更新日志')
  git('tag', 'v1.0.0')
  const direct = commit('direct')
  git('checkout', '-q', '-b', 'topic')
  const head = commit('pr head')
  git('checkout', '-q', 'main')
  git('merge', '-q', '--no-ff', '-m', 'merge', 'topic')
  const merge = git('rev-parse', 'HEAD')
  const squash = commit('fix(chat): 修问题 (#17) 与不存在编号 (#999)', '- 条目（[#18](https://github.com/fixture/project/issues/18)、[#19](https://github.com/fixture/project/issues/19)、[#20](https://github.com/fixture/project/issues/20)、[#21](https://github.com/fixture/project/issues/21)）')
  const tip = commit('another')
  const pull = (number, login, { type = 'User', merged = true, base = 'fixture/project' } = {}) =>
    ({ number, merged_at: merged ? '2026-12-04T00:00:00Z' : null, base: { repo: { full_name: base } }, user: { login, type } })
  const issue = (number, login, { type = 'User', isPR = false } = {}) =>
    ({ number, user: { login, type }, ...(isPR ? { pull_request: {} } : {}) })
  const fixture = (sha, pulls) => writeFileSync(join(fixtures, sha), JSON.stringify(pulls))
  fixture(merge, [pull(15, 'nukewarrior')])
  fixture(head, [pull(15, 'nukewarrior')])
  fixture(squash, [pull(8, 'helper'), pull(9, 'Fixture'), pull(10, 'renovate[bot]', { type: 'Bot' }),
    pull(11, 'drafter', { merged: false }), pull(12, 'elsewhere', { base: 'other/project' })])
  fixture(tip, [pull(16, 'helper')])
  writeFileSync(join(issueFixtures, '17'), JSON.stringify(issue(17, 'e4glet')))
  writeFileSync(join(issueFixtures, '18'), JSON.stringify(issue(18, '9527La')))
  writeFileSync(join(issueFixtures, '19'), JSON.stringify(issue(19, 'Fixture')))
  writeFileSync(join(issueFixtures, '20'), JSON.stringify(issue(20, 'github-actions[bot]', { type: 'Bot' })))
  writeFileSync(join(issueFixtures, '21'), JSON.stringify(issue(21, 'unmerged-pr-user', { isPR: true })))
  writeFileSync(join(dir, 'gh'), `#!/bin/sh
case "$2" in
  */commits/*/pulls)
    sha=\${2#*/commits/}; sha=\${sha%/pulls}
    test "$sha" != "$FAIL" || exit 1
    if [ -f "$FIXTURES/$sha" ]; then cat "$FIXTURES/$sha"; else echo '[]'; fi
    ;;
  */issues/*)
    num=\${2##*/issues/}
    if [ "$num" = "$FAIL_ISSUE" ]; then echo "HTTP 500" >&2; exit 1; fi
    if [ -f "$ISSUE_FIXTURES/$num" ]; then cat "$ISSUE_FIXTURES/$num"; else echo "gh: Not Found (HTTP 404)" >&2; exit 1; fi
    ;;
esac
`, { mode: 0o700 })
  const run = (prev, sha, fail = '', failIssue = '') => execFileSync('bash', [join(__dirname, 'release-thanks.sh'), prev, sha], {
    cwd: repo, encoding: 'utf8', stdio: 'pipe',
    env: { ...process.env, PATH: dir + ':' + process.env.PATH, FIXTURES: fixtures, ISSUE_FIXTURES: issueFixtures,
      FAIL: fail, FAIL_ISSUE: failIssue, GITHUB_REPOSITORY: 'fixture/project' },
  })
  assert.equal(
    run('v1.0.0', tip),
    '- 贡献者：感谢 @helper（[#8](https://github.com/fixture/project/pull/8)、[#16](https://github.com/fixture/project/pull/16)）、' +
    '@nukewarrior（[#15](https://github.com/fixture/project/pull/15)）、' +
    '@e4glet（[#17](https://github.com/fixture/project/issues/17)）、' +
    '@9527La（[#18](https://github.com/fixture/project/issues/18)）\n',
  )
  assert.equal(run('v1.0.0', direct), '')
  assert.equal(run('', tip), '')
  assert.throws(() => run('v1.0.0', tip, squash))
  assert.throws(() => run('v1.0.0', tip, '', '17'))
  const workflow = readFileSync(join(__dirname, '../workflows/go-binaries.yml'), 'utf8')
  assert.match(workflow, /bash \.github\/scripts\/release-thanks\.sh "\$PREV" "\$GITHUB_SHA"/)
  assert.match(workflow, /^      issues: read/m)
  const mainRelease = readFileSync(join(__dirname, '../workflows/main-release.yml'), 'utf8')
  assert.match(mainRelease, /^      issues: read$/m)
  assert.match(mainRelease, /^      pull-requests: read$/m)
})
