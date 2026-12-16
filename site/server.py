#!/usr/bin/env python3
"""沙箱网关：托管静态页面，并把 /api/ 反向代理到后端。

目的：让浏览器只与沙箱域名通信。页面用相对路径 /api/v1/... 发请求，
同源，因此不需要 CORS、不需要暴露后端域名给浏览器、也不需要预检。

安全边界没有移动：真正的鉴权仍在后端（WorkBuddy token 校验 + 审批表）。
本进程只做转发，不判断身份，也不放宽任何检查。
"""

import os
import sys
import http.client
import urllib.parse
from http.server import ThreadingHTTPServer, SimpleHTTPRequestHandler

# 后端地址。可用环境变量覆盖，便于本地联调。
BACKEND = os.environ.get("WB_BACKEND", "https://chyileon.cloud-ip.cc")
BACKEND_URL = urllib.parse.urlsplit(BACKEND)
BACKEND_TLS = BACKEND_URL.scheme == "https"
BACKEND_HOST = BACKEND_URL.hostname or "127.0.0.1"
BACKEND_PORT = BACKEND_URL.port or (443 if BACKEND_TLS else 80)

# 只代理这些前缀，其余路径一律按静态文件处理
PROXY_PREFIXES = ("/api/",)

# 不对外提供的文件：本进程源码、说明文档、隐藏文件。
# 静态托管的根目录就是本目录，若不拦截，server.py 会被直接下载。
BLOCKED_SUFFIXES = (".py", ".md", ".pyc")
BLOCKED_NAMES = {"server.py", "README.md", ".DS_Store"}

# 不转发的请求头：逐跳头与由本进程重新计算的头
HOP_BY_HOP = {
    "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
    "te", "trailers", "transfer-encoding", "upgrade",
    "host", "content-length", "accept-encoding",
}

# 不转发的响应头：长度由本进程重算；CORS 头同源时无需存在
DROP_RESPONSE_HEADERS = {"content-length", "transfer-encoding", "connection",
                         "access-control-allow-origin",
                         "access-control-allow-credentials",
                         "access-control-allow-headers",
                         "access-control-allow-methods",
                         "access-control-max-age", "vary"}

MAX_BODY = 8 * 1024 * 1024  # 8MB，够推送持仓，也能挡住误传的大文件


def should_proxy(path: str) -> bool:
    return any(path.startswith(p) for p in PROXY_PREFIXES)


def is_blocked(path: str) -> bool:
    """拦掉源码与文档，避免静态托管把实现细节一并公开。"""
    clean = urllib.parse.unquote(path.split("?", 1)[0])
    name = clean.rsplit("/", 1)[-1]
    if name in BLOCKED_NAMES:
        return True
    if name.startswith("."):
        return True
    return any(name.endswith(s) for s in BLOCKED_SUFFIXES)


class GatewayHandler(SimpleHTTPRequestHandler):
    # 静态文件目录默认为本文件所在目录
    def __init__(self, *args, **kwargs):
        super().__init__(*args, directory=os.path.dirname(os.path.abspath(__file__)), **kwargs)

    def log_message(self, fmt, *args):
        sys.stderr.write("[gateway] %s - %s\n" % (self.address_string(), fmt % args))

    # ---- 代理 ----
    def _proxy(self):
        path = self.path
        length = int(self.headers.get("Content-Length") or 0)
        if length > MAX_BODY:
            self.send_error(413, "request body too large")
            return
        body = self.rfile.read(length) if length else None

        # 只转发必要头。把浏览器的全部头透传会把 Host/Referer/Accept-Encoding
        # 等一起带过去，实测会让后端长时间不响应；白名单更可预测。
        fwd = {}
        auth = self.headers.get("Authorization")
        if auth:
            fwd["Authorization"] = auth
        ctype = self.headers.get("Content-Type")
        if ctype:
            fwd["Content-Type"] = ctype
        fwd["Accept"] = "application/json"

        conn = None
        try:
            conn_cls = http.client.HTTPSConnection if BACKEND_TLS else http.client.HTTPConnection
            conn = conn_cls(BACKEND_HOST, BACKEND_PORT, timeout=25)
            conn.request(self.command, path, body=body, headers=fwd)
            resp = conn.getresponse()
            data = resp.read()
            status = resp.status
            headers = resp.getheaders()
        except Exception as e:
            self.log_message("proxy error for %s: %s: %s", path, type(e).__name__, e)
            self.send_error(502, "backend unreachable")
            return
        finally:
            if conn is not None:
                try:
                    conn.close()
                except Exception:
                    pass

        self.send_response(status)
        for k, v in headers:
            if k.lower() not in DROP_RESPONSE_HEADERS:
                self.send_header(k, v)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(data)

    def _static(self, head=False):
        if is_blocked(self.path):
            self.send_error(404)
            return
        if head:
            super().do_HEAD()
        else:
            super().do_GET()

    def do_GET(self):
        if should_proxy(self.path):
            self._proxy()
        else:
            self._static()

    def do_HEAD(self):
        if should_proxy(self.path):
            self._proxy()
        else:
            self._static(head=True)

    def do_POST(self):
        if should_proxy(self.path):
            self._proxy()
        else:
            self.send_error(405, "only /api/ accepts POST")

    def do_PUT(self):
        self.do_POST()

    def do_DELETE(self):
        self.do_POST()

    def do_OPTIONS(self):
        # 同源请求不会有预检。若仍收到，直接 204，避免把 OPTIONS 透传到后端。
        self.send_response(204)
        self.send_header("Content-Length", "0")
        self.end_headers()


def main():
    port = int(os.environ.get("PORT", "3000"))
    srv = ThreadingHTTPServer(("0.0.0.0", port), GatewayHandler)
    sys.stderr.write(
        "[gateway] listening on 0.0.0.0:%d, proxying %s -> %s\n"
        % (port, ", ".join(PROXY_PREFIXES), BACKEND)
    )
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass

if __name__ == "__main__":
    main()
