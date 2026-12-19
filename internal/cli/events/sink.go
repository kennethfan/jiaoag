package events

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// sink 是导出目标的抽象：stdout，或一个会被日志轮转挪走的文件。
//
// 轮转这件事只能由写入方处理：外部工具（logrotate / newsyslog）把文件改名
// 后，如果进程还持着旧 fd，继续写下去日志就丢了。所以这里**不长期持有句柄**：
// 每写一行开→追加→关，路径被别人改名后下一行自然落到新文件上。
//
// 早先的做法是常驻一个 fd 并用 os.SameFile 检测 inode 变化，但 Windows 上
// 「文件被打开时不能改名」——logrotate 那一步会直接失败。每行开合换来的
// 代价只是一次 open/close，对导出这种频率完全够用，且两个平台行为一致。
type sink interface {
	writeLine(b []byte) error
	Close() error
}

type streamSink struct{ w io.Writer }

func (s *streamSink) writeLine(b []byte) error {
	_, err := s.w.Write(append(b, '\n'))
	return err
}

func (s *streamSink) Close() error { return nil }

// fileSink 追加写一个文件；句柄按行开合，因此轮转/删除后自动落到新文件。
type fileSink struct {
	path   string
	append bool
	mu     sync.Mutex
}

// openFileSink 准备导出文件。appendMode=false 用于一次性的快照导出（立即
// 截断旧内容并把首行标记为已写），true 用于 -follow（接着写，别把上一段
// 历史抹掉）。
func openFileSink(path string, appendMode bool) (*fileSink, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("解析输出路径失败: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
		return nil, fmt.Errorf("创建输出目录失败: %w", err)
	}
	if !appendMode {
		// 快照导出在打开时就该把旧内容清掉：即使之后一行都没写（空会话），
		// 也不该留着上次的导出。
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return nil, fmt.Errorf("打开输出文件失败: %w", err)
		}
		f.Close()
	}
	return &fileSink{path: abs, append: appendMode}, nil
}

func (s *fileSink) writeLine(b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 一律追加：快照的「覆盖」已在 openFileSink 里做完，这里每次重开不能
	// 再截断，否则同一进程写第二行时第一行会被抹掉。
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("打开输出文件失败: %w", err)
	}
	_, werr := f.Write(append(b, '\n'))
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

func (s *fileSink) Close() error { return nil }

// newSink 按选项选目标：没给 -output 就写 stdout，给了就写文件（-follow 时
// 追加，否则覆盖）。
func newSink(opts options) (sink, error) {
	if opts.output == "" {
		return &streamSink{w: os.Stdout}, nil
	}
	return openFileSink(opts.output, opts.follow)
}
