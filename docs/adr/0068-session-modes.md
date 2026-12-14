# ADR-0068：会话工作模式（plan / work / code）

- 状态：已采纳（v2.92）
- 日期：2026-12-13
- 相关：ADR-0001（信任模型）、ADR-0010（权限只能收紧）、ADR-0012（提示分层与冻结）、ADR-0042（工作区写入免审）

## 背景

同一套工具集要服务两种相反的意图：有时只想让 agent 调查、给方案（不希望它顺手改文件），
有时希望它直接动手改完再自测。此前只能靠提示词叮嘱「先别改」，但工具就在清单里，
模型经常一边说「我先看一下」一边已经调了 `write_file`。

需要一个用户可切换、且**结构性生效**的档位——不靠模型自觉，而是把不该出现的工具
从这一轮的工具清单里摘掉。

## 决策

1. **三个档位**：`plan`（计划）/ `work`（工作，默认）/ `code`（代码）。
2. **档位是会话属性**，落 `sessions.mode`（迁移 0015，`TEXT NOT NULL DEFAULT 'work'`），
   历史会话升级后自动落在 `work`，行为不变。
3. **计划模式裁工具集**（`builtinTools`）：只留 `read_file` / `grep` / `glob` /
   `git_status` / `git_diff` / `git_log` / `skill`；`write_file`、`edit_file`、
   `run_command`、`check_command`、`read_output`、`stop_command`、`remember` 全部不装，
   插件来源整台不装。MCP 保留——LSP 这类只读 server 正是调查主力，外部调用仍走审批
   （`trust: allow` 的 server 例外，见「后果」）。
4. **档位追加一层提示**（`host:mode`），位置紧跟 `builtin:core`：
   plan 要求停在方案，code 要求动手并自测，work **不加层**（默认档不该多付 token）。
5. **不放宽任何权限**：`code` 不降低审批门槛，仍是工作区写入免审 + 敏感路径审批 +
   命令白名单。这是 ADR-0010「权限只能收紧」的延伸：档位只影响能力可见性与语气。
6. **切换入口**：`/mode plan|work|code`、`shift+tab` 循环（work → code → plan → work）、
   Web 顶栏 chip 点击循环。协议 `session.mode` → `session.mode.set`，落 `session.updated`
   事件（带 `mode`），因此回放与跨客户端都能重建。
7. **只影响之后的任务**：agent 在提交时构造，正在跑的任务按提交时冻结的
   `system_prompt_hash` 跑完。重启续跑按会话**当时**的模式重建（不重放历史档位）。
8. **重复设置幂等**：同档位再设一次不写事件，`shift+tab` 连按不会灌垃圾进事件日志。

## 后果

- 计划模式是「结构性」的：模型看不到写工具，不会许下它做不到的承诺；但也意味着
  它无法用 `run_command` 跑只读命令（例如 `go list`）——需要这些能力就切到 work。
- `trust: allow` 的 MCP server 在计划模式下仍会直接执行：信任是整台 server 的，
  档位不改变这一点。想让计划模式绝对只读，就不要给 server `trust: allow`。
- 档位进系统提示 ⇒ 进 `system_hash`，所以「这条任务是在哪个模式下跑的」可以从
  `tasks.system_prompt_hash` 与 agent 事件里区分出来。
- 三档之外没有「自定义档」：需要更细的组合时，改 `agent.write_approval` 与命令白名单，
  不为一次性需求引入第四种模式。

## 备选方案

- **只加提示词、不裁工具**：模型仍会顺手写文件（这正是本 ADR 要解决的问题）。
- **code 档放宽审批**（自动应用一切写入）：与 ADR-0010 冲突；真需要时可用
  `agent.write_approval: off` 显式承担风险，而不是让一个「模式」悄悄放宽。
- **档位存在配置里**（全局）：模式是「这一会儿想怎么用」，不是机器级策略，放全局会
  逼用户每次改配置。
- **第四档 `review`（只读 + 强制出 diff 报告）**：与 plan 区别不足以支撑一个档位。
