package fast25

import "strings"

var normalize = strings.NewReplacer("預", "预", "檢", "检", "轉", "转", "膠", "胶", "補", "补", "報", "报", "驗", "验", "粗坯", "粗胚", "-", "", " ", "", "　", "")

var modes = map[string]string{"品检接收": "dispatch",
	"入模成型":   "mold",
	"成型整理":   "report",
	"裁切报工":   "report",
	"胶合接收":   "recv",
	"成型接收":   "recv",
	"补磨接收":   "recv",
	"成型移转":   "move",
	"胶合移转":   "move",
	"成型水检":   "inspect",
	"成型品检":   "inspect",
	"粗胚检验":   "inspect",
	"胶合配重":   "inspect",
	"胶合总重":   "inspect",
	"胶合品检":   "inspect",
	"XRAY检验": "inspect",
	"预型自检":   "inspect",
}

func legacyName(s string) string {
	s, _, _ = strings.Cut(s, " / ")
	s, _, _ = strings.Cut(s, "(")
	s, _, _ = strings.Cut(s, "（")
	return normalize.Replace(strings.TrimSpace(s))
}
func Mode(s string) string { return modes[Name(s)] }
func Next(current, route, next string) string {
	next = strings.TrimSpace(strings.Split(next, " / ")[0])
	if next == "" || next == "-" || next == "无" || Name(next) == Name(current) {
		return ""
	}
	for _, prefix := range []string{"无后续工序", "待确认", "未确认", "后续工序待确认", "跨段路线待核实", "路线节点待核实", "—", "--"} {
		if strings.HasPrefix(next, prefix) {
			return ""
		}
	}
	return next
}

func Name(value string) string {
	value = strings.NewReplacer("預", "预", "檢", "检", "驗", "验", "轉", "转", "膠", "胶", "補", "补", "報", "报", "總", "总", "粗坯", "粗胚", "質", "质", "稱", "称").Replace(value)
	return legacyName(strings.TrimSpace(strings.Split(value, " / ")[0]))
}
