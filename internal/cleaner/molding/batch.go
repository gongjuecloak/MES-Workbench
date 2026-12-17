package molding

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/smomauth"
)

// Store a queue before sending any report. Each row is replaced atomically at
// the boundaries where a crash could leave the MES result uncertain.
var batchFiles sync.Mutex
var moldingActive atomic.Bool
var moldingDraining atomic.Bool
var moldingBatchID = regexp.MustCompile(`^MP-[a-f0-9-]{36}$`)

func StopStartingBatches() { moldingDraining.Store(true) }

type moldingBatch struct {
	ID         string          `json:"id"`
	BaseURL    string          `json:"baseUrl"`
	TenantID   string          `json:"tenantId"`
	Operator   string          `json:"operator"`
	StartedAt  time.Time       `json:"startedAt"`
	FinishedAt time.Time       `json:"finishedAt,omitzero"`
	Total      int             `json:"total"`
	Items      []moldingResult `json:"items,omitempty"`
}

func batchRoot() string       { return filepath.Join(appdata.DirLogs, "molding") }
func legacyBatchRoot() string { return filepath.Join(appdata.DirData, "molding-batches") }

func existingBatchDir(id string) string {
	dir := filepath.Join(batchRoot(), id)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return filepath.Join(legacyBatchRoot(), id)
	}
	return dir
}

func writeBatchJSON(dir, name string, value any) error {
	f, err := os.CreateTemp(dir, ".stage-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

func readBatchJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func createMoldingBatch(plan *moldingPlan, operator string) (*moldingBatch, error) {
	batchFiles.Lock()
	defer batchFiles.Unlock()
	batch := &moldingBatch{ID: plan.ID, BaseURL: plan.BaseURL, TenantID: plan.TenantID, Operator: operator, StartedAt: time.Now(), Total: len(plan.Items), Items: make([]moldingResult, len(plan.Items))}
	for i, item := range plan.Items {
		row := moldingResultFor(item)
		row.Status = "pending"
		if item.Error != "" {
			row.Status, row.Error, row.Source = "skipped", item.Error, item.Source
		}
		batch.Items[i] = row
	}
	if err := os.MkdirAll(batchRoot(), 0o700); err != nil {
		return nil, err
	}
	dir := filepath.Join(batchRoot(), batch.ID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	if err := writeBatchJSON(dir, "queue.json", batch.Items); err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	metadata := *batch
	metadata.Items = nil
	if err := writeBatchJSON(dir, "batch.json", metadata); err != nil {
		_ = os.Remove(filepath.Join(dir, "queue.json"))
		_ = os.Remove(dir)
		return nil, err
	}
	return batch, nil
}

func rowFile(index int) string { return fmt.Sprintf("row-%05d.json", index) }

func saveMoldingBatchRow(id string, index int, row moldingResult) error {
	batchFiles.Lock()
	defer batchFiles.Unlock()
	return writeBatchJSON(filepath.Join(batchRoot(), id), rowFile(index), row)
}

func finishMoldingBatch(id string) error {
	batchFiles.Lock()
	defer batchFiles.Unlock()
	return writeBatchJSON(filepath.Join(batchRoot(), id), "finished.json", time.Now())
}

func loadMoldingBatch(id string, config smomauth.Config) (*moldingBatch, error) {
	batchFiles.Lock()
	defer batchFiles.Unlock()
	return readMoldingBatch(id, config, true)
}

func readMoldingBatch(id string, config smomauth.Config, rows bool) (*moldingBatch, error) {
	if !moldingBatchID.MatchString(id) {
		return nil, os.ErrNotExist
	}
	dir := existingBatchDir(id)
	var batch moldingBatch
	if err := readBatchJSON(filepath.Join(dir, "batch.json"), &batch); err != nil {
		return nil, err
	}
	if batch.BaseURL != config.BaseURL || batch.TenantID != config.TenantID {
		return nil, os.ErrNotExist
	}
	if err := readBatchJSON(filepath.Join(dir, "finished.json"), &batch.FinishedAt); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if rows {
		if err := readBatchJSON(filepath.Join(dir, "queue.json"), &batch.Items); err != nil {
			return nil, err
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		saved := make(map[string]bool, len(files))
		for _, file := range files {
			saved[file.Name()] = true
		}
		for i := range batch.Items {
			if name := rowFile(i); saved[name] {
				if err := readBatchJSON(filepath.Join(dir, name), &batch.Items[i]); err != nil {
					return nil, err
				}
			}
		}
	}
	return &batch, nil
}

type moldingBatchSummary struct {
	ID         string    `json:"id"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt,omitzero"`
	Total      int       `json:"total"`
	Running    bool      `json:"running"`
}

func listMoldingBatches(config smomauth.Config) ([]moldingBatchSummary, error) {
	batchFiles.Lock()
	defer batchFiles.Unlock()
	batches := make([]moldingBatchSummary, 0)
	seen := make(map[string]bool)
	for _, root := range []string{batchRoot(), legacyBatchRoot()} {
		dirs, err := os.ReadDir(root)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, dir := range dirs {
			if !dir.IsDir() || seen[dir.Name()] {
				continue
			}
			batch, err := readMoldingBatch(dir.Name(), config, false)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			seen[batch.ID] = true
			batches = append(batches, moldingBatchSummary{batch.ID, batch.StartedAt, batch.FinishedAt, batch.Total, moldingBatchRunning(batch.ID)})
		}
	}
	sort.Slice(batches, func(i, j int) bool { return batches[i].StartedAt.After(batches[j].StartedAt) })
	return batches, nil
}

func moldingBatchRunning(id string) bool {
	progress, ok := getMoldingProgress(id)
	return ok && !progress.Done
}

type moldingRequestRef struct {
	BatchID string `json:"batchId"`
	Index   int    `json:"index"`
}

func moldingRequestFile(config smomauth.Config, serial string) string {
	key := sha256.Sum256([]byte(config.BaseURL + "\n" + config.TenantID + "\n" + serial))
	return filepath.Join(batchRoot(), "unresolved", fmt.Sprintf("%x.json", key))
}

func existingMoldingRequestFile(config smomauth.Config, serial string) string {
	path := moldingRequestFile(config, serial)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return filepath.Join(legacyBatchRoot(), "unresolved", filepath.Base(path))
	}
	return path
}

func markMoldingRequest(config smomauth.Config, serial, id string, index int) error {
	path := moldingRequestFile(config, serial)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeBatchJSON(filepath.Dir(path), filepath.Base(path), moldingRequestRef{id, index})
}

func clearMoldingRequest(config smomauth.Config, serial string) error {
	err := os.Remove(existingMoldingRequestFile(config, serial))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func unresolvedMoldingRequest(config smomauth.Config, serial string) error {
	var ref moldingRequestRef
	path := existingMoldingRequestFile(config, serial)
	if err := readBatchJSON(path, &ref); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("无法读取历史请求状态：%w", err)
	}
	if !moldingBatchID.MatchString(ref.BatchID) || ref.Index < 0 || ref.Index >= moldingMaxSerials {
		return errors.New("历史请求引用无效，请联系管理员")
	}
	var previous moldingResult
	if err := readBatchJSON(filepath.Join(existingBatchDir(ref.BatchID), rowFile(ref.Index)), &previous); err != nil {
		return fmt.Errorf("无法读取批次 %s 的上次请求状态：%w", ref.BatchID, err)
	}
	if previous.Status == "success" || previous.Status == "failed" {
		return nil
	}
	return fmt.Errorf("批次 %s 的报工或解绑仍待核实，请先核对该批次", ref.BatchID)
}
