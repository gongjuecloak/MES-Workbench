package mesconv

import (
	"net/http"
	"os"
	"path/filepath"
)

func outputDir() string {
	if workbenchOutput != "" {
		return workbenchOutput
	}
	return filepath.Join(exeDir(), "out")
}
func logDir() string {
	if workbenchLogs != "" {
		return workbenchLogs
	}
	return filepath.Join(exeDir(), "logs")
}

var workbenchLogs, workbenchOutput string

// Handler is mounted once at workbench startup. Authentication and request logging belong to the host.
func Handler(dataDir string) http.Handler {
	exeDirOverride = filepath.Join(dataDir, "config", "mesconv")
	workbenchLogs = filepath.Join(dataDir, "logs", "mesconv")
	workbenchOutput = filepath.Join(dataDir, "exports", "mesconv")
	handler := limitBodyMiddleware(sameOriginMiddleware(buildMux()))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := os.MkdirAll(exeDir(), 0700); err != nil {
			http.Error(w, "无法创建转换配置目录", 500)
			return
		}
		if err := os.MkdirAll(logDir(), 0700); err != nil {
			http.Error(w, "无法创建转换日志目录", 500)
			return
		}
		handler.ServeHTTP(w, r)
	})
}
