# ADR-0072：`jiaoag team` 只读团队视图子命令

- 状态：已采纳（v2.98，团队协作 #20）
- 日期：2026-12-23
- 相关：ADR-0053（只读 CLI 直连库）、ADR-0069（每用户令牌与角色）、ADR-0070（会话只读共享）、ADR-0071（团队资产 `team.dir`）

## 背景

团队能力散在配置与几个已有入口里：`team.dir` 配没配、加载了哪些资产、当前令牌是谁什么角色、
哪些会话被共享了，没有一个地方能一眼看全；也没有统一的 `team` 子命令供成员和脚本查询。

本单依赖的三张单（#15 用户/角色、#17 共享会话、#18 团队资产）已落地，只需一个只读聚合入口：
不新增服务端能力、不写库、不拉服务端。

## 决策

1. 统一 CLI 入口新增 `team` 子命令，含三个只读子命令：
   - `jiaoag team status`：团队目录配置与摘要（提示/技能/记忆数、内容摘要）、当前身份；
   - `jiaoag team users`：令牌绑定的用户与角色（不显示明文令牌或哈希）；
   - `jiaoag team sessions [--shared]`：会话列表（`--shared` 只看共享会话，`-workspace`/`-all` 过滤）。
2. 只读且直连数据库：`users`/`sessions` 用 `store.OpenReadOnly` 打开 SQLite（不建库、不迁移）；
   库不存在/未初始化时沿用现有只读 CLI 的提示（「先启动一次 jiaoag」）。`status` 不打开数据库。
   `-db` 可覆盖 `storage.db_path`，两边都做 `~` 展开。
3. `status` 口径与运行时自述/`/status` 一致：复用 `internal/team.Discover` 计算摘要与计数；
   未配置 `team.dir` 时探测当前工作区 `.jiaoag/memory/team.md` 作为兜底记忆。当前身份按
   `Server.ClientToken` 的选择规则从配置取可写令牌（`server.token` → `default/default/admin`，
   否则第一个非只读 `server.tokens[]`），角色走 `EffectiveRole()`。
4. `users` 以库为准：数据库令牌表非空时只列未吊销行（role 空按 `read_only` 推断，只读或 viewer
   归 viewer）；表为空时回退到配置 `Server.AllTokens()`，角色/权限走 `EffectiveRole/EffectiveReadOnly`。
   输出绝不包含 `value` 或 `hash`。
5. `sessions` 读取会话表并沿用 `jiaoag sessions list` 的过滤规则：`-workspace` 默认当前目录，
   `-all` 不按工作区过滤，路径经 `canonicalPath` 比较；`--shared` 只保留共享标记为真的会话。
6. 输出：默认对齐文本表格（人类可读时间 `15:04`/`01-02`、`~` 缩写），`-format json` 输出字段名
   为 snake_case（如 `team_dir`、`fallback_memory`、`read_only`、`updated_at`）。
7. 失败与帮助约定：无参 / `-h` / 帮助返回 0；未知子命令、非法 flag、未知输出格式、多余参数
   返回 2；配置/数据库/读取错误写 stderr（前缀 `jiaoag team <子命令>:`）返回 1。
8. 本单不新增任何写操作（管理令牌继续用 `admin token`），不做 TUI/Web 面板、跨机器聚合或
   git 同步。

## 后果

- 团队成员与脚本用统一入口查看团队状态、令牌身份与共享会话；输出可安全贴到聊天（无凭据）。
- `users` 与 `sessions` 在未启动服务端时也能查；行为与既有只读 CLI 一致。
- `status` 的摘要与 `/status` 同源，但输出是 CLI 文本/JSON，不是事件帧。
- 令牌写操作、团队资产同步与跨机器视图仍不在范围内。

## 备选方案

- 在 TUI/Web 里做团队面板：本单是命令行验收，TUI/Web 面板另立后续。
- 起服务端后经 WS 查询：只读查询不该要求服务端在线；与 `jiaoag sessions` 的直连做法不一致。
- `users` 直接展示配置里的令牌集合：数据库令牌可能已轮换/吊销，以库为准才反映真实生效集合。
