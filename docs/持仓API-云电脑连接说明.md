# 持仓 API · 云电脑新沙箱连接说明

> 适用：WorkBuddy 云电脑每个任务一个新沙箱，公钥和本地目录都不稳定。
> 本文件提供**非敏感**部分：API 地址 + 调用方法。
> **token 不存这里**——由任务提示词提供（见文末）。

## 连接信息

- API 地址：`https://chyileon.cloud-ip.cc`（公网 HTTPS，443，已配 Let's Encrypt 证书）
- 鉴权头：`Authorization: Bearer <TOKEN>`
- 证书校验：**系统自动信任**（Let's Encrypt 公共证书），无需 `--cacert`，禁止用 `-k`
- 代理：若环境有 https_proxy 且连不上，加 `--noproxy '*'`（或把 chyileon.cloud-ip.cc 加进 no_proxy）

## 沙箱用法（每次新沙箱照做，无需安装任何东西）

一条 curl 调用即可，token 来自任务提示词：

```bash
curl -s --noproxy '*' \
  -H "Authorization: Bearer $TOKEN" \
  https://chyileon.cloud-ip.cc/api/v1/holdings
```

## 常用接口

| 目的 | 路径 |
|---|---|
| 最新持仓 | `/api/v1/holdings` |
| 账户汇总 | `/api/v1/account` |
| 个股行情（近 N 天） | `/api/v1/quotes/<代码>?n=30` |
| 交易流水 | `/api/v1/trades?code=&broker=&op=&start=&end=&limit=` |
| 全局统计 | `/api/v1/stats` |
| 健康检查（免 token） | `/health` |

返回格式：成功 `{"ok":true,"data":{...}}`，失败 `{"ok":false,"error":{...}}`。

## token 从哪里来

token 是访问凭证，**不写在资料库**。新沙箱执行任务时，从**任务提示词**里取（形如 `TOKEN=...`）。若任务提示词里没有 token，说明该任务未配置，请让用户补上，不要猜测或用 `-k` 绕过鉴权。

## 变更记录

- 2026-12-14：地址从 IP `https://8.146.205.178` 切到域名 `https://chyileon.cloud-ip.cc`，证书改为 Let's Encrypt。**不再需要 `--cacert` / CA 证书**。旧 IP 因证书域名不匹配已不再用于 HTTPS 直连（本地走 SSH 隧道不受影响）。
