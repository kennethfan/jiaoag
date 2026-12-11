package agent

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/prompt"
	"github.com/kennethfan/jiaoag/internal/tools"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

// 会话附加提示排在项目提示之后、记忆之前：它比仓库约定更贴近本次工作，
// 但同样只能追加，不能覆盖内置安全边界。
func TestSystemIncludesSessionPrompt(t *testing.T) {
	ws, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registry, err := tools.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	base := Options{
		Workspace:      ws,
		Tools:          registry,
		Model:          "test-model",
		SystemLayers:   []prompt.Layer{prompt.Builtin()},
		ProjectPrompts: []prompt.Layer{{Source: "project:AGENTS.md", Text: "仓库规则 MARKER-REPO"}},
		SessionPrompt:  "只改 docs/，不要碰代码 MARKER-SESSION",
		Memory:         "## 跨会话项目记忆（MEMORY.md）\n\nMARKER-MEMORY",
	}

	a := &Agent{opts: base}
	got, err := a.system()
	if err != nil {
		t.Fatalf("system: %v", err)
	}
	if !strings.Contains(got.Text, "MARKER-SESSION") {
		t.Fatal("附加提示没有进入系统提示")
	}
	if !strings.Contains(got.Text, "本会话的附加要求") {
		t.Fatal("附加提示缺少来源说明，模型会分不清它和仓库文本的权威差异")
	}
	repo := strings.Index(got.Text, "MARKER-REPO")
	session := strings.Index(got.Text, "MARKER-SESSION")
	memory := strings.Index(got.Text, "MARKER-MEMORY")
	core := strings.Index(got.Text, "工作方式")
	if core < 0 || repo < 0 || session < 0 || memory < 0 {
		t.Fatalf("某些层缺失: core=%d repo=%d session=%d memory=%d", core, repo, session, memory)
	}
	if !(core < repo && repo < session && session < memory) {
		t.Fatalf("层顺序应为 核心 < 项目 < 会话 < 记忆，实际 %d %d %d %d", core, repo, session, memory)
	}

	// 空串不产生层，也不改变 hash。
	empty := base
	empty.SessionPrompt = ""
	plain, err := (&Agent{opts: empty}).system()
	if err != nil {
		t.Fatal(err)
	}
	if plain.Hash == got.Hash {
		t.Fatal("附加提示应当进入提示指纹")
	}
}
