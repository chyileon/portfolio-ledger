// devserver 是本地开发用的轻量同源服务器：
//   - 静态托管 web/ 目录（app.html / app.css / app.js）
//   - 将 /api/ 与 /health 反代到本机 Go 后端（默认 127.0.0.1:8808）
//
// 用途：前端通过相对路径 /api/v1/* 请求，本地开发时把前后端挂在同一来源下，
// 避免跨域与 CSP connect-src 'self' 的问题。生产环境由 nginx 承担同样职责。
//
// 运行（从仓库根目录）：
//
//	go run ./tools/devserver
//
// 可用环境变量：
//
//	WB_DEV_ADDR      开发服务器监听地址，默认 127.0.0.1:8080
//	WB_DEV_BACKEND   后端上游地址，默认 http://127.0.0.1:8808
//	WB_DEV_WEBDIR    静态目录，默认 web
package main

import (
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"
)

func envOr(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

func main() {
	addr := envOr("WB_DEV_ADDR", "127.0.0.1:8080")
	backend := envOr("WB_DEV_BACKEND", "http://127.0.0.1:8808")
	webDir := envOr("WB_DEV_WEBDIR", "web")

	u, err := url.Parse(backend)
	if err != nil {
		log.Fatalf("后端地址无效 %q: %v", backend, err)
	}
	proxy := httputil.NewSingleHostReverseProxy(u)

	mux := http.NewServeMux()
	// API 与 health 反代到后端
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { proxy.ServeHTTP(w, r) })
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { proxy.ServeHTTP(w, r) })
	// 其余走静态文件；/ /cost /trades 都指向 app.html
	fs := http.FileServer(http.Dir(webDir))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/" || p == "/cost" || p == "/trades" {
			http.ServeFile(w, r, webDir+"/app.html")
			return
		}
		fs.ServeHTTP(w, r)
	})

	log.Printf("[devserver] 前端 http://%s (静态 %s)，API -> %s", addr, webDir, backend)
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("devserver 退出: %v", err)
	}
}
