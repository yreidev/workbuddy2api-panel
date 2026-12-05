#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
# SPDX-License-Identifier: AGPL-3.0-only
# 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

# 用法：release-thanks.sh <上一版本标签> <本次提交>
# 输出发布说明里的致谢行，@ 这两次发布之间合并进来的外部 PR 作者与本版关联的外部 Issue 提单人，
# 并附上显式的 PR / Issue 链接；没有外部贡献或没有上一版本时不输出。
# 仓库所有者和机器人账号不列。查询失败（除不存在的编号 404 外）直接退出，不发缺了人的致谢。
set -euo pipefail
prev=$1
sha=$2
[[ -n "$prev" ]] || exit 0
owner=${GITHUB_REPOSITORY%/*}

# 第一父链上的每个提交，再加上合并提交的第二父：网页合并、压缩合并、变基合并和本地合并都能对上 PR
commits=$(git rev-list --first-parent "$prev..$sha")
merged=$(git log --first-parent --merges --format='%P' "$prev..$sha" | awk '{ print $2 }')

tmpdir=$(mktemp -d)
trap 'rm -rf "$tmpdir"' EXIT
pulls="$tmpdir/pulls.json"
issues="$tmpdir/issues.json"
: > "$pulls"
: > "$issues"

for commit in $commits $merged; do
  gh api "repos/$GITHUB_REPOSITORY/commits/$commit/pulls" >> "$pulls"
done

known_pulls=$(jq -rs '[.[][] | .number] | unique | .[]' "$pulls")

# 从区间提交标题及 CHANGELOG 新增行提取关联的 Issue 编号（如 #16 或本仓库 /issues/16）
refs=$(
  {
    git log "$prev..$sha" --format='%s'
    git diff "$prev..$sha" -- docs/CHANGELOG.md 2>/dev/null | grep '^+[^+]' || true
  } | {
    grep -Eo "(^|[^0-9A-Za-z_/-])#[1-9][0-9]*|https://github\.com/${GITHUB_REPOSITORY}/issues/[1-9][0-9]*" || true
  } | grep -Eo '[1-9][0-9]*$' | sort -nu || true
)

for num in $refs; do
  if printf '%s\n' "$known_pulls" | grep -qx "$num"; then
    continue
  fi
  err_file="$tmpdir/err_$num"
  if out=$(gh api "repos/$GITHUB_REPOSITORY/issues/$num" 2>"$err_file"); then
    printf '%s\n' "$out" >> "$issues"
  elif grep -q 'HTTP 404' "$err_file"; then
    continue
  else
    cat "$err_file" >&2
    exit 1
  fi
done

thanks=$(jq -rs \
  --arg repo "$GITHUB_REPOSITORY" \
  --arg owner "$owner" \
  --slurpfile iss "$issues" '
  (
    [ .[][]
      | select(.merged_at != null and .base.repo.full_name == $repo)
      | select(.user.type != "Bot" and (.user.login | ascii_downcase) != ($owner | ascii_downcase))
      | { number, login: .user.login, url: "https://github.com/\($repo)/pull/\(.number)" } ]
    +
    [ $iss[]
      | select(.pull_request == null)
      | select(.user.type != "Bot" and (.user.login | ascii_downcase) != ($owner | ascii_downcase))
      | { number: .number, login: .user.login, url: "https://github.com/\($repo)/issues/\(.number)" } ]
  )
  | unique_by(.number)
  | sort_by(.number)
  | group_by(.login)
  | sort_by(.[0].number)
  | map("@\(.[0].login)（\(map("[#\(.number)](\(.url))") | join("、"))）")
  | join("、")' "$pulls")
if [[ -n "$thanks" ]]; then
  echo "- 贡献者：感谢 $thanks"
fi
