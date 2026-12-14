#!/bin/bash
# WorkBuddy 持仓 API —— 云电脑一键配置（域名 + Let's Encrypt，系统信任无需 CA）
# 用法：在云电脑上执行  bash setup-wbapi-cloud.sh
# 依赖：云电脑已能用公钥 ssh 到 root@8.146.205.178（仅用于首次拉取 token）
set -e

API="https://chyileon.cloud-ip.cc"
SERVER="root@8.146.205.178"
# 只让本机 API 域名绕过代理，不影响云电脑其他公网访问
export no_proxy="chyileon.cloud-ip.cc,${no_proxy:-}"
export NO_PROXY="chyileon.cloud-ip.cc,${NO_PROXY:-}"

echo "==> 1/3 获取 API token"
mkdir -p "$HOME/.config/wbapi"
TOKEN=$(ssh -o BatchMode=yes -o ConnectTimeout=8 "$SERVER" 'cat /root/work/api/token' | tr -d '\r\n')
printf '%s\n' "$TOKEN" > "$HOME/.config/wbapi/token"
chmod 600 "$HOME/.config/wbapi/token"

echo "==> 2/3 安装客户端 ~/bin/wbapi（HTTPS + 系统信任，无需 CA）"
mkdir -p "$HOME/bin"
cat > "$HOME/bin/wbapi" <<'CLIENT'
#!/bin/bash
# 持仓 API 客户端（域名 + Let's Encrypt，系统自动校验证书，无需 -k / --cacert）
#   wbapi holdings              持仓
#   wbapi account               账户汇总
#   wbapi quotes 000630 -n 10   行情
#   wbapi trades code=000630 limit=20
#   wbapi stats                 统计
#   wbapi push-holdings <file>  推送持仓 JSON
#   wbapi push-trades <file>    推送交易 JSON
#   wbapi health                健康检查
set -euo pipefail
API="https://chyileon.cloud-ip.cc"
CFG="$HOME/.config/wbapi"
TOKEN_FILE="$CFG/token"
[ -f "$TOKEN_FILE" ] || { echo "缺少 $TOKEN_FILE，请重新运行 setup-wbapi-cloud.sh" >&2; exit 1; }
TOKEN=$(cat "$TOKEN_FILE")
# 只让本机 API 域名绕过代理，不影响云电脑其他公网访问
export no_proxy="chyileon.cloud-ip.cc,${no_proxy:-}"
export NO_PROXY="chyileon.cloud-ip.cc,${NO_PROXY:-}"

get()  { curl -s -m 20 -H "Authorization: Bearer ${TOKEN}" "${API}$1"; }
post() { curl -s -m 60 -X POST -H "Authorization: Bearer ${TOKEN}" \
               -H "Content-Type: application/json" --data-binary "@$2" "${API}$1"; }

CMD="${1:-}"; shift || true
case "$CMD" in
  holdings) get "/api/v1/holdings$([ "${1:-}" = "--raw" ] && echo '?raw=1')" ;;
  account)  get "/api/v1/account" ;;
  quotes)
    CODE="${1:?用法: wbapi quotes <code> [-n N]}"; shift || true
    N=30; [ "${1:-}" = "-n" ] && N="${2:-30}"
    get "/api/v1/quotes/${CODE}?n=${N}" ;;
  trades)
    QS=""; for kv in "$@"; do QS="${QS}&${kv}"; done
    get "/api/v1/trades?${QS#&}" ;;
  stats)  get "/api/v1/stats" ;;
  push-holdings) F="${1:?用法: wbapi push-holdings <file>}"; post "/api/v1/push/holdings" "$F" ;;
  push-trades)   F="${1:?用法: wbapi push-trades <file>}";   post "/api/v1/push/trades" "$F" ;;
  health) curl -s -m 10 "${API}/health" ;;
  "") sed -n '2,12p' "$0" | sed 's/^# \?//' ;;
  *) echo "未知命令: $CMD" >&2; exit 1 ;;
esac
CLIENT
chmod +x "$HOME/bin/wbapi"

case ":$PATH:" in
  *":$HOME/bin:"*) ;;
  *) echo 'export PATH="$HOME/bin:$PATH"' >> "$HOME/.bashrc" ;;
esac
export PATH="$HOME/bin:$PATH"

echo "==> 3/3 验证"
echo "health: $("$HOME/bin/wbapi" health)"
echo "stats:  $("$HOME/bin/wbapi" stats | head -c 120) ..."
echo
echo "完成。以后直接用: wbapi holdings / quotes / trades / stats"
echo "（当前会话若提示找不到 wbapi，执行  source ~/.bashrc）"
