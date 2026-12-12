package tui

import (
	"strings"
	"testing"
)

func TestApproveSessionHintsWhenNoScope(t *testing.T) {
	m := newModel(t)
	m.approval = &approvalView{id: "apr_1", kind: "command", scope: ""}

	next, _ := m.Update(keyMsg("a"))
	got := next.(*Model)
	joined := strings.Join(got.dialog, "\n")
	if !strings.Contains(joined, "只放行这一次") {
		t.Fatalf("没有同类范围时应说明只覆盖这一条: %v", got.dialog)
	}
	if !strings.Contains(joined, "argv + cwd") {
		t.Fatalf("提示里应给出可行的替代写法: %v", got.dialog)
	}
}

func TestApproveSessionSilentWhenScopePresent(t *testing.T) {
	m := newModel(t)
	m.approval = &approvalView{id: "apr_1", kind: "command", scope: "命令 go build"}

	next, _ := m.Update(keyMsg("a"))
	got := next.(*Model)
	if strings.Contains(strings.Join(got.dialog, "\n"), "只放行这一次") {
		t.Fatalf("有范围时不该出现提示: %v", got.dialog)
	}
}
