-- 会话级放行的可读说明。
--
-- 放宽到「同类操作」之后，键是 `scope:cmd|go build` 这种内部形式，直接展示给
-- 人没有意义；/allow 面板要能说清「放行了什么」。标签在写入时一并记下，
-- 之后无需反解析（键的格式可能演进）。
ALTER TABLE session_approvals ADD COLUMN label TEXT NOT NULL DEFAULT '';
