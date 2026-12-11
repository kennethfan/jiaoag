package events

import (
	"fmt"
	"strings"
)

// resolveSessionPrefix 把列表里看到的短 id 补全成完整 id。
//
// 与 `jiaoag sessions` 的 resolveID 同语义：完整 id 命中直接用；否则按前缀
// 匹配，唯一才算成功，多条时报「请多给几位」并列出候选——静默挑第一个是最
// 容易导错会话的做法。
func resolveSessionPrefix(ids []string, prefix string) (string, error) {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return "", fmt.Errorf("会话 id 不能为空")
	}
	var hits []string
	for _, id := range ids {
		if id == prefix {
			return id, nil
		}
		if strings.HasPrefix(id, prefix) {
			hits = append(hits, id)
		}
	}
	switch len(hits) {
	case 0:
		return "", fmt.Errorf("没有匹配 %q 的会话", prefix)
	case 1:
		return hits[0], nil
	default:
		return "", fmt.Errorf("%q 匹配到 %d 条会话，请多给几位：%s", prefix, len(hits), strings.Join(hits, ", "))
	}
}
