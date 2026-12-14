-- 会话工作模式：plan / work / code（ADR-0068）。
--
-- 存成文本而不是枚举整数：默认值 'work' 让所有历史会话天然落在现行为上，
-- 与「老会话不该因为升级而改工具集」一致。
ALTER TABLE sessions ADD COLUMN mode TEXT NOT NULL DEFAULT 'work';
