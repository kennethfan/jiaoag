package team

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kennethfan/jiaoag/internal/memory"
	"github.com/kennethfan/jiaoag/internal/patch"
)

// ProjectMemoryRel 是未配置 team.dir 时团队记忆在工作区内的落点（ADR-0071）。
const ProjectMemoryRel = ".jiaoag/memory/team.md"

// MemoryTarget 是一条团队记忆的落点。
//
// 配了 team.dir 就写 team 目录下的 memory.md（跨项目共享）；没配就退回
// 当前项目的 .jiaoag/memory/team.md，由 git 跟着仓库走。
type MemoryTarget struct {
	// Dir 是文件所在根的绝对路径（team.dir 或工作区根）。
	Dir string
	// Rel 是根内的相对路径。
	Rel string
	// Display 是给人看的路径（审批面板、审计、/status 都用它）。
	Display string
	// Shared 表示落点是 team.dir（跨项目），false 表示项目内兜底。
	Shared bool
}

// MemoryLocation 按配置决定团队记忆落点。
func MemoryLocation(teamDir, workspaceRoot string) MemoryTarget {
	if dir := strings.TrimSpace(teamDir); dir != "" {
		abs := dir
		if a, err := filepath.Abs(dir); err == nil {
			abs = a
		}
		return MemoryTarget{Dir: abs, Rel: MemoryFile, Display: "team.dir/" + MemoryFile, Shared: true}
	}
	return MemoryTarget{Dir: workspaceRoot, Rel: ProjectMemoryRel, Display: ProjectMemoryRel}
}

// AppendMemory 校验一条记忆并生成追加后的完整内容（纯函数，不落盘）。
//
// entry 是格式化后的新行（不含结尾换行），content 是合并后的整份文件内容，
// 换行风格跟随旧文件。错误信息直接给用户看。
func AppendMemory(old []byte, exists bool, rawText string, at time.Time) (entry string, content []byte, err error) {
	text := strings.Join(strings.Fields(rawText), " ")
	if text == "" {
		return "", nil, errors.New("记忆内容不能为空")
	}
	if utf8.RuneCountInString(text) > memory.MaxEntryRunes {
		return "", nil, fmt.Errorf("一条记忆最多 %d 字，请拆成多条或精简", memory.MaxEntryRunes)
	}
	if exists && bytes.Contains(old, []byte(text)) {
		return "", nil, errors.New("已经有一条相同内容，不用重复追加")
	}
	entry = memory.FormatEntry(text, at)
	content = bytes.TrimRight(old, "\n")
	if len(content) > 0 {
		content = append(content, '\n')
	}
	content = append(content, entry...)
	content = append(content, '\n')
	if exists {
		content = patch.Normalize(content, patch.LineEndings(old))
	}
	if len(content) > memory.MaxLoadBytes {
		return "", nil, fmt.Errorf("追加后会超过 %d 字节上限；请先删除或精简旧条目", memory.MaxLoadBytes)
	}
	return entry, content, nil
}

// ReadMemory 读取一份团队记忆文件（team.dir/memory.md 或项目内兜底文件）。
//
// 不存在返回 exists=false；超过上限按 rune 边界截断并附提示。供装配层注入
// 团队记忆层与运行时自述使用。
func ReadMemory(dir, rel string) (text string, exists bool, err error) {
	path := rel
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, rel)
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("读取团队记忆 %s 失败: %w", filepath.Base(path), err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", false, fmt.Errorf("读取团队记忆 %s 失败: %w", filepath.Base(path), err)
	}
	if info.IsDir() {
		return "", false, fmt.Errorf("团队记忆 %s 是目录，不是文件", filepath.Base(path))
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxMemoryBytes)+1))
	if err != nil {
		return "", false, fmt.Errorf("读取团队记忆 %s 失败: %w", filepath.Base(path), err)
	}
	text = clipTruncated(string(data), maxMemoryBytes)
	if text == "" {
		return "", false, nil
	}
	return text, true, nil
}

// MemoryAuditDetail 是 /team-remember 写入审计的 detail 结构。
type MemoryAuditDetail struct {
	SessionID string `json:"session_id"`
	Path      string `json:"path"`
	Entry     string `json:"entry"`
	User      string `json:"user,omitempty"`
}

// Marshal 把审计详情编码成 JSON。
func (d MemoryAuditDetail) Marshal() json.RawMessage {
	b, err := json.Marshal(d)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}
