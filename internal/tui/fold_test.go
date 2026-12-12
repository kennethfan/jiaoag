package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
)

func longOutput(lines int) domain.ToolResultPayload {
	exit := 0
	var b strings.Builder
	for i := 1; i <= lines; i++ {
		fmt.Fprintf(&b, "line %03d\n", i)
	}
	return domain.ToolResultPayload{ExitCode: &exit, Output: b.String()}
}

func TestLongOutputFoldsIntoClickableLine(t *testing.T) {
	m := newModel(t)
	m.appendOutputPreview(longOutput(30))

	// 12 行预览 + 1 行折叠提示。
	if len(m.dialog) != maxOutputPreviewLines+1 {
		t.Fatalf("对话应有 %d 行，实际 %d", maxOutputPreviewLines+1, len(m.dialog))
	}
	marker := m.dialog[len(m.dialog)-1]
	if !strings.Contains(marker, "还有 18 行") || !strings.Contains(marker, "点击展开") {
		t.Fatalf("折叠行文案不对: %q", marker)
	}
	if len(m.folds) != 1 {
		t.Fatalf("应记下一条折叠，实际 %d", len(m.folds))
	}
}

func TestClickExpandsAndCollapsesFold(t *testing.T) {
	m := newModel(t)
	m.appendOutputPreview(longOutput(30))
	index := len(m.dialog) - 1

	if !m.toggleFoldAt(index) {
		t.Fatal("点折叠行应被识别")
	}
	if len(m.dialog) != (maxOutputPreviewLines + 18 + 1) {
		t.Fatalf("展开后应有全部内容，实际 %d 行", len(m.dialog))
	}
	if !strings.Contains(m.dialog[index], "已展开 18 行") {
		t.Fatalf("展开后的提示不对: %q", m.dialog[index])
	}
	if !strings.Contains(m.dialog[len(m.dialog)-1], "line 030") {
		t.Fatalf("最后一行应是原始输出的尾部: %q", m.dialog[len(m.dialog)-1])
	}

	if !m.toggleFoldAt(index) {
		t.Fatal("再点一次应收起")
	}
	if len(m.dialog) != maxOutputPreviewLines+1 {
		t.Fatalf("收起后应回到折叠态，实际 %d 行", len(m.dialog))
	}
	if !strings.Contains(m.dialog[index], "点击展开") {
		t.Fatalf("收起后的提示不对: %q", m.dialog[index])
	}
}

func TestShortOutputHasNoFold(t *testing.T) {
	m := newModel(t)
	m.appendOutputPreview(longOutput(3))
	if len(m.folds) != 0 {
		t.Fatalf("短输出不该折叠: %+v", m.folds)
	}
	if len(m.dialog) != 3 {
		t.Fatalf("三行输出应原样显示，实际 %d", len(m.dialog))
	}
}

func TestExpandIsCappedWithPointerToLog(t *testing.T) {
	m := newModel(t)
	m.appendOutputPreview(longOutput(400))
	index := len(m.dialog) - 1
	m.toggleFoldAt(index)

	if len(m.dialog) > maxExpandedLines+maxOutputPreviewLines+2 {
		t.Fatalf("展开不该把整个日志铺进来：%d 行", len(m.dialog))
	}
	if !strings.Contains(m.dialog[len(m.dialog)-1], "见输出日志") {
		t.Fatalf("截断时应该指向输出日志: %q", m.dialog[len(m.dialog)-1])
	}
}

func TestClickOnNormalLineDoesNotToggle(t *testing.T) {
	m := newModel(t)
	m.appendOutputPreview(longOutput(30))
	if m.toggleFoldAt(0) {
		t.Fatal("普通行不该被当成折叠行")
	}
}

func TestDialogIndexAtMapsVisualRows(t *testing.T) {
	m := newModel(t)
	m.width = 100
	m.dialog = []string{"first", "second", "third"}
	for _, tc := range []struct{ abs, want int }{{0, 0}, {1, 1}, {2, 2}, {3, -1}, {-1, -1}} {
		if got := m.dialogIndexAt(tc.abs); got != tc.want {
			t.Errorf("abs=%d 应映射到 %d，实际 %d", tc.abs, tc.want, got)
		}
	}
}
