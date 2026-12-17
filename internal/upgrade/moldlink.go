package upgrade

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

type moldSelection struct {
	ID               int64
	Code, Name, Spec string
}
type moldRequest struct {
	MoldID         int64
	MoldCode, Code string
}
type moldResult struct{ Name, Status, Reason string }

var moldWrite sync.Mutex

func (s *server) MoldHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		html, _ := webFiles.ReadFile("web/mold.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(html)
	})
	mux.HandleFunc("GET /api/bindings", func(w http.ResponseWriter, r *http.Request) {
		c, _ := s.auth.Config(r)
		id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		code := strings.TrimSpace(r.URL.Query().Get("code"))
		if err != nil || id <= 0 || code == "" {
			writeError(w, 400, errors.New("请选择模具"))
			return
		}
		items, err := s.moldBindings(r.Context(), c, id, code)
		if err != nil {
			writeError(w, 502, errors.New(safeError(err, c.Token)))
			return
		}
		writeJSON(w, 200, items)
	})
	mux.HandleFunc("GET /api/molds", func(w http.ResponseWriter, r *http.Request) {
		c, _ := s.auth.Config(r)
		q := r.URL.Query().Get("q")
		field := "moldCode"
		if r.URL.Query().Get("field") == "name" {
			field = "moldName"
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		raw, err := s.get(r.Context(), c, "/mdm/mold/page?"+url.Values{"pageNo": {strconv.Itoa(page)}, "pageSize": {"50"}, field: {q}}.Encode(), nil)
		if err != nil {
			writeError(w, 502, errors.New(safeError(err, c.Token)))
			return
		}
		rows, err := objectList(raw)
		if err != nil {
			writeError(w, 502, err)
			return
		}
		list := []moldSelection{}
		for _, m := range rows {
			if x := availableMold(m); x.ID > 0 {
				list = append(list, x)
			}
		}
		obj, _ := asObject(raw)
		total := anyInt(obj["total"])
		writeJSON(w, 200, map[string]any{"items": list, "more": int64(page*50) < total || total == 0 && len(rows) == 50})
	})
	mux.HandleFunc("POST /api/link", func(w http.ResponseWriter, r *http.Request) {
		c, _ := s.auth.Config(r)
		if owner := r.Header.Get("X-Queue-Owner"); owner != "" && owner != url.QueryEscape(c.BaseURL+"|"+c.TenantID+"|"+c.Account) {
			writeError(w, 409, errors.New("登录账号已变更"))
			return
		}
		var in moldRequest
		if err := decodeJSON(r, &in); err != nil || in.MoldID <= 0 || in.Code == "" || len(in.Code) > 150 || in.MoldCode == "" {
			writeError(w, 400, errors.New("请选择模具并输入料号"))
			return
		}
		out, err := s.linkMaterial(r.Context(), c, in)
		if err != nil {
			out.Reason = safeError(err, c.Token)
			if out.Status == "" {
				out.Status = "failed"
			}
		}
		s.appLog.Printf("INFO mold_link account=%q mold=%q material=%q status=%s reason=%q", c.Account, in.MoldCode, in.Code, out.Status, out.Reason)
		writeJSON(w, 200, out)
	})
	return mux
}
func availableMold(m map[string]any) moldSelection {
	if traceField(m, "status") == "0" || anyInt(m["isScrap"]) == 1 || m["isScrap"] == true || traceField(m, "moldCode") == "" {
		return moldSelection{}
	}
	return moldSelection{anyInt(m["id"]), traceField(m, "moldCode"), traceField(m, "moldName"), traceField(m, "moldSpec")}
}
func (s *server) moldRelation(ctx context.Context, c connectionConfig, in moldRequest, id int64) (string, error) {
	status := ""
	var received int64
	for p := 1; p <= 100; p++ {
		raw, err := s.get(ctx, c, "/mdm/mold-product/page?"+url.Values{"materialId": {strconv.FormatInt(id, 10)}, "pageSize": {"100"}, "pageNo": {strconv.Itoa(p)}}.Encode(), nil)
		if err != nil {
			return "", err
		}
		rows, err := objectList(raw)
		if err != nil {
			return "", err
		}
		for _, r := range rows {
			if mid := anyInt(r["materialId"]); (mid > 0 && mid != id) || (mid <= 0 && traceField(r, "materialCode") != in.Code) {
				continue
			}
			if mid := anyInt(r["moldId"]); (mid > 0 && mid != in.MoldID) || (mid <= 0 && traceField(r, "moldCode") != in.MoldCode) {
				continue
			}
			if traceField(r, "status") == "1" {
				return "exists", nil
			}
			status = "inactive"
		}
		obj, _ := asObject(raw)
		total := anyInt(obj["total"])
		received += int64(len(rows))
		if total > 0 && received >= total || total == 0 && len(rows) < 100 {
			return status, nil
		}
		if len(rows) == 0 {
			break
		}
	}
	return "", errors.New("模具关联分页异常")
}
func (s *server) linkMaterial(ctx context.Context, c connectionConfig, in moldRequest) (moldResult, error) {
	var out moldResult
	in.Code = strings.TrimSpace(in.Code)
	id, _, _, err := s.resolveMaterialCode(ctx, c, in.Code, "")
	if err != nil {
		return out, err
	}
	material, err := s.traceObject(ctx, c, "/mdm/material/get", id)
	if err != nil {
		return out, err
	}
	x := traceInfo(material)
	out.Name = x.Name
	if x.Code != in.Code || x.ID != id {
		return out, errors.New("物料信息已变更，请重新查询")
	}
	moldWrite.Lock()
	defer moldWrite.Unlock()
	m, err := s.traceObject(ctx, c, "/mdm/mold/get", in.MoldID)
	if err != nil {
		return out, err
	}
	mold := availableMold(m)
	if mold.ID != in.MoldID || mold.Code != in.MoldCode {
		return out, errors.New("模具不可用或已变更")
	}
	out.Status, err = s.moldRelation(ctx, c, in, id)
	if err != nil || out.Status != "" {
		return out, err
	}
	payload := map[string]any{"moldId": mold.ID, "moldName": mold.Name, "materialId": id, "materialCode": x.Code, "materialName": x.Name, "materialModel": x.Model, "productName": "", "status": 1}
	_, postErr := s.post(ctx, c, "/mdm/mold-product/create", payload, nil)
	out.Status = "unknown"
	state, err := s.moldRelation(ctx, c, in, id)
	if state == "exists" {
		out.Status = "success"
		return out, nil
	}
	if postErr != nil {
		return out, postErr
	}
	return out, err
}

type moldBinding struct{ Code, Name, Model, Cavity, Status string }

func (s *server) moldBindings(ctx context.Context, c connectionConfig, id int64, code string) ([]moldBinding, error) {
	result := []moldBinding{}
	var received int64
	for page := 1; page <= 200; page++ {
		raw, err := s.get(ctx, c, "/mdm/mold-product/page?"+url.Values{"moldId": {strconv.FormatInt(id, 10)}, "pageNo": {strconv.Itoa(page)}, "pageSize": {"100"}}.Encode(), nil)
		if err != nil {
			return nil, err
		}
		rows, err := objectList(raw)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			mid := anyInt(r["moldId"])
			if mid != 0 && mid != id || mid == 0 && traceField(r, "moldCode") != code {
				continue
			}
			result = append(result, moldBinding{traceField(r, "materialCode"), traceField(r, "materialName"), traceField(r, "materialModel"), traceField(r, "cavityNo"), traceField(r, "status")})
		}
		received += int64(len(rows))
		obj, _ := asObject(raw)
		total := anyInt(obj["total"])
		if total > 0 && received >= total || total == 0 && len(rows) < 100 {
			return result, nil
		}
		if len(rows) == 0 {
			break
		}
	}
	return nil, errors.New("模具关联分页异常")
}
