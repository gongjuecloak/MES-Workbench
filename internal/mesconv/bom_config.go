package mesconv

// BOM 模块的配置。
//
// 与物料档案（mapping.json）、订单（orders.json）同一策略：模块字段体系完全不同，
// 各自一份配置文件。BOM 源是 ERP 固定格式的「BOM 抓取」大表，所以映射的最小单位是
// 「角色 -> 源列」：值可以填源表表头名（优先，按表头匹配，不依赖列序），
// 也可以填列号（如 A / J / 10），留空用内置默认列位。
//
// bom_mapping.json，默认值内嵌在 exe 里，磁盘上有同名文件则覆盖。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/xuri/excelize/v2"
)

// BomConfig BOM 模块唯一数据源（界面与转换都读它）
type BomConfig struct {
	// Schema 配置结构版本。0 = 老版本写的（无此字段），加载时按 v0 迁移到 schemaBom。
	Schema      int               `json:"schema,omitempty"`
	SrcSheet    string            `json:"src_sheet"`    // 源工作表名，空用内置默认
	MasterSheet string            `json:"master_sheet"` // 输出主表名，空用内置默认
	DetailSheet string            `json:"detail_sheet"` // 输出明细表名，空用内置默认
	Columns     map[string]string `json:"columns"`      // 角色 -> 源表头名或列号（A/J/10）
	// MasterFixed 主表固定值：name_prefix（BOM 名称前缀，编码本身是主件品号不带前缀）、bom_type、kind、unit
	MasterFixed map[string]string `json:"master_fixed"`
	// DetailFixed 明细固定值：layer（层级）、issue_type（发料方式）、allow_sub（允许替代）、main_flag（主体默认值）
	// 以及主体判定规则 main_flag_yes（命中时写的值）、main_trigger（主件品名关键词）、main_part（子件品名关键词）
	DetailFixed map[string]string `json:"detail_fixed"`
	// UnitAliases 源单位别名（匹配时忽略大小写）-> 归一后的单位名，如 PCSQ -> PCS。
	// 优先级高于单位映射表。
	UnitAliases map[string]string `json:"unit_aliases"`
	// UnitMap 单位映射表（键为大写源单位，值为标准单位名）。来自首次上传的
	// 「计量单位」映射表，解析后持久化在这里，之后转换不再需要人工上传。
	// 优先级低于 UnitAliases。
	UnitMap map[string]string `json:"unit_map,omitempty"`
	// Basediv 转换页「基础用量归一化」复选框的默认值
	Basediv bool `json:"basediv"`
}

func bomConfigPath() string {
	return filepath.Join(exeDir(), "bom_mapping.json")
}

// bomColumnDefaults 各角色的内置列位（0 基，对应 ERP「BOM 抓取 V1.1」导出格式）：
// A 主件品号 / B 主件品名 / D 项次 / E 子件品号 / F 子件品名 / H 源單位 / J 組成用量 / K 底數 / L 損耗率
var bomColumnDefaults = map[string]int{
	"parent": 0, "parent_name": 1, "seq": 3, "child": 4, "child_name": 5,
	"unit": 7, "base": 9, "base_div": 10, "loss": 11,
}

func defaultBomConfig() *BomConfig {
	return &BomConfig{
		SrcSheet:    bomSrcSheetDefault,
		MasterSheet: bomMasterSheetDefault,
		DetailSheet: bomDetailSheetDefault,
		Columns: map[string]string{
			"parent": "A", "parent_name": "B", "seq": "D", "child": "E", "child_name": "F",
			"unit": "H", "base": "J", "base_div": "K", "loss": "L",
		},
		MasterFixed: map[string]string{
			"name_prefix": "BOM-", "bom_type": "量产BOM", "kind": "production", "unit": "支",
		},
		DetailFixed: map[string]string{
			"layer": "1", "issue_type": "定额发料", "allow_sub": "是", "main_flag": "否",
			// 主体判定：主件品名含 main_trigger（如「膠合」）且该 BOM 有子件品名含
			// main_part（如「前三角」）时，那一行的「是否主体」写 main_flag_yes。
			"main_flag_yes": "是", "main_trigger": "膠合", "main_part": "前三角",
		},
		UnitAliases: map[string]string{
			"PCSQ": "PCS",
		},
		Basediv: false,
	}
}

// loadBomConfig 磁盘优先；没有或解析失败则回退内置默认配置。
// 第二个返回值表示「是否发生了 schema 迁移」，写回由 ensureBomConfig 负责。
func loadBomConfig() (*BomConfig, bool) {
	path := bomConfigPath()
	if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
		var c BomConfig
		if json.Unmarshal(b, &c) == nil {
			c.fillDefaults()
			if c.Schema > schemaBom {
				addConfigNote("bom_mapping.json 由更高版本的程序写入（schema %d > %d）：本版本只读不写，请升级程序",
					c.Schema, schemaBom)
				return &c, false
			}
			changed := reconcileBomConfig(&c)
			if c.Schema != schemaBom {
				c.Schema = schemaBom
				changed = true
			}
			return &c, changed
		}
		if name, e := backupFile(path, backupRoot()); e == nil && name != "" {
			addConfigNote("bom_mapping.json 解析失败，已备份为 backup/%s，本次改用内置默认配置", name)
		}
	}
	c := defaultBomConfig()
	c.Schema = schemaBom
	return c, true
}

// saveBomConfig 写回配置。schema 比程序新时拒绝写入，避免旧版抹掉新版写入的键。
func saveBomConfig(c *BomConfig) error {
	if c.Schema > schemaBom {
		return fmt.Errorf("配置由更高版本的程序写入（schema %d > %d），本版本不回写，以免丢字段；请先升级程序",
			c.Schema, schemaBom)
	}
	c.fillDefaults()
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeConfigFile(bomConfigPath(), b)
}

// ensureBomConfig 首次运行写出配置文件；返回当前生效的配置。
// 发生迁移时：先备份旧文件，再把迁移结果写回。
func ensureBomConfig() *BomConfig {
	path := bomConfigPath()
	c, changed := loadBomConfig()
	if !fileExists(path) {
		_ = saveBomConfig(c)
		return c
	}
	if changed && c.Schema <= schemaBom {
		if name := backupBeforeMigrate(path); name != "" {
			addConfigNote("bom_mapping.json 迁移前已备份：backup/%s", name)
		}
		if e := saveBomConfig(c); e != nil {
			addConfigNote("警告：bom_mapping.json 迁移结果写回失败（%v），本次仍按迁移后的配置运行", e)
		}
	}
	return c
}

// reconcileBomConfig 把盘上 BOM 配置向内置默认补齐，返回是否改动。
// 补的是「角色 -> 源列」与两组固定值：新版本新增一个角色（或某个固定值）时，
// 旧配置里的 map 已经非 nil，fillDefaults 看不出来，转换时那一列/那个值就是空的。
// 只补缺键，不覆盖已有值（留空往往是用户有意为之，交给 bomFixedVal 兜底）。
func reconcileBomConfig(c *BomConfig) bool {
	d := defaultBomConfig()
	added := 0
	var filled []string

	merge := func(path string, cur, def map[string]string) map[string]string {
		out, n := mergeMissingMap(cur, def)
		if n > 0 {
			added += n
			filled = append(filled, path)
		}
		return out
	}
	c.Columns = merge("columns", c.Columns, d.Columns)
	c.MasterFixed = merge("master_fixed", c.MasterFixed, d.MasterFixed)
	c.DetailFixed = merge("detail_fixed", c.DetailFixed, d.DetailFixed)
	c.UnitAliases = merge("unit_aliases", c.UnitAliases, d.UnitAliases)

	if added > 0 {
		addConfigNote("bom_mapping.json 已按 schema v%d 补齐 %d 项（列映射 / 固定值 / 单位别名）", schemaBom, added)
	}
	recordConfigDiff(bomConfigDiff(c, filled))
	return added > 0
}

// bomConfigDiff 计算 bom_mapping.json 与内置默认的差异（供界面「配置一致性」显示）。
func bomConfigDiff(c *BomConfig, filled []string) *configDiff {
	d := defaultBomConfig()
	out := &configDiff{File: "bom_mapping.json", Schema: c.Schema, SchemaNow: schemaBom, Filled: filled}

	diffMapString("columns", c.Columns, d.Columns, out)
	diffMapString("master_fixed", c.MasterFixed, d.MasterFixed, out)
	diffMapString("detail_fixed", c.DetailFixed, d.DetailFixed, out)
	diffMapString("unit_aliases", c.UnitAliases, d.UnitAliases, out)

	if c.SrcSheet != "" && c.SrcSheet != d.SrcSheet {
		out.Custom = append(out.Custom, "src_sheet")
	}
	if c.MasterSheet != "" && c.MasterSheet != d.MasterSheet {
		out.Custom = append(out.Custom, "master_sheet")
	}
	if c.DetailSheet != "" && c.DetailSheet != d.DetailSheet {
		out.Custom = append(out.Custom, "detail_sheet")
	}
	if c.Basediv != d.Basediv {
		out.Custom = append(out.Custom, "basediv")
	}

	return out
}

// fillDefaults 补齐缺失分支，避免配置里没写的键到处判空
func (c *BomConfig) fillDefaults() {
	def := defaultBomConfig()
	if c.SrcSheet == "" {
		c.SrcSheet = def.SrcSheet
	}
	if c.MasterSheet == "" {
		c.MasterSheet = def.MasterSheet
	}
	if c.DetailSheet == "" {
		c.DetailSheet = def.DetailSheet
	}
	if c.Columns == nil {
		c.Columns = def.Columns
	}
	if c.MasterFixed == nil {
		c.MasterFixed = def.MasterFixed
	}
	if c.DetailFixed == nil {
		c.DetailFixed = def.DetailFixed
	}
	if c.UnitAliases == nil {
		c.UnitAliases = def.UnitAliases
	}
}

// bomFixedVal 取固定值，空回退默认
func bomFixedVal(m map[string]string, key, def string) string {
	if v := strings.TrimSpace(m[key]); v != "" {
		return v
	}
	return def
}

var bomColLetterRe = regexp.MustCompile(`^[A-Za-z]{1,3}$`)

// bomNormKey 表头归一：去所有空白 + 转大写（繁简不做转换——ERP 导出表头稳定，写配置时照抄即可）
func bomNormKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if r == ' ' || r == '\t' || r == '　' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// bomResolveColumns 把配置里的「角色 -> 表头名/列号」解析成实际列下标（0 基）。
// 规则：纯数字按 1 基列号；1-3 位字母按列标（A=第一列）；否则当表头名在源表第一行找
// （忽略空白与大小写）；找不到或配置为空时回退内置默认列位。
// 第二个返回值是「配置值没识别出来、回退了默认列位」的角色列表，供日志提示。
func bomResolveColumns(f *excelize.File, sheet string, cols map[string]string) (map[string]int, []string) {
	res := map[string]int{}
	for role, def := range bomColumnDefaults {
		res[role] = def
	}
	if len(cols) == 0 {
		return res, nil
	}
	// 读源表第一行表头，建归一化下标表
	header := map[string]int{}
	if f != nil {
		rows, err := f.GetRows(sheet)
		if err == nil && len(rows) > 0 {
			for i, h := range rows[0] {
				k := bomNormKey(h)
				if k != "" {
					if _, dup := header[k]; !dup {
						header[k] = i
					}
				}
			}
		}
	}
	var fallback []string
	for role := range bomColumnDefaults {
		v := strings.TrimSpace(cols[role])
		if v == "" {
			continue
		}
		if n, err := parsePositiveInt(v); err == nil && n >= 1 {
			res[role] = n - 1
			continue
		}
		if bomColLetterRe.MatchString(v) {
			res[role] = bomColToNum(strings.ToUpper(v)) - 1
			continue
		}
		if idx, ok := header[bomNormKey(v)]; ok {
			res[role] = idx
			continue
		}
		fallback = append(fallback, role)
	}
	return res, fallback
}

func parsePositiveInt(s string) (int, error) {
	n := 0
	if s == "" {
		return 0, errBomNotNumber
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, errBomNotNumber
		}
		n = n*10 + int(c-'0')
	}
	if n <= 0 {
		return 0, errBomNotNumber
	}
	return n, nil
}

type bomError string

func (e bomError) Error() string { return string(e) }

const errBomNotNumber = bomError("not a number")

// handlerBomGetConfig GET /api/bom/config
func handlerBomGetConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]interface{}{"ok": true, "config": ensureBomConfig()})
}

// handlerBomSaveConfig POST /api/bom/config（覆盖前自动备份）
func handlerBomSaveConfig(w http.ResponseWriter, r *http.Request) {
	var c BomConfig
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		writeJSON(w, map[string]interface{}{"ok": false, "error": "配置格式错误：" + err.Error()})
		return
	}
	if len(c.Columns) == 0 {
		writeJSON(w, map[string]interface{}{"ok": false, "error": "配置里没有源列映射，拒绝保存"})
		return
	}
	// 请求体没带 unit_map 时保留磁盘上已有的单位映射（配置页保存不应抹掉它）
	if c.UnitMap == nil {
		prev, _ := loadBomConfig()
		c.UnitMap = prev.UnitMap
	}
	// 保存时把 schema 标成当前版本：界面上改过的配置同样是「当前代」的配置
	c.Schema = schemaBom
	c.fillDefaults()
	backupName := ""
	if fileExists(bomConfigPath()) {
		var err error
		if backupName, err = backupFile(bomConfigPath(), backupRoot()); err != nil {
			writeJSON(w, map[string]interface{}{"ok": false, "error": "备份当前配置失败，已取消保存：" + err.Error()})
			return
		}
	}
	if err := saveBomConfig(&c); err != nil {
		writeJSON(w, map[string]interface{}{"ok": false, "error": err.Error()})
		return
	}
	appLog("BOM 模块配置已保存：%s", bomConfigPath())
	writeJSON(w, map[string]interface{}{"ok": true, "backup": backupName})
}
