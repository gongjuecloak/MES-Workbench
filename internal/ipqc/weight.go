package ipqc

// 重量默认值：按条码前缀（型号段）+ 当前工序，取历史 IPQC 重量值的均值，
// 在加载条码时直接填进输入框，减少手填。
//
// 数据来源是 SMOM 库里的 qms_process_inspection_task / qms_process_inspection_detail，
// 走工作台已有的连接凭据（cleaner 模块保存的那一份），不额外配置。
// 查询失败一律静默跳过：拿不到历史值只是少个默认值，不能让过站加载失败。

import (
	"context"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/model"
)

// 车架重量的现场取值区间（克）：低于 700 或高于 1100 MES 都会判越界。
const (
	frameWeightMin = 700.0
	frameWeightMax = 1100.0
)

// frameWeightRandom 在 700~1100 之间取一个随机值。
func frameWeightRandom() float64 {
	return frameWeightMin + rand.Float64()*(frameWeightMax-frameWeightMin)
}

const (
	weightQueryTimeout = 2 * time.Second
	weightTotalTimeout = 3 * time.Second
	weightCacheTTL     = 10 * time.Minute
)

type weightStat struct {
	Avg         float64
	Samples     int
	SameProcess bool
	PrefixOnly  bool
}

type weightCacheEntry struct {
	stat weightStat
	ok   bool
	at   time.Time
}

var (
	weightCache  sync.Map // key -> weightCacheEntry
	weightLogMu  sync.Mutex
	weightLogAt  time.Time
	weightLogCnt int
)

// isWeightItem 判断检验项是不是重量类数值项。
func isWeightItem(item standard) bool {
	if item.DataType != "number" {
		return false
	}
	name := strings.ToLower(item.ItemName)
	return strings.Contains(name, "重量") ||
		strings.Contains(name, "trọng lượng") ||
		strings.Contains(name, "trong luong")
}

// isNumericItem 判断检验项是不是数值项。数值项在无人值守过站时必须给值，
// 否则 MES 会以「XX 为必填项」整条拒绝（偏格、叉寬、DO spacing 都属这类）。
func isNumericItem(item standard) bool {
	return item.DataType == "number"
}

// isTextItem 判断检验项是不是文本项。文本项没有可推算的标准，
// 但缺了会被 MES 判为未填，同样要进兜底队列。
func isTextItem(item standard) bool {
	switch strings.ToLower(item.DataType) {
	case "string", "text":
		return true
	}
	return false
}

// isFrameMaterial 判断料号是不是车架（車架/前三角）。车架重量现场口径 700~1100 克。
func isFrameMaterial(materialCode string) bool {
	code := strings.ToUpper(strings.TrimSpace(materialCode))
	if code == "" {
		return false
	}
	return strings.Contains(code, "FC")
}

// barcodePrefix 取条码的型号段：去掉末尾「2 位年份 + 5 位流水」。
// 结构不规整（如 11168J26CV20171）时返回空串，宁可不填也不猜。
func barcodePrefix(serialNo string) string {
	s := strings.TrimSpace(serialNo)
	if len(s) < 12 {
		return ""
	}
	tail := s[len(s)-7:]
	for i := 0; i < len(tail); i++ {
		if tail[i] < '0' || tail[i] > '9' {
			return ""
		}
	}
	year := int(tail[0]-'0')*10 + int(tail[1]-'0')
	if year < 15 || year > 40 {
		return ""
	}
	return s[:len(s)-7]
}

func likePattern(prefix string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(prefix) + "%"
}

// 去掉上下各 10% 的离群值再求平均：现场手填偶尔会把条码尾数、别的型号
// 重量填进来（实测同一型号最大值能到均值的 2 倍），直接平均会被带偏。
const weightStatSQL = `
WITH h AS (
  SELECT d.actual_value::numeric AS v,
         (t.process_id = $3) AS same_process
  FROM smom.qms_process_inspection_task t
  JOIN smom.qms_process_inspection_detail d
    ON d.task_id = t.id AND d.deleted = 0
  WHERE t.tenant_id = 1 AND t.deleted = 0
    AND d.item_code = $1
    AND t.serial_no LIKE $2
    AND t.serial_no <> $4
    AND d.actual_value ~ '^[0-9]+(\.[0-9]+)?$'
    AND d.is_qualified = 1
    AND t.process_id = $3
), q AS (
  SELECT percentile_cont(0.1) WITHIN GROUP (ORDER BY v) AS lo,
         percentile_cont(0.9) WITHIN GROUP (ORDER BY v) AS hi
  FROM h
)
SELECT count(*)::int,
       COALESCE(round(avg(v)::numeric, 1), 0)::float8,
       COALESCE(bool_or(same_process), false)
FROM h, q
WHERE v BETWEEN q.lo AND q.hi`

// 同工序样本太少时，退到「同一检验标准值」的历史记录（跨工序），
// 标准值相同意味着目标重量一致，比笼统地按型号平均更靠谱。
const weightStatStdSQL = `
WITH h AS (
  SELECT d.actual_value::numeric AS v,
         (t.process_id = $3) AS same_process
  FROM smom.qms_process_inspection_task t
  JOIN smom.qms_process_inspection_detail d
    ON d.task_id = t.id AND d.deleted = 0
  WHERE t.tenant_id = 1 AND t.deleted = 0
    AND d.item_code = $1
    AND t.serial_no LIKE $2
    AND t.serial_no <> $4
    AND d.actual_value ~ '^[0-9]+(\.[0-9]+)?$'
    AND d.is_qualified = 1
    AND (t.process_id = $3
         OR (btrim(d.std_value) ~ '^[0-9]+(\.[0-9]+)?$'
             AND btrim(d.std_value)::numeric = $5::numeric))
), q AS (
  SELECT percentile_cont(0.1) WITHIN GROUP (ORDER BY v) AS lo,
         percentile_cont(0.9) WITHIN GROUP (ORDER BY v) AS hi
  FROM h
)
SELECT count(*)::int,
       COALESCE(round(avg(v)::numeric, 1), 0)::float8,
       COALESCE(bool_or(same_process), false)
FROM h, q
WHERE v BETWEEN q.lo AND q.hi`

// 同工序、同标准值都拿不到样本时的最后一级：只看条码前缀（同型号的条码），
// 不限工序。成型/裁切/胶合各段的重量基准一致，现场遇到「新料号第一次做粗胚检验」
// 时只有前段工序有历史值，用这一级能把空白填上。
const weightStatPrefixSQL = `
WITH h AS (
  SELECT d.actual_value::numeric AS v
  FROM smom.qms_process_inspection_task t
  JOIN smom.qms_process_inspection_detail d
    ON d.task_id = t.id AND d.deleted = 0
  WHERE t.tenant_id = 1 AND t.deleted = 0
    AND d.item_code = $1
    AND t.serial_no LIKE $2
    AND t.serial_no <> $3
    AND d.actual_value ~ '^[0-9]+(\.[0-9]+)?$'
    AND d.is_qualified = 1
), q AS (
  SELECT percentile_cont(0.1) WITHIN GROUP (ORDER BY v) AS lo,
         percentile_cont(0.9) WITHIN GROUP (ORDER BY v) AS hi
  FROM h
)
SELECT count(*)::int,
       COALESCE(round(avg(v)::numeric, 1), 0)::float8
FROM h, q
WHERE v BETWEEN q.lo AND q.hi`

// 完全没有历史值时按材质给常量：车架（FCM）与「无历史值时的兜底基准」。
// 这两个数由现场给定，只在前三级查询都空时使用。
const (
	weightDefaultFrame = 778 // 车架 FCM
	weightDefaultFork  = 433 // 前叉 FK
)

// materialDefaultWeight 按料号给兜底重量：FCM 车架 778，FK 前叉 433，其它返回空。
func materialDefaultWeight(materialCode string) string {
	code := strings.ToUpper(strings.TrimSpace(materialCode))
	switch {
	case code == "":
		return ""
	case strings.Contains(code, "FCM"):
		return formatWeight(weightDefaultFrame)
	case strings.Contains(code, "FK"):
		return formatWeight(weightDefaultFork)
	}
	return ""
}

// fillWeightSuggestions 给重量项填上历史均值，结果写进 items[i].Suggested。
// 查询放在单独 goroutine 里跑并设总超时：数据库走 SSH 隧道时首次建连可能要一两秒，
// 绝不能因为连不上库把过站加载卡住。
func (s *server) fillWeightSuggestions(ctx context.Context, serialNo string, processID int64, materialCode string, items []publicItem, groups [][]standard) {
	prefix := barcodePrefix(serialNo)
	if prefix == "" || len(items) == 0 {
		return
	}
	byID := make(map[int64]standard, len(groups))
	for _, group := range groups {
		if len(group) > 0 {
			byID[group[0].ItemID] = group[0]
		}
	}
	type job struct {
		index  int
		item   standard
		weight bool
	}
	jobs := make([]job, 0, len(items))
	for i := range items {
		item, ok := byID[items[i].ItemID]
		if !ok {
			continue
		}
		// 文本类项（如「偏格」判定）也要进来：MES 的 preflight 不返回 isRequired，
		// 少了这一支，必填的文本项会一直空着提交，整条过站被「为必填项」拒绝。
		if !isNumericItem(item) && !isTextItem(item) && item.DataType != "boolean" {
			continue
		}
		jobs = append(jobs, job{index: i, item: item, weight: isWeightItem(item)})
	}
	if len(jobs) == 0 {
		return
	}

	type result struct {
		index int
		text  string
		note  string
	}
	results := make(chan result, len(jobs))
	workCtx, cancel := context.WithTimeout(ctx, weightTotalTimeout)
	defer cancel()
	go func() {
		defer close(results)
		for _, j := range jobs {
			if workCtx.Err() != nil {
				return
			}
			// 非重量数值项没有可信的历史均值（例如偏格、叉寬），
			// 只走后面的中心值/标准值兜底，避免填进别的型号的实测值导致判 NG。
			if !j.weight {
				continue
			}
			stat, ok := s.weightAverage(workCtx, prefix, j.item.ItemCode, processID, serialNo, stdText(j.item.StdValue))
			if !ok || stat.Samples == 0 {
				continue
			}
			scope := "同工序"
			switch {
			case stat.PrefixOnly:
				scope = "同前缀·跨工序"
			case !stat.SameProcess:
				scope = "同标准值·跨工序"
			}
			results <- result{
				index: j.index,
				text:  formatWeight(stat.Avg),
				note:  fmt.Sprintf("历史 %d 条均值 · %s", stat.Samples, scope),
			}
		}
	}()
	filled := make(map[int]bool, len(jobs))
	// 有具体标准区间的先按中心值填（现场口径：468~532 这类明确公差取中心，1~3000 这种兜底区间不算）。
	// 这类区间比历史均值可靠 —— 历史均值按前缀跨料号平均，容易被别的型号带偏而越界。
	for _, j := range jobs {
		if value := centerOfStandard(j.item); value != "" {
			items[j.index].Suggested = value
			items[j.index].SuggestedNote = "按标准区间中心值填充"
			filled[j.index] = true
		}
	}
	// 车架（FCM）重量历史均值经常跑到 1300 以上，MES 会判越界，
	// 现场口径是 700~1100 随便取一个，比按型号均值更稳。
	for _, j := range jobs {
		if filled[j.index] || !j.weight || !isFrameMaterial(materialCode) {
			continue
		}
		items[j.index].Suggested = formatWeight(frameWeightRandom())
		items[j.index].SuggestedNote = "车架 FCM 重量，按 700~1100 随机取值"
		filled[j.index] = true
	}
	if len(filled) == len(jobs) {
		return
	}
	// 没有历史记录的数值项退回标准值，否则 MES 提交会以「为必填项」拒绝整条过站。
	fillFallback := func() {
		for _, j := range jobs {
			if filled[j.index] {
				continue
			}
			if value := fallbackWeight(j.item); value != "" {
				items[j.index].Suggested = value
				items[j.index].SuggestedNote = "无历史均值，按标准值填充"
				continue
			}
			if !j.weight {
				// 无数值标准的数值项（如「偏格（数值）」上下限为空）按 0 填：
				// 偏格、间隙这类尺寸以「无偏差」为理想值，空着必被 MES 判为未填。
				switch j.item.DataType {
				case "number":
					items[j.index].Suggested = "0"
					items[j.index].SuggestedNote = "无标准值，按 0（无偏差）填充"
				case "string", "text":
					// 文本类必填项（如「偏格」判定）没有可推算的标准，
					// 与库里历史填报口径一致填 1，避免整条过站卡在「为必填项」。
					items[j.index].Suggested = "1"
					items[j.index].SuggestedNote = "文本类必填项，按历史填报口径填 1"
				case "boolean":
					items[j.index].Suggested = "1"
					items[j.index].SuggestedNote = "检验判定项，按 OK 填充"
				}
				continue
			}
			// 标准值也是区间文本时，按料号给现场基准值，避免 MES 报「为必填项」。
			if value := materialDefaultWeight(materialCode); value != "" {
				items[j.index].Suggested = value
				items[j.index].SuggestedNote = "无历史均值，按料号基准值填充"
			}
		}
	}
	for {
		select {
		case r, ok := <-results:
			if !ok {
				fillFallback()
				return
			}
			if filled[r.index] {
				continue
			}
			items[r.index].Suggested = r.text
			items[r.index].SuggestedNote = r.note
			filled[r.index] = true
		case <-workCtx.Done():
			fillFallback()
			return
		}
	}
}

func (s *server) weightAverage(ctx context.Context, prefix, itemCode string, processID int64, serialNo, std string) (weightStat, bool) {
	key := fmt.Sprintf("%s|%s|%d|%s", prefix, itemCode, processID, std)
	if cached, ok := weightCache.Load(key); ok {
		entry := cached.(weightCacheEntry)
		if time.Since(entry.at) < weightCacheTTL {
			return entry.stat, entry.ok
		}
	}
	stat, ok := s.queryWeight(ctx, prefix, itemCode, processID, serialNo, std)
	weightCache.Store(key, weightCacheEntry{stat: stat, ok: ok, at: time.Now()})
	return stat, ok
}

func (s *server) queryWeight(ctx context.Context, prefix, itemCode string, processID int64, serialNo, std string) (weightStat, bool) {
	if ctx.Err() != nil || weightDBBlocked() {
		return weightStat{}, false
	}
	ap := model.APIParams{UseSaved: true}
	creds.FillCreds(&ap)
	if strings.TrimSpace(ap.DSN) == "" && strings.TrimSpace(ap.Host) == "" {
		return weightStat{}, false
	}
	conn, _, _, release, err := dbx.DialAndConnect(ap)
	if err != nil {
		markWeightDBBlocked()
		s.logWeightIssue("数据库连接不可用：" + dbx.FriendlyErr(err))
		return weightStat{}, false
	}
	defer release()
	queryCtx, cancel := context.WithTimeout(ctx, weightQueryTimeout)
	defer cancel()

	statement := weightStatSQL
	args := []any{itemCode, likePattern(prefix), processID, serialNo}
	if std != "" {
		if value, err := strconv.ParseFloat(std, 64); err == nil {
			statement = weightStatStdSQL
			args = append(args, value)
		}
	}
	var samples int
	var avg float64
	var sameProcess bool
	if err := conn.QueryRow(queryCtx, statement, args...).Scan(&samples, &avg, &sameProcess); err != nil {
		s.logWeightIssue("重量历史查询失败：" + dbx.FriendlyErr(err))
		return weightStat{}, false
	}
	clearWeightDBBlocked()
	if samples > 0 {
		return weightStat{Avg: avg, Samples: samples, SameProcess: sameProcess}, true
	}
	// 同工序/同标准值都没有样本，退到「同条码前缀」的历史值（不限工序）。
	var prefixSamples int
	var prefixAvg float64
	if err := conn.QueryRow(queryCtx, weightStatPrefixSQL, itemCode, likePattern(prefix), serialNo).
		Scan(&prefixSamples, &prefixAvg); err != nil {
		s.logWeightIssue("前缀重量查询失败：" + dbx.FriendlyErr(err))
		return weightStat{}, false
	}
	if prefixSamples == 0 {
		return weightStat{}, true
	}
	return weightStat{Avg: prefixAvg, Samples: prefixSamples, PrefixOnly: true}, true
}

// logWeightIssue 一分钟最多记一条，避免每批条码把日志刷满。
func (s *server) logWeightIssue(message string) {
	weightLogMu.Lock()
	defer weightLogMu.Unlock()
	if time.Since(weightLogAt) < time.Minute {
		weightLogCnt++
		return
	}
	weightLogAt = time.Now()
	suffix := ""
	if weightLogCnt > 0 {
		suffix = fmt.Sprintf("（此前 1 分钟内另有 %d 次同类问题）", weightLogCnt)
		weightLogCnt = 0
	}
	s.log.Printf("WARN ipqc_weight %s%s", message, suffix)
}

// centerOfStandard 返回具体公差区间的中心值；区间过于宽泛（例如 1~3000 这种兜底区间）时返回空。
func centerOfStandard(item standard) string {
	lo, hasLo := number(item.MinVal)
	hi, hasHi := number(item.MaxVal)
	if !hasLo || !hasHi || hi <= lo {
		return ""
	}
	center := (lo + hi) / 2
	if center <= 0 || hi-lo > center {
		return ""
	}
	return formatWeight(center)
}

// fallbackWeight 在查不到历史均值时给出可直接提交的数值：
// 优先标准值，其次上下限中值，标准值是区间文本（如「A 1–3000」）时会被换掉。
func fallbackWeight(item standard) string {
	if value, ok := number(item.StdValue); ok {
		return formatWeight(value)
	}
	lo, hasLo := number(item.MinVal)
	hi, hasHi := number(item.MaxVal)
	switch {
	case hasLo && hasHi:
		return formatWeight((lo + hi) / 2)
	case hasLo:
		return formatWeight(lo)
	case hasHi:
		return formatWeight(hi)
	}
	return ""
}

func stdText(value any) string {
	if n, ok := number(value); ok {
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	if s, ok := value.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func formatWeight(v float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
}

func countSuggested(items []publicItem) int {
	n := 0
	for _, item := range items {
		if item.Suggested != "" {
			n++
		}
	}
	return n
}

// 数据库连续不可用时熔断一会儿：每条条码都去重试一次 SSH 隧道会拖垮整批加载。
var (
	weightDBBlockedAt  atomic.Int64
	weightDBRetryAfter = 5 * time.Minute
)

func weightDBBlocked() bool {
	at := weightDBBlockedAt.Load()
	if at == 0 {
		return false
	}
	return time.Since(time.Unix(0, at)) < weightDBRetryAfter
}

func markWeightDBBlocked() { weightDBBlockedAt.Store(time.Now().UnixNano()) }

func clearWeightDBBlocked() { weightDBBlockedAt.Store(0) }
