package upgrade

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type bomNode struct{ ID, Code, Name, BOM, Version, Qty, Base, Unit, Line string }
type bomResult struct {
	Nodes    []bomNode
	Warnings []string
}

func (s *server) BOMHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		b, _ := webFiles.ReadFile("web/bom.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(b)
	})
	mux.HandleFunc("POST /api/query", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Code, ID, Direction string }
		if decodeJSON(r, &in) != nil {
			writeError(w, 400, errors.New("请求格式错误"))
			return
		}
		cfg, _ := s.auth.Config(r)
		c, err := validateConnection(cfg)
		if err != nil {
			writeError(w, 401, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		var out any
		if in.Direction == "" {
			var n bomNode
			var id int64
			id, n.Code, n.Name, err = s.resolveMaterialCode(ctx, c, strings.TrimSpace(in.Code), "")
			n.ID = strconv.FormatInt(id, 10)
			out = n
		} else {
			id, e := strconv.ParseInt(in.ID, 10, 64)
			if e != nil || id <= 0 || (in.Direction != "up" && in.Direction != "down") {
				writeError(w, 400, errors.New("物料或方向无效"))
				return
			}
			out, err = s.bomNeighbors(ctx, c, id, in.Direction == "up")
		}
		if err != nil {
			writeError(w, 400, errors.New(safeError(err, c.Token)))
			return
		}
		writeJSON(w, 200, out)
	})
	return mux
}

func (s *server) childBOMs(ctx context.Context, c connectionConfig, id int64) ([]map[string]any, error) {
	var all []map[string]any
	for page := 1; page <= 100; page++ {
		q := url.Values{"pageNo": {strconv.Itoa(page)}, "pageSize": {"50"}, "materialId": {strconv.FormatInt(id, 10)}, "latestOnly": {"true"}}
		raw, err := s.get(ctx, c, "/project/bom/page?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		rows, err := objectList(raw)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
		obj, _ := asObject(raw)
		total := intValue(obj, "total")
		if len(rows) == 0 || (total > 0 && int64(len(all)) >= total) || (total == 0 && len(rows) < 50) {
			return all, nil
		}
	}
	return nil, errors.New("下阶 BOM 列表超过查询上限")
}

func bomActive(m map[string]any) bool {
	for _, key := range []string{"isLatest", "status"} {
		if v := m[key]; v != nil && fmt.Sprint(v) != "" && fmt.Sprint(v) != "1" && fmt.Sprint(v) != "true" {
			return false
		}
	}
	return true
}

func (s *server) bomNeighbors(ctx context.Context, c connectionConfig, id int64, up bool) (bomResult, error) {
	out := bomResult{Nodes: []bomNode{}}
	list := s.childBOMs
	if up {
		list = s.parentBOMs
	}
	headers, err := list(ctx, c, id)
	if err != nil {
		return out, err
	}
	seen := map[int64]bool{}
	cache := map[int64]traceMaterial{}
	for _, h := range headers {
		bid := intValue(h, "id", "bomId")
		if seen[bid] || !bomActive(h) {
			continue
		}
		seen[bid] = true
		if ctx.Err() != nil {
			out.Warnings = append(out.Warnings, "查询超时，结果不完整")
			break
		}
		b, e := s.traceObject(ctx, c, "/project/bom/get", bid)
		if e != nil {
			out.Warnings = append(out.Warnings, fmt.Sprintf("BOM %d 读取失败：%s", bid, safeError(e, c.Token)))
			continue
		}
		if !bomActive(b) {
			continue
		}
		parent := anyInt(traceField(b, "materialId", "parentMaterialId"))
		if parent == 0 {
			parent = anyInt(traceField(h, "materialId", "parentMaterialId"))
		}
		if !up && parent != 0 && parent != id {
			continue
		}
		base := bomNode{BOM: traceField(b, "bomCode", "code"), Version: traceField(b, "bomVer", "version"), Base: traceField(b, "baseQty")}
		if base.BOM == "" {
			base.BOM = traceField(h, "bomCode", "code")
		}
		if base.BOM == "" {
			base.BOM = strconv.FormatInt(bid, 10)
		}
		if base.Version == "" {
			base.Version = traceField(h, "bomVer")
		}
		rows, ok := b["details"].([]any)
		if !ok || len(rows) == 0 {
			if other, found := b["bomDetails"].([]any); found {
				rows, ok = other, true
			}
		}
		if !ok && !up {
			out.Warnings = append(out.Warnings, base.BOM+" 未返回明细")
			continue
		}
		// 部分上阶接口只提供表头，保留关联但不推算用量。
		if up && !ok {
			rows = []any{map[string]any{"materialId": strconv.FormatInt(id, 10)}}
		}
		for _, raw := range rows {
			d, valid := raw.(map[string]any)
			if !valid {
				out.Warnings = append(out.Warnings, base.BOM+" 明细格式异常")
				continue
			}
			if v := traceField(d, "status"); v != "" && v != "1" {
				continue
			}
			mid := intValue(d, "materialId", "childMaterialId")
			n := base
			n.Line = traceField(d, "itemNo", "lineNo")
			n.Qty = traceField(d, "baseQty", "qty")
			n.Unit = traceField(d, "unitName")
			source := d
			if up {
				if mid != id {
					continue
				}
				mid = parent
				source = b
			}
			n.ID = strconv.FormatInt(mid, 10)
			n.Code = traceField(source, "materialCode")
			n.Name = traceField(source, "materialName")
			if mid <= 0 {
				out.Warnings = append(out.Warnings, base.BOM+" 缺少物料 ID")
				continue
			}
			if n.Code == "" {
				x, found := cache[mid]
				if !found {
					m, e := s.traceObject(ctx, c, "/mdm/material/get", mid)
					if e != nil {
						out.Warnings = append(out.Warnings, base.BOM+" 无法读取物料 "+n.ID)
						continue
					}
					x = traceInfo(m)
					cache[mid] = x
				}
				n.Code, n.Name = x.Code, x.Name
			}
			if n.Code == "" {
				out.Warnings = append(out.Warnings, base.BOM+" 缺少料号")
				continue
			}
			out.Nodes = append(out.Nodes, n)
		}
	}
	return out, nil
}
