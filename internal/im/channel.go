package im

import (
	"context"
	"fmt"
	"strings"

	"github.com/kennethfan/jiaoag/internal/domain"
)

// Channel 是一条 IM 通道：能把审批推出去，也能把人的裁决收回来。
//
// 三家能力不一样：飞书有交互卡片（按钮），钉钉与企业微信走「消息 + 回复 1/2」。
// 接口只约定这两件事，形态由各自实现决定——但裁决一律回到同一个 Handler。
type Channel interface {
	// Name 是通道名（feishu / dingtalk / wecom），只用于日志。
	Name() string
	// Start 开始接收回调。实现必须自己重连，不要把错误抛给调用方。
	Start(ctx context.Context, handler Handler)
	// SendApproval 推一条审批。失败只代表这条通道没送到，不影响别的通道。
	SendApproval(ctx context.Context, c Card) error
	// Close 断开连接，可重复调用。
	Close()
}

// Message 是文本类通道（钉钉、企业微信）的正文。
//
// 与飞书卡片内容一致，只是没有按钮：结论仍然是「回复 1 批准 / 2 拒绝」。
// 详情链接只在这条卡片有绝对地址时出现——相对路径对方打不开。
func Message(c Card) string {
	var b strings.Builder
	b.WriteString("【待审批 · " + KindTitle(c.Kind) + "】\n")
	if c.SessionID != "" {
		b.WriteString("会话：" + c.SessionID + "\n")
	}
	if c.TaskID != "" {
		b.WriteString("任务：" + c.TaskID + "\n")
	}
	if label := labelFor(c); label != "" {
		b.WriteString(label + "：" + strings.TrimSpace(c.Summary) + "\n")
	}
	if reason := strings.TrimSpace(c.Reason); reason != "" {
		b.WriteString("为什么问：" + reason + "\n")
	}
	if link := detailLink(c); link != "" {
		b.WriteString("详情：" + link + "\n")
	}
	b.WriteString("\n回复 " + TextApprove + " 批准 / " + TextDeny + " 拒绝")
	return b.String()
}

// SendAll 把一条审批推给所有通道，返回第一个错误（用于日志）。
//
// 任一通道失败都不阻碍其它通道：审批已经在库里，谁先送到谁先被看到。
func SendAll(ctx context.Context, channels []Channel, c Card) error {
	var first error
	for _, ch := range channels {
		if err := ch.SendApproval(ctx, c); err != nil && first == nil {
			first = fmt.Errorf("%s: %w", ch.Name(), err)
		}
	}
	return first
}

// ResolveText 把文本指令映射成裁决，同时要求文本通道知道「哪条待审批」。
//
// 单独抽出来是为了让三家驱动共用同一套语义：只有 1/2 算裁决，其它内容一律
// 忽略（群里聊天不该被当成批准）。
func ResolveText(pending *Pending, conversation, text string) (Item, domain.Decision, bool) {
	decision, ok := ParseText(text)
	if !ok {
		return Item{}, "", false
	}
	item, ok := pending.Get(conversation)
	if !ok {
		return Item{}, "", false
	}
	return item, decision, true
}
