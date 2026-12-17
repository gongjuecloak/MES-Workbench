package routeflow

import (
	"context"
	"log"
	"net/http"

	"smom-helper-workbench/internal/smomauth"
)

// Person 是无人值守推进时固定的责任人（检验员/报工人）。
type Person struct {
	EmpID     int64  `json:"empId"`
	EmpName   string `json:"empName"`
	TeamID    int64  `json:"teamId"`
	TeamName  string `json:"teamName"`
	PieceID   int64  `json:"pieceId"`
	PieceName string `json:"pieceName"`
}

// Step 是一步操作的记录，供命令行输出。
type Step struct {
	Process string `json:"process"`
	Action  string `json:"action"`
	Detail  string `json:"detail,omitempty"`
	OK      bool   `json:"ok"`
}

// Result 是单条条码的推进结果。
type Result struct {
	Barcode    string `json:"barcode"`
	Bucket     string `json:"bucket"`
	EndProcess string `json:"endProcess,omitempty"`
	Steps      int    `json:"steps"`
	Message    string `json:"message,omitempty"`
	Logs       []Step `json:"logs,omitempty"`
}

// Runner 是不带界面的推进器：复用页面同一套导航与动作实现，
// 供命令行批量跑（GUI 工作台需要用户登录会话，批处理不能依赖它）。
type Runner struct {
	eng    *engine
	config smomauth.Config
}

// NewRunner 加载工位与全局工序索引，索引只付一次成本。
func NewRunner(ctx context.Context, client *http.Client, appLog *log.Logger, config smomauth.Config) *Runner {
	a := &api{http: client, log: appLog}
	stations, fallback, err := loadStations(ctx, a, config)
	if err != nil {
		appLog.Printf("WARN routeflow_stations_failed error=%q", err)
		stations, fallback = map[int64]string{}, ""
	}
	eng := &engine{api: a, stations: stations, fallbackStation: fallback}
	eng.ensureIndex(ctx, config)
	return &Runner{eng: eng, config: config}
}

// RunOne 把一条条码沿 MES 导航推进到目标工序。
func (r *Runner) RunOne(ctx context.Context, barcode string, target int64, p Person, dryRun bool) Result {
	raw := r.eng.runOne(ctx, r.config, task{
		barcode: barcode,
		target:  target,
		person: person{
			EmpID: p.EmpID, EmpName: p.EmpName,
			TeamID: p.TeamID, TeamName: p.TeamName,
			PieceID: p.PieceID, PieceName: p.PieceName,
		},
		dryRun: dryRun,
	})
	logs := make([]Step, 0, len(raw.Logs))
	for _, item := range raw.Logs {
		logs = append(logs, Step{Process: item.Process, Action: item.Action, Detail: item.Detail, OK: item.OK})
	}
	return Result{
		Barcode: raw.Barcode, Bucket: raw.Bucket, EndProcess: raw.EndProcess,
		Steps: raw.Steps, Message: raw.Message, Logs: logs,
	}
}
