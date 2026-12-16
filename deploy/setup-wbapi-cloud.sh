#!/bin/bash
# WorkBuddy 持仓 API —— 云电脑一键配置（SSH 隧道 + 回环端口，无任何 token）
# 用法：在云电脑上执行  bash setup-wbapi-cloud.sh
# 依赖：云电脑已能用公钥 ssh 到 root@8.146.205.178
#
# 原理：推送接口监听服务器 127.0.0.1:8809，公网到不了。
# 本脚本通过 ssh -L 把该端口转发到本地，请求走隧道直连，
# 因此不需要任何共享密钥——安全性来自网络拓扑，而不是口令。
set -e

SERVER="root@8.146.205.178"
RPORT=8809
LPORT=18809

echo "==> 1/2 安装客户端 ~/bin/wbapi-push"
mkdir -p "$HOME/bin"
cat > "$HOME/bin/wbapi-push" <<CLIENT
#!/bin/bash
# 持仓推送客户端（SSH 隧道，无 token）
#   wbapi-push holdings <file>   推送持仓 JSON
#   wbapi-push trades <file>     推送交易 JSON
#   wbapi-push account <file>    推送分账户持仓 JSON
#   wbapi-push health            隧道连通性检查
set -euo pipefail
SERVER="${SERVER}"
RPORT=${RPORT}
LPORT=${LPORT}

ensure_tunnel() {
  if curl -s -m 2 -o /dev/null "http://127.0.0.1:\${LPORT}/health" 2>/dev/null; then
    return 0
  fi
  ssh -f -N -o BatchMode=yes -o ExitOnForwardFailure=yes \\
      -L "\${LPORT}:127.0.0.1:\${RPORT}" "\${SERVER}"
  for i in 1 2 3 4 5 6 7 8 9 10; do
    curl -s -m 1 -o /dev/null "http://127.0.0.1:\${LPORT}/health" 2>/dev/null && return 0
    sleep 0.3
  done
  echo "隧道建立失败：请确认能 ssh \${SERVER}" >&2
  return 1
}

CMD="\${1:-}"; shift || true
case "\$CMD" in
  holdings)  F="\${1:?用法: wbapi-push holdings <file>}"; EP=/api/v1/push/holdings ;;
  trades)    F="\${1:?用法: wbapi-push trades <file>}";   EP=/api/v1/push/trades ;;
  account)   F="\${1:?用法: wbapi-push account <file>}";  EP=/api/v1/push/account-holdings ;;
  health)    ensure_tunnel; curl -s -m 5 "http://127.0.0.1:\${LPORT}/health"; echo; exit 0 ;;
  "")        sed -n '2,7p' "\$0" | sed 's/^# \?//'; exit 0 ;;
  *)         echo "未知命令: \$CMD" >&2; exit 1 ;;
esac
[ -f "\$F" ] || { echo "文件不存在: \$F" >&2; exit 1; }
ensure_tunnel
curl -s -m 120 -X POST -H "Content-Type: application/json" \\
     --data-binary "@\$F" "http://127.0.0.1:\${LPORT}\${EP}"
echo
CLIENT
chmod +x "$HOME/bin/wbapi-push"

case ":$PATH:" in
  *":$HOME/bin:"*) ;;
  *) echo 'export PATH="$HOME/bin:$PATH"' >> "$HOME/.bashrc" ;;
esac
export PATH="$HOME/bin:$PATH"

echo "==> 2/2 验证隧道"
"$HOME/bin/wbapi-push" health || true
echo
echo "完成。以后推送数据:"
echo "  wbapi-push holdings holdings.json"
echo "  wbapi-push trades   trades.json"
echo
echo "注意：脚本读取数据（持仓/行情/统计）的能力已随共享 token 一并移除，"
echo "      浏览器端统一走 WorkBuddy 登录。"
echo "（当前会话若提示找不到命令，执行  source ~/.bashrc）"
