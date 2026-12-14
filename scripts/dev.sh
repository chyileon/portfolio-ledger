#!/usr/bin/env bash
# 本地一键启动：Go 后端 + 同源 devserver。
# 数据只写入仓库内 data/ 目录（已被 .gitignore 排除），不碰生产路径。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
mkdir -p "$ROOT/data"

# 首次运行：用 db/schema.sql 初始化空库（RESET_DB=1 可强制重建）
DB_PATH_DEFAULT="$ROOT/data/portfolio.db"
if [ "${RESET_DB:-0}" = "1" ]; then rm -f "$DB_PATH_DEFAULT" "$DB_PATH_DEFAULT-shm" "$DB_PATH_DEFAULT-wal"; fi
if [ ! -f "$DB_PATH_DEFAULT" ]; then
  echo "[dev] 初始化本地空库 $DB_PATH_DEFAULT"
  sqlite3 "$DB_PATH_DEFAULT" < "$ROOT/db/schema.sql"
fi

export WB_DB_PATH="${WB_DB_PATH:-$DB_PATH_DEFAULT}"
export WB_TOKEN_FILE="${WB_TOKEN_FILE:-$ROOT/data/token}"
export WB_LISTEN_ADDR="${WB_LISTEN_ADDR:-127.0.0.1:8808}"
export WB_DEV_ADDR="${WB_DEV_ADDR:-127.0.0.1:8080}"
export WB_DEV_WEBDIR="${WB_DEV_WEBDIR:-$ROOT/web}"
# devserver 上游自动跟随后端监听地址（除非显式指定）
export WB_DEV_BACKEND="${WB_DEV_BACKEND:-http://$WB_LISTEN_ADDR}"

echo "[dev] 构建后端 ..."
(cd "$ROOT/api" && go build -o "$ROOT/data/wbapi" .)

echo "[dev] 启动后端 $WB_LISTEN_ADDR (DB=$WB_DB_PATH)"
"$ROOT/data/wbapi" &
BACKEND_PID=$!
trap 'kill $BACKEND_PID 2>/dev/null || true' EXIT

# 等后端健康检查就绪
for i in $(seq 1 30); do
  if curl -sf "http://$WB_LISTEN_ADDR/health" >/dev/null 2>&1; then break; fi
  sleep 0.2
done

echo "[dev] 前端 http://$WB_DEV_ADDR  (Ctrl+C 退出)"
(cd "$ROOT/api" && go run ./devserver)
