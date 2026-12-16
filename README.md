# wbapi · 持仓 / 成本 / 交易查询服务

个人持仓管理工具：Go API + SQLite + 静态单页前端，公网经 nginx 终止 TLS 后反代到 Go。

线上地址：`https://chyileon.cloud-ip.cc`

## 架构

```
浏览器 ──HTTPS──> nginx(443, TLS/静态页/安全头)
                     │ 反代 /api/ 与 /health
                     ▼
                 Go wbapi(127.0.0.1:8808, 纯 API)
                     │
                     ▼
              SQLite(modernc.org/sqlite, WAL)
```

- **nginx**：终止 TLS（Let's Encrypt，acme.sh 自动续期）、托管 `web/` 静态页、统一安全响应头（HSTS / CSP 无 inline 放行 / X-Frame-Options 等）、access log 记录状态码。
- **Go 后端**：只监听本机回环，处理鉴权、持仓/交易/统计/红利税/利息计算、实时行情（腾讯接口，10s 缓存）。
- **鉴权**：`Authorization: Bearer <token>`，token 为 256 bit 随机值存于服务端（不入库，gitignore 已排除）。仅 `/health` 免鉴权。公网同源，未配 `WB_ALLOW_ORIGINS` 时拒绝一切跨域。
- **跨域白名单**：`WB_ALLOW_ORIGINS` 逗号分隔，支持精确项与后缀通配 `https://*.example.com`（仅 https、至少一级子域，裸域名需另写精确项）。生产当前放行 `https://*.app.workbuddy.host`，供 WorkBuddy 发布沙箱里的静态站访问；配置在 `/etc/systemd/system/wbapi.service.d/cors.conf`。

## 目录结构

```
api/           Go 源码（main / interest / taxlot / realtime）+ devserver 本地同源代理
web/           前端静态页（app.html + app.css + app.js，严格 CSP 无内联）
db/schema.sql  本地空库初始化脚本（从生产库导出的完整表结构）
scripts/dev.sh 本地一键启动（后端 + devserver）
scripts/deploy.sh 一键部署到生产（编译 + 备份 + 上传 + 重启 + 验证）
deploy/        nginx 配置、systemd 单元、云电脑客户端一键脚本
docs/          连接用法说明
tools/analysis 利息/红利税算法核对与回溯脚本（只读分析）
tools/bench    压测辅助程序
```

## 本地开发

需要 Go 1.26+、sqlite3 CLI（本机 Go 1.27.5 / sqlite3 3.55 已验证）。

**一键启动**（推荐）：

```bash
./scripts/dev.sh
# 浏览器打开 http://127.0.0.1:8080
```

脚本会自动：用 `db/schema.sql` 初始化 `data/portfolio.db`（若不存在）→ 生成 `data/token` → 编译并启动后端（`127.0.0.1:8808`）→ 启动同源 devserver（`127.0.0.1:8080`，静态页 + API 反代）。所有产物都在 `data/` 内，已被 `.gitignore` 排除，不碰生产路径。

- `RESET_DB=1 ./scripts/dev.sh` 可清空本地库重建。
- 端口可用 `WB_LISTEN_ADDR`（后端）、`WB_DEV_ADDR`（前端）覆盖，devserver 上游会自动跟随后端地址。
- 前端 token 在 `data/token`，首次打开页面填入即可。

单独运行后端：

```bash
cd api
go build -o wbapi .
WB_DB_PATH=/path/to/local/portfolio.db \
WB_TOKEN_FILE=/path/to/local/token \
WB_LISTEN_ADDR=127.0.0.1:8808 \
./wbapi
```

三个环境变量默认值即生产路径（`WB_DB_PATH` 默认 `/root/work/db/portfolio.db`、`WB_TOKEN_FILE` 默认 `/root/work/api/token`），不设置时行为与线上一致。`devserver`（`api/devserver`）单独运行时用 `WB_DEV_ADDR`、`WB_DEV_BACKEND`、`WB_DEV_WEBDIR` 配置。

### 本地数据库与数据

仓库不含真实数据。`db/schema.sql` 是从生产库导出的完整表结构（去掉 SQLite 内部表），`dev.sh` 首次启动自动导入。后端也会自补 `account_holdings` 表。空库下 `/api/v1/stats`、`/trades`、`/tax-lots` 等返回空结果（正常），`/holdings`、`/account` 返回 `no_data`。可通过推送接口 `POST /api/v1/push/holdings`、`/api/v1/push/trades` 写入测试数据。

## 接口

无需鉴权：
- `GET /health`

需鉴权（`Authorization: Bearer <token>`）：
- `GET /api/v1/holdings[?raw=1]` 最新持仓（默认按股票合并）
- `GET /api/v1/account` 账户资产汇总
- `GET /api/v1/quotes/{code}?n=30` 个股行情
- `GET /api/v1/trades?code=&broker=&op=&start=&end=&limit=` 交易流水
- `GET /api/v1/stats` 全局统计
- `GET /api/v1/tax-lots?code=` FIFO 红利税批次（免税窗口 / 是否分红）
- `POST /api/v1/push/holdings` 推送持仓快照
- `POST /api/v1/push/trades` 推送交易流水（幂等）

响应格式：成功 `{"ok":true,"data":{...}}`，失败 `{"ok":false,"error":{"code":"...","message":"..."}}`。

## 业务口径要点

- **东北系**：东北证券与东北融通同视为同一账户组，页面与持仓聚合均合并。
- **红利税**：按 FIFO 税lot，买入满 1 年的**次日**起免税；只有经历过分红的批次卖出才计税；同日多笔派息去重。
- **利息**：逐票欠款余额曲线，先计息后变动；年基准 360 天，利率统一 3.5%；余额可为负（结余可抵扣后续买入/缴税），仅余额 >0 计息；页面不展示累计利息，但成本价含息。
- **实时股价**：盘中从腾讯行情拉取（A 股 sh/sz、港股 hk + 汇率），10s TTL，港股按 HKD→CNY 折算。

## 部署（生产）

生产机为单机部署，**服务器上不装 Go 工具链**（本地开发、服务器只跑编译好的二进制）。

### 一键部署

```bash
./scripts/deploy.sh              # 后端 + 前端
./scripts/deploy.sh --backend    # 只发后端
./scripts/deploy.sh --web        # 只发前端
./scripts/deploy.sh --no-verify  # 跳过验证
```

脚本会：交叉编译 linux/amd64（CGO 关闭，静态链接）→ 备份远端二进制与静态目录 → 上传 → 重启 `wbapi` → 验证 health/页面/stats/401。备份带时间戳，回滚即还原对应的 `.bak.<ts>` 并重启。

可用环境变量覆盖目标：`DEPLOY_HOST`、`DEPLOY_BIN_PATH`、`DEPLOY_WEB_DIR`、`DEPLOY_URL`、`DEPLOY_SVC`。

### 手工部署的文件对应关系

- `nginx-wbapi.conf` → `/etc/nginx/conf.d/wbapi.conf`
- `wbapi.service` → `/etc/systemd/system/wbapi.service`
- 静态页 `web/*` → `/var/www/chyileon.cloud-ip.cc/`
- 编译后的二进制 → `/root/work/api/wbapi`

服务器上运行期必需文件：`/root/work/api/{wbapi,token,q.sh}`、`/root/work/db/portfolio.db`、`/var/www/chyileon.cloud-ip.cc/*`、`/etc/nginx/ssl/chyileon.cloud-ip.cc/*`。除此之外的源码、旧二进制备份、Go 工具链均已清理。

证书由 acme.sh（TLS-ALPN-01）签发并部署到 `/etc/nginx/ssl/chyileon.cloud-ip.cc/`，续期钩子会短暂停 nginx 并 reload。详见 `docs/`。

> 前端已于 2026-12-14 完成前后端分离：样式、脚本全部外置，CSP 不含 `unsafe-inline`。改动页面时分别编辑 `web/app.css` / `web/app.js` / `web/app.html`。

## 静态发布（WorkBuddy 沙箱）

`site/` 是给 WorkBuddy「发布为应用」用的纯静态目录：`index.html` 由 `web/app.html` 生成，多一行
`<meta name="wb-api-base" content="https://chyileon.cloud-ip.cc">` 指向远程后端，`/app.js`、`/app.css`
改成相对路径，并从 `web/` 同步两个文件。`app.js` 里 `API_BASE` 读该 meta：留空走同源相对路径（生产 nginx），
填了就打远程后端（跨域，依赖上面的白名单）。

线上：`https://portfolio-ledger-19797.app.workbuddy.host`

改了 `web/` 之后同步 `site/`：

```sh
sed -e 's#/app.js#app.js#g' -e 's#/app.css#app.css#g' web/app.html > /tmp/site-index.html
# 再手工在 <head> 补上 analytics 脚本与 wb-api-base meta（见 site/index.html 现状）
cp web/app.js web/app.css site/
```
