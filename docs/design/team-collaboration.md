# 团队协作设计（草案）

> 状态：拷问定稿（三轮 grilling，2026-12-20），待拆分实施。
> 前提变更：**不改核心的单机单用户假设**；团队能力是可选模块（`internal/team` + `jiaoag team` + `team:` 配置节），
> 不启用时对现有行为零影响。

## 背景

现有设计全部建立在单人单机上：单 token（或一列表名令牌）、本机 SQLite、`allow_session` 按会话、
审计 `actor` 只有 `user` / `policy` / `system`、会话没有归属人、团队资产只能靠各人手工同步。
团队使用时最先疼的四件事（按优先级）：

1. **配置/技能/规则各人一套**——同一个仓库，不同人的 agent 行为不一致。
2. **看不见别人在干什么**——不知道同事的 agent 在改哪些文件、跑到哪一步。
3. **责任与审计**——出事时要能回答「谁在哪个会话里批了什么、改了哪个文件」。
4. **知识不沉淀**——一个人调教出来的提示、技能、记忆，换个人从零开始。

（审批流转/转交这次明确不做，见「不做」。）

## 决策总表

| # | 问题 | 结论 |
|---|---|---|
| 1 | 协作形态 | 先「各自本机 + 共享资产」（B），中央运行时（A）作为以后的可选部署形态；资产来源做抽象，B 只是多一个来源 |
| 2 | 可见性 | 只读观测聚合（A）+ 共享会话只读视图（B）；共享**不共享控制权** |
| 3 | 身份 | 核心 `server.tokens[]` 扩展：每令牌绑 `user` + `role`（admin/member/viewer）；legacy `server.token` = `default` 用户 + `admin` |
| 4 | 身份/审计落点 | 审计保留 `actor` 枚举，新增 `principal` 列；`approvals` 加 `resolved_by` |
| 5 | 共享会话「谁能看」 | 同一工作区的成员可见（工作区维度，不做逐人 ACL） |
| 6 | 共享开关 | **默认私有**，`/share` 显式开启、`/unshare` 撤回（或创建时 `-shared`） |
| 7 | 团队记忆 | 显式「提升为团队记忆」：复用 `remember` 工具 `target: team`（默认 `project`），走 diff 审批，带出处；另给 `/team-remember` |
| 8 | 团队资产载体 | 项目仓库内（`.jiaoag/` / `AGENTS.md` / `MEMORY.md`，已有）+ 跨项目的 `team.dir`（git 仓库）；优先级：内置 < 机器 `~/.agents/skills` < **team** < **项目** |
| 9 | 打包形态 | `jiaoag team` 子命令 + `internal/team` 包 + `team:` 配置节；不启用时零影响 |
| 10 | 中央下发 | 后做：serve 下发带摘要签名的 team bundle（先做时把「资产来源」抽象好） |

## 不改的三条不变量

事件日志语义、状态机与审批流、权限引擎只能收紧——团队功能全部是**追加**，不引入新的放宽路径：

- 共享会话只读：看得到事件，发不了任务、批不了审批（控制权仍归会话所有者/持有该会话客户端的人）。
- 团队记忆写入走既有 diff 审批 + CAS；`team.dir` 在工作区之外，按现有规则本来就属于「必须审批」。
- 角色只是把现有「可写/只读」两档扩成三档，`viewer` 的边界与今天 `read_only` 相同。

## 数据模型变更（示意）

```sql
-- 0016_team_collab.sql（示意，实施时按实际列名对齐）
ALTER TABLE audit       ADD COLUMN principal  TEXT NOT NULL DEFAULT '';  -- 操作人（人名，可空=旧数据）
ALTER TABLE approvals   ADD COLUMN resolved_by TEXT NOT NULL DEFAULT '';  -- 谁批的（人名）
ALTER TABLE sessions    ADD COLUMN shared     INTEGER NOT NULL DEFAULT 0; -- 只读共享开关
ALTER TABLE server_tokens ADD COLUMN user     TEXT NOT NULL DEFAULT '';  -- 人（显示名）
ALTER TABLE server_tokens ADD COLUMN role     TEXT NOT NULL DEFAULT '';  -- admin | member | viewer
```

- `actor` 不变（`user` / `policy` / `system`），旧过滤与文档不破；新列可直接 SQL / `jiaoag events` 过滤。
- `role` 空表示沿用旧语义：可写令牌 = member，`read_only` = viewer；legacy 令牌按 admin 处理。
- 会话共享字段只加在 `sessions`，事件里同步到 `session.created` / 新增 `session.shared`（只带 bool，不带正文）。

## 配置（示意）

```yaml
server:
  token: file:~/.config/jiaoag/token        # 兼容：视作 default 用户 / admin
  tokens:
    - name: alice-laptop
      user: alice
      role: member
      value: file:~/.config/jiaoag/tokens/alice
    - name: bob
      user: bob
      role: admin
      value: file:~/.config/jiaoag/tokens/bob
    - name: viewer
      user: ci
      role: viewer                           # 等价于 read_only: true
      value: file:~/.config/jiaoag/tokens/ci

team:
  dir: ~/agent/team-config                   # 跨项目团队资产（git 仓库），可缺省
```

## 功能拆解（按阶段）

### 第一批（先做，不依赖中央运行时）

1. **身份与角色**（核心最小改动）
   - `config.ServerToken` 加 `User`、`Role`；校验（角色白名单、user 非空时不重复等）。
   - `server.Token` 带上 `User`/`Role`；`Principal{TokenName, User, Role, ReadOnly}`（`ReadOnly` 对 viewer 为真）。
   - `guardWrite` / `isWriteCommand` 继续按 `ReadOnly` 拦写；admin-only 动作（删除任意会话、改令牌）走新判定。
   - 握手时把当前 `user`/`role` 告知客户端（`hello` 或 `client.hello` 回包），TUI/Web 状态栏可显示。
2. **审计归因**
   - `domain.AuditRecord` 加 `Principal`；`store.ListAudit` 返回；`jiaoag events` 的 audit JSONL 带 `principal`。
   - 审批裁决 `ResolveApproval` 写 `resolved_by`（来自 `Principal.User`，空则写令牌名）。
   - 写入、命令、外部工具、工具拒绝等既有审计点统一填 `Principal`。
3. **共享会话（只读）**
   - `/share`、`/unshare`（创建时 `-shared`）；协议 `session.share{shared}` + `session.updated`。
   - `session.manage` 对同工作区成员返回共享会话（带 `shared`/`owner` 标记）；订阅只读会话允许 `event.subscribe`，`task.submit` / `approval.resolve` 拒绝（`forbidden`）。
   - TUI/Web：会话列表里区分「我的」与「共享（只读）」，只读会话隐藏输入框与审批按钮。
4. **团队资产（`team.dir`）**
   - `internal/team`：加载 `team.dir` 里的 `prompts/`、`skills/`、`memory.md`；产出 `prompt.Layer` 与额外技能目录。
   - 优先级：内置核心 < 机器 `~/.agents/skills` < **team** < **项目**（沿用技能「后出现者赢」）。
   - 资产 digest 进 `extensions_digest`（与 `.jiaoag` 同样可追溯）；`/status` 列出 team.dir 与条目数；`jiaoag config check` 校验路径与 `team:` 配置。
5. **提升团队记忆**
   - `remember` 工具 schema 加 `target: project | team`（默认 project）。
     - `team` 落点：配了 `team.dir` 写 `team.dir/memory.md`；没配写项目 `.jiaoag/memory/team.md`。
     - 仍产出 diff → 审批 → CAS；`team.dir` 在工作区外，自然走「工作区之外必须审批」。
   - TUI `/team-remember <text>` 直接提议一条。
   - 团队记忆作为独立提示层（`team:memory`）注入；提议出处（会话/用户）记在审计。
6. **`jiaoag team` 子命令**
   - `team status`：team.dir 是否配置、digest、prompts/skills/memory 数量、当前用户的 role。
   - `team users`（或复用 `jiaoag admin token` 加 `--user`/`--role`）：列出令牌绑定的用户与角色。
   - `team share`/`team sessions --shared`：列出共享会话（只读）。
7. **只读观测聚合（说明/脚本为主）**
   - 文档写清：指定一台机器跑 `jiaoag serve` 只给 `viewer` 令牌，其他人用 `jiaoag events -url ...` / `--until-now` / 审计导出汇总；不新增服务端功能。

### 第二批（后做，中央运行时出现后）

- **serve 下发 team bundle**：带摘要签名、可强制版本；`team.dir` 从「本地 git 目录」扩展成「来源」之一（本地目录 / HTTP bundle）。
- 共享会话的实时多客户端视图（同一 serve 上多人订阅同一条共享会话）。
- 反向代理注入 `X-Forwarded-User` 作为可选补充（SSO 部署时用）。

### 不做

- **审批流转 / 转交 / 多人批**（Q2 未选 3）。
- **多人同时操控同一条会话**（共享默认只读，不共享输入权）。
- **逐人 ACL**（共享范围 = 同一工作区，Q1 选 B）。
- **自动提炼团队记忆**（Q4 选 B：必须显式提升并经审批）。
- **独立 team-gateway 进程**（Q5 选 A：仍是 `jiaoag` 二进制里的子命令）。
- **用户密码/OIDC 自建认证**（交给 token + 可选反代头）。

## 需要新增/修订的 ADR（草案）

- **ADR-0069 每用户令牌、角色与审计主体**：`server.tokens[]` 加 `user`/`role`；`Principal` 贯穿；审计加 `principal`、审批加 `resolved_by`；legacy 兼容规则。
- **ADR-0070 会话只读共享**：`sessions.shared`；工作区成员只读可见；不共享控制权；事件与协议变更。
- **ADR-0071 团队资产与团队记忆**：`team.dir` 来源与优先级、digest 进 `extensions_digest`、`remember target: team` 的落点与审批路径、`/team-remember`。

## Issue 草案（实施时拆）

1. `身份与角色：server.tokens 加 user/role，Principal 贯穿 rpc 与审计`
2. `审计归因：audit.principal + approvals.resolved_by，jiaoag events 导出`
3. `共享会话（只读）：/share、同工作区可见、只读订阅`
4. `团队资产：team.dir 加载 prompts/skills/memory 并进 digest/状态`
5. `提升团队记忆：remember target=team、/team-remember、team:memory 提示层`
6. `jiaoag team 子命令：status / 用户令牌 / 共享会话`

## 待实施时再敲定的细节

- 共享会话能否跨工作区全员只读（当前只做同工作区）。
- `/share` 的权限：会话所有者必可；admin 是否可撤回他人共享（建议可）。
- `team` 提示层与项目提示层的相对位置（建议排在 `session:prompt` 之前、`project:*` 之后或之前二选一，实施时对齐 ADR-0012 的层级顺序）。
- 令牌 `user` 为空的历史数据：审计 `principal` 保持空串（不猜人）。
