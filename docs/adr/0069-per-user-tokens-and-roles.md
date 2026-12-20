# ADR-0069：每用户令牌、角色与身份贯穿

- 状态：已采纳（v2.93，团队协作 #15）
- 日期：2026-12-20
- 相关：ADR-0029（多令牌与只读权限）、ADR-0060（令牌落库、轮换与限速）、`docs/design/team-collaboration.md`

## 背景

团队协作下需要回答「谁在操作」，并区分普通成员与管理员；现有令牌只有 `read_only` 一档，
没有用户与角色的概念，`Principal` 只带令牌名与只读标记，握手也不告诉客户端自己是谁。

## 决策

1. `server.tokens[]` 的每个令牌新增可选 `user`（显示名，可空）与 `role`（`admin` / `member` / `viewer`）。
   一个令牌绑一个人，一人可多令牌。
2. 兼容：`server.token` 视作 `default` 用户 + `admin`；不写 `role` 时按 `read_only` 推断
   （可写 = `member`，只读 = `viewer`）；旧库记录同理。
3. 冲突取严：`read_only: true` 与 `role: admin/member` 同时出现时按 `viewer` 生效，不静默放宽。
4. `Principal` 扩展为 `{TokenName, ReadOnly, User, Role, ApprovalOnly, SessionOnly}`；
   契约层 `rpc.Service` 的每个方法都接收它。新增集中判定 `Principal.IsAdmin()`。
   进程内本地调用（owner）视为 `admin`、无显示名；审批票据两者皆为 `admin`。
5. 数据库令牌表加 `user` / `role` 两列（迁移 0016），按既有「以库为准 + 版本轮询 / SIGHUP」规则加载。
6. 握手 `hello` 载荷增加 `user` / `role` 字段（均可空）；TUI 状态行与 Web 顶栏显示 `@user`
   （用户名为空时不显示）。
7. `jiaoag admin token create` 增加 `--user` / `--role`；`token list` 增加用户与角色列，不输出明文。

## 后果

- 不改审计与审批的落库格式——归因字段（`audit.principal` / `approvals.resolved_by`）留待下一张单。
- 本步不新增任何「仅管理员」动作，只提供 `IsAdmin()` 供后续功能使用。
- 不引入用户表：用户就是令牌上的字符串；需要更强身份时再考虑 SSO/反代头。

## 备选方案

- 独立用户表 + 成员管理：改动更大，单机/小团队不必要。
- 直接把 `read_only` 改名成 `scope`：会破坏旧配置，不取值。
- 角色放在数据库外（配置独有）：与「令牌以库为准」冲突，易出现两套真相。
