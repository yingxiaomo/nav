#!/usr/bin/env bash
# 清理 GHCR 旧镜像版本，docker-publish 与 cleanup-images 共用。
# 用法：cleanup-ghcr.sh <owner> <package> <keep>，需要 GH_TOKEN（packages:write）。
# DRY_RUN=1 时只打印将删除的版本。
#
# 多架构推送一次产生 index + 各平台镜像 + attestation 共多个版本，只有 index 带 tag。
# 因此按 digest 保留：最新 KEEP 个带 tag 的镜像、受保护 tag 与语义化版本，
# 以及它们 index 引用的子 manifest；只按版本自身 tag 判断会删掉 latest 的平台镜像。
set -euo pipefail

OWNER="${1,,}"
PACKAGE="$2"
KEEP="$3"
[[ "$KEEP" =~ ^[0-9]+$ ]] || { echo "::error::保留数量必须是非负整数：$KEEP"; exit 1; }
PROTECT_RE='^(latest|main|refactor-go-rewrite|feat-merge-server|v?[0-9]+\.[0-9]+\.[0-9]+.*)$'
# 并发的另一次推送可能已上传平台镜像、还没推 index，近期版本一律不动
CUTOFF=$(date -u -d '1 hour ago' +%Y-%m-%dT%H:%M:%SZ)

# 每行：created_at<TAB>id<TAB>digest<TAB>逗号分隔的 tags，按创建时间从新到旧
if ! VERSIONS=$(gh api --paginate "/users/$OWNER/packages/container/$PACKAGE/versions?per_page=100" \
  --jq '.[] | [.created_at, (.id | tostring), .name, ((.metadata.container.tags // []) | join(","))] | @tsv'); then
  echo "::warning::读取版本列表失败，跳过清理"
  exit 0
fi
VERSIONS=$(printf '%s\n' "$VERSIONS" | sed '/^$/d' | sort -r)
if [ -z "$VERSIONS" ]; then echo "无版本记录，跳过清理"; exit 0; fi

# 公开包匿名也能拉清单；带上 GH_TOKEN 兼容私有包
REG_TOKEN=$(curl -fsS -u "$OWNER:$GH_TOKEN" "https://ghcr.io/token?service=ghcr.io&scope=repository:$OWNER/$PACKAGE:pull" 2>/dev/null \
  || curl -fsS "https://ghcr.io/token?service=ghcr.io&scope=repository:$OWNER/$PACKAGE:pull") || {
  echo "::warning::获取 registry token 失败，跳过清理"
  exit 0
}
REG_TOKEN=$(printf '%s' "$REG_TOKEN" | sed -n 's/.*"token"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')

# 输出 manifest 里引用的 digest（index 的子清单；单平台镜像只会多出 config/layer，无害）。
# 拉取失败时返回非 0，由调用方放弃本轮删除。
children() {
  local body
  body=$(curl -fsS -H "Authorization: Bearer $REG_TOKEN" \
    -H "Accept: application/vnd.oci.image.index.v1+json,application/vnd.docker.distribution.manifest.list.v2+json,application/vnd.oci.image.manifest.v1+json,application/vnd.docker.distribution.manifest.v2+json" \
    "https://ghcr.io/v2/$OWNER/$PACKAGE/manifests/$1") || return 1
  printf '%s' "$body" | grep -o '"digest"[[:space:]]*:[[:space:]]*"sha256:[0-9a-f]*"' | grep -o 'sha256:[0-9a-f]*' || true
}

declare -A KEEP_DIGESTS=()
kept=0
while IFS=$'\t' read -r _ _ digest tags; do
  [ -n "$tags" ] || continue
  protected=""
  IFS=',' read -ra tag_list <<< "$tags"
  for t in "${tag_list[@]}"; do
    if [[ "$t" =~ $PROTECT_RE ]]; then protected=1; fi
  done
  if [ -z "$protected" ]; then
    [ "$kept" -lt "$KEEP" ] || continue
    kept=$((kept + 1))
  fi
  KEEP_DIGESTS[$digest]=1
  # 取不到子清单就整轮放弃删除：宁可多留，也不能删掉在用镜像的平台层
  if ! kids=$(children "$digest"); then
    echo "::warning::读取 $digest ($tags) 的子清单失败，跳过清理"
    exit 0
  fi
  for k in $kids; do KEEP_DIGESTS[$k]=1; done
done <<< "$VERSIONS"

deleted=0
while IFS=$'\t' read -r created id digest tags; do
  [ -z "${KEEP_DIGESTS[$digest]:-}" ] || continue
  [[ "$created" < "$CUTOFF" ]] || continue
  if [ "${DRY_RUN:-}" = 1 ]; then
    echo "[dry-run] 将删除 ID=$id $digest${tags:+ (tags: $tags)}"
  elif gh api -X DELETE "/users/$OWNER/packages/container/$PACKAGE/versions/$id" >/dev/null; then
    echo "已删除 ID=$id $digest${tags:+ (tags: $tags)}"
  else
    echo "删除失败 ID=$id"
    continue
  fi
  deleted=$((deleted + 1))
done <<< "$VERSIONS"
echo "清理完成：删除 $deleted 个版本，保留 ${#KEEP_DIGESTS[@]} 个 digest"
