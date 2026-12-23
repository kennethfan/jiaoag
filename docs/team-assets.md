# 团队资产（team.dir）

跨项目共享的提示、技能与团队记忆。项目级扩展（`.jiaoag/`、`AGENTS.md`）跟随仓库走；
团队资产是「大家共同用的一套」，指向一个 git 仓库，团队成员各自配置同一个路径即可。

## 配置

```yaml
team:
  dir: ~/agent/team-config      # 可缺省；支持 ~
```

- 启动校验：配置了就必须存在、是目录、可读，`~` 会展开；不合法直接报错，不静默跳过。
- 不配置时行为与之前完全一致；分发和版本管理交给 git，jiaoag 不自动拉取/推送。
- 目录结构：

```text
team-config/
├── prompts/            # 按文件名排序，*.md，单文件 ≤16 KB、总量 ≤32 KB
│   ├── 10-review.md
│   └── 20-style.md
├── skills/             # 与 ~/.agents/skills 同结构
│   └── review/
│       └── SKILL.md
└── memory.md           # 团队记忆（追加条目，≤8 KB）
```

团队提示与技能没有兜底目录；团队记忆例外：未配置 `team.dir` 时读写工作区
`.jiaoag/memory/team.md`（随仓库走）。配了 `team.dir` 时只看 `<team.dir>/memory.md`，不叠加兜底文件。

## 优先级与注入位置

**内置 < 机器级 `~/.agents/skills` < 团队 < 项目级**（同名技能后加载者胜）。

系统提示里的顺序（越靠后越具体）：

1. 内置核心
2. 工作模式提示（plan / code）
3. 技能索引（含团队技能）
4. 团队提示 `team:prompts/*.md`
5. 项目提示 `project:*`（AGENTS.md / .jiaoag/prompts）
6. 点名技能正文
7. 会话附加提示
8. 团队记忆 `team:memory`（team.dir/memory.md；未配置 team.dir 时为 `.jiaoag/memory/team.md`）
9. 工作区记忆 `workspace:memory`

团队提示只能追加，不能覆盖核心安全边界。

## 观测

- `/status` 的「团队资产」行：目录路径（`~` 缩写）· 提示/技能/记忆数量 · 摘要前 12 位；
  未配置 `team.dir` 但存在 `.jiaoag/memory/team.md` 时显示 `.jiaoag/memory/team.md · 记忆 1 份`；
  都没有则显示「未配置」。
- 运行时自述载荷（`runtime.info`）带 `team_dir` / `team_prompts` / `team_skills` /
  `team_memory` / `team_digest` 字段。
- 任务冻结的 `extensions_digest` 里包含系统提示哈希，所以团队资产内容变了，之后提交的
  任务 digest 也会变。

## 写入团队记忆

两条路，都不做自动提炼（必须显式提升）：

1. 模型 `remember` 工具加 `target`（默认 `project`）。`target: "team"` 时落点：
   - 配了 `team.dir` → `<team.dir>/memory.md`（审批/审计显示 `team.dir/memory.md`）；
   - 没配 → 工作区 `.jiaoag/memory/team.md`。

   仍产出 diff → 审批 → CAS；团队目标强制人工审批（`Change.RequireApproval`），即使
   `agent.write_approval: off` 或目录在临时目录下也要人裁决。写入成功记 `write.applied` 审计，
   principal 为会话所有者。
2. 人类在 TUI 用 `/team-remember <内容>`（RPC `team.remember`）：直接追加，不弹审批面板——
   显式命令即授权。做与工具相同的校验（去空白、空/超 500 字、重复、追加后 ≤ 8 KB），
   写前用快照比对做 CAS（并发修改最多重试 3 次）。只有会话所有者且可写令牌可调用；
   共享会话的只读视图/非所有者/只读令牌被拒。每次写入记独立审计：
   `actor=user`、`principal=<用户>`、`action=team.memory.remember`，detail 含
   `session_id`、`path`、`entry`、`user`。TUI 回执显示「已追加到 <路径>：<条目>」。

## 边界

- 加载失败（目录被删、某文件读不了）只告警并跳过坏项，不让任务失败；配置校验仍会在启动时
  拦住「一开始就不存在」的目录。
- 不做同名校验之外的语义解析：技能 frontmatter 沿用 `internal/skills` 的规则。
- 团队记忆写入见上节；team.dir 之外的团队提示/技能没有兜底位置。
- 服务端下发资产包留待后续；当前来源是本机目录。
