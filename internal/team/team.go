// Package team 加载团队资产目录（team.dir）：跨项目共享的提示、技能与记忆。
//
// 形态与项目级扩展（internal/project）同构，但来源是本机配置里显式指定的
// 目录（通常是团队 git 仓库），不需要交互确认。发现本身是纯读操作：不写盘、
// 不建目录；缺失的目录由配置校验拦住，内容损坏时由调用方记录告警并跳过坏项。
package team

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// PromptsDir 是提示片段目录，文件名 *.md 按名字排序拼接。
	PromptsDir = "prompts"
	// SkillsDir 是技能目录，结构与 ~/.agents/skills 一致（skills/<name>/SKILL.md）。
	SkillsDir = "skills"
	// MemoryFile 是团队记忆（追加条目，格式与 MEMORY.md 一致）。
	MemoryFile = "memory.md"
	// SkillFile 是技能目录里必须存在的入口文件。
	SkillFile = "SKILL.md"

	maxPromptFileBytes = 16 << 10
	maxPromptBytes     = 32 << 10
	maxMemoryBytes     = 8 << 10
	// maxEntries 是单次扫描的条目上限，防止超大目录拖慢启动。
	maxEntries = 500
)

// Prompt 是一段团队提示。Path 是相对团队目录的路径（如 prompts/10-style.md）。
type Prompt struct {
	Path string
	Text string
}

// Assets 是一次团队资产发现的结果。
type Assets struct {
	Dir     string
	Prompts []Prompt
	// SkillDirs 是可以直接交给 skills.Load 的容器目录（<team>/skills）；
	// skills.Load 会把容器里的每个子目录当成一个技能。
	SkillDirs []string
	// skills 是容器里含 SKILL.md 的子目录名（已排序）。
	skills []string
	Memory string
	// Digest 覆盖全部团队资产的内容与路径；没有资产时为空。
	Digest string
}

// Empty 报告是否什么都没发现。
func (a *Assets) Empty() bool {
	return a == nil || (len(a.Prompts) == 0 && len(a.skills) == 0 && a.Memory == "")
}

// Summary 返回一行中文描述，用于 /status 与日志。
func (a *Assets) Summary() string {
	if a.Empty() {
		return ""
	}
	var parts []string
	if len(a.Prompts) > 0 {
		parts = append(parts, fmt.Sprintf("提示 %d 个", len(a.Prompts)))
	}
	if len(a.skills) > 0 {
		parts = append(parts, fmt.Sprintf("技能 %d 个", len(a.skills)))
	}
	if a.Memory != "" {
		parts = append(parts, "记忆 1 份")
	}
	return strings.Join(parts, "、")
}

// PromptPaths 返回提示片段的相对路径。
func (a *Assets) PromptPaths() []string {
	if a == nil {
		return nil
	}
	out := make([]string, 0, len(a.Prompts))
	for _, p := range a.Prompts {
		out = append(out, p.Path)
	}
	return out
}

// SkillNames 返回团队技能的目录名（含 SKILL.md 的那些）。
func (a *Assets) SkillNames() []string {
	if a == nil {
		return nil
	}
	return append([]string(nil), a.skills...)
}

// Discover 读取团队目录里的提示、技能与记忆。
//
// 返回的 Assets 尽量完整：单个文件读失败只跳过坏项，并把错误合在一起返回；
// 目录本身不存在/不可读时 Assets 为 nil。调用方按「告警但继续」处理错误。
func Discover(dir string) (*Assets, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("团队目录无法绝对化: %w", err)
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, fmt.Errorf("读取团队目录 %s 失败: %w", abs, err)
	}
	assets := &Assets{Dir: abs}
	var errs []error
	for _, e := range entries {
		if len(entries) > maxEntries {
			errs = append(errs, fmt.Errorf("团队目录条目超过 %d 个，只扫描前 %d 个", maxEntries, maxEntries))
			break
		}
		switch {
		case !e.IsDir() && e.Name() == MemoryFile:
			text, rerr := readFileLimit(filepath.Join(abs, MemoryFile), maxMemoryBytes)
			if rerr != nil {
				errs = append(errs, rerr)
				continue
			}
			assets.Memory = clipTruncated(text, maxMemoryBytes)
		case e.IsDir() && e.Name() == PromptsDir:
			prompts, perrs := readPrompts(filepath.Join(abs, PromptsDir))
			assets.Prompts = prompts
			errs = append(errs, perrs...)
		case e.IsDir() && e.Name() == SkillsDir:
			root := filepath.Join(abs, SkillsDir)
			names, serrs := readSkills(root)
			errs = append(errs, serrs...)
			if len(names) > 0 {
				assets.SkillDirs = []string{root}
				assets.skills = names
			}
		}
	}
	assets.Digest = digest(assets)
	if len(errs) > 0 {
		return assets, errors.Join(errs...)
	}
	return assets, nil
}

func readPrompts(dir string) ([]Prompt, []error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, []error{fmt.Errorf("读取团队提示目录 %s 失败: %w", dir, err)}
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	var out []Prompt
	var errs []error
	used := 0
	for _, name := range names {
		if used >= maxPromptBytes {
			break
		}
		if len(out) >= maxEntries {
			errs = append(errs, fmt.Errorf("团队提示超过 %d 个，只加载前 %d 个", maxEntries, maxEntries))
			break
		}
		remain := maxPromptBytes - used
		limit := maxPromptFileBytes
		if remain < limit {
			limit = remain
		}
		text, rerr := readFileLimit(filepath.Join(dir, name), limit)
		if rerr != nil {
			errs = append(errs, rerr)
			continue
		}
		text = clipTruncated(text, limit)
		if text == "" {
			continue
		}
		out = append(out, Prompt{Path: filepath.ToSlash(filepath.Join(PromptsDir, name)), Text: text})
		used += len(text)
	}
	return out, errs
}

// readSkills 扫描技能容器目录，返回含 SKILL.md 的子目录名（排序）。
func readSkills(dir string) ([]string, []error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, []error{fmt.Errorf("读取团队技能目录 %s 失败: %w", dir, err)}
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, statErr := os.Stat(filepath.Join(dir, e.Name(), SkillFile))
		if statErr != nil || info.IsDir() {
			// 没有 SKILL.md 的目录不是技能：像 ~/.agents/skills 一样静默跳过。
			continue
		}
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out, nil
}

// Digest 让团队资产与项目资产一样可追溯：内容或路径任一变化都会变。
func digest(a *Assets) string {
	if a.Empty() {
		return ""
	}
	var parts []string
	for _, p := range a.Prompts {
		parts = append(parts, "prompt\t"+p.Path+"\t"+hashString(p.Text))
	}
	for _, name := range a.skills {
		body, err := os.ReadFile(filepath.Join(a.Dir, SkillsDir, name, SkillFile))
		if err != nil {
			parts = append(parts, "skill\t"+name+"\tmissing")
			continue
		}
		parts = append(parts, "skill\t"+name+"\t"+hashBytes(body))
	}
	if a.Memory != "" {
		parts = append(parts, "memory\t"+hashString(a.Memory))
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}

func hashString(s string) string { return hashBytes([]byte(s)) }

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// readFileLimit 读一个文件并限制字节数，不做截断（截断由 clipTruncated 决定，
// 以便与「原样读取」区分）。超过上限的部分不继续读。
func readFileLimit(path string, limit int) (string, error) {
	if limit <= 0 {
		return "", nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("读取 %s 失败: %w", filepath.Base(path), err)
	}
	defer f.Close()
	// 多读 1 字节：用来判断是否真的超限（超了才由 clipTruncated 截断并加提示）。
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return "", fmt.Errorf("读取 %s 失败: %w", filepath.Base(path), err)
	}
	return string(data), nil
}

// clipTruncated 在超出字节上限时按 rune 边界截断并附提示，提醒用户精简。
func clipTruncated(s string, limit int) string {
	if len(s) <= limit {
		return strings.TrimSpace(s)
	}
	cut := s[:limit]
	for len(cut) > 0 {
		r, size := utf8.DecodeLastRuneInString(cut)
		if r != utf8.RuneError || size != 1 {
			break
		}
		cut = cut[:len(cut)-size]
	}
	return strings.TrimSpace(cut) + fmt.Sprintf("\n…（超过 %d 字节，已截断；请精简旧条目）", limit)
}
