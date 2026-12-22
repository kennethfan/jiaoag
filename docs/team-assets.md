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
8. 团队记忆 `team:memory`
9. 工作区记忆 `workspace:memory`

团队提示只能追加，不能覆盖核心安全边界。

## 观测

- `/status` 的「团队资产」行：目录路径（`~` 缩写）· 提示/技能/记忆数量 · 摘要前 12 位；
  未配置显示「未配置」。
- 运行时自述载荷（`runtime.info`）带 `team_dir` / `team_prompts` / `team_skills` /
  `team_memory` / `team_digest` 字段。
- 任务冻结的 `extensions_digest` 里包含系统提示哈希，所以团队资产内容变了，之后提交的
  任务 digest 也会变。

## 边界

- 加载失败（目录被删、某文件读不了）只告警并跳过坏项，不让任务失败；配置校验仍会在启动时
  拦住「一开始就不存在」的目录。
- 不做同名校验之外的语义解析：技能 frontmatter 沿用 `internal/skills` 的规则。
- 团队记忆的「提升」流程（`remember target: team`、`/team-remember`）另见团队协作 #19。
- 服务端下发资产包留待后续；当前来源是本机目录。
