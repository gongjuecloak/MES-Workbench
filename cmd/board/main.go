// 生产看板采集器。
//
// 职责单一：按固定间隔把 SMOM 的只读查询结果写成静态文件，供同目录的
// 看板.html 读取。不监听端口、不提供服务、不缓存业务状态。
//
// 两种跑法：
//
//	board-collect.exe                常驻，默认每 60 秒采集一次（关掉窗口即停）
//	board-collect.exe -once          采一次就退出，适合交给 Windows 任务计划程序
//	board-collect.exe -open          采完自动打开看板（首次使用时方便）
//
// 连接信息不写在任何配置文件里：它复用工作台的 _data/connection.vault，
// 由 crefs.AutoUnlock 在本机解密，密码不会以明文落到磁盘或命令行的历史里。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"smom-helper-workbench/internal/board"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/model"
)

func main() {
	var (
		once      = flag.Bool("once", false, "采集一次后退出（供任务计划程序调用）")
		interval  = flag.Duration("interval", 60*time.Second, "常驻模式下的采集间隔")
		outDir    = flag.String("out", "", "输出目录，默认 <exe目录>/_data/board")
		days      = flag.Int("days", 7, "日聚合覆盖天数（含今天）")
		detailDay = flag.Int("detail-days", 3, "明细覆盖天数（含今天）")
		openAfter = flag.Bool("open", false, "首次采集成功后打开看板")
	)
	flag.Parse()

	appdata.InitDataDir()

	dir := *outDir
	if dir == "" {
		dir = filepath.Join(appdata.DirData, "board")
	}

	fmt.Printf("SMOM 生产看板采集器\n")
	fmt.Printf("  输出目录：%s\n", dir)
	fmt.Printf("  数据范围：日聚合 %d 天 / 明细 %d 天\n", *days, *detailDay)
	if *once {
		fmt.Printf("  运行模式：单次采集\n\n")
	} else {
		fmt.Printf("  运行模式：常驻，每 %s 采集一次（Ctrl+C 退出）\n\n", interval.Round(time.Second))
	}

	// 连接信息：优先环境变量指定，否则用工作台已保存的加密连接
	opts := board.DefaultOptions()
	opts.Days = *days
	opts.DetailDays = *detailDay

	// Ctrl+C 优雅退出
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	first := true
	for {
		runStart := time.Now()
		p, err := collectOnce(opts)
		if err != nil {
			msg := fmt.Sprintf("采集失败：%v", err)
			fmt.Fprintln(os.Stderr, "  ✗ "+msg)
			board.AppendLog(dir, msg)
			if *once {
				os.Exit(1)
			}
			// 常驻模式下不退出：数据库抖动、VPN 重连都很常见，
			// 下一轮自然重试，看板侧会通过「数据已 N 分钟未更新」提示出来。
		} else {
			if err := board.Emit(dir, p); err != nil {
				msg := fmt.Sprintf("写入失败：%v", err)
				fmt.Fprintln(os.Stderr, "  ✗ "+msg)
				board.AppendLog(dir, msg)
				if *once {
					os.Exit(1)
				}
			} else {
				line := fmt.Sprintf("成功 在制=%d 工序=%d 型号=%d 拨出=%d 接收=%d 检验=%d 明细=%d/%d 耗时=%dms",
					p.Snapshot.WIPTotal, len(p.Snapshot.Stages), len(p.Snapshot.Materials),
					p.Daily[p.Dates[len(p.Dates)-1]].OutQty,
					p.Daily[p.Dates[len(p.Dates)-1]].InQty,
					p.Daily[p.Dates[len(p.Dates)-1]].InspectQty,
					len(p.Transfers), len(p.Inspections), p.CollectedMS)
				if len(p.Warnings) > 0 {
					line += " 告警=" + strings.Join(p.Warnings, "|")
				}
				fmt.Printf("  ✓ %s\n", line)
				board.AppendLog(dir, line)

				if first && *openAfter {
					openPage(filepath.Join(dir, board.PageName))
				}
			}
		}
		first = false

		if *once {
			return
		}

		// 按「本次开始时刻」对齐节拍，避免采集耗时时长把间隔越拉越长
		wait := *interval - time.Since(runStart)
		if wait < time.Second {
			wait = time.Second
		}
		select {
		case <-stop:
			fmt.Println("\n已停止。")
			dbx.CloseAllConns()
			return
		case <-time.After(wait):
		}
	}
}

// collectOnce 建立（或复用）连接，强制只读，然后采集一次。
func collectOnce(opts board.Options) (*board.Payload, error) {
	var ap model.APIParams

	// MES_DSN 直接给完整串时优先用它；否则走工作台保存的加密连接。
	if dsn := strings.TrimSpace(os.Getenv("MES_DSN")); dsn != "" {
		ap = model.APIParams{DSN: dsn, Database: "smom"}
	} else {
		if err := creds.AutoUnlock(); err != nil {
			return nil, fmt.Errorf("连接信息解密失败：%w", err)
		}
		creds.FillCreds(&ap)
	}
	if ap.DSN == "" && ap.Host == "" && ap.SSHHost == "" {
		return nil, errors.New("没有可用的数据库连接。请先在工作台的「系统配置 → 数据库连接」里保存一次")
	}
	opts.Host = connLabel(ap)

	conn, _, _, release, err := dbx.DialAndConnect(ap)
	if err != nil {
		return nil, fmt.Errorf("连接数据库失败：%s", dbx.FriendlyErr(err))
	}
	defer release()

	// 只读兜底：这个连接用的是 postgres 超级用户，一旦代码写错就是生产事故。
	// dbx 本身不设只读（它是清理工具，本来就要写），所以看板必须自己关死。
	// 用 SESSION CHARACTERISTICS 而不是 default_transaction_read_only，
	// 是为了让当前已开启的事务之外的所有后续语句一并只读。
	if _, err := conn.Exec(context.Background(),
		"SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY"); err != nil {
		return nil, fmt.Errorf("无法将连接置为只读：%w", err)
	}
	// 让 DBA 在 pg_stat_activity 里能分清这是看板还是条码清理
	_, _ = conn.Exec(context.Background(), "SET application_name = 'mes-board-collect'")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	return board.Collect(ctx, conn, opts)
}

// connLabel 生成给看板展示的数据源标签；不包含账号与密码。
func connLabel(ap model.APIParams) string {
	db := ap.Database
	if db == "" {
		db = "smom"
	}
	if ap.SSHHost != "" {
		return ap.SSHHost + " · " + db + "（SSH 隧道）"
	}
	host := ap.Host
	if host == "" {
		host = "已保存连接"
	}
	return host + " · " + db
}

// openPage 用系统默认浏览器打开看板。
func openPage(path string) {
	if _, err := os.Stat(path); err != nil {
		return
	}
	cmd := exec.Command("cmd", "/c", "start", "", path)
	_ = cmd.Start()
}
