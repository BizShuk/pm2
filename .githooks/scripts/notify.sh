#!/bin/bash
#
# scripts/notify.sh: pre-push 背景任務共用的 macOS 通知 (格式與 `inf deploy` 相同)。
#
# 用法: scripts/notify.sh <repo-dir> <message> [hook] [script]
#   標題: inf <hook> <script>
#   副標: <repo 名> <路徑 (~ 縮寫)>
#   內文: <message>, 例如 `Installed locally`
# terminal-notifier 優先 (依 inf:<hook>:<script> 分組, 同組新通知取代舊的; -execute true 讓點擊只消失不開視窗), 否則 osascript; 非 macOS 略過。

set -uo pipefail

dir="${1:?usage: notify.sh <repo-dir> <message> [hook] [script]}"
message="${2:?usage: notify.sh <repo-dir> <message> [hook] [script]}"
hook="${3:-}"
script="${4:-}"
[[ "$(uname -s)" == "Darwin" ]] || exit 0

tilde="~" # 變數取代: /bin/bash 3.2 會把 \~ 的反斜線一起印出來
repo="$(basename "$dir")"
subtitle="${repo} ${dir/#"$HOME"/$tilde}"
title="inf"
group="inf"
[[ -n "$hook" ]] && title="${title} ${hook}" && group="${group}:${hook}"
[[ -n "$script" ]] && title="${title} ${script}" && group="${group}:${script}"
if command -v terminal-notifier >/dev/null 2>&1; then
	terminal-notifier -title "$title" -subtitle "$subtitle" -message "$message" -group "$group" -execute "true" >/dev/null 2>&1
else
	osascript -e "display notification \"${message//\"/\\\"}\" with title \"${title//\"/\\\"}\" subtitle \"${subtitle//\"/\\\"}\"" >/dev/null 2>&1
fi
exit 0
