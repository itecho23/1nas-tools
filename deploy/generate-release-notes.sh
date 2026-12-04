#!/usr/bin/env bash
# 根据 git 提交历史生成 GitHub Release 说明（版本更新内容 + 安装与更新指引）。
#
# 环境变量：
#   TAG       必需，当前发布标签（例如 v0.1.5）
#   VERSION   版本号，默认取 TAG 去掉前缀 v
#   REPO      GitHub 仓库（owner/repo），默认 itecho23/1nas-tools
#   IMAGE     镜像地址（含标签），默认 ghcr.io/<REPO>:<VERSION>
#   TEMPLATE  模板路径，默认 deploy/release-notes.tmpl
#   OUTPUT    输出文件路径；未设置时输出到 stdout
set -euo pipefail

TAG="${TAG:-${1:-}}"
if [ -z "$TAG" ]; then
  echo "generate-release-notes.sh: 缺少 TAG 参数或环境变量" >&2
  exit 1
fi

VERSION="${VERSION:-${TAG#v}}"
REPO="${REPO:-itecho23/1nas-tools}"
IMAGE="${IMAGE:-ghcr.io/${REPO}:${VERSION}}"
TEMPLATE="${TEMPLATE:-deploy/release-notes.tmpl}"
OUTPUT="${OUTPUT:-}"

if [ ! -f "$TEMPLATE" ]; then
  echo "generate-release-notes.sh: 模板不存在: $TEMPLATE" >&2
  exit 1
fi

tag_commit="$(git rev-parse "${TAG}^{commit}")"

# 查找当前标签之前的最近一个正式版本标签（跳过指向同一提交的标签）。
prev_tag=""
while IFS= read -r candidate; do
  [ -n "$candidate" ] || continue
  [ "$candidate" = "$TAG" ] && continue
  cand_commit="$(git rev-parse "${candidate}^{commit}" 2>/dev/null || true)"
  [ -n "$cand_commit" ] || continue
  if [ "$cand_commit" = "$tag_commit" ]; then
    continue
  fi
  prev_tag="$candidate"
done < <(
  {
    git tag --merged "$TAG" --list 'v[0-9]*.[0-9]*.[0-9]*' \
      | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' \
      | sort -V
  } || true
)

if [ -n "$prev_tag" ]; then
  range="${prev_tag}..${TAG}"
else
  range="$TAG"
fi

feat_items=()
fix_items=()
ui_items=()
maint_items=()
other_items=()

append_item() {
  local bucket="$1"
  local line="$2"
  case "$bucket" in
    feat) feat_items+=("$line") ;;
    fix) fix_items+=("$line") ;;
    ui) ui_items+=("$line") ;;
    maint) maint_items+=("$line") ;;
    *) other_items+=("$line") ;;
  esac
}

commit_re='^([a-zA-Z]+)(\(([^)]+)\))?(!)?:[[:space:]]*(.+)$'

while IFS=$'\t' read -r full_hash short_hash subject; do
  [ -n "$short_hash" ] || continue
  # 去掉提交标题中的自动化标记
  clean_subject="${subject//\[skip release\]/}"
  clean_subject="${clean_subject//\[skip ci\]/}"
  clean_subject="$(printf '%s' "$clean_subject" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
  [ -n "$clean_subject" ] || continue

  link="([\`${short_hash}\`](https://github.com/${REPO}/commit/${full_hash}))"

  if [[ "$clean_subject" =~ $commit_re ]]; then
    ctype="$(printf '%s' "${BASH_REMATCH[1]}" | tr '[:upper:]' '[:lower:]')"
    scope="${BASH_REMATCH[3]}"
    desc="${BASH_REMATCH[5]}"
    if [ -n "$scope" ]; then
      entry="- **${scope}**：${desc} ${link}"
    else
      entry="- ${desc} ${link}"
    fi
    case "$ctype" in
      feat) append_item feat "$entry" ;;
      fix) append_item fix "$entry" ;;
      style|perf|refactor|ui) append_item ui "$entry" ;;
      docs|ci|build|test|chore) append_item maint "$entry" ;;
      *) append_item other "$entry" ;;
    esac
  else
    append_item other "- ${clean_subject} ${link}"
  fi
done < <(git log --no-merges -n 100 --format='%H%x09%h%x09%s' "$range")

changelog="## 更新内容"$'\n\n'
if [ -n "$prev_tag" ]; then
  changelog+="对比上一版本 \`${prev_tag}\`，\`${TAG}\` 包含以下更新："$'\n'
else
  changelog+="\`${TAG}\` 包含以下更新："$'\n'
fi

append_section() {
  local title="$1"
  shift
  if [ "$#" -eq 0 ]; then
    return
  fi
  changelog+=$'\n'"### ${title}"$'\n\n'
  local item
  for item in "$@"; do
    changelog+="${item}"$'\n'
  done
}

total_items=$(( ${#feat_items[@]} + ${#fix_items[@]} + ${#ui_items[@]} + ${#maint_items[@]} + ${#other_items[@]} ))
if [ "$total_items" -eq 0 ]; then
  changelog+=$'\n'"- 版本维护与重新构建发布。"$'\n'
else
  if [ "${#feat_items[@]}" -gt 0 ]; then append_section "新增功能" "${feat_items[@]}"; fi
  if [ "${#fix_items[@]}" -gt 0 ]; then append_section "问题修复" "${fix_items[@]}"; fi
  if [ "${#ui_items[@]}" -gt 0 ]; then append_section "界面与体验优化" "${ui_items[@]}"; fi
  if [ "${#maint_items[@]}" -gt 0 ]; then append_section "构建与维护" "${maint_items[@]}"; fi
  if [ "${#other_items[@]}" -gt 0 ]; then append_section "其他变更" "${other_items[@]}"; fi
fi

if [ -n "$prev_tag" ]; then
  changelog+=$'\n'"**完整变更对比**：[${prev_tag}...${TAG}](https://github.com/${REPO}/compare/${prev_tag}...${TAG})"$'\n'
fi

render() {
  local line
  while IFS= read -r line || [ -n "$line" ]; do
    if [ "$line" = "@CHANGELOG@" ]; then
      printf '%s' "$changelog"
      continue
    fi
    line="${line//@VERSION@/$VERSION}"
    line="${line//@REPO@/$REPO}"
    line="${line//@IMAGE@/$IMAGE}"
    printf '%s\n' "$line"
  done < "$TEMPLATE"
}

if [ -n "$OUTPUT" ]; then
  render > "$OUTPUT"
else
  render
fi
