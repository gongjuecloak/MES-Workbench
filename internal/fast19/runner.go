package fast19

import "strings"

var modes = map[string]string{
	"品检接收": "dispatch", "入模成型": "mold", "成型整理": "report",
	"胶合接收": "recv", "成型接收": "recv", "补磨接收": "recv", "成型移转": "move", "胶合移转": "move",
	"成型水检": "inspect", "成型品检": "inspect", "粗胚检验": "inspect", "胶合配重": "inspect", "胶合总重": "inspect", "胶合品检": "inspect", "XRAY检验": "inspect",
}

var normalize = strings.NewReplacer("預", "预", "檢", "检", "轉", "转", "膠", "胶", "補", "补", "報", "报", "驗", "验", "粗坯", "粗胚", "-", "", " ", "", "　", "")

func Name(s string) string {
	s, _, _ = strings.Cut(s, " / ")
	s, _, _ = strings.Cut(s, "(")
	s, _, _ = strings.Cut(s, "（")
	return normalize.Replace(strings.TrimSpace(s))
}
func Mode(s string) string { return modes[Name(s)] }
func Next(current, route, next string) string {
	if next != "" && next != "—" && !strings.HasPrefix(next, "无后续工序") {
		if Name(next) == Name(current) {
			return ""
		}
		return next
	}
	switch route + "|" + Name(current) {
	case "PROC-227|成型移转":
		return "胶合接收"
	case "PROC-228|补磨接收":
		return "品检接收"
	}
	return ""
}
