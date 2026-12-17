package ipqc

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Only read master data here. Registration happens on explicit confirmation.
func (s *server) personOptions(w http.ResponseWriter, r *http.Request) {
	c, ok := s.auth.Config(r)
	if !ok {
		writeError(w, 401, errors.New("请先登录 SMOM"))
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if len(code) > 100 {
		writeError(w, 400, errors.New("请输入员工或班组编码"))
		return
	}
	get := func(path string) (json.RawMessage, error) { return s.mes(r.Context(), c, http.MethodGet, path, nil) }
	out := map[string]any{}
	if code != "" {
		raw, e := get("/mdm/emp/page?pageNo=1&pageSize=50&status=1&empCode=" + url.QueryEscape(code))
		if e == nil {
			var page struct {
				List []struct {
					ID      int64
					EmpCode string
				}
			}
			if json.Unmarshal(raw, &page) == nil {
				for _, emp := range page.List {
					if emp.EmpCode == code && emp.ID > 0 {
						detail, e := get("/mdm/emp/get?id=" + strconv.FormatInt(emp.ID, 10))
						if e == nil {
							var info struct {
								PieceID                 int64
								PieceCode, PieceName    string
								PieceIds                []int64
								PieceList, EmpPieceList []responsibility
							}
							if json.Unmarshal(detail, &info) == nil {
								assigned := append(info.PieceList, info.EmpPieceList...)
								for _, id := range append(info.PieceIds, info.PieceID) {
									if id > 0 {
										v := id
										assigned = append(assigned, responsibility{PieceID: &v})
									}
								}
								if info.PieceCode != "" {
									assigned = append(assigned, responsibility{PieceCode: info.PieceCode, PieceName: info.PieceName})
								}
								out["assigned"] = assigned
							}
						}
						break
					}
				}
			}
		}
	}
	var pieces []responsibility
	for i := 1; i <= 50; i++ {
		raw, e := get("/mdm/piece/page?pageNo=" + strconv.Itoa(i) + "&pageSize=100")
		if e != nil {
			out["error"] = e.Error()
			break
		}
		var page struct {
			Total int
			List  []struct {
				ID                   int64
				PieceCode, PieceName string
			}
		}
		if json.Unmarshal(raw, &page) != nil {
			out["error"] = "工种读取失败"
			break
		}
		for _, p := range page.List {
			if p.PieceCode != "" {
				id := p.ID
				pieces = append(pieces, responsibility{PieceID: &id, PieceCode: p.PieceCode, PieceName: p.PieceName})
			}
		}
		if len(page.List) == 0 || i*100 >= page.Total {
			break
		}
	}
	out["pieces"] = pieces
	writeJSON(w, 200, out)
}
