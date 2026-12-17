package momfaq

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"momfaq/internal/content"
	"momfaq/internal/docs"
	"momfaq/internal/logx"
	"momfaq/internal/model"
	"momfaq/internal/service"
	"momfaq/internal/store"
)

func loadFixture(t *testing.T) *model.State {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	st := model.DefaultState()
	if err := json.Unmarshal(raw, st); err != nil {
		t.Fatal(err)
	}
	st.Normalize()
	return st
}

// 用旧工作台导出的原始 MD 当基准：Go 侧生成的格式不许漂移。
func TestGoldenMarkdown(t *testing.T) {
	st := loadFixture(t)
	want, err := os.ReadFile(filepath.Join("testdata", "golden_zh.md"))
	if err != nil {
		t.Fatal(err)
	}
	got := docs.Build(st, "zh", nil)
	if got != string(want) {
		t.Fatalf("MD 与 golden 不一致\n--- got ---\n%s\n--- want ---\n%s", got, string(want))
	}
}

// 单语 MD 解析后再生成，必须与原文一致（qImages / 步骤 / 标签都不许丢）。
func TestMarkdownRoundTrip(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("testdata", "golden_zh.md"))
	if err != nil {
		t.Fatal(err)
	}
	parsed := docs.Parse(string(golden))
	if len(parsed.Items) != 1 {
		t.Fatalf("解析出 %d 条，期望 1 条", len(parsed.Items))
	}
	if len(parsed.Items[0].QImages) != 1 {
		t.Fatalf("问题截图 %d 张，期望 1 张", len(parsed.Items[0].QImages))
	}
	fresh := model.DefaultState()
	fresh.Titles = map[string]string{}
	fresh.Subtitles = map[string]string{}
	for _, l := range fresh.Languages {
		fresh.Titles[l.Code] = ""
	}
	applyParsed(fresh, parsed, "zh")
	t.Logf("parsed title=%q subtitle=%q ; state title=%q", parsed.Title, parsed.Subtitle, fresh.Titles["zh"])
	if got := docs.Build(fresh, "zh", nil); got != string(golden) {
		t.Fatalf("往返后 MD 不一致:\n%s", got)
	}
}

// 多语对照 MD 里的三个 #### 段落必须落到同一个条目上。
func TestCombinedImportKeepsOneItem(t *testing.T) {
	st := loadFixture(t)
	combined := docs.Build(st, "COMBINED", []string{"zh", "en", "vi"})
	parsed := docs.Parse(combined)
	if len(parsed.Items) != 1 {
		t.Fatalf("解析出 %d 条，期望 1 条", len(parsed.Items))
	}
	if len(parsed.Items[0].Segments) != 3 {
		t.Fatalf("语种段落 %d 个，期望 3 个", len(parsed.Items[0].Segments))
	}
	fresh := model.DefaultState()
	added, _ := applyParsed(fresh, parsed, "zh")
	if added != 1 {
		t.Fatalf("新增 %d 条，期望 1 条", added)
	}
	if len(fresh.Items) != 1 {
		t.Fatalf("结果 %d 条，期望 1 条", len(fresh.Items))
	}
	for _, l := range []string{"zh", "en", "vi"} {
		tr := fresh.Items[0].TranslationOf(l)
		if tr.Q == "" || tr.A == "" {
			t.Errorf("%s 译文为空", l)
		}
	}
}

// Markdown 只写正文：问题、回答、图片引用必须在，结构化元数据不允许再复制进文件。
func TestContentStoresBodyOnly(t *testing.T) {
	dir := t.TempDir()
	cs, err := content.New(filepath.Join(dir, "content"))
	if err != nil {
		t.Fatal(err)
	}
	st := loadFixture(t)
	st.Items[0].Tags = []string{"PDA", "防错"}
	en := st.Items[0].Translations["en"]
	en.Status = "synced"
	en.Owner = "张三"
	st.Items[0].Translations["en"] = en
	if _, err := cs.Save(st); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "content", "zh", st.Items[0].ID+".md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"category:", "tags:", "status:", "owner:", "order:"} {
		if strings.Contains(string(raw), forbidden) {
			t.Errorf("Markdown 里不应再出现结构化字段 %q：\n%s", forbidden, raw)
		}
	}
	body, err := cs.ReadBody("zh", st.Items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if body.Q == "" || body.A == "" || len(body.QImages) != 1 {
		t.Fatalf("正文读回不完整: %+v", body)
	}
	// 只改元数据不应重写文件
	en2 := st.Items[0].Translations["en"]
	en2.Owner = "李四"
	st.Items[0].Translations["en"] = en2
	if n, err := cs.Save(st); err != nil || n != 0 {
		t.Errorf("仅元数据变化却写了 %d 个文件, err=%v", n, err)
	}
	issues, err := cs.VerifyDocs()
	if err != nil || len(issues) != 0 {
		t.Errorf("VerifyDocs: %v %v", issues, err)
	}
}

// 内容保存服务：结构化字段进 SQLite，正文进 Markdown，历史版本进快照。
func TestServiceSaveLoadAndRevisions(t *testing.T) {
	dir := t.TempDir()
	svc, _, _ := newTestService(t, dir)
	st := loadFixture(t)
	st.Items[0].Tags = []string{"PDA", "防错"}
	tr := st.Items[0].Translations["zh"]
	tr.Status = "review"
	tr.Owner = "张三"
	tr.Note = "待复核"
	st.Items[0].Translations["zh"] = tr

	res, err := svc.Save(st, service.SaveOptions{Actor: "小王", Role: "editor", Summary: "首次保存"})
	if err != nil {
		t.Fatal(err)
	}
	if res.FilesWritten == 0 || len(res.Versions) == 0 {
		t.Fatalf("没有产生正文与版本: %+v", res)
	}
	got, err := svc.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 {
		t.Fatalf("读回 %d 条", len(got.Items))
	}
	it := got.Items[0]
	if it.Category != st.Items[0].Category || strings.Join(it.Tags, ",") != "PDA,防错" {
		t.Errorf("分类/标签丢失: %+v", it)
	}
	if it.Translations["zh"].Status != "review" || it.Translations["zh"].Owner != "张三" {
		t.Errorf("工作流字段丢失: %+v", it.Translations["zh"])
	}
	if it.Translations["zh"].Q == "" || it.Translations["zh"].A == "" {
		t.Error("正文没有从 Markdown 装配回来")
	}
	if res.Snapshot == "" {
		t.Fatal("没有历史快照")
	}
	if _, err := os.Stat(filepath.Join(dir, "history", res.Snapshot, "_after", "zh", it.ID+".md")); err != nil {
		t.Fatalf("历史快照正文缺失: %v", err)
	}
	revs, total, err := svc.Revisions(store.RevisionFilter{ItemID: it.ID, Lang: "zh"})
	if err != nil || total != 1 || len(revs) != 1 {
		t.Fatalf("版本登记错误 total=%d revs=%v err=%v", total, revs, err)
	}
	if revs[0].VersionNo != 1 || revs[0].Actor != "小王" {
		t.Fatalf("版本元数据错误: %+v", revs[0])
	}
	res2, err := svc.Save(got, service.SaveOptions{Actor: "小王", Role: "editor"})
	if err != nil || res2.FilesWritten != 0 {
		t.Fatalf("空保存写了 %d 个文件 err=%v", res2.FilesWritten, err)
	}
	if _, total, _ := svc.Revisions(store.RevisionFilter{ItemID: it.ID, Lang: "zh"}); total != 1 {
		t.Fatalf("空保存不应新增版本，实际 %d", total)
	}
}

// 分享页必须是自包含的：图片内联、无外链脚本。
func TestShareHTMLSelfContained(t *testing.T) {
	st := loadFixture(t)
	html := docs.BuildShareHTML(st, "zh", "ALL", func(src string) string {
		return "data:image/webp;base64,AAAA"
	})
	for _, needle := range []string{"问题", "回答与处理步骤", "data:image/webp;base64,AAAA", "搜索问题", "id=\"q\""} {
		if !strings.Contains(html, needle) {
			t.Errorf("分享页缺少 %q", needle)
		}
	}
	if strings.Contains(html, `<script src=`) || strings.Contains(html, `<link href=`) {
		t.Error("分享页存在外部资源引用")
	}
	if !strings.Contains(html, "[hidden]{display:none!important}") {
		t.Error("分享页缺少 [hidden] 修复，灯箱遮罩会盖住页面")
	}
}

// 图片引用收集：相对路径、绝对路径都要能识别，外链要忽略。
func TestImageRefs(t *testing.T) {
	refs := docs.LocalImages("![a](./images/x.webp)", "![b](/images/y.png)", "![c](https://example.com/z.jpg)")
	if len(refs) != 2 || refs[0] != "x.webp" || refs[1] != "y.png" {
		t.Fatalf("refs=%v", refs)
	}
}

// 回答里的 [标题](html:x.html) 必须变成「附件卡片」，而不是一个死链。
func TestRenderAttachCard(t *testing.T) {
	html := docs.RenderMarkdown("先看工具：\n\n[扫码自检](html:demo_1.html)\n")
	if !strings.Contains(html, `class="html-attach"`) {
		t.Fatalf("没有渲染成附件卡片: %s", html)
	}
	if !strings.Contains(html, `href="/html/demo_1.html"`) || !strings.Contains(html, `target="_blank"`) {
		t.Errorf("附件链接不对: %s", html)
	}
	if !strings.Contains(html, "扫码自检") {
		t.Error("附件标题丢了")
	}
	// 普通外链不能被误伤
	plain := docs.RenderMarkdown("[官网](https://example.com)")
	if strings.Contains(plain, "html-attach") {
		t.Error("普通链接被误判成附件")
	}
}

func TestAttachRefsAndRelative(t *testing.T) {
	md := "[a](html:x.html) 和 [b](./html/y.html)\n"
	refs := docs.HTMLAttachRefs(md)
	if len(refs) != 1 || refs[0] != "x.html" {
		t.Fatalf("附件引用解析错: %v", refs)
	}
}

// 分享页折叠要真生效：服务端得给出按钮与折叠样式，不能只靠 JS 空转。
func TestShareHasCollapse(t *testing.T) {
	st := loadFixture(t)
	html := docs.BuildShareHTML(st, "zh", "ALL", func(s string) string { return s })
	for _, needle := range []string{"qa-toggle", ".qa.collapsed", "setAll(true)", "beforeprint"} {
		if !strings.Contains(html, needle) {
			t.Errorf("分享页缺少折叠实现: %s", needle)
		}
	}
}

// ZIP 交付件里 html: 要改成相对目录，客户解压后能直接点开。
func TestAttachToRelative(t *testing.T) {
	got := docs.AttachToRelative("[a](html:x.html)")
	if got != "[a](./html/x.html)" {
		t.Fatalf("got %q", got)
	}
}

// 服务端净化：外部 MD 里的脚本 / 事件属性 / javascript: 链接都不能进入分享页。
func TestSanitizeRenderedHTML(t *testing.T) {
	md := `污染测试

<script>window.__pwned=1</script>

<img src="/images/x.webp" onerror="alert(1)">

<svg onload="alert(2)"></svg>

<details><summary>展开</summary>步骤内容</details>

[点我](javascript:alert(3))
`
	html := docs.RenderMarkdown(md)
	for _, bad := range []string{"<script", "onerror=", "onload=", "javascript:", "__pwned"} {
		if strings.Contains(strings.ToLower(html), strings.ToLower(bad)) {
			t.Errorf("净化后仍包含 %q: %s", bad, html)
		}
	}
	for _, good := range []string{"<details", "<summary>展开</summary>", "步骤内容"} {
		if !strings.Contains(html, good) {
			t.Errorf("净化误伤了 %q: %s", good, html)
		}
	}
}

// 附件名必须走白名单，构造 ../ 不能读到 htmlDir 之外的文件。
func TestAttachNameRejectsTraversal(t *testing.T) {
	bad := "[x](html:../../secret.html)"
	if refs := docs.HTMLAttachRefs(bad); len(refs) != 0 {
		t.Fatalf("越权附件名未被拦截: %v", refs)
	}
	if got := docs.RenderAttachLinks(`<a href="html:../../secret.html">x</a>`); strings.Contains(got, "html-attach") {
		t.Fatalf("越权链接被渲染成附件卡片: %s", got)
	}
	if docs.CleanAttachName("./html/ok.html") != "ok.html" {
		t.Fatal("合法附件名解析错误")
	}
}

// taxonomy 变化也要被 watcher 发现；但 rev 只能在 reindex 成功后推进。
func TestScanDetectsTaxonomyWithoutBumpingRev(t *testing.T) {
	dir := t.TempDir()
	cs, err := content.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	st := loadFixture(t)
	if _, err := cs.Save(st); err != nil {
		t.Fatal(err)
	}
	rev := cs.Rev()
	if changed, err := cs.Scan(); err != nil || changed {
		t.Fatalf("无变化时 Scan=%v err=%v", changed, err)
	}
	p := dir + "/_taxonomy.json"
	raw, _ := os.ReadFile(p)
	if err := os.WriteFile(p, append(raw, []byte("\n/* external edit */\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := cs.Scan()
	if err != nil || !changed {
		t.Fatalf("taxonomy 变化未被发现: changed=%v err=%v", changed, err)
	}
	if cs.Rev() != rev {
		t.Fatal("Scan 不应提前推进 rev")
	}
	cs.Publish()
	if cs.Rev() <= rev {
		t.Fatal("Publish 后 rev 未推进")
	}
}

// 恢复历史版本必须生成新版本，绝不覆盖或删除旧版本。
func TestRestoreRevisionCreatesNewVersion(t *testing.T) {
	dir := t.TempDir()
	svc, _, _ := newTestService(t, dir)
	st := loadFixture(t)
	if _, err := svc.Save(st, service.SaveOptions{Actor: "a", Role: "editor", Summary: "v1"}); err != nil {
		t.Fatal(err)
	}
	itemID := st.Items[0].ID
	v1, _, err := svc.Revisions(store.RevisionFilter{ItemID: itemID, Lang: "zh"})
	if err != nil || len(v1) != 1 {
		t.Fatalf("v1 缺失: %v", err)
	}
	st2, _ := svc.Load()
	tr := st2.Items[0].Translations["zh"]
	tr.A = "第二版回答 V2"
	st2.Items[0].Translations["zh"] = tr
	if _, err := svc.Save(st2, service.SaveOptions{Actor: "b", Role: "editor", Summary: "v2"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.RestoreRevision(v1[0].ID, "c", "admin"); err != nil {
		t.Fatal(err)
	}
	list, total, err := svc.Revisions(store.RevisionFilter{ItemID: itemID, Lang: "zh"})
	if err != nil || total != 3 {
		t.Fatalf("恢复后版本数=%d，期望 3（v1/v2/恢复产生的新版本）err=%v", total, err)
	}
	fresh, _ := svc.Load()
	if fresh.Items[0].Translations["zh"].A != st.Items[0].Translations["zh"].A {
		t.Fatalf("恢复后正文不对: %q", fresh.Items[0].Translations["zh"].A)
	}
	var v2 *store.Revision
	for i := range list {
		if list[i].VersionNo == 2 {
			v2 = &list[i]
		}
	}
	if v2 == nil {
		t.Fatal("v2 被删除")
	}
	_, raw, err := svc.RevisionContent(v2.ID)
	if err != nil || !strings.Contains(string(raw), "V2") {
		t.Fatalf("旧版本正文被改动: %q err=%v", raw, err)
	}
	kinds := map[string]bool{}
	for _, r := range list {
		kinds[r.Kind] = true
	}
	if !kinds["restore"] {
		t.Error("恢复操作没有记录 restore 版本")
	}
}

// 外部直接改 Markdown：只同步正文，结构化元数据不能被文件覆盖。
func TestSyncFromDiskKeepsMetadata(t *testing.T) {
	dir := t.TempDir()
	svc, _, cs := newTestService(t, dir)
	st := loadFixture(t)
	tr := st.Items[0].Translations["zh"]
	tr.Status = "review"
	tr.Owner = "张三"
	st.Items[0].Translations["zh"] = tr
	if _, err := svc.Save(st, service.SaveOptions{Actor: "a", Role: "editor"}); err != nil {
		t.Fatal(err)
	}
	itemID := st.Items[0].ID
	body, err := cs.ReadBody("zh", itemID)
	if err != nil {
		t.Fatal(err)
	}
	body.A = "外部编辑器改过的回答"
	if err := cs.WriteAtomic(body.Path, content.EncodeBody(*body)); err != nil {
		t.Fatal(err)
	}
	res, err := svc.SyncFromDisk()
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed != 1 {
		t.Fatalf("同步变化数=%d", res.Changed)
	}
	got, _ := svc.Load()
	it := got.Items[0]
	if it.Category != st.Items[0].Category || it.Translations["zh"].Status != "review" || it.Translations["zh"].Owner != "张三" {
		t.Fatalf("外部同步覆盖了结构化元数据: %+v", it)
	}
	if it.Translations["zh"].A != "外部编辑器改过的回答" {
		t.Fatalf("正文未同步: %q", it.Translations["zh"].A)
	}
	if _, total, _ := svc.Revisions(store.RevisionFilter{ItemID: itemID, Lang: "zh"}); total != 2 {
		t.Fatalf("外部修改应生成新版本，当前 %d", total)
	}
}

// 一致性检查能发现孤立正文，修复能把它收录为知识条目。
func TestVerifyAndRepairOrphan(t *testing.T) {
	dir := t.TempDir()
	svc, _, cs := newTestService(t, dir)
	st := loadFixture(t)
	if _, err := svc.Save(st, service.SaveOptions{Actor: "a", Role: "editor"}); err != nil {
		t.Fatal(err)
	}
	if err := cs.WriteAtomic("zh/qa_orphan.md", content.EncodeBody(content.Body{
		ID: "qa_orphan", Lang: "zh", Q: "孤立问题", A: "孤立回答",
	})); err != nil {
		t.Fatal(err)
	}
	rep, err := svc.Verify()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, is := range rep.Issues {
		if is.Kind == "orphan_file" && is.ItemID == "qa_orphan" {
			found = true
		}
	}
	if !found {
		t.Fatalf("没有发现孤立正文: %+v", rep.Issues)
	}
	if _, err := svc.Repair("sync"); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Load()
	ok := false
	for _, it := range got.Items {
		if it.ID == "qa_orphan" && it.Translations["zh"].A == "孤立回答" {
			ok = true
		}
	}
	if !ok {
		t.Fatal("修复没有收录孤立正文")
	}
}

func TestTokenMaskAndCompare(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/state?token=supersecret&x=1", nil)
	uri := safeRequestURI(r)
	if strings.Contains(uri, "supersecret") || !strings.Contains(uri, "token=%2A%2A%2A") {
		t.Fatalf("日志里的 token 未脱敏: %s", uri)
	}
	if !tokenEqual("abc", "abc") || tokenEqual("abc", "abd") {
		t.Fatal("token 常量时间比较错误")
	}
}

func TestLogReadTail(t *testing.T) {
	p := t.TempDir() + "/x.log"
	var b strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&b, "line-%03d\n", i)
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	got := logx.ReadTail(p, 5)
	if !strings.HasPrefix(got, "line-096") || !strings.HasSuffix(got, "line-100") {
		t.Fatalf("ReadTail 结果不对: %q", got)
	}
}
