# 静态发布站点

供 WorkBuddy「发布为应用」使用的纯静态目录。

- `index.html` — 由 `web/app.html` 生成，多了一行 `<meta name="wb-api-base">` 指向远程后端，以及访问统计脚本
- `app.js` / `app.css` — 从 `web/` 复制，与生产完全同一份代码

API 基址由页面里的 meta 决定，`web/app.js` 里 `API_BASE` 读取它：
留空则走同源相对路径（生产 nginx 场景），填了就打远程后端（跨域场景）。

重新生成：见仓库根目录 README 的「静态发布」一节。
