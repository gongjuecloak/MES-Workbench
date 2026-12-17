package momfaq

import (
	"encoding/json"
	"fmt"
	"momfaq/internal/content"
	"momfaq/internal/docs"
	"momfaq/internal/logx"
	"momfaq/internal/model"
	"momfaq/internal/service"
	"momfaq/internal/store"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// App 汇总所有 HTTP 处理需要的路径与存储句柄。
//
// 写路径的顺序是「先写文件、再刷索引、最后生成 dist」：
// content 是事实来源，SQLite 只是它的投影，dist 是给客户的交付件。
type App struct {
	admins      *adminList
	st          *store.Store
	svc         *service.Service
	cs          *content.Store
	dataDir     string
	imgDir      string
	htmlDir     string
	distDir     string
	mu          sync.Mutex // 写文件 / 刷索引 / 出 dist 串行化
	version     string
	bootTime    time.Time
	logPath     string
	logger      *logx.Writer
	historyDir  string
	historyKeep int

	notifyCh chan struct{} // 内容/索引变更事件，SSE 推送给前端
	imgMu    sync.Mutex    // 图片哈希索引的并发写入锁

	notifyCfg *NotifyConfig // webhook 变更通知

	// 当前写操作者（保存 / 恢复 / 导入的请求人），用于历史快照 _meta.json 归属。
	// 写路径都持有 a.mu，这里直接在锁内读写即可。
	actorUser string
	actorRole string
}

// setActor 记录本次请求的操作者，供快照归属使用。
func (a *App) setActor(r *http.Request) {
	a.actorUser, a.actorRole = actorOf(r)
}

// noteSnapshotMeta 给快照目录补一个 _meta.json（谁在这次操作前留下的版本）。
// 同一目录只写一次；外部直接改文件时归为「外部修改」。
func (a *App) noteSnapshotMeta(dir string) {
	mp := filepath.Join(dir, "_meta.json")
	if _, err := os.Stat(mp); err == nil {
		return
	}
	user, role := a.actorUser, a.actorRole
	if user == "" {
		user, role = "外部修改", "external"
	}
	b, err := json.Marshal(snapshotMeta{User: user, Role: role, At: time.Now().Format("2006-01-02 15:04:05")})
	if err != nil {
		return
	}
	_ = os.WriteFile(mp, b, 0o644)
}

// metaInfo 是返回给前端的环境状态，用于顶部那颗「同步状态」灯。
type metaInfo struct {
	DBPath       string `json:"dbPath"`
	ContentDir   string `json:"contentDir"`
	DistDir      string `json:"distDir"`
	ImagesDir    string `json:"imagesDir"`
	Rev          int64  `json:"rev"`
	Items        int    `json:"items"`
	Translations int    `json:"translations"`
	Images       int    `json:"images"`
	ImageFiles   int    `json:"imageFiles"`
	Version      string `json:"version"`
}

type stateResponse struct {
	State  *model.State      `json:"state"`
	Meta   metaInfo          `json:"meta"`
	Fps    map[string]string `json:"fps,omitempty"`    // 每条问答的内容指纹，前端保存时回传做条目级冲突检测
	Merged []string          `json:"merged,omitempty"` // 本次保存里被服务端保留的新版本（客户端本地是旧内容）
}

func (a *App) buildMeta() metaInfo {
	m := metaInfo{
		DBPath:     a.st.Path(),
		ContentDir: a.svc.ContentDir(),
		DistDir:    a.distDir,
		ImagesDir:  a.imgDir,
		Version:    a.version,
		Rev:        a.svc.Rev(),
	}
	items, trs, imgs, _ := a.st.Stats()
	m.Items, m.Translations, m.Images = items, trs, imgs
	if entries, err := os.ReadDir(a.imgDir); err == nil {
		m.ImageFiles = len(entries)
	}
	return m
}

// ---------------- 状态读写 ----------------

func (a *App) persistState(st *model.State, opt service.SaveOptions) (*service.SaveResult, error) {
	res, err := a.svc.Save(st, opt)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// reindex 从内容目录重建结构化骨架（维护 / 首次启动 / 导入使用）。
func (a *App) reindex() (*model.State, error) {
	if err := a.svc.ReindexFromFiles(); err != nil {
		return nil, err
	}
	return a.svc.Load()
}

// ensureIndex 保留调用点：v6 起数据库是结构化事实来源，不再需要「库落后于文件」的补偿重建。
// 真正的文件变化由 watchContent → SyncFromDisk 增量吸收。
func (a *App) ensureIndex() {}

// writeDist 把索引状态合成为「客户拿得走」的交付件：每语种一份 MD + config JSON。
func (a *App) writeDist(st *model.State) error {
	if err := os.MkdirAll(a.distDir, 0o755); err != nil {
		return err
	}
	for _, l := range st.Languages {
		md := docs.Build(st, l.Code, nil)
		title := strings.TrimSpace(st.Titles[l.Code])
		if title == "" {
			title = strings.TrimSpace(st.Titles[st.MasterLang])
		}
		name := docs.Filename(title, l.Code)
		if err := os.WriteFile(filepath.Join(a.distDir, name), []byte(md), 0o644); err != nil {
			return err
		}
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(a.distDir, "mom_faq_config.json"), raw, 0o644)
}

// ---------------- 渲染 / 导出 ----------------

func (a *App) loadStateOrFail(w http.ResponseWriter) (*model.State, bool) {
	st, err := a.svc.Load()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	return st, true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("[momfaq] json encode error: %v", err)
	}
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

var reAsciiSafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func contentDisposition(name string) string {
	ascii := reAsciiSafe.ReplaceAllString(name, "_")
	ascii = strings.Trim(ascii, "_")
	if ascii == "" {
		ascii = "download"
	}
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii, urlEncode(name))
}

func urlEncode(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteString(fmt.Sprintf("%%%02X", c))
		}
	}
	return b.String()
}
