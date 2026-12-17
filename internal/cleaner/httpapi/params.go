package httpapi

// 接口参数：网页提交的表单结构与转换，以及统一的 JSON 响应写法。

import (
	"fmt"
	"net/url"
	"smom-helper-workbench/internal/cleaner/model"
)

func toParams(ap model.APIParams) model.Params {
	dsn := ap.DSN
	// 简化连接：未给完整 DSN 时，由 主机/端口/账号/密码/库名 自动拼接
	if dsn == "" && ap.Host != "" {
		port := ap.Port
		if port == "" {
			port = "5432"
		}
		ssl := ap.SSLMode
		if ssl == "" {
			ssl = "disable"
		}
		dsn = fmt.Sprintf("postgres://%s@%s:%s/%s?sslmode=%s",
			url.UserPassword(ap.User, ap.Password), ap.Host, port, ap.Database, ssl)
	}
	serialCol := ap.SerialCol
	if serialCol == "" {
		serialCol = "serial_no"
	}
	return model.Params{
		DSN:            dsn,
		WoNo:           ap.WoNo,
		WoNoSerial:     ap.WoNoSerial,
		BusinessNo:     ap.BusinessNo,
		SerialPrefix:   ap.SerialPrefix,
		SerialCol:      serialCol,
		SegPrefix:      ap.SegPrefix,
		SegMergePrefix: ap.SegMergePrefix,
		SegMergeExact:  ap.SegMergeExact,
		SegSeqID:       ap.SegSeqID,
		NewSerialCount: ap.SerialCount,
		NewCurrentSeq:  ap.CurrentSeq,
		DelPrintLog:    ap.DelPrintLog,
		SampleLimit:    200,
	}
}
