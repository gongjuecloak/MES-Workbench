package barcode

// 操作计划（plan）：把「预览看到的东西」固化成后端持有的一份不可篡改计划。
//
// 为什么要有它：
//   - 以前前端把 snapshot（各表行数）和确认词一起回传，理论上可以被改；
//     现在计划存在后端，前端只拿一个 plan_id，执行时后端自己比对。
//   - 计划有有效期（默认 10 分钟），过期必须重新预览，杜绝「上午的核对，下午执行」。
//   - 计划只能用一次；同一个幂等键重复提交会直接返回上次结果，不会重复删数据。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ExecPlan 是一次预览产出的执行凭证。
type ExecPlan struct {
	ID          string            `json:"id"`
	Fingerprint string            `json:"fingerprint"`
	WoNo        string            `json:"woNo"`
	SegPrefix   string            `json:"segPrefix"`
	Snapshot    map[string]string `json:"snapshot"`
	Confirm     string            `json:"-"`
	DelRows     int               `json:"delRows"`
	KeepRows    int               `json:"keepRows"`
	UpdSteps    int               `json:"updSteps"`
	StepCount   int               `json:"stepCount"`
	DelPrintLog bool              `json:"delPrintLog"`
	CreatedAt   time.Time         `json:"createdAt"`
	ExpiresAt   time.Time         `json:"expiresAt"`
	Used        bool              `json:"used"`
	Discarded   bool              `json:"discarded"`
	Operator    string            `json:"operator"`
}

// PlanTTL 是计划的默认有效期。核对完隔太久再执行，世界早就变了。
func PlanTTL() time.Duration {
	if v := os.Getenv("MES_PLAN_TTL"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 30 {
			return time.Duration(n) * time.Second
		}
	}
	return 10 * time.Minute
}

var (
	planMu    sync.Mutex
	planStore = map[string]*ExecPlan{}
	planOrder []string
)

// NewPlanID 生成形如 PL-20261027-110432-3F9A 的计划编号，人能一眼看出是哪天做的。
func NewPlanID() string {
	return fmt.Sprintf("PL-%s-%04X", time.Now().Format("20060102-150405"), rand.Intn(0xFFFF))
}

func NewOpID() string {
	return fmt.Sprintf("OP-%s-%04X", time.Now().Format("20060102-150405"), rand.Intn(0xFFFF))
}

// FingerprintOf 只对「会影响执行结果」的参数取指纹。
// 连接信息不参与：换个连接方式但目标是同一个库，计划仍然有效。
func FingerprintOf(p model.Params) string {
	parts := []string{
		"wo=" + strings.TrimSpace(p.WoNo),
		"woSerial=" + strings.TrimSpace(p.WoNoSerial),
		"business=" + strings.TrimSpace(p.BusinessNo),
		"prefix=" + strings.TrimSpace(p.SerialPrefix),
		"col=" + strings.TrimSpace(p.SerialCol),
		"segPrefix=" + strings.TrimSpace(p.SegPrefix),
		"segMerge=" + strings.TrimSpace(p.SegMergeExact),
		"segMergePrefix=" + strings.TrimSpace(p.SegMergePrefix),
		"seqID=" + strconv.FormatInt(p.SegSeqID, 10),
		"serialCount=" + strconv.Itoa(p.NewSerialCount),
		"currentSeq=" + strings.TrimSpace(p.NewCurrentSeq),
		"delPrintLog=" + strconv.FormatBool(p.DelPrintLog),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:8])
}

// PutPlan 存入计划，并顺手淘汰过期 / 过多的旧计划。
func PutPlan(p *ExecPlan) {
	planMu.Lock()
	defer planMu.Unlock()
	now := time.Now()
	for id, old := range planStore {
		if now.After(old.ExpiresAt.Add(30 * time.Minute)) {
			delete(planStore, id)
		}
	}
	planStore[p.ID] = p
	planOrder = append(planOrder, p.ID)
	// 只保留最近 40 份，防止长时间运行后内存里堆一屋子计划。
	for len(planOrder) > 40 {
		oldest := planOrder[0]
		planOrder = planOrder[1:]
		if cur, ok := planStore[oldest]; ok && (cur.Used || cur.Discarded) {
			delete(planStore, oldest)
		}
	}
}

// planError 带上机器可读的 code，前端据此决定「重新预览」还是「先抓号段」。
type planError struct {
	Code string
	Msg  string
}

func (e *planError) Error() string { return e.Msg }

// CheckPlan 校验计划可用性：存在 / 未作废 / 未过期 / 未被用过 / 参数未变。
func CheckPlan(id string, p model.Params) (*ExecPlan, *planError) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, &planError{Code: "no_plan", Msg: "这次执行没有携带操作计划：请先点「只读核对」生成计划，再执行。"}
	}
	planMu.Lock()
	pl := planStore[id]
	planMu.Unlock()
	if pl == nil {
		return nil, &planError{Code: "plan_unknown", Msg: "操作计划不存在（可能服务已重启或计划已被清理）：请重新核对一次。"}
	}
	if pl.Discarded {
		return nil, &planError{Code: "plan_discarded", Msg: "这份操作计划已被作废（参数改过或已撤销）：请重新核对。"}
	}
	if pl.Used {
		return nil, &planError{Code: "plan_used", Msg: "这份操作计划已经执行过了，不能重复使用：如需再执行请重新核对。"}
	}
	if time.Now().After(pl.ExpiresAt) {
		return nil, &planError{Code: "plan_expired", Msg: "操作计划已过期（有效期 " + HumanDuration(PlanTTL()) + "）：数据可能已变化，请重新核对。"}
	}
	if fp := FingerprintOf(p); fp != pl.Fingerprint {
		return nil, &planError{Code: "plan_mismatch", Msg: "工单号 / 号段 / 恢复数值改过了，这份计划的核对结果已失效：请重新核对。"}
	}
	return pl, nil
}

// MarkPlanUsed 在事务提交成功后才调用：执行失败的计划允许原样重试。
func MarkPlanUsed(id string) {
	planMu.Lock()
	defer planMu.Unlock()
	if pl, ok := planStore[id]; ok {
		pl.Used = true
	}
}

// DiscardOtherPlans 让同一套参数只保留最新一份计划：
// 连点两次「核对」不会留下两份都能执行的凭证。
func DiscardOtherPlans(fp, keepID string) {
	planMu.Lock()
	defer planMu.Unlock()
	for id, pl := range planStore {
		if id != keepID && pl.Fingerprint == fp && !pl.Used {
			pl.Discarded = true
		}
	}
}

// discardPlans 在参数变化时把同指纹的所有未用计划作废。
func discardPlans(reason string) int {
	planMu.Lock()
	defer planMu.Unlock()
	n := 0
	for _, pl := range planStore {
		if !pl.Used && !pl.Discarded {
			pl.Discarded = true
			n++
		}
	}
	if n > 0 {
		logx.LogInfo("已作废 %d 份未执行的操作计划（%s）", n, reason)
	}
	return n
}

func planSummaryMap(pl *ExecPlan) map[string]any {
	ttl := int(time.Until(pl.ExpiresAt).Seconds())
	if ttl < 0 {
		ttl = 0
	}
	return map[string]any{
		"planId":      pl.ID,
		"expiresAt":   pl.ExpiresAt.Format("2006-01-02 15:04:05"),
		"ttlSec":      ttl,
		"fingerprint": pl.Fingerprint,
	}
}

func HumanDuration(d time.Duration) string {
	if d%time.Minute == 0 {
		return strconv.Itoa(int(d.Minutes())) + " 分钟"
	}
	return strconv.Itoa(int(d.Seconds())) + " 秒"
}

// ---------------- 幂等键 ----------------
//
// 网络抖动时浏览器可能重发同一个 POST；对删除操作来说，「重发」等于「再删一遍」。
// 这里把每个幂等键的响应缓存下来（默认 30 分钟），重放时原样返回。

type idemEntry struct {
	Code int
	Body []byte
	At   time.Time
}

var (
	idemMu      sync.Mutex
	idemResults = map[string]idemEntry{}
)

func IdemGet(key string) (int, []byte, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return 0, nil, false
	}
	idemMu.Lock()
	defer idemMu.Unlock()
	e, ok := idemResults[key]
	if !ok {
		return 0, nil, false
	}
	if time.Since(e.At) > 30*time.Minute {
		delete(idemResults, key)
		return 0, nil, false
	}
	return e.Code, e.Body, true
}

func IdemPut(key string, code int, v any) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	idemMu.Lock()
	defer idemMu.Unlock()
	if len(idemResults) > 64 {
		for k, e := range idemResults {
			if time.Since(e.At) > 30*time.Minute {
				delete(idemResults, k)
			}
		}
	}
	idemResults[key] = idemEntry{Code: code, Body: b, At: time.Now()}
}

// HandlePlanDiscard 让前端在参数变化时显式作废计划（后端另有指纹兜底）。
func HandlePlanDiscard(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		PlanID string `json:"planId"`
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if strings.TrimSpace(req.PlanID) != "" {
		planMu.Lock()
		if pl, ok := planStore[req.PlanID]; ok {
			pl.Discarded = true
		}
		planMu.Unlock()
	} else {
		discardPlans(util.StringOr(req.Reason, "前端请求作废"))
	}
	util.WriteJSON(w, 200, map[string]any{"ok": true})
}
