package dbx

// 只读查询：把 SELECT 结果转成字符串矩阵，供差异分析与前端表格使用。

import (
	"context"
	"fmt"
	"smom-helper-workbench/internal/cleaner/model"
	"time"

	"github.com/jackc/pgx/v5"
)

// Querier 是连接与事务的共同能力：两者都能跑 SELECT。
// 执行后回读要在事务里做（看到的就是写进去的），所以这里不写死 *pgx.Conn。
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// QueryRows 执行 SELECT 并以字符串矩阵返回列名与数据。
func QueryRows(ctx context.Context, conn Querier, o model.Op) ([]string, [][]string, error) {
	rows, err := conn.Query(ctx, o.SQL, o.Args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	cols := make([]string, len(rows.FieldDescriptions()))
	for i, fd := range rows.FieldDescriptions() {
		cols[i] = string(fd.Name)
	}
	var data [][]string
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, nil, err
		}
		row := make([]string, len(vals))
		for i, v := range vals {
			row[i] = formatValue(v)
		}
		data = append(data, row)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return cols, data, nil
}

func formatValue(v any) string {
	if v == nil {
		return "<NULL>"
	}
	switch x := v.(type) {
	case []byte:
		return string(x)
	case string:
		return x
	case time.Time:
		return x.Format("2006-01-02 15:04:05")
	default:
		return fmt.Sprintf("%v", x)
	}
}

func CollectSelect(ctx context.Context, conn Querier, o model.Op, maxRows int) (model.SelectResult, error) {
	rows, err := conn.Query(ctx, o.SQL, o.Args...)
	if err != nil {
		return model.SelectResult{}, err
	}
	defer rows.Close()
	cols := make([]string, len(rows.FieldDescriptions()))
	for i, fd := range rows.FieldDescriptions() {
		cols[i] = string(fd.Name)
	}
	var data [][]string
	count := 0
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return model.SelectResult{}, err
		}
		count++
		if len(data) < maxRows {
			row := make([]string, len(vals))
			for i, v := range vals {
				row[i] = formatValue(v)
			}
			data = append(data, row)
		}
	}
	if err := rows.Err(); err != nil {
		return model.SelectResult{}, err
	}
	return model.SelectResult{Key: o.Key, Label: o.Label, Cols: cols, Rows: data, Count: count}, nil
}
