package rpc

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/kennethfan/jiaoag/internal/app"
	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/event"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

// replayBatch 是单次回放的分批大小。存储层允许 1..1000，这里取 500 作为
// 折中：首屏不会一次拉太多，积压较多时往返次数也可控。
const replayBatch = 500

// streamBuffer 是本地订阅通道的容量。远程 WS 的积压由服务器连接的写队列
// 吸收；进程内没有网络缓冲，必须自己给一个上限，否则慢消费者会把内存吃光。
const streamBuffer = 256

// tailInterval 是跨运行时补拉事件库的间隔。本地 hub 负责本进程事件（含流式
// delta），库里补拉负责别的运行时写的会话事件；250ms 是「像在同一台机器上」
// 与「每秒 4 次只读查询」的折中。
const tailInterval = 250 * time.Millisecond

// Streams 把「订阅 → 回放 → 快照 → 去重 → 实时」这条链路封成一份实现，
// 输出统一的协议信封。WS 适配器把它写进连接，TUI 直接读这个通道。
type Streams struct {
	app *app.App
	log *slog.Logger
}

func NewStreams(a *app.App, log *slog.Logger) *Streams {
	return &Streams{app: a, log: log}
}

// Subscribe 返回一个只读通道与取消函数。通道关闭表示订阅结束；
// 积压溢出时通道里会先出现一条错误帧再关闭。
func (s *Streams) Subscribe(ctx context.Context, p Principal, in protocol.EventSubscribePayload) (<-chan protocol.Envelope, func(), error) {
	if s.app == nil {
		return nil, nil, &Error{Code: protocol.CodeUnsupported, Message: "服务端尚未接入会话存储"}
	}
	sessionID := domain.SessionID(in.SessionID)
	if !sessionID.Valid() {
		return nil, nil, badRequest("event.subscribe 缺少 session_id")
	}
	sess, err := s.app.GetSession(ctx, sessionID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, nil, notFound(err)
		}
		return nil, nil, internal(err)
	}
	// 默认私有：只有所有者或已共享的会话能被订阅（共享会话对成员只读可见）。
	if !canReadSession(sess, p) {
		return nil, nil, &Error{Code: protocol.CodeForbidden, Message: "这个会话没有共享给你（默认私有）"}
	}
	sharedOnly := !sessionOwnerMatches(sess, p)
	if in.FromSeq < 0 {
		return nil, nil, badRequest("from_seq 不能为负数")
	}

	subCtx, cancel := context.WithCancel(ctx)
	sub := s.app.Hub().Subscribe(sessionID)
	out := make(chan protocol.Envelope, streamBuffer)
	go s.run(subCtx, out, sub, sessionID, domain.Seq(in.FromSeq), in.Batch, sharedOnly)
	return out, cancel, nil
}

func (s *Streams) run(ctx context.Context, out chan<- protocol.Envelope, sub *event.Subscription,
	sessionID domain.SessionID, from domain.Seq, batching bool, sharedOnly bool) {
	defer sub.Close()
	defer close(out)

	sent := from
	// 1) 回放：把 from 之后的既有事件补齐。
	for {
		batch, err := s.app.Replay(ctx, sessionID, sent, replayBatch)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.pushError(ctx, out, protocol.CodeInternal, err.Error())
			return
		}
		if len(batch) > 0 {
			// 整批一帧：客户端一次应用、一次重绘。逐条发送会让几百条历史
			// 变成几百帧，屏幕一行行往上刷。
			items := make([]protocol.StreamEventPayload, 0, len(batch))
			for _, ev := range batch {
				items = append(items, protocol.StreamEventPayload{
					Kind:    string(ev.Type),
					TaskID:  string(ev.TaskID),
					Seq:     int64(ev.Seq),
					Payload: ev.Payload,
				})
				sent = ev.Seq
			}
			if batching {
				if !pushBatch(ctx, out, sessionID, items) {
					return
				}
			} else {
				// 客户端没声明能处理批量：维持一事件一帧的老行为。
				for _, item := range items {
					if !pushStreamEvent(ctx, out, sessionID, item) {
						return
					}
				}
			}
		}
		if len(batch) < replayBatch {
			break
		}
	}

	// 2) 增量订阅补快照：approval.requested 如果发生在 from 之前，回放永远
	// 不会补到它。全量回放（from=0）本身就包含待审批，不需要快照。
	if from > 0 {
		if err := s.pushSnapshot(ctx, out, sessionID, from); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.pushError(ctx, out, protocol.CodeInternal, err.Error())
			return
		}
	}

	// 3) 清空回放期间进入缓冲的事件；已发送过的 seq 直接丢弃。
	for {
		select {
		case ev, ok := <-sub.C():
			if !ok {
				s.reportOverflow(ctx, out, sub)
				return
			}
			if ev.Seq != 0 && ev.Seq <= sent {
				continue
			}
			if sharedOnly && sessionUnshared(ev) {
				s.pushError(ctx, out, protocol.CodeForbidden, "会话已取消共享")
				return
			}
			if !pushEvent(ctx, out, ev) {
				return
			}
			if ev.Seq != 0 {
				sent = ev.Seq
			}
		default:
			goto live
		}
	}

live:
	// 4) 实时推送。缓冲写满意味着消费者跟不上：明确告知，让它带 from_seq 重连。
	//
	// 同时按 tailInterval 从事件库补拉：别的运行时写的会话事件不会经过本地
	// hub，只靠内存订阅会永远看不到。两路按 seq 去重，本地流式 delta（seq=0）
	// 不受影响。
	ticker := time.NewTicker(tailInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !s.tail(ctx, out, sessionID, &sent, sharedOnly) {
				return
			}
		case <-sub.Overflow():
			s.reportOverflow(ctx, out, sub)
			return
		case ev, ok := <-sub.C():
			if !ok {
				s.reportOverflow(ctx, out, sub)
				return
			}
			if ev.Seq != 0 && ev.Seq <= sent {
				continue
			}
			if sharedOnly && sessionUnshared(ev) {
				s.pushError(ctx, out, protocol.CodeForbidden, "会话已取消共享")
				return
			}
			if !pushEvent(ctx, out, ev) {
				return
			}
			if ev.Seq != 0 {
				sent = ev.Seq
			}
		}
	}
}

// sessionUnshared 报告一条事件是否是「取消共享」通知（session.updated 带
// shared=false）。只读旁观者的订阅据此结束（ADR-0070）。
func sessionUnshared(ev domain.Event) bool {
	if ev.Type != domain.EventSessionUpdated {
		return false
	}
	var p domain.SessionUpdatedPayload
	if err := ev.Decode(&p); err != nil || p.Shared == nil {
		return false
	}
	return !*p.Shared
}

// tail 把事件库里 sent 之后的新事件补发出去。返回 false 表示订阅应当结束。
//
// 只按 seq 去重：本地已推送过的事件在这里会被跳过（seq<=sent）；反过来，若
// 补拉先拿到某条事件，本地 hub 随后送达的同一 seq 也会被丢弃。
func (s *Streams) tail(ctx context.Context, out chan<- protocol.Envelope,
	sessionID domain.SessionID, sent *domain.Seq, sharedOnly bool) bool {
	for {
		batch, err := s.app.Replay(ctx, sessionID, *sent, replayBatch)
		if err != nil {
			if ctx.Err() != nil {
				return false
			}
			s.pushError(ctx, out, protocol.CodeInternal, err.Error())
			return false
		}
		for _, ev := range batch {
			if ev.Seq != 0 && ev.Seq <= *sent {
				continue
			}
			if sharedOnly && sessionUnshared(ev) {
				s.pushError(ctx, out, protocol.CodeForbidden, "会话已取消共享")
				return false
			}
			if !pushEvent(ctx, out, ev) {
				return false
			}
			if ev.Seq != 0 {
				*sent = ev.Seq
			}
		}
		if len(batch) < replayBatch {
			return true
		}
	}
}

func (s *Streams) pushSnapshot(ctx context.Context, out chan<- protocol.Envelope, sessionID domain.SessionID, from domain.Seq) error {
	head, err := s.app.LastSeq(ctx, sessionID)
	if err != nil {
		return err
	}
	payload := protocol.EventSnapshotPayload{HeadSeq: int64(head)}
	if int64(from) > int64(head) {
		payload.Reset = true
	} else {
		raws, err := s.app.PendingApprovalPayloads(ctx, sessionID)
		if err != nil {
			return err
		}
		payload.Pending = make([]protocol.StreamEventPayload, 0, len(raws))
		for _, raw := range raws {
			payload.Pending = append(payload.Pending, protocol.StreamEventPayload{
				Kind:    string(domain.EventApprovalRequested),
				Payload: raw,
			})
		}
	}
	if !payload.Reset && len(payload.Pending) == 0 {
		return nil
	}
	env, err := protocol.New(protocol.TypeEventSnapshot, payload)
	if err != nil {
		return err
	}
	env.SessionID = string(sessionID)
	if !send(ctx, out, env) {
		return ctx.Err()
	}
	return nil
}

func (s *Streams) reportOverflow(ctx context.Context, out chan<- protocol.Envelope, sub *event.Subscription) {
	select {
	case <-sub.Overflow():
		s.pushError(ctx, out, protocol.CodeInternal, "事件积压超出缓冲，请带 from_seq 重连")
	default:
	}
}

func (s *Streams) pushError(ctx context.Context, out chan<- protocol.Envelope, code, message string) {
	env, err := protocol.New(protocol.TypeError, protocol.ErrorPayload{Code: code, Message: message})
	if err != nil {
		return
	}
	_ = send(ctx, out, env)
}

// send 在 ctx 结束或消费者长时间不读取时放弃，避免把订阅协程卡死。
func send(ctx context.Context, out chan<- protocol.Envelope, env protocol.Envelope) bool {
	select {
	case <-ctx.Done():
		return false
	case out <- env:
		return true
	}
}

// pushBatch 把一批回放事件发成一帧。外层 Seq 取最后一条，供客户端兜底推进水位。
func pushBatch(ctx context.Context, out chan<- protocol.Envelope,
	sessionID domain.SessionID, items []protocol.StreamEventPayload) bool {
	if len(items) == 0 {
		return true
	}
	env, err := protocol.New(protocol.TypeEventBatch, protocol.EventBatchPayload{Events: items})
	if err != nil {
		return true // 序列化失败不该终止整条订阅
	}
	env.SessionID = string(sessionID)
	env.Seq = items[len(items)-1].Seq
	return send(ctx, out, env)
}

// pushStreamEvent 发送一条已经归一化成 StreamEventPayload 的事件。
func pushStreamEvent(ctx context.Context, out chan<- protocol.Envelope,
	sessionID domain.SessionID, item protocol.StreamEventPayload) bool {
	env, err := protocol.New(protocol.TypeEvent, item)
	if err != nil {
		return true // 单条坏事件不该终止整条订阅
	}
	env.SessionID = string(sessionID)
	env.Seq = item.Seq
	return send(ctx, out, env)
}

func pushEvent(ctx context.Context, out chan<- protocol.Envelope, ev domain.Event) bool {
	env, err := protocol.New(protocol.TypeEvent, protocol.StreamEventPayload{
		Kind:    string(ev.Type),
		TaskID:  string(ev.TaskID),
		Payload: ev.Payload,
	})
	if err != nil {
		return true // 单条坏事件不该终止整条订阅
	}
	env.SessionID = string(ev.SessionID)
	env.Seq = int64(ev.Seq)
	env.TS = ev.At.UnixMilli()
	return send(ctx, out, env)
}
