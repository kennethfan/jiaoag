package team

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
)

// writeJSON 按统一缩进写 JSON（字段全由调用方的结构体标签决定）。
func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// canonicalPath 便于跨工作区比较：解析符号链接后一致才算同一目录。
func canonicalPath(path string) string {
	clean, err := filepath.Abs(path)
	if err != nil {
		clean = filepath.Clean(path)
	}
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return real
	}
	return clean
}

// shortID 把会话 ID 截短到 12 字符（列表里够认人，不占满一列）。
func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// abbrevHome 把家目录前缀缩成 `~`，表格里省宽度。
func abbrevHome(path, home string) string {
	if home != "" && strings.HasPrefix(path, home+string(filepath.Separator)) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}

// when 把毫秒时间戳格式化成表格里好读的短时间。
func when(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	at := time.UnixMilli(ms).Local()
	now := time.Now()
	if at.Year() == now.Year() && at.YearDay() == now.YearDay() {
		return at.Format("15:04")
	}
	return at.Format("01-02")
}

// newTable 建统一的表格输出（列间两个空格）。
func newTable(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
}

// homeDir 返回当前用户家目录；拿不到时返回空串（abbrevHome 会原样输出）。
func homeDir() string {
	home, _ := os.UserHomeDir()
	return home
}

// dash 把空字段显示成 `-`，避免表格里出现空洞。
func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// writeKV 以两列对齐的形式输出键值行。
func writeKV(w io.Writer, rows [][2]string) {
	tw := newTable(w)
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\n", r[0], r[1])
	}
	_ = tw.Flush()
}
