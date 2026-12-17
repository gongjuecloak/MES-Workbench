package buildinfo

// 构建信息。
//
// 目标只有一个：让「手上这个 exe 到底是哪一版」一眼可见 —— 发布目录里躺着旧 exe、
// 发给别人一个过期版本，这类问题靠界面底部一行字就能挡住。
//
// 三个来源，按可靠性排序：
//   1. 编译期注入（build.bat 用 -ldflags 传 Version/BuildTime/BuildRev）；
//   2. 没有注入时，退回到「exe 文件自身的修改时间」—— 这一条不依赖 git、
//      不依赖 PowerShell、不受区域设置影响，任何机器上都成立；
//   3. 都拿不到才显示 dev。
//
// 前两条任一成立，页面上就不会出现「不知道是哪个版本」的情况。

import (
	"os"
	"runtime"
	"time"
)

var (
	Version   = "dev"
	BuildTime = ""
	BuildRev  = ""
)

// exeModTime 是 exe 文件本身的修改时间，作为版本兜底。
func exeModTime() time.Time {
	exe, err := os.Executable()
	if err != nil {
		return time.Time{}
	}
	st, err := os.Stat(exe)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// VersionLabel 返回适合展示/写日志的版本串，如 v2026.10.27-10:36 (a1b2c3d)。
func VersionLabel() string {
	v := Version
	if v == "" || v == "dev" {
		if t := exeModTime(); !t.IsZero() {
			v = t.Format("2006.01.02-15:04")
		} else {
			v = "dev"
		}
	}
	if BuildRev != "" {
		return "v" + v + " (" + BuildRev + ")"
	}
	return "v" + v
}

// VersionDetail 是给页面脚注用的完整信息（含编译时间与运行平台）。
func VersionDetail() string {
	s := VersionLabel()
	bt := BuildTime
	if bt == "" {
		if t := exeModTime(); !t.IsZero() {
			bt = t.Format("2006-01-02 15:04")
		}
	}
	if bt != "" {
		s += " · 编译于 " + bt
	}
	s += " · " + runtime.GOOS + "/" + runtime.GOARCH
	if Version == "dev" && BuildRev == "" {
		s += " · 未注入版本号"
	}
	return s
}

// NowStamp 统一时间戳格式，便于日志与备份目录对齐。
func NowStamp() string { return time.Now().Format("2006-01-02 15:04:05") }
