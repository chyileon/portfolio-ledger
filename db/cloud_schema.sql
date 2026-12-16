-- =============================================================
-- 投资持仓账本 · 云数据库建表脚本
-- 用途：跨设备同步「按用户隔离」的前端偏好
-- 执行位置：云服务管理页 → 数据库（本工具在本次运行中不可用，
--           需在控制台或工具恢复后执行）
-- 注意：以下每条语句必须【单独执行】，不能一次粘贴全部
-- =============================================================

-- 1. 建表
CREATE TABLE user_prefs (
  id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  owner_id    TEXT        NOT NULL DEFAULT auth.uid(),
  owner_name  TEXT,
  pref_key    TEXT        NOT NULL,
  pref_value  JSONB       NOT NULL,
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (owner_id, pref_key)
);

-- 2. 表说明（管理界面可见）
COMMENT ON TABLE user_prefs IS '用户前端偏好，按 owner_id 隔离，跨设备同步';

-- 3. 开启行级安全
ALTER TABLE user_prefs ENABLE ROW LEVEL SECURITY;

-- 4. 授权（两个角色都要给，否则匿名/登录态都会 42501）
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE public.user_prefs TO authenticated, anon;

-- 5. 读：只能看自己的
DROP POLICY IF EXISTS user_prefs_read_own ON user_prefs;
CREATE POLICY user_prefs_read_own ON user_prefs
  FOR SELECT TO authenticated, anon
  USING (owner_id = auth.uid());

-- 6. 写：只能插自己的（owner_id 由 DEFAULT auth.uid() 填，前端不传）
DROP POLICY IF EXISTS user_prefs_insert_own ON user_prefs;
CREATE POLICY user_prefs_insert_own ON user_prefs
  FOR INSERT TO authenticated, anon
  WITH CHECK (owner_id = auth.uid());

-- 7. 改：USING 和 WITH CHECK 都要写，防止把行改给别人
DROP POLICY IF EXISTS user_prefs_update_own ON user_prefs;
CREATE POLICY user_prefs_update_own ON user_prefs
  FOR UPDATE TO authenticated, anon
  USING (owner_id = auth.uid())
  WITH CHECK (owner_id = auth.uid());

-- 8. 删：只能删自己的
DROP POLICY IF EXISTS user_prefs_delete_own ON user_prefs;
CREATE POLICY user_prefs_delete_own ON user_prefs
  FOR DELETE TO authenticated, anon
  USING (owner_id = auth.uid());

-- =============================================================
-- 验证（建完后跑这两条，应返回 0 行但无报错）
-- =============================================================
-- SELECT * FROM user_prefs;
-- 写入回读测试（登录态下执行，应能读回自己刚写的行）：
-- INSERT INTO user_prefs (pref_key, pref_value) VALUES ('view', '{"cur":"cost"}') RETURNING *;
