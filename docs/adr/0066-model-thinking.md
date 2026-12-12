# ADR-0066：展示并记录模型的思考内容

## 背景

推理模型（DeepSeek R1、vLLM 部署的 Qwen、OpenRouter 上的推理模型、Anthropic 的
extended thinking）会在正文之前输出一段「思考」。这些内容对判断「它为什么这么
做、要不要批准下一步」很有用，但现在被完全丢掉了：

- OpenAI 兼容适配器只读 `delta.content`，`reasoning_content` / `reasoning` 被忽略；
- Anthropic 适配器只认 `text` 与 `tool_use` 块，`thinking` 块被跳过；
- 事件层只有 `assistant.delta` 与 `assistant.message`。

## 决策

1. **归一成 `Chunk.ThinkingDelta`**。OpenAI 兼容侧按 `reasoning_content`
   （DeepSeek/vLLM）→ `reasoning`（OpenRouter）的顺序取；Anthropic 认
   `thinking` 块与 `thinking_delta`。`redacted_thinking` 没有明文，直接跳过。
2. **流式与正文分开**。临时帧是 `assistant.thinking.delta`，正文仍是
   `assistant.delta`；两者都 `Seq=0`，都不落库。
3. **一轮结束后落一条 `assistant.thinking` 事件**（全文 + 轮次 + 字数），
   超过 64 KB 按 rune 截断并标 `truncated`。理由：不落库的话断线重连、第二天
   打开会话就再也看不到当时想了什么；而思考是给人看的，保留它的价值高于省这点
   空间。
4. **思考不进上下文**。`MessagesFromEvents` 不认这类事件，回填给模型会被当成
   它自己说过的话，既浪费 token 又干扰推理。它是纯展示资料。
5. **界面默认折叠**。流式期间展开显示（正在推理时看得见）；正文一开始就折成
   `⋯ 思考（1.2k 字，ctrl+t 展开）`，TUI 用 `ctrl+t` 切换。Web 端用原生
   `<details>`。一千字的思考铺在对话里会把回答顶出屏幕。
6. **多轮之间折成摘要行**。新一轮开始（或收到下一条 `assistant.thinking`）时，
   上一轮折叠成 `⋯ 思考 #N（M 字）`，只有最近一轮可以展开；更早的全文去事件
   日志里看。
7. **Anthropic 只做解析，不主动开启**。启用 extended thinking 需要请求里带
   `thinking.budget_tokens`，且与 `temperature` 互斥——那是另一个取舍，等真有
   需求再加；这里保证「上游给了就能显示」。

## 后果

- 事件体积随推理模型增长：一轮 60 KB 的上限，长会话会明显变大；`retention_days`
  与手动删除会话是现有的控制手段。
- 跨运行时看别人的任务时看不到思考的流式增量（临时帧不进库），只能看到落库的
  全文——与正文的既有行为一致。
- 不同网关字段名不一致（`reasoning_content` vs `reasoning`），这里两种都认；
  将来出现第三个名字需要再加一条分支。
- TUI 与 Web 只显示最近一轮的展开态，历史轮次只有摘要——刻意如此。

## 备选

- **完全不入库**：省空间，但等于「关掉会话就丢」，回放里也看不到。
- **入上下文**：会污染推理，且 Anthropic 的 thinking 块回放需要 signature。
- **默认展开**：干扰阅读，长思考会把回答顶出屏幕。
- **只在 Web 显示**：手机上恰恰最需要看到「它准备干什么」。
