# 本会话放行（allow_session）

审批面板上的 `a` 是「本会话内别再问我」，但这个承诺到底覆盖什么，取决于操作类型。

## 覆盖范围

| 操作 | `a` 覆盖什么 | 例子 |
|---|---|---|
| 写入 `write_file` / `edit_file` | **同一个目录**下的改动 | 批准 `notes/a.md` 后，`notes/b.md` 不再问；`src/c.md` 仍然问 |
| 构建类命令 | **程序 + 子命令** | 批准 `go build ./...` 后，`go build ./cmd/x` 不再问；`go test` 仍然问 |
| 其它命令（含 `shell`、解释器） | 只覆盖**那一条** | `sh -c "…"`、`python3 -c "…"` 每次都问 |
| 需要换目录的命令 | 用 `cwd` 而不是 shell 里的 `cd` | `{"argv":["go","run","."],"cwd":"/tmp/x"}` → 范围键 `go run` |
| 发布/部署/安装类子命令 | 只覆盖**那一条** | `npm publish`、`mvn deploy`、`make install` 每次都问 |
| 外部工具（MCP / 插件）、其余内置工具 | 按**整个工具**或精确 | 同一个 `mcp__fs__read` 不再问 |

**敏感路径永远只精确**：`.env*`、私钥、`AGENTS.md`、`MEMORY.md`、`Makefile`、
`.jiaoag/`、`.github/workflows/` 等，即使用户按了 `a`，下一次也要重新确认。

按钮上会直接写出范围：没有范围时是「本会话内仅此一条」，有范围时是
「本会话内命令 go build 同类都批准」。

## 有效期

默认 **12 小时**（`agent.approval_ttl`）。落库在 `session_approvals` 表里，
所以重启、换客户端都还在；过期后自动失效，查询时也不会返回。

## 查看与撤销

```
/allow
```

面板列出本会话的所有放行：标签、剩余时间、精确还是同类。`d` 两段确认后撤销
一条，之后的同类操作会重新询问。

命令行等价物（只读）：

```sql
SELECT key, label, created_at, expires_at
FROM session_approvals
WHERE session_id = 'ses_…' AND expires_at > now
ORDER BY expires_at;
```

## 与「工作区写入免审」的关系

`agent.write_approval: workspace`（默认）下，工作区与临时目录内的普通写入本来
就不弹审批，所以目录级放宽主要服务于两种情况：`write_approval: always`，以及
敏感路径之外的附加根写入。

## 边界

- 放宽是**会话级**的：换一个会话要重新批准。
- `shell` 形态（`sh -c "cd X && …"`）永远只精确；想反复执行同一类命令，用
  `argv` + `cwd` 表达。
- 放宽只影响「要不要问」，不影响审批本身的记录：被放行的调用照样产生
  `approval.requested` / `approval.resolved`（`source=policy`）与审计。
- 已经执行的动作不会因为撤销而回滚。
