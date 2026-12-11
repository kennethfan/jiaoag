package llm

import (
	"encoding/json"
	"testing"
)

// 缓存断点只打两处：system 块与最后一个工具。断点太多会浪费 Anthropic
// 每请求 4 个断点的额度，太少则覆盖不到工具定义这段稳定前缀。
func TestAnthropicPromptCacheBreakpoints(t *testing.T) {
	req := Request{
		System:   "内置核心提示",
		Messages: []Message{TextMessage(RoleUser, "你好")},
		Tools: []ToolSpec{
			{Name: "read_file", Description: "读文件", Schema: json.RawMessage(`{"type":"object"}`)},
			{Name: "write_file", Description: "写文件", Schema: json.RawMessage(`{"type":"object"}`)},
			{Name: "grep", Description: "搜索", Schema: json.RawMessage(`{"type":"object"}`)},
		},
	}

	on := &anthropicAdapter{name: "anthropic", model: "claude-x", promptCache: true}
	body := encodeAnth(t, on.buildRequest(req, false))
	if n := countCacheControl(body); n != 2 {
		t.Fatalf("开启缓存时应有 2 个断点（system + 最后一个工具），实际 %d：%v", n, body["tools"])
	}

	system := body["system"].([]any)
	if len(system) != 1 {
		t.Fatalf("system 应是 1 个文本块，实际 %d 个", len(system))
	}
	if _, ok := system[0].(map[string]any)["cache_control"]; !ok {
		t.Errorf("system 块应带 cache_control: %v", system[0])
	}

	tools := body["tools"].([]any)
	last := tools[len(tools)-1].(map[string]any)
	if cc, ok := last["cache_control"].(map[string]any); !ok || cc["type"] != "ephemeral" {
		t.Errorf("最后一个工具应带 ephemeral 断点: %v", last)
	}
	for i, raw := range tools[:len(tools)-1] {
		if _, ok := raw.(map[string]any)["cache_control"]; ok {
			t.Errorf("第 %d 个工具不该带断点: %v", i, raw)
		}
	}
}

func TestAnthropicPromptCacheDisabled(t *testing.T) {
	req := Request{
		System:   "内置核心提示",
		Messages: []Message{TextMessage(RoleUser, "你好")},
		Tools:    []ToolSpec{{Name: "read_file"}},
	}
	off := &anthropicAdapter{name: "anthropic", model: "claude-x", promptCache: false}
	if n := countCacheControl(encodeAnth(t, off.buildRequest(req, false))); n != 0 {
		t.Fatalf("关闭缓存时不应出现 cache_control，实际 %d 处", n)
	}
}

func TestAnthropicPromptCacheWithoutTools(t *testing.T) {
	req := Request{System: "只有系统提示", Messages: []Message{TextMessage(RoleUser, "hi")}}
	on := &anthropicAdapter{name: "anthropic", model: "claude-x", promptCache: true}
	body := encodeAnth(t, on.buildRequest(req, false))
	if n := countCacheControl(body); n != 1 {
		t.Fatalf("没有工具时只应有一个 system 断点，实际 %d 处", n)
	}
	if _, ok := body["tools"]; ok {
		t.Errorf("没有工具时不应输出 tools 字段: %v", body["tools"])
	}
}

func encodeAnth(t *testing.T, req anthRequest) map[string]any {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("序列化请求失败: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("反序列化请求失败: %v", err)
	}
	return body
}

func countCacheControl(body map[string]any) int {
	n := 0
	if system, ok := body["system"].([]any); ok {
		for _, block := range system {
			if m, ok := block.(map[string]any); ok {
				if _, has := m["cache_control"]; has {
					n++
				}
			}
		}
	}
	if tools, ok := body["tools"].([]any); ok {
		for _, raw := range tools {
			if m, ok := raw.(map[string]any); ok {
				if _, has := m["cache_control"]; has {
					n++
				}
			}
		}
	}
	return n
}
