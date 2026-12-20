package tui

import (
	"strings"
	"testing"
)

func TestStatusLineShowsUserOnlyWhenBound(t *testing.T) {
	m := newModel(t)
	line := stripANSI(m.statusLine(120))
	if strings.Contains(line, "@") {
		t.Fatalf("没有绑定用户时不该显示身份：%q", line)
	}
	m.user = "alice"
	line = stripANSI(m.statusLine(120))
	if !strings.Contains(line, "@alice") {
		t.Fatalf("绑定用户后状态行应显示 @alice：%q", line)
	}
}
