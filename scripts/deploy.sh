#!/usr/bin/env bash
# 本地一键部署到生产服务器。
#
# 流程：交叉编译 Linux 二进制 → 备份远端现有二进制与静态页 → 上传 → 重启 wbapi → 验证。
#
# 用法（在仓库根目录）：
#   ./scripts/deploy.sh              # 部署后端 + 前端
#   ./scripts/deploy.sh --backend    # 只部署后端
#   ./scripts/deploy.sh --web        # 只部署前端
#   ./scripts/deploy.sh --no-verify  # 跳过部署后验证
#
# 可用环境变量覆盖默认值：
#   DEPLOY_HOST           默认 root@8.146.205.178
#   DEPLOY_BIN_PATH       远端二进制路径，默认 /root/work/api/wbapi
#   DEPLOY_WEB_DIR        远端静态目录，默认 /var/www/chyileon.cloud-ip.cc
#   DEPLOY_URL            验证用站点地址，默认 https://chyileon.cloud-ip.cc
#   DEPLOY_KEEP_BACKUPS   每类备份保留最近 N 份，默认 3（0 表示不自动清理）
#   DEPLOY_NGINX_CONF     远端 nginx 站点配置，默认 /etc/nginx/conf.d/wbapi.conf
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
HOST="${DEPLOY_HOST:-root@8.146.205.178}"
BIN_PATH="${DEPLOY_BIN_PATH:-/root/work/api/wbapi}"
WEB_DIR="${DEPLOY_WEB_DIR:-/var/www/chyileon.cloud-ip.cc}"
SITE="${DEPLOY_URL:-https://chyileon.cloud-ip.cc}"
SVC="${DEPLOY_SVC:-wbapi}"
NGINX_CONF="${DEPLOY_NGINX_CONF:-/etc/nginx/conf.d/wbapi.conf}"
KEEP="${DEPLOY_KEEP_BACKUPS:-3}"

DEPLOY_BACKEND=1
DEPLOY_WEB=1
VERIFY=1
for arg in "$@"; do
  case "$arg" in
    --backend) DEPLOY_WEB=0 ;;
    --web)     DEPLOY_BACKEND=0 ;;
    --no-verify) VERIFY=0 ;;
    -h|--help) sed -n '2,17p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "未知参数: $arg" >&2; exit 2 ;;
  esac
done

SSH="ssh -o BatchMode=yes -o ConnectTimeout=15"
TS="$(date +%Y%m%d-%H%M%S)"

if [ "$DEPLOY_BACKEND" = 1 ]; then
  echo "[deploy] 交叉编译 linux/amd64 ..."
  (cd "$ROOT/api" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o /tmp/wbapi-linux-amd64 .)
  echo "[deploy] 编译完成：$(ls -lh /tmp/wbapi-linux-amd64 | awk '{print $5}')"

  echo "[deploy] 备份远端二进制 ..."
  $SSH "$HOST" "set -e; cp -p '$BIN_PATH' '$BIN_PATH.bak.$TS'; echo '  备份: $BIN_PATH.bak.$TS'"

  echo "[deploy] 上传二进制 ..."
  scp -o BatchMode=yes /tmp/wbapi-linux-amd64 "$HOST:$BIN_PATH.new"
  $SSH "$HOST" "set -e; chmod 755 '$BIN_PATH.new'; mv '$BIN_PATH.new' '$BIN_PATH'"
fi

if [ "$DEPLOY_WEB" = 1 ]; then
  echo "[deploy] 备份远端静态目录 ..."
  $SSH "$HOST" "set -e; cp -rp '$WEB_DIR' '$WEB_DIR.bak.$TS'; echo '  备份: $WEB_DIR.bak.$TS'"
  echo "[deploy] 上传前端文件 ..."
  for f in app.html app.css app.js; do
    [ -f "$ROOT/web/$f" ] || { echo "缺少 web/$f" >&2; exit 1; }
    scp -q -o BatchMode=yes "$ROOT/web/$f" "$HOST:$WEB_DIR/$f"
  done
  # nginx 配置同步：只有内容变化才 reload，避免每次发版都动 nginx
  if [ -f "$ROOT/deploy/nginx-wbapi.conf" ]; then
    echo "[deploy] 同步 nginx 配置 ..."
    scp -q -o BatchMode=yes "$ROOT/deploy/nginx-wbapi.conf" "$HOST:/tmp/nginx-wbapi.conf.new"
    CHANGED=$($SSH "$HOST" "if cmp -s /tmp/nginx-wbapi.conf.new '$NGINX_CONF'; then echo no; else echo yes; fi")
    if [ "$CHANGED" = "yes" ]; then
      $SSH "$HOST" "set -e; cp -p '$NGINX_CONF' '$NGINX_CONF.bak.$TS'; cp /tmp/nginx-wbapi.conf.new '$NGINX_CONF'; nginx -t && nginx -s reload"
      echo "  nginx 已更新并 reload（备份: $NGINX_CONF.bak.$TS）"
    else
      echo "  nginx 配置未变化，跳过"
    fi
  fi
fi

echo "[deploy] 重启 $SVC ..."
$SSH "$HOST" "systemctl restart $SVC; sleep 1; systemctl is-active $SVC"

# 清理旧备份：每类只保留最近 KEEP 份（KEEP=0 时跳过）
if [ "$KEEP" != "0" ]; then
  echo "[deploy] 清理旧备份（保留最近 ${KEEP} 份）..."
  $SSH "$HOST" "set -e; KEEP=$KEEP
    prune() {
      pat=\"\$1\"
      n=0
      # 备份名形如 prefix.bak.YYYYMMDD-HHMMSS，按文件名倒序即时间倒序
      # （不能用 ls -t：cp -p/-rp 会保留源 mtime，按修改时间排序会错乱）
      for d in \$(ls -1d \$pat 2>/dev/null | LC_ALL=C sort -r); do
        n=\$((n+1))
        if [ \$n -gt \$KEEP ]; then rm -rf \"\$d\"; echo \"  删除: \$d\"; fi
      done
    }
    [ \"$DEPLOY_BACKEND\" = 1 ] && prune '$BIN_PATH.bak.*'
    [ \"$DEPLOY_WEB\" = 1 ] && prune '$WEB_DIR.bak.*'
    true"
fi

if [ "$VERIFY" = 1 ]; then
  echo "[deploy] 验证 ..."
  TOKEN="$($SSH "$HOST" "cat /root/work/api/token" | tr -d '\r\n')"
  echo -n "  health: ";  curl -sS --max-time 10 "$SITE/health"; echo
  echo "  page:   $(curl -sS -o /dev/null -w '%{http_code}' --max-time 10 "$SITE/")"
  echo "  stats:  $(curl -sS -o /dev/null -w '%{http_code}' --max-time 15 -H "Authorization: Bearer $TOKEN" "$SITE/api/v1/stats")"
  echo "  noauth: $(curl -sS -o /dev/null -w '%{http_code}' --max-time 10 "$SITE/api/v1/stats")  (应为 401)"
fi

echo "[deploy] 完成。回滚：把 '$BIN_PATH.bak.$TS' 与 '$WEB_DIR.bak.$TS' 还原后重启 ${SVC}。"
