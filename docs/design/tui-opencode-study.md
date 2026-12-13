# opencode TUI 调研：它为什么看起来更"像个应用"

> 调研对象：`sst/opencode` 的 `packages/tui`（与 `packages/theme`），2026-12 的 master。
> 方法：只读源码（`gh api` 取文件），没有跑起来逐屏对比截图；凡标「目录显示存在」的是从
> 目录结构推断存在该组件，未逐个读实现。对照对象是本仓库 `internal/tui`。

## 0. 结论先说

差距不在"信息多少"，而在**三件事**：

1. **形状**：它的输入区是一个带左右竖边的框，提示行在框内；我们的输入行是一条裸文本。
2. **块结构**：它每条回复是一个带头部元信息、可折叠活动组的块，正文走 markdown；我们把所有东西
   摊平进一个 `[]string` 的对话流，靠前缀区分角色。
3. **层次**：它有一套语义主题（surface 比背景亮一档、border 单独一色、feedback 分四类），
   我们是 8 个散装 SGR 常量 + 斑马纹。

第 4 件才是"能力"：markdown 渲染、语法高亮、可拖拽分栏、30+ 个对话框。这些很贵，而且对
"每天读代码、批 diff"这个场景，收益远小于前三条。

## 1. opencode 的结构

### 1.1 外壳：pane 布局，不是"三段横切"

`component/session-frame.tsx`（已读）：

- 左：竖直会话栏（`session-tabs-rail.tsx`），宽度常量 `SESSION_SIDEBAR_WIDTH`，可开关（`sidebarOpen`）。
- 主区：会话视图（`routes/session/index.tsx`）。
- 右：可选终端 pane（`terminal-pane.tsx`），宽度可拖拽（`createPaneResize`、`PaneResizeHandle`），
  拖拽宽度持久化到 `useStorage().store("layout")`。
- 上面叠 `PanelHost`（浮动面板宿主）、`Dialog`（对话框栈）、`Toast`。
- 宽度预算：`availableWidth = dimensions().width - verticalTabsWidth`，每一层自己算可用宽度，
  而不是像我们那样全局一个 `width` 减去 `top/dock/modal`。

**要点**：它的"固定区"不是行，而是**矩形**。状态信息不必挤在最后一行，可以放到 sidebar、
pane 头、composer 内部。这正是它看起来"信息多但不挤"的原因。

### 1.2 会话视图：滚动与导航是一等公民

`routes/session/index.tsx`（已读，约 1000+ 行）里能看到的机制：

- **锚点滚动**：`saveScrollAnchor` / `restoreScrollPosition` / `anchors.ts` —— 内容变高时
  保持视口停在同一段文字上，不是简单"到底/不到底"两态。我们只有 `scroll int`（距底行数）。
- **按需挂载**：`mount-budget.ts`、`windowTranscript`、`revealOlderRows` —— 只渲染视口附近
  的行，往上翻再补。我们是全量 dialog（上限 500 行）每帧重新折行。
- **跳转与查找**：`message-navigation.ts`、`find-view.tsx`、`jumpToMessage`、`alignMessage` ——
  在长会话里按消息跳、按关键字找。
- **分组**：`grouping/` + `group-view.tsx` + `groupExpanded(groupID, kind)` —— 活动组
  可折叠、状态持久。
- **离底提示**：`isAwayFromBottom` / `toBottom` —— 与我们 `↕ 上翻 N 行 / ↓ N 新行` 同类，
  但它是滚动容器的属性，不是手算的行数。

### 1.3 消息渲染：结构化 part，不是字符串

`routes/session/message-parts.tsx`（目录/签名级）：

- 消息 = 一组 `part`：`text` / `reasoning` / `tool` / `patch` / `file` …，每类有自己的渲染器。
- `activity-summary.ts`（已读全部关键函数）：
  - 组标题是**统计**：`3 commands, 1 edit, 2 thoughts, 4 reads`（`activitySummary`）。
  - 运行中给动词式标签：`Thinking…` / `Running command…` / `Preparing read…`（`busyLabel`）。
  - 没结束的项不进统计，单独报 `active`。
- `patch-diff.tsx`：diff 是独立渲染器（增删底色、块边界），不是文本行。
- `thinking-syntax.ts`：思考内容的显示规则单独一个文件。

**要点**：因为它有 part 结构，才能做到"组标题带统计、正文 markdown、diff 上色"三者共存。
我们的 `dialog []string` 只能承载"已经渲染好的文本"，任何富结构都要靠私有前缀（斑马纹、
工具分组）打补丁，越往后越难加。

### 1.4 composer：带左右竖边的框

`routes/session/composer/index.tsx`（已读关键行）：

```
{...SplitBorder}
border={["left"]}
borderColor={theme.border.base}
```

`ui/border.ts`（已读全文）里的 `SplitBorder`：

```ts
customBorderChars: { ...EmptyBorder, vertical: "┃" }
```

即：左右各一条 `┃`，上下不封口；`footerHints` 渲染在框内底部，格式是
`<b>label</b> <muted>shortcut</muted>`。模型选择是框内的一个可点 chip（`model-options.tsx`）。

对比我们：`renderInputRow` 是一条 `› text▏`，提示行是状态栏里"填空隙"的字符串，放不下就整段丢弃。

### 1.5 对话框体系：30+ 个专门面板

`component/` 目录（目录显示存在）：`dialog-agent`、`dialog-config`、`dialog-mcp`、`dialog-model`、
`dialog-session-list`、`dialog-session-rename`、`dialog-skill`、`dialog-status`、`dialog-theme-list`、
`dialog-timeline`、`dialog-workspace-file-changes`、`dialog-workspaces`、`command-palette`、
`panel-host`、`theme-error-toast`、`todo-item`、`spinner`、`shimmer-text` …

`dialog-status.tsx`（已读全文）只有一件事：列 MCP server 与连接状态（connected / failed /
disabled / needs_auth，四色）。—— 注意它**很克制**：不是把所有信息塞进一个"状态"页。

我们对应物：`/status`（刚做）、`/mcp`、`/ps`、`/allow`、`/sessions`、`/queue`。数量上够用，
缺的是统一的**外观骨架**（标题、分隔线、底栏、滚动窗口各面板各写一遍）。

### 1.6 主题：语义 token，OKLCH 生成

`packages/theme/src/tui/schema.ts`（已读）：surface（`dialog`、`dialog.footer`）、
action variant/state（primary/secondary/destructive × disabled/pressed/focused/selected/hovered）、
feedback kind（error/warning/success/info）、hue 名 + 100–900 色阶、hex 或 `$hue.accent.500` 引用。

`color.ts`（已读）：OKLCH ↔ sRGB 互转 + gamut fit —— 用户给一个主色，整套色阶自动派生。

**要点**：它的"高级感"大半来自**表面分层**（面板比背景亮、对话框比面板亮、边框单独一档），
而不是配色多花哨。我们现在只有 `bg` 与斑马纹 `236`，面板与正文同底，靠分隔线与缩进区分。

### 1.7 状态与用量：对话框，不是常驻

- `/status`：MCP 列表 + 状态（见上）。
- `component/usage.tsx`（已读关键函数）：`useUsageLimits` 拉额度（`go` allowance、按模型
  剩余额度、重置时间、花费 `formatDollars`），`/usage` 里以表格呈现。
- 常驻区只有：composer 内 hints、会话头（标题/模型/分支）、离底提示、toast。

即：**只把"每秒都在变"的东西放常驻，把"想查才看"的放对话框。** 我们反过来：把策略、轮次、
排队、技能、单次模型都塞进最后一行，靠 `drop` 等级硬裁。

## 2. 我们的现状（代码位置）

| 关注点 | 现在 | 位置 |
|---|---|---|
| 布局 | 单列三段：`top`（标签+横线+空行）/ 内容 / `dock`（空行+横线+输入+状态）= 7 行 chrome | `internal/tui/tui.go` `View()` |
| 对话数据 | `dialog []string` 纯文本；样式渲染时按行首前缀施加 | `tui.go`、`style.go` |
| 富结构 | 私有前缀：`\x01` 成员行、`\x02` 汇总行、斑马纹按 `blockKind` | `toolgroup.go` |
| 输入 | 单行 `› text▏`，超宽横向留尾 | `renderInputRow` |
| 状态 | 一行左侧若干 `segment{drop}` + 右侧模型/ctx/token | `renderStatusBar` |
| 面板 | 各自拼字符串，固定高度（10–18 行），无边框、无滚动 | `*_panel.go` |
| 颜色 | 8 个 SGR 常量（plain/strong/accent/ok/warn/err/muted/add/del） | `style.go` |
| 选择/复制 | `viewRows` 屏幕行映射 + 鼠标拖选 + 键盘选择模式 | `select.go` |
| 滚动 | `scroll int`（距底行数）+ `unseen`，按视觉行开窗 | `View()` |

已经踩过的宽度坑（写进报告的教训）：`─`（U+2500）在部分终端是 ambiguous width，
iTerm2 按双宽处理导致整行折行、帧高 +1、底部被顶走；现在用的是 ASCII `-`。
opencode 用的 `┃`（U+2503）同样是 ambiguous width —— 照搬它前必须先在本机 iTerm2/Alacritty
上验证，否则会重演闪烁。

## 3. 差距矩阵

按「改善观感 ÷ 成本」排序。成本单位≈半天。

| # | 项 | 现状 | 目标 | 观感收益 | 成本 | 风险 |
|---|---|---|---|---|---|---|
| 1 | composer 框 | 裸输入行 | 左右竖边 + 框内 hints（模型/ctx/快捷键） | ★★★★★ | 0.5 | 宽度/ambiguous 字符（见上） |
| 2 | 消息块 | `jiaoag:` 前缀 | 提问竖条引用 + 回复头部元信息（模型·耗时·工具数） | ★★★★★ | 1 | 无（纯渲染） |
| 3 | 主题 token | 8 散装色 | surface/text/border/accent/feedback 语义 token + 亮暗两套 | ★★★★ | 0.5–1 | 需重排 `style.go` 与全部调用点 |
| 4 | 工具行对齐 | 一行文本 | 名称左、耗时右对齐、状态图标独立色 | ★★★ | 0.5 | 依赖 1/2 的宽度预算 |
| 5 | 对话框骨架 | 各写一遍 | 统一 `panel` 组件（标题/分隔/滚动/底栏） | ★★★ | 1 | 触及全部 `*_panel.go` |
| 6 | markdown | 纯文本 | 标题/列表/行内码/代码块 + 语言标签 | ★★★★ | 2–3 | 需把 dialog 改成结构化块；引 chroma |
| 7 | 语法高亮 | 无 | chroma 高亮代码块与 diff | ★★★★ | 含在 6 | 二进制体积、暗色主题映射 |
| 8 | 左侧会话栏 | 顶部横标签 | 竖排标签 + 可折叠 | ★★ | 1 | 80 列以下必须自动隐藏 |
| 9 | 锚点滚动 | 距底行数 | 内容变高时锚住文字 | ★★ | 1 | 需重做渲染与滚动模型 |
| 10 | 消息跳转/查找 | 无 | `ctrl+g` 跳消息、`/` 内查找 | ★★ | 1 | 依赖 6 的结构 |
| 11 | toast | 状态栏提示 | 右下浮层 | ★ | 0.5 | 与帧高约束冲突（我们帧高必须恒等于终端高） |
| 12 | 命令面板 | 斜杠补全 | `ctrl+k` 可搜索列表 | ★ | 0.5 | 与斜杠补全重叠 |

## 4. 三阶段方案

### 阶段一「形状」（约 2 天）—— 第一眼最像

1. **composer 框**
   - `renderInputRow` 扩成 3 行：上边不封口，第 1–2 行是输入正文（多行，`shift+enter` 换行），
     每行前置 `┃ `、后置空格补到宽；第 3 行是框内 hints：`模型 · ctx · /status · ?`。
   - 状态栏并入 composer 底行（连接/状态/动作/队列），删除独立的 `dock` 状态行；`dock` 仍是固定
     行数（3–4），保持"帧高恒等于终端高"这条硬约束。
   - 先用 ASCII `|` 验证，再切 `┃`（需在 iTerm2 实测）。
2. **消息块**
   - 提问：`┃ 提问`（accent）→ 正文缩进 2，块底色保留斑马纹。
   - 回复：头部元信息行 `jiaoag · agnes-3.0-flash · 12s · 3 工具`（muted，模型来自
     `assistant.start`，耗时来自首次 `activityAt`，工具数来自本轮分组统计）。
   - 工具行：`⚙ read_file a.go` 左，`✔ 12ms` 右对齐（需要把 `finishToolCall` 的后缀拆成两段）。
3. **主题 token**
   - `style.go` 改成 `theme{surface, surfaceAlt, border, text, muted, accent, ok, warn, err, add, del}`，
     每个 token 一个 SGR 序列；暗/亮两套；`/theme` 切换并写进配置。
   - 面板底色用 `surface`（比背景亮一档），边框用 `border`——这一步负责"层次感"。

验收：`?` 面板、审批面板、`/status` 都换成同一个 `panel` 骨架；截图与现在的差异一眼可见。

### 阶段二「结构」（约 2 天）

4. **对话改为结构化块**（关键改造）
   - `dialog []string` → `[]block`：`{kind: prompt|assistant|tool|meta|note, text, meta...}`。
   - 保留一个 `textOf(block)` 适配器，让复制、折叠、分组前缀逻辑先跑通，再逐步迁移到字段。
   - 这一步是 markdown 与"每块独立渲染"的前置条件。
5. **统一 panel 组件**：标题 + 分隔线 + 滚动窗口 + 底栏，替换 9 个面板各自实现。

验收：渲染层不再依赖行首字符判断类型；`toolgroup` 的私有前缀可以退役。

### 阶段三「渲染」（约 3–4 天）

6. **markdown**：自写子集（标题、无序/有序列表、行内码、围栏代码块、表格可选），
   不引第三方渲染器；块内按宽度折行。
7. **语法高亮**：`github.com/alecthomas/chroma/v2`，只在渲染代码块时调用；暗色主题映射到我们的 token。
8. 可选：左侧会话栏（80 列以下自动隐藏）、锚点滚动。

## 5. 明确不建议照搬

- **可拖拽分栏 + 右侧终端 pane**：我们的使用场景是"在项目里问一句、批一个 diff"，终端在
  另一个窗口；引入 pane 会把宽度预算、帧高约束、鼠标选择三件事同时复杂化。
- **30+ 对话框**：数量不是目标；我们现在 9 个够用，缺的是统一外观。
- **完整主题引擎（OKLCH 色阶派生）**：收益是"用户能配主色"，成本是一整套颜色科学；
  两套手写调色板性价比更高。
- **按需挂载（mount-budget）**：我们 dialog 上限 500 行，全量折行的开销在 1ms 级；
  那是为"几万行会话"设计的，不是我们的瓶颈。

## 6. 工作量汇总与推荐

| 阶段 | 内容 | 估算 |
|---|---|---|
| 一 | composer 框 + 消息块 + 主题 token | 2 天 |
| 二 | 结构化对话 + 统一面板 | 2 天 |
| 三 | markdown + chroma 高亮 | 3–4 天 |

推荐先做**阶段一**：它不改数据模型，风险最低，而"看起来像不像一个应用"的差异有 70% 在这里。
阶段二是给阶段三铺路，单独做也有收益（面板统一后视觉更整），但用户感知不如阶段一直接。

## 7. 附：阶段一目标样张

```
┃ 把 stats.Sum 的循环边界修掉
┃
jiaoag · agnes-3.0-flash · 12s · 3 工具
  … 我先看一眼 stats.go 里的循环。
  ⚙ 3 次调用 · read_file×2 edit_file · 1.2s            点击展开
  ✔ 已完成 · 2 轮 · 输入 9.9k / 输出 127 · 12s
┃
┃ ─────────────────────────────────────────────────────────────
┃ › 再帮我补一个测试_
┃ agnes-3.0-flash  ctx 5.6k/30k  [运行中]  ⏱ 3s 执行 edit_file
```

（`┃` 是候选边框字符，落地前需在 iTerm2 上验证宽度；不行则退回 ASCII `|`。）
