package dbx

// 备份导出与事务执行：把选中的行落成 CSV，把变更语句放进一个事务里跑。

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/model"

	"github.com/jackc/pgx/v5"
)

func BackupRows(ctx context.Context, conn *pgx.Conn, selects []model.Op, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, o := range selects {
		cols, rows, err := QueryRows(ctx, conn, o)
		if err != nil {
			return fmt.Errorf("%s 查询失败: %w", o.Label, err)
		}
		if len(rows) == 0 {
			continue
		}
		path := filepath.Join(dir, o.Key+".csv")
		f, err := os.Create(path)
		if err != nil {
			return err
		}
		w := csv.NewWriter(f)
		_ = w.Write(cols)
		for _, r := range rows {
			_ = w.Write(r)
		}
		w.Flush()
		_ = f.Close()
		fmt.Printf("  ✓ %s (%d 行) -> %s\n", o.Label, len(rows), path)
	}
	return nil
}

// StepResult 是一步变更的真实执行结果。
// 必须带 RowsAffected：只看「语句没报错」是不够的，UPDATE 0 行同样叫成功。
type StepResult struct {
	Seq   int    `json:"seq"`
	Key   string `json:"key"`
	Label string `json:"label"`
	Tag   string `json:"tag"`
	Rows  int64  `json:"rows"`
}

func (s StepResult) String() string {
	return fmt.Sprintf("[%d] %s — %s", s.Seq, s.Label, s.Tag)
}

// TxOptions 是执行期的两个附加要求。
type TxOptions struct {
	// Expect 是每步「预计影响行数」（来自预览时的快照计数）。
	// 实际影响行数超过预计，说明删除范围比核对时更大，整个事务回滚。
	Expect map[string]int
	// Verify 在提交前、同一事务内执行，用来回读关键值。
	// 放在事务里而不是提交后再查，是为了让「看到的就是写进去的」。
	Verify []model.Op
}

// ErrTooManyRows 表示某一步影响的行数超过核对时的预计值。
type ErrTooManyRows struct {
	Step     StepResult
	Expected int
}

func (e *ErrTooManyRows) Error() string {
	return fmt.Sprintf("第%d步 %s 影响了 %d 行，超过核对时的预计 %d 行，已回滚",
		e.Step.Seq, e.Step.Label, e.Step.Rows, e.Expected)
}

// ExecuteInTx 在单个事务里依序执行变更；失败或影响行数超标则整体回滚。
//
// 第三道防线：预览时每张表算过命中行数（快照），执行前又复核过一次。
// 但「复核完」到「真正 DELETE」之间仍有毫秒级窗口，这段时间别人补打的条码
// 不会被快照发现 —— 只有实际影响行数能暴露它。所以这里逐条比对行数，
// 只惩罚「删多了」这个危险方向；删少了只记录，不阻断（可能是并发清理）。
func ExecuteInTx(ctx context.Context, conn *pgx.Conn, mutations []model.Op, opts TxOptions) ([]StepResult, []model.SelectResult, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)

	steps := make([]StepResult, 0, len(mutations))
	for i, o := range mutations {
		tag, err := tx.Exec(ctx, o.SQL, o.Args...)
		if err != nil {
			return steps, nil, fmt.Errorf("第%d步 %s 执行失败: %w", i+1, o.Label, err)
		}
		sr := StepResult{Seq: i + 1, Key: o.Key, Label: o.Label, Tag: tag.String(), Rows: tag.RowsAffected()}
		steps = append(steps, sr)

		if want, ok := opts.Expect[o.Key]; ok && sr.Rows > int64(want) {
			return steps, nil, &ErrTooManyRows{Step: sr, Expected: want}
		}
	}

	// 提交前回读：确认写进去的值确实是预期值，而不是「语句成功但没改到」。
	var after []model.SelectResult
	if len(opts.Verify) > 0 {
		for _, o := range opts.Verify {
			sr, err := CollectSelect(ctx, tx, o, 50)
			if err != nil {
				return steps, nil, fmt.Errorf("执行后回读 %s 失败: %w", o.Label, err)
			}
			after = append(after, sr)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return steps, nil, err
	}
	return steps, after, nil
}

// IsTooManyRows 判断错误是否为「影响行数超标」。
func IsTooManyRows(err error) (*ErrTooManyRows, bool) {
	var e *ErrTooManyRows
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}
