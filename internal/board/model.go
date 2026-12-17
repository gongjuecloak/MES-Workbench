// Package board 生产看板的数据采集。
//
// 与其它模块的区别：它不提供服务，只负责把 SMOM 的数据捞出来写成静态文件，
// 由同目录的单文件 HTML 读取。这样看板可以双击打开，不需要端口、不需要登录，
// 也不会因为长时间挂着页面而一直占着数据库连接。
package board

// Payload 是写给前端的全部数据。
//
// 分两类，别混：
//   - 快照类（Snapshot）：时点值，不随日期切换变化。WIP 在制本质上是「当前
//     每支条码最后一条记录」，没有日期维度，切日期不会重算。
//   - 事件类（Days）：近 N 天按日聚合，前端切日期时直接切片，不再回查数据库。
type Payload struct {
	GeneratedAt string `json:"generatedAt"` // 采集完成时间（越南时区）
	CollectedMS int64  `json:"collectedMs"` // 本次采集耗时
	Host        string `json:"host"`        // 数据来源，便于确认连的是哪套库
	Tenant      string `json:"tenant"`
	Days        int    `json:"days"` // Days 覆盖的天数

	// 快照：当前时点
	Snapshot Snapshot `json:"snapshot"`

	// 事件：近 Days 天，按日期升序
	Dates []string      `json:"dates"`
	Daily map[string]*Day `json:"daily"`

	// 近 3 天拨出接收明细（最新在前）
	Transfers []Transfer `json:"transfers"`
	// 近 3 天检验任务明细（最新在前）
	Inspections []Inspection `json:"inspections"`

	// 采集过程中的非致命问题（某一张表查失败时记下来，不让整份数据作废）
	Warnings []string `json:"warnings,omitempty"`
}

// Snapshot 是时点快照。
type Snapshot struct {
	WIPTotal  int64      `json:"wipTotal"`
	Stages    []Stage    `json:"stages"`
	Materials []Material `json:"materials"`
}

// Stage 是工序维度的一行。
// WIP / Pending 是时点值；Out / In / Inspect 是当前所选日期的事件值，
// 由前端从 Day.Stages 覆盖进来，所以这里只装时点部分。
type Stage struct {
	Code    string `json:"code"`
	Name    string `json:"name"`
	WIP     int64  `json:"wip"`
	Pending int64  `json:"pending"`
	// Unknown 标记未在 edm_process 登记的工序（process_id 为空或查不到）。
	// 前端用虚线灰化展示，既不掩盖也不放大。
	Unknown bool `json:"unknown"`
}

// Material 是在制型号分布。
type Material struct {
	Code string `json:"code"`
	Name string `json:"name,omitempty"`
	Qty  int64  `json:"qty"`
}

// Day 是某一天的事件聚合。
type Day struct {
	Date string `json:"date"`

	OutQty     int64 `json:"outQty"`     // 拨出数量
	OutRows    int64 `json:"outRows"`    // 拨出单数
	InQty      int64 `json:"inQty"`      // 接收数量
	InRows     int64 `json:"inRows"`     // 已接收单数
	InspectQty int64 `json:"inspectQty"` // 检验数量
	OkQty      int64 `json:"okQty"`      // 合格
	NgQty      int64 `json:"ngQty"`      // 不合格
	InspectTasks int64 `json:"inspectTasks"`
	NgTasks      int64 `json:"ngTasks"` // 结论为 NG 的检验任务数

	// 工序维度：当日拨出/接收/检验数量
	Stages []DayStage `json:"stages"`
}

// DayStage 是某日某工序的事件量。
type DayStage struct {
	Code    string `json:"code"`
	Out     int64  `json:"out"`
	In      int64  `json:"in"`
	Inspect int64  `json:"inspect"`
}

// Transfer 是一条拨出接收明细。
type Transfer struct {
	TransferNo string `json:"transferNo"`
	SerialNo   string `json:"serialNo"`
	FromName   string `json:"fromName"`
	ToName     string `json:"toName"`
	Qty        int64  `json:"qty"`
	RecvQty    int64  `json:"recvQty"`
	Date       string `json:"date"`
	Time       string `json:"time"`
	RecvTime   string `json:"recvTime"`
	Status     string `json:"status"`
	EmpName    string `json:"empName"`
	Qualified  int    `json:"qualified"`
}

// Inspection 是一条制程检验明细。
type Inspection struct {
	TaskNo     string `json:"taskNo"`
	SerialNo   string `json:"serialNo"`
	ProcessName string `json:"processName"`
	MaterialCode string `json:"materialCode"`
	InspectQty int64  `json:"inspectQty"`
	QualedQty  int64  `json:"qualedQty"`
	UnqualedQty int64 `json:"unqualedQty"`
	Date       string `json:"date"`
	Time       string `json:"time"`
	Result     string `json:"result"`
	EmpName    string `json:"empName"`
}
