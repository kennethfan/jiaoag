-- 审计与审批的操作人归因（团队协作 #16，ADR-0069 的落地）：
--   audit.principal     操作人显示名（空 = 旧数据 / 策略与系统类动作）
--   approvals.resolved_by 审批裁决人显示名（空 = 用户名未知或自动过期）
-- actor 枚举（user / policy / system）保持不变，旧过滤与文档不破。
ALTER TABLE audit ADD COLUMN principal TEXT NOT NULL DEFAULT '';
ALTER TABLE approvals ADD COLUMN resolved_by TEXT NOT NULL DEFAULT '';
