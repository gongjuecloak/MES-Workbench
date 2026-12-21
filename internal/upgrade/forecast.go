package upgrade

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type routePrediction struct{ Parent, Name, BOM, Route, Process, Problem string }
type forecast struct {
	Branches []routePrediction
	Warnings []string
}

func (s *server) Forecast(w http.ResponseWriter, r *http.Request) {
	cfg, ok := s.auth.Config(r)
	if !ok {
		writeError(w, 401, errors.New("请先登录 SMOM"))
		return
	}
	var input struct{ Code string }
	if decodeJSON(r, &input) != nil || strings.TrimSpace(input.Code) == "" || len(input.Code) > 160 {
		writeError(w, 400, errors.New("缺少有效料号"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	result, err := s.predict(ctx, cfg, strings.TrimSpace(input.Code))
	if err != nil {
		writeError(w, 400, errors.New(safeError(err, cfg.Token)))
		return
	}
	writeJSON(w, 200, result)
}

func (s *server) predict(ctx context.Context, c connectionConfig, code string) (forecast, error) {
	var out forecast
	id, _, _, e := s.resolveMaterialCode(ctx, c, code, "")
	if e != nil {
		return out, e
	}
	parents, e := s.bomNeighbors(ctx, c, id, true)
	if e != nil {
		return out, e
	}
	out.Warnings = parents.Warnings
	seen := map[[3]string]bool{}
	cache := map[string][]routePrediction{}
	for _, p := range parents.Nodes {
		k := [3]string{p.ID, p.BOM, p.Version}
		if seen[k] {
			continue
		}
		seen[k] = true
		if ctx.Err() != nil {
			out.Warnings = append(out.Warnings, "查询超时，部分分支未核实")
			break
		}
		if anyInt(p.ID) == id {
			out.Warnings = append(out.Warnings, "跳过自引用 BOM "+p.BOM)
			continue
		}
		routes, ok := cache[p.ID]
		if !ok {
			routes = s.parentRoutes(ctx, c, p.ID)
			cache[p.ID] = routes
		}
		for _, row := range routes {
			row.Parent, row.Name, row.BOM = p.Code, p.Name, p.BOM
			if p.Version != "" {
				row.BOM += " · " + p.Version
			}
			out.Branches = append(out.Branches, row)
		}
	}
	return out, nil
}
func (s *server) parentRoutes(ctx context.Context, c connectionConfig, mid string) []routePrediction {
	raw, e := s.get(ctx, c, "/edm/route/list?materialId="+mid, nil)
	routes, err := objectList(raw)
	if e != nil || err != nil {
		return []routePrediction{{Problem: "路线查询失败"}}
	}
	var out []routePrediction
	seen := map[int64]bool{}
	for _, r := range routes {
		if !bomActive(r) {
			continue
		}
		rid := intValue(r, "id", "routeId")
		if rid <= 0 {
			out = append(out, routePrediction{Problem: "缺少路线 ID"})
			continue
		}
		if seen[rid] {
			continue
		}
		seen[rid] = true
		row := routePrediction{Route: traceField(r, "routeName", "routeCode", "name")}
		if row.Route == "" {
			row.Route = strconv.FormatInt(rid, 10)
		}
		if v := traceField(r, "routeVer"); v != "" {
			row.Route += " · " + v
		}
		raw, e = s.get(ctx, c, "/edm/route-process/list?routeId="+strconv.FormatInt(rid, 10), nil)
		steps, err := objectList(raw)
		if e != nil || err != nil {
			row.Problem = "读取路线工序失败"
		} else {
			step, problem := firstRouteStep(steps)
			row.Problem = problem
			if problem == "" {
				row.Process = traceField(step, "processName", "name")
				if row.Process == "" {
					info, err := s.traceObject(ctx, c, "/edm/process/get", intValue(step, "processId"))
					if err == nil {
						row.Process = traceField(info, "processName", "name")
					}
					if row.Process == "" {
						row.Problem = "首道工序名称未确认"
					}
				}
			}
		}
		out = append(out, row)
	}
	if len(out) == 0 {
		return []routePrediction{{Problem: "无可用的最新工艺路线"}}
	}
	return out
}

// 路线明细可能乱序，不能直接取接口返回的第一行。
func firstRouteStep(steps []map[string]any) (map[string]any, string) {
	var first map[string]any
	var minSeq int
	tied := false
	for _, step := range steps {
		seq, e := strconv.Atoi(traceField(step, "processSeq"))
		if e != nil || seq < 0 {
			if len(steps) == 1 {
				return step, ""
			}
			return nil, "工序顺序不完整"
		}
		if first == nil || seq < minSeq {
			first, minSeq, tied = step, seq, false
		} else if seq == minSeq {
			tied = true
		}
	}
	if first == nil {
		return nil, "路线未配置工序"
	}
	if tied {
		return nil, "首道工序并列，请核对路线"
	}
	return first, ""
}
