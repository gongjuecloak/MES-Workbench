package ipqc

import "testing"

func TestParseUpgradeRefs(t *testing.T) {
	message := "工单 WORK2026091400027 完成后存在多个升阶方向：[62FK2491ABB47A/19/1, 62FK2491ABB47A/5/1]，系统无法自动选择，请手动选择下一阶任务"
	if !isUpgradeAmbiguity(message) {
		t.Fatalf("应识别为升阶歧义")
	}
	refs := parseUpgradeRefs(message)
	if len(refs) != 2 {
		t.Fatalf("应解析出 2 个方向，得到 %d：%+v", len(refs), refs)
	}
	if refs[0].MaterialCode != "62FK2491ABB47A" || refs[0].RouteID != 19 || refs[0].Seq != 1 {
		t.Fatalf("第一条解析错误：%+v", refs[0])
	}
	if refs[1].RouteID != 5 || refs[1].Seq != 1 {
		t.Fatalf("第二条解析错误：%+v", refs[1])
	}
}

func TestParseUpgradeRefsIgnoresOtherErrors(t *testing.T) {
	if isUpgradeAmbiguity("Trọng lượng 重量 为必填项") {
		t.Fatalf("必填报错不应识别为升阶歧义")
	}
	if refs := parseUpgradeRefs("产品不存在"); len(refs) != 0 {
		t.Fatalf("无方向列表时应返回空，得到 %+v", refs)
	}
}

func TestAutoPickUpgrade(t *testing.T) {
	if _, ok := autoPickUpgrade(nil); ok {
		t.Fatalf("无候选时不应自动匹配")
	}
	// 不同料号 = 真分支，必须人工选。
	if _, ok := autoPickUpgrade([]candidate{
		{TaskID: 11, MaterialCode: "62FK2491ABB47A"},
		{TaskID: 12, MaterialCode: "62FC2466SBB490AB"},
	}); ok {
		t.Fatalf("两个不同料号时必须人工选")
	}
	// 同料号多路线 = 同一个 BOM 目标，自动选，且优先余量大的。
	pick, ok := autoPickUpgrade([]candidate{
		{TaskID: 11, TaskNo: "T1", MaterialCode: "62FK2491ABB47A", RouteID: 19, RemainingQty: 3},
		{TaskID: 12, TaskNo: "T2", MaterialCode: "62FK2491ABB47A", RouteID: 5, RemainingQty: 8},
	})
	if !ok || pick.TaskID != 12 || pick.RouteID != 5 {
		t.Fatalf("同料号应自动选余量最大的，得到 %+v ok=%v", pick, ok)
	}
	// 只剩一个可执行任务时照旧自动匹配。
	pick, ok = autoPickUpgrade([]candidate{{TaskID: 11, TaskNo: "T1", MaterialCode: "62FK2491ABB47A", RouteID: 5}, {TaskID: 0}})
	if !ok || pick.TaskID != 11 {
		t.Fatalf("只剩一个可执行任务时应自动匹配，得到 %+v ok=%v", pick, ok)
	}
}
