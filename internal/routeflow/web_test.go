package routeflow

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestInlineScriptSyntax 用 node --check 校验页面内联脚本。
// 与 IPQC 页面同样的教训：内联 JS 语法错误会让整块脚本静默失效，
// Go 编译与测试都看不出来，必须单独兜一道。
func TestInlineScriptSyntax(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("未安装 node，跳过前端脚本语法检查")
	}
	html, err := os.ReadFile(filepath.Join("web", "index.html"))
	if err != nil {
		t.Fatalf("读取页面失败: %v", err)
	}
	blocks := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindAllStringSubmatch(string(html), -1)
	checked := 0
	for index, block := range blocks {
		script := strings.TrimSpace(block[1])
		if script == "" {
			continue
		}
		file := filepath.Join(t.TempDir(), "inline.js")
		if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
			t.Fatalf("写入临时脚本失败: %v", err)
		}
		if output, err := exec.Command(node, "--check", file).CombinedOutput(); err != nil {
			t.Fatalf("第 %d 段内联脚本语法错误:\n%s", index+1, output)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("页面里没有任何内联脚本，疑似文件损坏")
	}
}
