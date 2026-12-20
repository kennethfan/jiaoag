-- 会话所有者与只读共享（团队协作 #17，ADR-0070）。
--
-- owner 记录创建会话的用户显示名；空表示旧会话（或未绑定用户的令牌创建），
-- 按旧行为对任何可写调用者按所有者处理，保证升级后旧数据不被锁死。
-- shared 默认 0：会话默认私有，要显式 /share 才被同工作区的成员看到。
ALTER TABLE sessions ADD COLUMN owner TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN shared INTEGER NOT NULL DEFAULT 0;
