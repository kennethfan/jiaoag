# IM 审批

人不在电脑前时，审批会出现在聊天里；回复一条消息（或点按钮）就完成裁决，不用
打开浏览器。

## 三条通道

| 通道 | 连接方式 | 形态 | 需要什么 |
|---|---|---|---|
| 飞书 | 自建应用长连接（`ws`） | **交互卡片**，按钮「批准一次 / 拒绝」 | `app_id` / `app_secret` / `chat_id` |
| 钉钉 | Stream 模式（官方 SDK） | markdown 消息，**回复 `1` / `2`** | `client_id` / `client_secret` / `robot_code` / `conversation_id` |
| 企业微信 | 智能机器人 aibot 长连接 | markdown 消息，**回复 `1` / `2`** | `bot_id` / `secret` / `chat_id` |

三者都**不需要公网地址、证书或反代**：进程主动连出去，回调从这条连接回来。

只有飞书有按钮，原因是钉钉的互动卡片必须先去卡片平台建模板、企微的卡片回调协议
也不开放；「消息 + 回复 1/2」是三家都能稳定做到的形态。三条通道可以同时开，
同一条审批会各推一份，谁先裁决谁生效（裁决本身是 CAS）。

## 配置

```yaml
im:
  feishu:
    enabled: true
    app_id: cli_xxxxxxxxxxxx
    app_secret: file:~/.config/jiaoag/feishu.secret
    chat_id: oc_xxxxxxxxxxxx
    allowed_users: []          # 可选：留空表示该群里谁点都行

  dingtalk:
    enabled: true
    client_id: dingxxxxxxxxxxxx
    client_secret: file:~/.config/jiaoag/dingtalk.secret
    robot_code: dingxxxxxxxxxxxx
    conversation_id: cidxxxxxxxxxxxx     # 群 openConversationId，不是 chatId
    allowed_staff_ids: []

  wecom:
    enabled: true
    bot_id: botxxxxxxxxxxxx
    secret: file:~/.config/jiaoag/wecom.secret
    chat_id: wrxxxxxxxxxxxx
    allowed_users: []
```

`enabled` 不写时「填了 `client_id` / `bot_id` / `app_id` 就算启用」；显式 `false`
可临时关掉。启用后缺字段会**启动报错**：机器人连不上却安静地不发消息，比启动
失败更难查。

## 一次性设置

### 飞书

1. [开发者后台](https://open.feishu.cn/app) 建**企业自建应用**，抄 `App ID` /
   `App Secret`。
2. 「权限管理」开通 `im:message`（发消息）与 `im:message.receive_v1`（收群消息）。
3. 「事件与回调」→ 订阅方式选**使用长连接接收事件**，订阅 `im.message.receive_v1`
   与回调 `card.action.trigger`。
4. 发布应用，把机器人拉进自己的群，复制群的 `chat_id`。

### 钉钉

1. [开发者后台](https://open-dev.dingtalk.com) 建**企业内部应用**，开「机器人」能力。
2. 抄 `Client ID` / `Client Secret`（应用凭证）与 `robotCode`（机器人页）。
3. 「机器人」页把**消息接收模式**设为 **Stream 模式**（不用填回调 URL）。
4. 把机器人拉进群，取群的 `openConversationId`（可通过「获取群会话」接口或
   机器人回调里的 `conversationId` 得到）。
5. 权限：`机器人发送群聊消息`（`Robot.Message.Write`）用于主动推送。

### 企业微信

1. 企业微信管理后台 → 应用管理 → **智能机器人**，创建机器人，抄 `bot_id` 与
   `secret`。
2. 开启「长连接」接收消息（不需要配置回调 URL）。
3. 把机器人拉进群，取群 `chatid`。

## 消息长什么样

飞书是卡片：

```
┌ 待审批 · 写文件 ────────────────────┐
│ 会话  ses_1f3c…      任务  tsk_9a2b… │
│ 目标  `notes/a.md`                    │
│ 为什么问  工作区外写入需要确认         │
│ [批准一次]  [拒绝]  [查看详情]         │
│ 也可直接回复 1 批准 / 2 拒绝           │
└──────────────────────────────────────┘
```

钉钉与企业微信是文本：

```
【待审批 · 写文件】
会话：ses_1f3c…
任务：tsk_9a2b…
目标：notes/a.md
为什么问：工作区外写入需要确认
详情：https://jiaog.example.com/m/a/v1.abc

回复 1 批准 / 2 拒绝
```

- 「详情」/「查看详情」只在配了 `server.public_url` 时出现——相对路径对方打不开。
  详情页就是 [移动端审批](mobile-approval.md) 那一页。
- 命令类显示整条命令（`shell` 形态显示原文），外部工具显示工具名与参数。
- diff 正文不在消息里：聊天窗口放不下，也不该把代码内容复制到第三方服务器。

## 文本兜底

回复 `1` = 批准一次，`2` = 拒绝。作用于**该会话最近推送的那一条审批**。

同时有多条待办时请回 TUI 或网页——只留一条的用意就是「回复 1 指向明确的对象」。
飞书也保留了这条退路：如果开发者后台把回调订阅方式留成了 HTTP，按钮点不动，
回复仍然能批。

## 裁决的语义

三家都走 `app.ResolveApproval`，与 TUI、网页完全一致：

- 写 `approvals` 表（CAS），发 `approval.resolved` 事件，审计 `actor=user`；
- 只能 `allow_once` / `deny`，**不能** `allow_session`；
- 不支持多块 diff 逐块勾选，多块默认整份；
- `approvals.note` 记「通过飞书/钉钉/企业微信审批」，事后能区分渠道。

## 观测

```sql
-- 最近通过 IM 裁决的审批
SELECT id, task_id, kind, decision, note, resolved_at
FROM approvals
WHERE note LIKE '通过%审批'
ORDER BY resolved_at DESC
LIMIT 20;
```

日志关键字：

- `飞书长连接已就绪` / `企业微信长连接已就绪` / `钉钉 Stream 连接已断开`
- `已推送飞书审批卡片` / `已推送钉钉审批消息` / `已推送企业微信审批消息`
- `推送飞书审批卡片失败`（投递失败只记日志，审批仍在库里）
- `操作者不在允许名单`

## 边界

- **投递失败不影响审批本身**：某条通道挂了，TUI、网页、webhook 与其它通道仍能看到。
- **消息是快照**：审批在别处被裁决后，聊天里的那条不会自动变成「已处理」；飞书再点
  按钮会收到 toast，钉钉/企微再回复 `1` 会因为没有待办而被忽略。
- **不补推**：长连接断开期间错过的审批不会在重连后补发。
- 钉钉/企微**只认文本 `1` / `2`**，不是自然语言。
- 不配 `im.*` 时，对应 SDK 代码不会被调用。
