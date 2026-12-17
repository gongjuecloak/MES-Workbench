package smomclient

import (
	"errors"
	"testing"
)

func TestNewBusinessErrorKeepsTransKey(t *testing.T) {
	be := NewBusinessError(500, "工序校验失败 trans_key=PRODUCT_NOT_EXISTS", 200, "/qms/process-inspection-task/create")
	if be.TransKey != "PRODUCT_NOT_EXISTS" {
		t.Fatalf("trans_key 应被提取，实际 %q", be.TransKey)
	}
	if be.Code != 500 || be.HTTPStatus != 200 || be.Path == "" {
		t.Fatalf("结构化字段丢失: %#v", be)
	}
	if !HasTransKey(be, "product_not_exists") {
		t.Fatal("HasTransKey 应大小写不敏感")
	}
}

func TestNewBusinessErrorEmptyMsg(t *testing.T) {
	be := NewBusinessError(0, "", 502, "/x")
	if be.Msg == "" || be.TransKey != "" {
		t.Fatalf("空 msg 兜底失败: %#v", be)
	}
}

func TestTransKeyVariants(t *testing.T) {
	cases := map[string]string{
		"失败 trans_key=NO_RESPONSIBILITY, 请扫员工码": "NO_RESPONSIBILITY",
		"transKey:PRODUCT_NOT_EXISTS":              "PRODUCT_NOT_EXISTS",
		"TRANS_KEY = A_B_C":                        "A_B_C",
		"没有机器码，只有中文文案":                         "",
	}
	for msg, want := range cases {
		if got := transKey(msg); got != want {
			t.Errorf("transKey(%q) = %q, want %q", msg, got, want)
		}
	}
}

func TestAsBusinessErrorWrapped(t *testing.T) {
	be := NewBusinessError(1, "x", 200, "/y")
	wrapped := errors.Join(errors.New("前缀"), be)
	if AsBusinessError(wrapped) != be {
		t.Fatal("包装后应仍能取到 BusinessError")
	}
	if AsBusinessError(errors.New("普通错误")) != nil {
		t.Fatal("普通错误不应被当成 BusinessError")
	}
}
