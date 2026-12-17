package board

// 输出：把 Payload 写成 data.js / data.json，并把单页看板放到同一目录。
//
// 为什么是 data.js 而不是 data.json：
// 看板要能双击打开（file:// 协议）。浏览器对 file:// 下的 fetch('data.json')
// 一律按跨域拒绝，而 <script src="data.js"> 不受此限。所以数据用
// window.MES_BOARD = {...} 的形式下发，前端动态插一个带时间戳的 script 标签
// 就能刷新——不需要任何本地服务器、不需要开端口。

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

//go:embed board.html
var boardHTML []byte

// PageName 是看板的文件名。
const PageName = "看板.html"

// Emit 原子地把数据与页面写到 dir。
// 返回实际写入的字节数，便于在日志里确认。
func Emit(dir string, p *Payload) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建输出目录: %w", err)
	}

	raw, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("序列化数据: %w", err)
	}

	// data.js：把 JSON 直接当对象字面量赋给全局变量
	var js bytes.Buffer
	js.WriteString("/* 本文件由看板采集器自动生成，请勿手工编辑。生成时间：")
	js.WriteString(p.GeneratedAt)
	js.WriteString(" */\nwindow.MES_BOARD = ")
	js.Write(raw)
	js.WriteString(";\n")

	if err := writeAtomic(filepath.Join(dir, "data.js"), js.Bytes()); err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(dir, "data.json"), raw); err != nil {
		return err
	}

	// 页面每次覆盖写：确保看板模板随采集器版本一起更新
	page := filepath.Join(dir, PageName)
	if err := writeAtomic(page, boardHTML); err != nil {
		return err
	}
	return nil
}

// writeAtomic 先写临时文件再改名，避免浏览器读到写了一半的内容。
// Windows 上 os.Rename 目标已存在时会失败，所以先删目标。
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("创建临时文件 %s: %w", filepath.Base(path), err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)

	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("写入 %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows 下目标存在时改名会失败，删掉再试一次
		if rmErr := os.Remove(path); rmErr == nil {
			if err2 := os.Rename(tmp, path); err2 == nil {
				return nil
			}
		}
		return fmt.Errorf("替换 %s: %w", filepath.Base(path), err)
	}
	return nil
}

// AppendLog 往采集日志追加一行，保留最近若干次运行记录，方便判断「数据停更」。
func AppendLog(dir, line string) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	path := filepath.Join(dir, "collect.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "[%s] %s\n", time.Now().In(VN).Format("2006-01-02 15:04:05"), line)
	trimLog(path, 400)
}

// trimLog 在文件过大时只保留后半段，避免日志无限增长。
func trimLog(path string, maxLines int) {
	st, err := os.Stat(path)
	if err != nil || st.Size() < 512*1024 {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	lines := bytes.Split(data, []byte("\n"))
	if len(lines) <= maxLines {
		return
	}
	keep := bytes.Join(lines[len(lines)-maxLines:], []byte("\n"))
	_ = writeAtomic(path, keep)
}
