package momfaq

import (
	"momfaq/internal/docs"
	"net/http"
)

func (a *App) handlePrint(w http.ResponseWriter, r *http.Request) {
	st, ok := a.loadStateOrFail(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	lang := q.Get("lang")
	if lang == "" {
		lang = st.MasterLang
	}
	scope := q.Get("scope")
	if scope == "" {
		scope = "ALL"
	}
	html := docs.BuildPrintHTML(st, docs.PrintOptions{LangMode: lang, Scope: scope})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(html))
}
