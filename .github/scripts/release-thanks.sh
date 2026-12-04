#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
# SPDX-License-Identifier: AGPL-3.0-only
# 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

# 用法：release-thanks.sh <上一版本标签> <本次提交>
# 输出发布说明里的致谢行，@ 这两次发布之间合并进来的外部 PR 作者；没有外部贡献或没有上一版本时不输出。
# 仓库所有者和机器人账号不列。查询失败直接退出，不发缺了人的致谢。
set -euo pipefail
prev=$1
sha=$2
[[ -n "$prev" ]] || exit 0
owner=${GITHUB_REPOSITORY%/*}

# 第一父链上的每个提交，再加上合并提交的第二父：网页合并、压缩合并、变基合并和本地合并都能对上 PR
commits=$(git rev-list --first-parent "$prev..$sha")
merged=$(git log --first-parent --merges --format='%P' "$prev..$sha" | awk '{ print $2 }')

pulls=$(mktemp)
trap 'rm -f "$pulls"' EXIT
for commit in $commits $merged; do
  gh api "repos/$GITHUB_REPOSITORY/commits/$commit/pulls" >> "$pulls"
done

thanks=$(jq -rs --arg repo "$GITHUB_REPOSITORY" --arg owner "$owner" '
  [ .[][]
    | select(.merged_at != null and .base.repo.full_name == $repo)
    | select(.user.type != "Bot" and (.user.login | ascii_downcase) != ($owner | ascii_downcase))
    | { number, login: .user.login } ]
  | unique_by(.number) | group_by(.login) | sort_by(.[0].number)
  | map("@\(.[0].login)（\(map("#\(.number)") | join("、"))）") | join("、")' "$pulls")
if [[ -n "$thanks" ]]; then
  echo "- 贡献者：感谢 $thanks"
fi
