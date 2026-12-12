# 移动端审批

手机上批一条待审批（diff / 命令 / 外部工具），不用打开电脑。

想更省一步（在飞书群里直接点按钮，连浏览器都不用开），见
[`docs/im-approval.md`](im-approval.md)。

## 为什么是「审批票据」

手机上往往只有一条 IM 通知和一个链接。如果链接里放访问令牌，那等于把整台机器
的钥匙塞进聊天记录；如果只放审批 id，任何拿到链接的人都能改。所以链接里放的是
**一张票据**：

- 它只覆盖**一条**审批、**一次**裁决；
- 默认 30 分钟过期（`server.approval_ticket_ttl`，范围 1m–24h）；
- 只能 `allow_once` 或 `deny`，**不能** `allow_session`（那是「本会话内都批准」，
  必须在桌面端做）；
- 不入库：票据是 HMAC 签名的一段文本，多个运行时共用同一把密钥即可验签。

## 启用

```yaml
server:
  listen: 0.0.0.0:8788
  token: file:~/.config/jiaoag/token
  tls_cert: ~/.config/jiaoag/tls/cert.pem
  tls_key: ~/.config/jiaoag/tls/key.pem
  # 外部能访问到的地址（不一定是公网，局域网/Tailscale 地址同样可以）
  public_url: https://jiaoag.example.com
  # 可选：不配则自动生成 32 字节到数据目录的 approval.secret（0600）
  # approval_secret: file:~/.local/share/jiaoag/approval.secret
  # approval_ticket_ttl: 30m
```

再给 webhook 配一个端点（`notify.webhooks`），审批发起时会推送一条带
`approval_url` 的通知。链接形如：

```
https://jiaoag.example.com/m/a/v1.eyJhcHByb3ZhbF9pZCI...
```

没有 `public_url` 也能用：票据照样生成，通知里改给相对路径
`approval_path: /m/a/<票据>`，由接收端（IM 机器人、脚本）自己拼主机名。
适合「地址不稳定、不想写死在配置里」，或想先看通知再决定从哪个入口打开。

注意事项：

- **必须走 HTTPS 或反代**。票据在 URL 里，明文 HTTP 等于公开它；`docs/tls.md`
  里两种方式都写了。
- `public_url` 的主机会自动加入 WS 的 `Origin` 白名单，否则手机浏览器的握手会被拒。
- 内嵌 TUI（裸跑 `jiaoag`）没有 HTTP 监听，手机打不开 `/m/`；移动端审批需要
  `jiaoag serve` 常驻。

## 页面能做什么

| 入口 | 鉴权 | 能力 |
|---|---|---|
| `GET /m/a/<票据>` | 票据 | 显示这一条审批、批准一次 / 拒绝 |
| `GET /m/a/<票据>/state` | 票据 | 轮询状态：`pending` / `resolved` / `expired` + 原始载荷 |
| WS `?ticket=<票据>` | 票据 | 只允许 `client.hello`、`ping`、`approval.resolve`（id 与会话必须匹配） |

页面上：

- diff 按行着色显示（`+` 绿 / `-` 红 / `@@` 蓝），多块审批**默认全选**——手机屏
  幕做不了逐块取消，需要细粒度时回桌面端；
- 命令类显示 `argv`（或 `shell` 原文）、`cwd`、`backend`、超时；
- 外部工具显示 `tool` / `source` / `args`。

**打开链接本身不做任何裁决**：页面是先加载、再由 JS 轮询状态。IM 的链接预览
机器人抓一次页面不会误批。

## 安全语义

- 票据过期后：页面仍可读到最终状态（`expired`），但 WS 握手直接 401，不能再裁决。
- 票据只能碰到它自己的那条审批：换成别的 `approval_id` 或别的 `session_id` 都是
  `forbidden`。
- 票据不限制在本机使用：拿到链接的人就能批这一条。所以**别把链接贴进群聊**，
  私聊或用只给自己看的通道。
- 审计里这次裁决的 `actor` 仍是 `user`，`approvals` 表记录 `decision` / `note`，
  与桌面端裁决无法区分——这是有意的：谁批的都该是「用户」。

## 排障

| 现象 | 原因 |
|---|---|
| webhook 里只有 `approval_path` | 没配 `server.public_url`：自己拼成 `http(s)://<主机>:<端口>/m/a/<票据>` |
| webhook 里两个都没有 | 没有票据密钥（`approval.secret` 读不出来），看启动日志 |
| 页面 404 | 票据被截断（IM 客户端改写链接）、签名不匹配、或换了数据目录导致密钥不同 |
| 点了批准没反应 | 票据过期，或页面与 `public_url` 的域名不同（Origin 不匹配） |
| 手机上 `ws` 握手 403 | `public_url` 的主机名与实际访问域名不一致 |
