# 静态发布站点

供 WorkBuddy「发布为应用」使用的纯静态目录。

- `index.html` — 由 `web/app.html` 生成，多了一行 `<meta name="wb-api-base">` 指向远程后端，以及访问统计脚本
- `app.js` / `app.css` — 从 `web/` 复制，与生产完全同一份代码

API 基址由页面里的 meta 决定，`web/app.js` 里 `API_BASE` 读取它：
留空则走同源相对路径（生产 nginx 场景），填了就打远程后端（跨域场景）。

重新生成：见仓库根目录 README 的「静态发布」一节。

## 云端鉴权与审批门（仅本目录）

`index.html` 里的 `wb-cloud-config` meta 开启云模式，`cloud-auth.js` 接管启动：

1. 未登录 → 显示「使用 WorkBuddy 登录」，跳 OAuth
2. 登录但未审批 → 显示「等待管理员审批」，可刷新状态
3. 审批通过 → 进入应用，顶部显示昵称，点击可退出

生产目录 `web/` 没有该 meta 也没有 `cloud-auth.js`，`app.js` 里
`__WB_CLOUD_MODE__` 未定义时走原启动路径，行为不变。

**审批只在沙箱域名有效**：云服务对 Origin 精确匹配，且 Relay 拒绝 localhost 与预览，
必须发布后实测。
