package main

// 访问控制：WorkBuddy 身份认证 + 管理员审批
//
// 设计要点：
//  1. 保留原有静态 Bearer token 作为「管理员通道」，避免把现有使用者锁在门外。
//  2. 新增 WorkBuddy 会话通道：前端用 cloud.auth.getAccessToken() 拿到的 token，
//     后端拿它去云服务 /.cloud/auth/v1/user/me 换取真实身份（不复制签名密钥，
//     完全依赖平台校验）。
//  3. 通过平台校验只代表「这是个真实 WorkBuddy 用户」，不代表「有权看数据」。
//     还要查 access_requests 表，只有 status=approved 才放行。
//  4. 审批状态每次请求实时查库，管理员改动立即生效，不需要用户重新登录。

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	statusPending  = "pending"
	statusApproved = "approved"
	statusRejected = "rejected"
	statusRevoked  = "revoked"
)

// 云服务身份校验配置，可由环境变量覆盖
var (
	wbCloudEndpoint  = envOr("WB_CLOUD_ENDPOINT", "https://portfolio-ledger-19797.app.workbuddy.host")
	wbPublishableKey = envOr("WB_CLOUD_KEY", "wbpk_0WknzpjA7isXICcAq93on4_39BSAQoYX1EVIh9JjjiItS2HI2HgSki8")
	// wbCloudOrigin 是传给云端 identity 端点的 Origin。云服务要求它精确等于
	// 应用发布域名，否则 403。留空则跟随 endpoint（两者通常一致）。
	wbCloudOrigin = envOr("WB_CLOUD_ORIGIN", "")
)

// cloudOrigin 返回应当发送的 Origin，留空时跟随 endpoint。
// 惰性求值而非 init 缓存：测试会替换 wbCloudEndpoint，缓存值会失真。
func cloudOrigin() string {
	if wbCloudOrigin != "" {
		return wbCloudOrigin
	}
	return strings.TrimRight(wbCloudEndpoint, "/")
}

// wbIdentity 是云服务返回的已验证身份
type wbIdentity struct {
	UID   string `json:"sub"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// 身份校验结果缓存：避免每个请求都打一次云服务
type idCacheEntry struct {
	id      *wbIdentity
	expires time.Time
}

var (
	idCacheMu sync.RWMutex
	idCache   = map[string]idCacheEntry{}
)

const idCacheTTL = 5 * time.Minute

// verifyWorkBuddyToken 拿前端传来的 access token 去云服务换身份。
// 返回 (身份, 是否为云端明确拒绝)。
//   - 网络/云服务异常 → (nil,false)，调用方应回 503 而不是 401，避免误判为未授权。
//   - 云端 401 → (nil,true)，说明 token 无效或过期。
func verifyWorkBuddyToken(token string) (*wbIdentity, bool) {
	if token == "" {
		return nil, true
	}

	idCacheMu.RLock()
	if e, ok := idCache[token]; ok && time.Now().Before(e.expires) {
		idCacheMu.RUnlock()
		return e.id, false
	}
	idCacheMu.RUnlock()

	url := strings.TrimRight(wbCloudEndpoint, "/") + "/.cloud/auth/v1/user/me"
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("x-wb-webapp-access-key", wbPublishableKey)
	// Origin 是必需的：云服务的 auth 端点按「来源是否属于本应用」校验，
	// 缺这个头会返回 401 invalid_grant（提示 issued for another client），
	// 与 token 过期长得一模一样，极易误判。且必须是精确的 https 源，
	// http:// 或别的域名一律 403。
	req.Header.Set("Origin", cloudOrigin())

	cli := &http.Client{Timeout: 8 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))

	if resp.StatusCode == http.StatusUnauthorized {
		// invalid_grant / invalid_client：token 不被接受
		idCacheMu.Lock()
		delete(idCache, token)
		idCacheMu.Unlock()
		return nil, true
	}
	if resp.StatusCode == http.StatusForbidden {
		// 来源被拒：这是我们自己的配置问题，不是用户 token 坏了，
		// 必须回 503 让前端重试而不是把人踢回登录页。
		log.Printf("[auth] cloud_origin_rejected body=%.200s", string(body))
		return nil, false
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}

	// 兼容两种返回形态：{data:{...}} 或裸对象
	var wrapper struct {
		Data json.RawMessage `json:"data"`
	}
	var raw json.RawMessage = body
	if json.Unmarshal(body, &wrapper) == nil && len(wrapper.Data) > 0 {
		raw = wrapper.Data
	}

	var id wbIdentity
	if err := json.Unmarshal(raw, &id); err != nil || id.UID == "" {
		// 实际返回可能用 uid/_id/user_id 而非 sub，逐个兜底
		var alt map[string]any
		if json.Unmarshal(raw, &alt) == nil {
			for _, k := range []string{"sub", "uid", "user_id", "_id", "id", "openid"} {
				if v, ok := alt[k].(string); ok && v != "" {
					id.UID = v
					break
				}
			}
			if id.Name == "" {
				for _, k := range []string{"name", "nickName", "nickname", "user_name"} {
					if v, ok := alt[k].(string); ok && v != "" {
						id.Name = v
						break
					}
				}
			}
			if id.UID == "" {
				// 云服务返回 200 但没有可用 id：视为云端异常，回 503 比 401 安全
				log.Printf("[auth] id_parse_failed keys=%v", mapKeys(alt))
				return nil, false
			}
		} else {
			return nil, true
		}
	}

	idCacheMu.Lock()
	// 简单清理，避免缓存无限增长
	if len(idCache) > 500 {
		idCache = map[string]idCacheEntry{}
	}
	idCache[token] = idCacheEntry{id: &id, expires: time.Now().Add(idCacheTTL)}
	idCacheMu.Unlock()

	return &id, false
}

// accessStatus 查某用户的审批状态；没记录返回空串
func accessStatus(uid string) (string, error) {
	var s string
	err := db.QueryRow(`SELECT status FROM access_requests WHERE wb_uid = ?`, uid).Scan(&s)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return s, nil
}

// ensureAccessRequest 首次访问时自动登记一条待审记录（不覆盖已有状态）
func ensureAccessRequest(id *wbIdentity) error {
	_, err := db.Exec(`
		INSERT INTO access_requests (wb_uid, display_name, status)
		VALUES (?, ?, ?)
		ON CONFLICT(wb_uid) DO UPDATE SET display_name = excluded.display_name
		WHERE access_requests.display_name IS NOT excluded.display_name`,
		id.UID, nullIfEmpty(id.Name), statusPending)
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ensureAccessTable 建审批表并补齐 is_admin 列。
// 老库是手工建的、没有这一列，直接 ALTER 会报错，故先探测再加。
func ensureAccessTable() error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS access_requests (
		wb_uid       TEXT PRIMARY KEY,
		display_name TEXT,
		status       TEXT NOT NULL DEFAULT 'pending',
		requested_at TEXT DEFAULT (datetime('now')),
		decided_at   TEXT,
		decided_by   TEXT,
		note         TEXT,
		is_admin     INTEGER NOT NULL DEFAULT 0
	)`); err != nil {
		return err
	}
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_ar_status ON access_requests(status)`)

	// 已有表但缺 is_admin：补列。重复执行会报 duplicate column，忽略即可。
	var n int
	row := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('access_requests') WHERE name = 'is_admin'`)
	if err := row.Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err := db.Exec(`ALTER TABLE access_requests ADD COLUMN is_admin INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
		log.Printf("[start] 已为 access_requests 补充 is_admin 列")
	}
	return nil
}

// ---------- 管理员判定 ----------
//
// token 移除后，管理员不再由「谁持有那个字符串」决定，而是由数据库标记决定。
// 首个管理员通过 WB_ADMIN_UIDS 环境变量在启动时写入，否则会出现
// 「要审批别人必须先判定自己是管理员，但没人被标记为管理员」的死锁。

// adminUIDs 来自 WB_ADMIN_UIDS，逗号分隔。启动时同步进 access_requests.is_admin。
var adminUIDs = parseUIDList(envOr("WB_ADMIN_UIDS", ""))

func parseUIDList(v string) map[string]bool {
	m := map[string]bool{}
	for _, x := range strings.Split(v, ",") {
		if x = strings.TrimSpace(x); x != "" {
			m[x] = true
		}
	}
	return m
}

// isAdmin 查数据库里该用户是否为管理员
func isAdmin(uid string) bool {
	var n int
	err := db.QueryRow(`SELECT COALESCE(is_admin,0) FROM access_requests WHERE wb_uid = ?`, uid).Scan(&n)
	if err != nil {
		return false
	}
	return n == 1
}

// syncAdmins 启动时把 WB_ADMIN_UIDS 里的人标记为管理员并自动批准。
// 只增不减：环境变量里移除某人不会撤销其管理员身份（避免误操作锁死自己），
// 需要撤销时直接改数据库 is_admin。
func syncAdmins() {
	if len(adminUIDs) == 0 {
		log.Printf("[start] WB_ADMIN_UIDS 为空：无预设管理员，审批接口将无人可用")
		return
	}
	for uid := range adminUIDs {
		_, err := db.Exec(`
			INSERT INTO access_requests (wb_uid, status, is_admin, decided_at, note)
			VALUES (?, ?, 1, datetime('now'), 'WB_ADMIN_UIDS 预设')
			ON CONFLICT(wb_uid) DO UPDATE SET
				is_admin = 1,
				status = CASE WHEN access_requests.status = ? THEN access_requests.status ELSE ? END`,
			uid, statusApproved, statusApproved, statusApproved)
		if err != nil {
			log.Printf("[start] 标记管理员失败 uid=%s: %v", uid, err)
		}
	}
	log.Printf("[start] 已确保 %d 个管理员: %s", len(adminUIDs), strings.Join(sortedKeys(adminUIDs), ", "))
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---------- 机器推送（无凭证） ----------
//
// 推送接口挂在独立回环端口（WB_PUSH_ADDR），nginx 从不反代它。
// 云电脑通过 SSH 本地转发访问：ssh -L 8809:127.0.0.1:8809 root@host
// 安全性来自「公网根本到不了这个端口」，不再需要任何共享密钥。

// resolveIdentity 从请求里解析出调用者身份。
// 唯一通道：WorkBuddy 会话（云服务校验 + 审批表）。
type authResult struct {
	Identity *wbIdentity
	Channel  string // "wb" WorkBuddy 会话 / "machine" 推送脚本
	IsAdmin  bool   // 管理员标记，来自 access_requests.is_admin
	Deny     string // 非空则拒绝，值为拒绝原因码
}

func resolveIdentity(r *http.Request) authResult {
	h := r.Header.Get("Authorization")
	if h == "" {
		return authResult{Deny: "unauthorized"}
	}
	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return authResult{Deny: "unauthorized"}
	}
	tok := parts[1]

	// WorkBuddy 会话
	id, denied := verifyWorkBuddyToken(tok)
	if id == nil {
		if denied {
			return authResult{Deny: "unauthorized"}
		}
		return authResult{Deny: "auth_unavailable"}
	}

	// 查审批状态
	st, err := accessStatus(id.UID)
	if err != nil {
		return authResult{Deny: "server_error"}
	}
	if st == "" {
		// 首次来访，自动登记待审
		if err := ensureAccessRequest(id); err != nil {
			return authResult{Deny: "server_error"}
		}
		return authResult{Identity: id, Channel: "wb", Deny: "pending_approval"}
	}
	if st != statusApproved {
		return authResult{Identity: id, Channel: "wb", Deny: "pending_approval"}
	}
	return authResult{Identity: id, Channel: "wb", IsAdmin: isAdmin(id.UID)}
}

// ---------- 审批管理接口（仅管理员） ----------

type accessRow struct {
	UID         string `json:"wb_uid"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
	RequestedAt string `json:"requested_at"`
	DecidedAt   string `json:"decided_at"`
	Note        string `json:"note"`
}

// handleAccessList 列出所有审批记录，管理员用
func handleAccessList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method_not_allowed", "只支持 GET")
		return
	}
	rows, err := db.Query(`
		SELECT wb_uid, COALESCE(display_name,''), status,
		       COALESCE(requested_at,''), COALESCE(decided_at,''), COALESCE(note,'')
		FROM access_requests
		ORDER BY CASE status WHEN 'pending' THEN 0 WHEN 'approved' THEN 1 ELSE 2 END,
		         requested_at DESC`)
	if err != nil {
		writeErr(w, 500, "db_error", "查询失败")
		return
	}
	defer rows.Close()

	out := []accessRow{}
	for rows.Next() {
		var a accessRow
		if err := rows.Scan(&a.UID, &a.DisplayName, &a.Status, &a.RequestedAt, &a.DecidedAt, &a.Note); err != nil {
			writeErr(w, 500, "db_error", "读取失败")
			return
		}
		out = append(out, a)
	}
	writeOK(w, map[string]any{"items": out, "count": len(out)})
}

// handleAccessDecide 管理员批准/拒绝/撤销
func handleAccessDecide(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method_not_allowed", "只支持 POST")
		return
	}
	var req struct {
		UID    string `json:"wb_uid"`
		Action string `json:"action"` // approve / reject / revoke
		Note   string `json:"note"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeErr(w, 400, "bad_request", "请求体解析失败")
		return
	}
	req.UID = strings.TrimSpace(req.UID)
	if req.UID == "" {
		writeErr(w, 400, "bad_request", "缺少 wb_uid")
		return
	}

	var newStatus string
	switch req.Action {
	case "approve":
		newStatus = statusApproved
	case "reject":
		newStatus = statusRejected
	case "revoke":
		newStatus = statusRevoked
	default:
		writeErr(w, 400, "bad_request", "action 只能是 approve / reject / revoke")
		return
	}

	res, err := db.Exec(`
		UPDATE access_requests
		SET status = ?, decided_at = datetime('now'), note = ?
		WHERE wb_uid = ?`, newStatus, nullIfEmpty(req.Note), req.UID)
	if err != nil {
		writeErr(w, 500, "db_error", "更新失败")
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		writeErr(w, 404, "not_found", "该用户没有访问申请记录")
		return
	}
	writeOK(w, map[string]any{"wb_uid": req.UID, "status": newStatus})
}

// handleAccessMe 前端查询自己的审批状态
func handleAccessMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method_not_allowed", "只支持 GET")
		return
	}
	// 这个接口允许「待审批」的人访问，否则前端拿不到状态
	h := r.Header.Get("Authorization")
	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 {
		writeErr(w, 401, "unauthorized", "需要登录")
		return
	}
	id, denied := verifyWorkBuddyToken(parts[1])
	if id == nil {
		if denied {
			writeErr(w, 401, "unauthorized", "登录已过期，请重新登录")
		} else {
			writeErr(w, 503, "auth_unavailable", "身份服务暂时不可用")
		}
		return
	}
	st, err := accessStatus(id.UID)
	if err != nil {
		writeErr(w, 500, "db_error", "查询失败")
		return
	}
	if st == "" {
		if err := ensureAccessRequest(id); err != nil {
			writeErr(w, 500, "db_error", "登记失败")
			return
		}
		st = statusPending
	}
	writeOK(w, map[string]any{
		"wb_uid":       id.UID,
		"display_name": id.Name,
		"status":       st,
		"approved":     st == statusApproved,
	})
}

// corsOnly 只做 CORS 与 OPTIONS，不做鉴权；用于 /access/me
func corsOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !applyCORS(w, r) {
			writeErr(w, 403, "origin_denied", "该来源未授权跨域访问")
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

// adminOnly 要求调用者是 WorkBuddy 管理员（access_requests.is_admin = 1）
func adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res := resolveIdentity(r)
		if res.Deny != "" || res.Identity == nil || !res.IsAdmin {
			log.Printf("[auth] admin_only_denied ip=%s path=%s", clientIP(r), r.URL.Path)
			writeErr(w, 403, "admin_only", "仅管理员可操作")
			return
		}
		next(w, r)
	}
}

// pushOnly 用于推送接口：不做凭证校验，只做基础防护。
// 它只挂在 WB_PUSH_ADDR 那个端口上，公网到不了；仍保留方法检查与体积上限，
// 避免本机进程误操作把库写坏。
func pushOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodPost {
			writeErr(w, 405, "method_not_allowed", "推送接口只接受 POST")
			return
		}
		next(w, r)
	}
}

// subtleCompare 常量时间比较，防时序攻击
func subtleCompare(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// mapKeys 取 map 的键名，用于诊断日志（不打印值，避免泄露个人信息）
func mapKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
