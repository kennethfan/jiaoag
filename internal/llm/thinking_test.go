package llm

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func joinedThinking(chunks []Chunk) string {
	var out string
	for _, c := range chunks {
		out += c.ThinkingDelta
	}
	return out
}

func TestOpenAIStreamCarriesReasoningContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(t, w,
			`data: {"choices":[{"delta":{"reasoning_content":"先看文件"}}]}`+"\n\n",
			`data: {"choices":[{"delta":{"reasoning_content":"，再改"}}]}`+"\n\n",
			`data: {"choices":[{"delta":{"content":"好的"}}]}`+"\n\n",
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":6}}`+"\n\n",
			"data: [DONE]\n\n",
		)
	}))
	defer srv.Close()

	a := newOpenAI("test", srv.URL, "sk", "gpt-test", srv.Client())
	chunks, err := collectStream(t, a, Request{Model: "gpt-test"})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if got := joinedThinking(chunks); got != "先看文件，再改" {
		t.Fatalf("思考内容不对: %q", got)
	}
	if got := joinedText(chunks); got != "好的" {
		t.Fatalf("正文不应混入思考: %q", got)
	}
}

// OpenRouter 用 reasoning 而不是 reasoning_content，两个字段都要认。
func TestOpenAIStreamCarriesReasoningField(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(t, w,
			`data: {"choices":[{"delta":{"reasoning":"想一想"}}]}`+"\n\n",
			`data: {"choices":[{"delta":{"content":"答"}}]}`+"\n\n",
			"data: [DONE]\n\n",
		)
	}))
	defer srv.Close()

	a := newOpenAI("test", srv.URL, "sk", "m", srv.Client())
	chunks, err := collectStream(t, a, Request{Model: "m"})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if got := joinedThinking(chunks); got != "想一想" {
		t.Fatalf("reasoning 字段未透传: %q", got)
	}
	if got := joinedText(chunks); got != "答" {
		t.Fatalf("正文不对: %q", got)
	}
}

func TestAnthropicStreamCarriesThinkingBlocks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(t, w,
			`event: message_start
data: {"type":"message_start","message":{"model":"claude-test","usage":{"input_tokens":3,"output_tokens":0}}}`+"\n\n",
			`event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"先读"}}`+"\n\n",
			`event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"再写"}}`+"\n\n",
			`event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":"完成"}}`+"\n\n",
			`event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"了"}}`+"\n\n",
			`event: content_block_stop
data: {"type":"content_block_stop","index":1}`+"\n\n",
			`event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":9}}`+"\n\n",
			`event: message_stop
data: {"type":"message_stop"}`+"\n\n",
		)
	}))
	defer srv.Close()

	a := newAnthropic("test", srv.URL, "sk-ant", "claude-default", srv.Client(), false)
	chunks, err := collectStream(t, a, Request{Model: "claude-test"})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if got := joinedThinking(chunks); got != "先读再写" {
		t.Fatalf("thinking 块未透传: %q", got)
	}
	if got := joinedText(chunks); got != "完成了" {
		t.Fatalf("正文不对: %q", got)
	}
}

// redacted_thinking 没有明文，不能当成空思考塞给界面。
func TestAnthropicStreamSkipsRedactedThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(t, w,
			`event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"zzz"}}`+"\n\n",
			`event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":"ok"}}`+"\n\n",
			`event: message_stop
data: {"type":"message_stop"}`+"\n\n",
		)
	}))
	defer srv.Close()

	a := newAnthropic("test", srv.URL, "sk-ant", "claude-default", srv.Client(), false)
	chunks, err := collectStream(t, a, Request{Model: "m"})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if got := joinedThinking(chunks); got != "" {
		t.Fatalf("redacted 不该产生思考文本: %q", got)
	}
	if got := joinedText(chunks); got != "ok" {
		t.Fatalf("正文不对: %q", got)
	}
}
