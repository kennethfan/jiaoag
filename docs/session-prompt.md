# 会话级附加提示

有些要求只对「这个会话」成立——「只改 docs/」「用 pnpm」「回答用英文」。这类话既不该每次提交都重复写在 prompt 里，也不该写进仓库的 `.jiaoag/prompts/`（那会对所有人、所有会话生效，还要一次信任确认）。

会话级附加提示就是给这个场景的：一句话常驻在系统提示里，只影响当前这条会话。

## 怎么用

TUI 里：

```
/prompt 只改 docs/，不要碰代码        # 设置（之后的任务生效）
/prompt                              # 看当前值
/prompt -                            # 清空
```

命令行（会话 id 支持唯一前缀）：

```bash
jiaoag sessions prompt ses_8d64 "只改 docs/，不要碰代码"
jiaoag sessions prompt ses_8d64 -     # 清空
```

两种入口都走 WS 写命令，所以只读令牌会被拒绝（`forbidden`）；TUI 内嵌运行时不需要令牌。

## 生效方式

- **只影响之后的任务**：提交任务时读取当时的提示，冻结进 `system_prompt_hash`。正在跑的任务不受影响，与 `/model` 切模型同一语义。
- **粘性**：每个后续任务都会带上，直到你改它或清空（这一点与 `/skill` 的一次性点名不同）。
- **层位置**：内置核心 → 技能索引 → 点名技能正文 → 项目提示（AGENTS.md 等）→ **会话提示** → `MEMORY.md`。它只能追加，覆盖不了内置的安全边界。
- **上限 4096 字**：它是常驻提示，每个请求都付 token。更长的内容应该写进项目提示。
- **不解析变量**：写 `{{workspace}}` 不会被替换（变量只在内置核心层展开）。

## 观测

```sql
-- 当前值
SELECT id, title, prompt_append FROM sessions WHERE prompt_append <> '';

-- 变更历史（另一个客户端或重放靠它）
SELECT seq, json_extract(payload, '$.text')
FROM events WHERE type = 'session.prompted' ORDER BY seq;
```

`task.queued` 事件里的 `system_prompt_hash` 能区分「同一句话有没有带附加提示」，审计里对比两次提交的 hash 即可。

## 边界

- 它不是权限约束：写着「别改代码」，模型仍可能改——真正的硬约束是审批、`policy.d` 的命令白名单与 sandbox。
- 它不随会话复制：`/new` 出来的新会话是干净的，需要就再设一次。
- 它不进 `MEMORY.md`：记忆是工作区级、跨会话、写文件要审批的；会话提示恰恰相反。
