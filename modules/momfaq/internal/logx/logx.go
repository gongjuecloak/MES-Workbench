// Package logx 把运行日志同时写到控制台和数据目录下的日志文件。
// 日志按天命名、超过 20MB 自动滚动，保留最近 5 份，避免长期运行撑爆磁盘。
package logx

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var Logger = log.New(io.Discard, "", log.LstdFlags)

const keepFiles = 5

// Writer 是并发安全的日志文件写入器。
type Writer struct {
	mu       sync.Mutex
	dir      string
	file     *os.File
	path     string
	day      string
	maxBytes int64
}

// allWriter 依次写给每个 writer，任何一个失败都不影响其余的。
// 这是无控制台运行（GUI 双击启动）的关键：此时 os.Stderr 是无效句柄，
// io.MultiWriter 一遇到 stderr 报错就会中断，日志文件会一行都写不进去。
type allWriter struct{ writers []io.Writer }

func (m allWriter) Write(p []byte) (int, error) {
	n := 0
	var lastErr error
	for _, w := range m.writers {
		n2, err := w.Write(p)
		if err != nil {
			lastErr = err
			continue
		}
		n = n2
	}
	if n == 0 && lastErr != nil {
		return 0, lastErr
	}
	return n, nil
}

// Setup 配置全局 log 输出：日志文件（mirrorStderr 为真时同时打到控制台）。
// mirrorStderr 应在「确实有控制台」时才传 true —— GUI 双击启动时应传 false，
// 否则 stderr 写入失败会连带吃掉文件日志。
func Setup(dir string, maxBytes int64, mirrorStderr bool) (*Writer, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建日志目录失败: %w", err)
	}
	day := time.Now().Format("2006-01-02")
	name := filepath.Join(dir, "momfaq-"+day+".log")
	rotate(name, maxBytes)

	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("打开日志文件失败: %w", err)
	}
	w := &Writer{dir: dir, file: f, path: name, day: day, maxBytes: maxBytes}
	if mirrorStderr {
		Logger.SetOutput(allWriter{writers: []io.Writer{os.Stderr, w}})
	} else {
		Logger.SetOutput(w)
	}
	Logger.SetFlags(log.LstdFlags | log.Lmicroseconds)
	Logger.Printf("[log] file=%s rotate_at=%dMB mirror_stderr=%v", name, maxBytes/(1<<20), mirrorStderr)
	return w, nil
}

// Path 返回当前日志路径（滚动后会自动指向新文件）。
func (w *Writer) Path() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.path
}

// Dir 返回日志目录，供「系统日志」页面列出历史文件。
func (w *Writer) Dir() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dir
}

// Write 实现 io.Writer。每次写入前检查跨天与大小，长时间运行也能自动滚动。
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	today := time.Now().Format("2006-01-02")
	if today != w.day {
		w.reopen(filepath.Join(w.dir, "momfaq-"+today+".log"))
		w.day = today
	} else if w.maxBytes > 0 {
		if fi, err := w.file.Stat(); err == nil && fi.Size()+int64(len(p)) > w.maxBytes {
			rotate(w.path, w.maxBytes)
			w.reopen(w.path)
		}
	}
	return w.file.Write(p)
}

func (w *Writer) reopen(name string) {
	_ = w.file.Close()
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		// 极端情况下仍保留一个可用的 stderr，避免日志写入把主流程拖垮。
		w.file = os.Stderr
		w.path = ""
		return
	}
	w.file = f
	w.path = name
}

// Close 关闭文件句柄。
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.file.Close()
}

// rotate 把超限的日志挪成 .1/.2/...，最多保留 keepFiles 份历史。
func rotate(name string, maxBytes int64) {
	fi, err := os.Stat(name)
	if err != nil || fi.Size() < maxBytes {
		return
	}
	for i := keepFiles - 1; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", name, i)
		dst := fmt.Sprintf("%s.%d", name, i+1)
		if _, err := os.Stat(src); err == nil {
			_ = os.Rename(src, dst)
		}
	}
	_ = os.Rename(name, name+".1")
}

// ReadTail 只读日志文件末尾 N 行，不把整份日志读进内存。
func ReadTail(path string, lines int) string {
	if lines <= 0 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 {
		return ""
	}

	pos := fi.Size()
	buf := make([]byte, 64<<10)
	chunks := make([][]byte, 0, 8)
	newlines := 0
	want := lines + 1
	for pos > 0 && newlines < want {
		n := int64(len(buf))
		if pos < n {
			n = pos
		}
		part := make([]byte, n)
		if _, err := f.ReadAt(part, pos-n); err != nil {
			break
		}
		chunks = append(chunks, part)
		newlines += strings.Count(string(part), "\n")
		pos -= n
	}
	var b strings.Builder
	for i := len(chunks) - 1; i >= 0; i-- {
		b.Write(chunks[i])
	}
	parts := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}

// Section 输出一个带分隔线的启动/关闭摘要。
func Section(title string) {
	Logger.Printf("[%s] %s", title, strings.Repeat("-", 46))
}
