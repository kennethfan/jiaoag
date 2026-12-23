package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/kennethfan/jiaoag/internal/memory"
	"github.com/kennethfan/jiaoag/internal/team"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

const rememberVersion = "2"

// NewRemember 返回跨会话记忆的追加工具（只写项目级 MEMORY.md）。
func NewRemember(ws *workspace.Workspace) Tool { return &rememberTool{ws: ws} }

// NewRememberWithTeam 返回支持 target: team 的记忆工具：teamDir 是 team.dir
// 展开后的路径；空串表示未配置，此时团队记忆落到项目内的
// .jiaoag/memory/team.md（ADR-0071）。
func NewRememberWithTeam(ws *workspace.Workspace, teamDir string) Tool {
	return &rememberTool{ws: ws, teamDir: teamDir}
}

type rememberTool struct {
	ws      *workspace.Workspace
	teamDir string
}

type rememberArgs struct {
	Text   string `json:"text"`
	Target string `json:"target,omitempty"`
}

func (t *rememberTool) Spec() Spec {
	return Spec{
		Name: "remember",
		Description: "把值得跨会话保留的事实追加成一条记忆。默认（target=project）追加到工作区根目录的 " +
			memory.FileName + "；target=team 追加到团队记忆（team.dir/memory.md，未配置 team.dir 时为 " +
			team.ProjectMemoryRel + "），跨项目共享，必须经人工审批。" +
			"适合：构建/测试命令、目录约定、踩过的坑、已定决策；不适合临时进度或会话历史。" +
			"调用不会立刻落盘：用户会先看到 diff 并决定是否批准。",
		Version: rememberVersion,
		Effects: []Effect{EffectProposeWrite},
		Schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "text": {"type": "string", "description": "一条独立成立的事实，尽量一句话；超过 500 字会被拒绝"},
    "target": {"type": "string", "enum": ["project", "team"], "description": "写到哪：project（默认）写项目 MEMORY.md；team 写团队记忆，供所有项目共享"}
  },
  "required": ["text"]
}`),
	}
}

func (t *rememberTool) Prepare(ctx context.Context, call Call) (Prepared, error) {
	if err := ctx.Err(); err != nil {
		return Prepared{}, err
	}
	var args rememberArgs
	if err := decodeArgs(call, &args); err != nil {
		return Prepared{}, err
	}
	switch args.Target {
	case "", "project":
		return t.prepare(call, args, t.ws, memory.FileName, memory.FileName, "", false)
	case "team":
		loc := team.MemoryLocation(t.teamDir, t.ws.Root())
		if !loc.Shared {
			return t.prepare(call, args, t.ws, loc.Rel, loc.Display, "", true)
		}
		teamWS, err := workspace.New(loc.Dir)
		if err != nil {
			return Prepared{}, fmt.Errorf("团队目录 %s 不可用: %w", loc.Dir, err)
		}
		// team.dir 在工作区之外：Base 告诉上层落盘根；Path 只用于展示。
		return t.prepare(call, args, teamWS, loc.Rel, loc.Display, loc.Dir, true)
	default:
		return Prepared{}, invalidArgs(call.Name, "target 只支持 project 或 team，当前为 %q", args.Target)
	}
}

func (t *rememberTool) prepare(call Call, args rememberArgs, ws *workspace.Workspace,
	rel, display, base string, requireApproval bool) (Prepared, error) {
	abs, err := ws.Resolve(rel)
	if err != nil {
		return Prepared{}, err
	}
	old, exists, err := ws.Snapshot(rel)
	if err != nil {
		return Prepared{}, err
	}
	_, newContent, err := team.AppendMemory(old, exists, args.Text, time.Now())
	if err != nil {
		return Prepared{}, invalidArgs(call.Name, "%s：%s", display, err.Error())
	}
	change, err := buildChange(call.Name, display, rel, "", base, old, exists, newContent)
	if err != nil {
		return Prepared{}, err
	}
	change.RequireApproval = requireApproval
	return Prepared{Call: call, Spec: t.Spec(), Args: args, Paths: []string{abs}, Change: change}, nil
}

func (t *rememberTool) Execute(ctx context.Context, p Prepared) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return Result{Content: "remember 必须经过审批：落盘由上层在批准后调用 workspace.Write 完成", IsError: true}, nil
}
