-- 每用户令牌：记录令牌绑定的用户（显示名）与角色（admin / member / viewer）。
--
-- 旧令牌保持兼容：两列默认空串，读取时按 read_only 推断（可写 = member，
-- 只读 = viewer）；旧配置里的单个 server.token 在导入时写 user=default、
-- role=admin（ADR-0069）。
ALTER TABLE server_tokens ADD COLUMN user TEXT NOT NULL DEFAULT '';
ALTER TABLE server_tokens ADD COLUMN role TEXT NOT NULL DEFAULT '';
