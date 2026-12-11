-- 0013: 会话级附加提示。
--
-- 用途：这个会话专门做某件事（「只改 docs」「用 pnpm」），把一句常驻要求
-- 写进系统提示，不必每次提交都重复。空串表示没有。
--
-- 它与项目级提示（.jiaoag/prompts）的区别：项目级来自仓库、需要一次信任
-- 确认；会话级是用户自己为本会话写的，只影响这一个会话，不涉及信任。
ALTER TABLE sessions ADD COLUMN prompt_append TEXT NOT NULL DEFAULT '';
