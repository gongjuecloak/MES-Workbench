package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type traceInput struct {
	Barcode, Keyword, Field string
	MaterialID              int64
}
type traceMaterial struct {
	ID                                                    int64
	Code, Name, Model, Spec, Height, Frame, Unit, Version string
}
type traceBranch struct {
	ID                       int64
	BOM, Code, Name, Problem string
	Orders                   []existingOrder
}
type traceResult struct {
	Current  traceMaterial
	Branches []traceBranch
	Problem  string
}

func (s *server) TraceHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		b, _ := webFiles.ReadFile("web/trace.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(b)
	})
	mux.HandleFunc("POST /api/find", s.traceQuery)
	mux.HandleFunc("POST /api/trace", s.traceQuery)
	return mux
}
func (s *server) traceQuery(w http.ResponseWriter, r *http.Request) {
	var in traceInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, 400, err)
		return
	}
	cfg, _ := s.auth.Config(r)
	cfg, err := validateConnection(cfg)
	if err != nil {
		writeError(w, 401, err)
		return
	}
	var out any
	if r.URL.Path == "/api/find" {
		out, err = s.findCandidates(r.Context(), cfg, in)
	} else {
		out, err = s.trace(r.Context(), cfg, in)
	}
	if err != nil {
		writeError(w, 400, errors.New(safeError(err, cfg.Token)))
		return
	}
	writeJSON(w, 200, out)
}

func traceField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(anyString(m[k])); v != "" {
			return v
		}
	}
	return ""
}
func frameValue(v any, depth int) string {
	if depth > 5 {
		return ""
	}
	switch m := v.(type) {
	case map[string]any:
		if h := traceField(m, "架高", "frameHeight", "frame_height", "frameSize", "frameHigh", "架高值", "jiaGao", "jiagao"); h != "" {
			return h
		}
		if traceField(m, "fieldName", "label", "name", "attrName", "attributeName", "key", "propName") == "架高" {
			return traceField(m, "fieldValue", "value", "attrValue", "attributeValue", "propValue")
		}
		for k, x := range m {
			key := strings.ToLower(k)
			if strings.Contains(key, "ext") || strings.Contains(key, "attr") || strings.Contains(key, "custom") || strings.Contains(key, "field") || strings.Contains(key, "prop") {
				if h := frameValue(x, depth+1); h != "" {
					return h
				}
			}
		}
	case []any:
		for _, x := range m {
			if h := frameValue(x, depth+1); h != "" {
				return h
			}
		}
	case string:
		var obj any
		if json.Unmarshal([]byte(m), &obj) == nil {
			return frameValue(obj, depth+1)
		}
	}
	return ""
}
func traceInfo(m map[string]any) traceMaterial {
	return traceMaterial{ID: anyInt(m["id"]), Code: traceField(m, "materialCode", "code"), Name: traceField(m, "materialName", "name"), Model: traceField(m, "materialModel", "model", "modelName"), Spec: traceField(m, "materialSpec", "specification", "spec"), Height: traceField(m, "materialHeight", "height", "materialHigh", "物料高度"), Frame: frameValue(m, 0), Unit: traceField(m, "baseUnitName", "unitName"), Version: traceField(m, "materialVersion", "version", "versionNo")}
}
func (s *server) findCandidates(ctx context.Context, c connectionConfig, in traceInput) ([]traceMaterial, error) {
	q := strings.TrimSpace(in.Keyword)
	if q == "" || len(q) > 200 {
		return nil, errors.New("请输入型号关键词")
	}
	switch in.Field {
	case "materialName", "materialModel", "materialCode":
	default:
		return nil, errors.New("请选择查询字段")
	}
	res := []traceMaterial{}
	seen := map[int64]bool{}
	for n := 1; n <= 100; n++ {
		raw, err := s.get(ctx, c, "/mdm/material/page?"+url.Values{in.Field: {q}, "pageSize": {"50"}, "pageNo": {strconv.Itoa(n)}}.Encode(), nil)
		if err != nil {
			return nil, err
		}
		items, err := objectList(raw)
		if err != nil {
			return nil, err
		}
		for _, m := range items {
			x := traceInfo(m)
			if x.ID <= 0 || x.Code == "" || seen[x.ID] {
				continue
			}
			field := map[string]string{"materialName": x.Name, "materialModel": x.Model, "materialCode": x.Code}[in.Field]
			if !strings.Contains(strings.ToLower(field), strings.ToLower(q)) {
				continue
			}
			seen[x.ID] = true
			res = append(res, x)
		}
		page, _ := asObject(raw)
		total := anyInt(page["total"])
		if total > 5000 {
			break
		}
		if len(items) == 0 || total > 0 && int64(n*50) >= total || total == 0 && len(items) < 50 {
			return res, nil
		}
	}
	return nil, errors.New("结果过多，请缩小型号范围")
}
func (s *server) traceObject(ctx context.Context, c connectionConfig, path string, id int64) (map[string]any, error) {
	if id <= 0 {
		return nil, errors.New("缺少记录 ID")
	}
	raw, err := s.get(ctx, c, path+"?id="+strconv.FormatInt(id, 10), nil)
	if err != nil {
		return nil, err
	}
	return asObject(raw)
}
func (s *server) trace(ctx context.Context, c connectionConfig, in traceInput) (traceResult, error) {
	var out traceResult
	id := in.MaterialID
	barcode := strings.TrimSpace(in.Barcode)
	if barcode != "" && id == 0 {
		raw, err := s.get(ctx, c, "/mes/serial-no/getDataByScanCode?"+url.Values{"scanCode": {barcode}}.Encode(), nil)
		if err != nil {
			return out, err
		}
		var code, name string
		id, code, name, err = s.resolveScanMaterial(ctx, c, raw)
		if err != nil {
			return out, err
		}
		out.Current = traceMaterial{ID: id, Code: code, Name: name}
	} else if barcode != "" || id <= 0 {
		return out, errors.New("请扫描条码或确认物料")
	}
	m, err := s.traceObject(ctx, c, "/mdm/material/get", id)
	if err == nil {
		x := traceInfo(m)
		if x.ID != 0 && x.ID != id {
			return out, errors.New("物料 ID 不一致")
		}
		x.ID = id
		if x.Code == "" {
			x.Code = out.Current.Code
		}
		if x.Name == "" {
			x.Name = out.Current.Name
		}
		out.Current = x
	} else if out.Current.Code == "" {
		return out, err
	}
	if out.Current.Code == "" {
		return out, errors.New("未返回物料编码")
	}
	items, err := s.parentBOMs(ctx, c, id)
	if err != nil {
		out.Problem = safeError(err, c.Token)
		return out, nil
	}
	seen := map[int64]bool{}
	cache := map[string][]existingOrder{}
	for _, item := range items {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		b := traceBranch{ID: intValue(item, "id", "bomId"), BOM: traceField(item, "bomCode", "code")}
		if b.ID > 0 && seen[b.ID] {
			continue
		}
		seen[b.ID] = true
		if err := s.traceParent(ctx, c, item, &b, cache); err != nil {
			b.Problem = safeError(err, c.Token)
		}
		out.Branches = append(out.Branches, b)
	}
	return out, nil
}
func (s *server) traceParent(ctx context.Context, c connectionConfig, item map[string]any, b *traceBranch, cache map[string][]existingOrder) error {
	bom, err := s.traceObject(ctx, c, "/project/bom/get", b.ID)
	if err != nil {
		return err
	}
	if code := traceField(bom, "bomCode", "code"); code != "" {
		b.BOM = code
	}
	id := anyInt(bom["materialId"])
	if id <= 0 {
		id = anyInt(bom["parentMaterialId"])
	}
	if id <= 0 {
		id = intValue(item, "materialId", "parentMaterialId")
	}
	m, err := s.traceObject(ctx, c, "/mdm/material/get", id)
	if err != nil {
		return err
	}
	x := traceInfo(m)
	b.Code = x.Code
	b.Name = x.Name
	if b.Code == "" {
		return fmt.Errorf("BOM %d 未返回上阶料号", b.ID)
	}
	if orders, ok := cache[b.Code]; ok {
		b.Orders = orders
		return nil
	}
	b.Orders, err = s.ordersForMaterial(ctx, c, b.Code, nil, false)
	if err == nil {
		cache[b.Code] = b.Orders
	}
	return err
}
