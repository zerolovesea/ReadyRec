package trainer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
)

type service struct {
	store    *core.Store
	mu       sync.Mutex
	queue    []job
	draining bool
	stopping bool
	workers  sync.WaitGroup
	cancels  map[string]context.CancelFunc
}

type job struct {
	project string
	id      string
	ctx     context.Context
}

// A persisted envelope binds the exact model to a validated batch. The package
// digest covers both, preventing a valid model from being paired with stale scores.
type artifact struct {
	Model       model        `json:"model"`
	Predictions []Prediction `json:"predictions"`
}

func loadArtifact(s *core.Store, p string, r Run) (artifact, error) {
	var a artifact
	if !filepath.IsLocal(r.ID) || filepath.Base(r.ID) != r.ID {
		return a, errors.New("模型编号无效")
	}
	b, err := os.ReadFile(filepath.Join(s.Dir(p), r.ID+".model.json"))
	if err != nil || sum(b) != r.Digest || json.Unmarshal(b, &a) != nil || a.Model.Format != 1 || a.Model.Signature != r.Signature || a.Model.Config.FeatureVersion != r.FeatureVersion {
		return artifact{}, errors.New("模型包不存在或摘要校验未通过")
	}
	return a, nil
}

// Approved returns only a verified, approved model and its frozen predictions.
// Publication and every online request must re-check approval before delivery.
func Approved(ctx context.Context, s *core.Store, p, id string) (Run, []Prediction, error) {
	var r Run
	if s.Get(ctx, p, "run", id, &r) != nil || !r.Approved || r.State != "succeeded" || r.Task == "selection" {
		return Run{}, nil, errors.New("请选择已批准的预测模型")
	}
	a, err := loadArtifact(s, p, r)
	if err != nil {
		return Run{}, nil, err
	}
	var latest Run
	if s.Get(ctx, p, "run", id, &latest) != nil || r.Revision != latest.Revision || !latest.Approved {
		return Run{}, nil, errors.New("模型审批状态已变更")
	}
	return r, a.Predictions, nil
}

// Runs returns this project's experiment summaries in reverse submission order.
func Runs(ctx context.Context, s *core.Store, p string) ([]Run, error) {
	var rows []Run
	if err := s.List(ctx, p, "run", &rows); err != nil {
		return nil, err
	}
	return rows, resolveCohorts(ctx, s, p, rows)
}

func (r *Run) note(text string) {
	r.UpdatedAt = time.Now().UTC()
	if text != "" {
		r.Logs = append(r.Logs, r.UpdatedAt.Format("15:04:05")+" UTC  "+text)
	}
}

// Reserve both the model name/version and job in the same transaction.
// The deterministic ID makes resubmitting a frozen plan safe even after restart.
func (v *service) reserve(ctx context.Context, p string, pl plan) (Run, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	id := "run_" + pl.ID
	var old Run
	if err := v.store.Get(ctx, p, "run", id, &old); err == nil {
		return old, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Run{}, err
	}
	if v.stopping || len(v.cancels) >= 16 {
		return Run{}, errQueue
	}
	if time.Now().After(pl.Expires) {
		return Run{}, errors.New("训练计划已过期，请重新检查配置")
	}
	r := Run{Config: pl.Config, PlanID: pl.ID, ID: id, FeatureName: pl.FeatureName, SnapshotID: pl.SnapshotID, Task: pl.Task, Signature: pl.Signature, Counts: pl.Counts, Cohort: pl.Cohort, TopK: pl.Params.TopK, GroupLimit: pl.Params.GroupLimit, State: "queued", CreatedAt: time.Now().UTC(), Revision: 1, Approval: "pending", Decisions: []decision{}, Metrics: map[string][]float64{}, Selected: []string{}}
	r.note("计划已冻结，等待本机 CPU 训练槽")
	body, err := json.Marshal(r)
	if err != nil {
		return Run{}, err
	}
	tx, err := v.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, err
	}
	defer tx.Rollback()
	now := r.CreatedAt.UnixMicro()
	query := "INSERT INTO resources(project,kind,id,body,created_us,updated_us) VALUES(?,?,?,?,?,?)"
	marker, _ := json.Marshal(map[string]string{"id": id})
	if _, err = tx.ExecContext(ctx, query, p, "train_name", sum([]byte(r.Name+"\x00"+r.VersionName)), marker, now, now); err != nil {
		return Run{}, errConflict
	}
	if _, err = tx.ExecContext(ctx, query, p, "run", id, body, now, now); err != nil {
		return Run{}, err
	}
	if err := core.Commit(ctx, tx, 202, r); err != nil {
		return Run{}, err
	}
	detached, cancel := context.WithCancel(context.Background())
	v.cancels[id] = cancel
	v.queue = append(v.queue, job{p, id, detached})
	if !v.draining {
		v.draining = true
		v.workers.Go(v.drain)
	}
	return r, nil
}

var (
	errConflict = errors.New("同名模型版本已存在，请更换版本名")
	errQueue    = errors.New("训练队列已满，请稍后提交")
)

func (v *service) drain() {
	for {
		v.mu.Lock()
		if len(v.queue) == 0 {
			v.draining = false
			v.mu.Unlock()
			return
		}
		j := v.queue[0]
		v.queue = v.queue[1:]
		v.mu.Unlock()
		v.execute(j)
	}
}

func (v *service) execute(j job) {
	var r Run
	bg := context.Background()
	defer func() {
		fault := recover() != nil
		v.mu.Lock()
		defer v.mu.Unlock()
		if fault && r.ID != "" {
			r.State = "failed"
			r.Error = "训练执行器异常"
			r.Digest = ""
			r.note(r.Error)
			_ = v.store.Put(bg, j.project, "run", j.id, r)
		}
		if cancel := v.cancels[j.id]; cancel != nil {
			cancel()
		}
		delete(v.cancels, j.id)
	}()
	if v.store.Get(bg, j.project, "run", j.id, &r) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(j.ctx, time.Duration(r.Params.Timeout)*time.Second)
	defer cancel()
	r.started = time.Now()
	r.Elapsed = make(map[string][]int64)
	emit := func(values metrics, note string) error {
		v.mu.Lock()
		defer v.mu.Unlock()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for _, value := range values {
			if !finite(value) {
				return errors.New("训练产生非有限指标，请调整配置")
			}
		}
		elapsed := time.Since(r.started).Microseconds()
		for key, value := range values {
			r.Elapsed[key] = append(r.Elapsed[key], elapsed)
			r.Metrics[key] = append(r.Metrics[key], value)
		}
		r.note(note)
		return v.store.Put(ctx, j.project, "run", j.id, r)
	}
	err := v.fit(ctx, j.project, &r, emit)
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case errors.Is(j.ctx.Err(), context.Canceled):
		r.State = "cancelled"
		r.Error = "训练已取消"
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		r.State = "failed"
		r.Error = "超过训练时限，请缩小数据或提高预算"
	case err != nil:
		r.State = "failed"
		r.Error = err.Error()
	default:
		r.State = "succeeded"
		r.note("模型已封存，等待审核")
	}
	if r.State != "succeeded" {
		r.note(r.Error)
		r.Digest = ""
		_ = os.Remove(filepath.Join(v.store.Dir(j.project), j.id+".model.json"))
	}
	_ = v.store.Put(bg, j.project, "run", j.id, r)
}

func (v *service) fit(ctx context.Context, p string, r *Run, emit report) error {
	r.State = "preparing"
	if err := emit(nil, "检查特征版本与输入签名"); err != nil {
		return err
	}
	d, err := data.Load(ctx, v.store, p, r.FeatureVersion)
	if err != nil || d.Signature != r.Signature || d.SnapshotID != r.SnapshotID {
		return errors.New("输入快照或特征签名已变更")
	}
	pl, err := preflight(ctx, r.Config, d)
	if err != nil {
		return err
	}
	if len(r.Cohort) == 64 {
		r.Cohort = evaluationCohort(r.Cohort, d.TargetSignature)
	}
	if pl.Cohort != r.Cohort {
		return errors.New("评价样本与冻结计划不一致")
	}
	m := model{Format: 1, Signature: r.Signature, Config: r.Config}
	r.State = "running"
	if err := emit(nil, fmt.Sprintf("本机运行 %s，训练 %d 行，验证 %d 行，测试 %d 行", r.Algorithm, r.Counts["train"], r.Counts["valid"], r.Counts["test"])); err != nil {
		return err
	}
	err = v.tune(ctx, p, r, &m, d, emit)
	if err != nil {
		return err
	}
	r.Selected = append([]string{}, m.Selected...)
	r.State = "validating"
	if err := emit(nil, "独立评估并核验模型重载"); err != nil {
		return err
	}
	pred, measures, err := predict(ctx, &m, d, true)
	if err != nil {
		return err
	}
	if m.Forest != nil {
		r.Forest = &m.Forest.Report
	}
	raw, err := json.Marshal(artifact{m, pred})
	if err != nil || len(raw) > 256<<20 {
		return errors.New("模型含无效值或超过本机单包 256 MiB 限额")
	}
	path := filepath.Join(v.store.Dir(p), r.ID+".model.json")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("不能创建模型包，请检查本机磁盘")
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	cerr := f.Close()
	if err != nil || cerr != nil {
		return errors.New("模型包写入失败")
	}
	r.Digest = sum(raw)
	a, err := loadArtifact(v.store, p, *r)
	if err != nil {
		return err
	}
	check, _, err := predict(ctx, &a.Model, d, false)
	if err != nil || !slices.Equal(pred, check) || !slices.Equal(pred, a.Predictions) {
		return errors.New("模型重载核验失败")
	}
	return emit(measures, "重载验证通过，预测键、分数与排序一致")
}

func (v *service) cancel(ctx context.Context, p, id string) (Run, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	var r Run
	if err := v.store.Get(ctx, p, "run", id, &r); err != nil {
		return r, err
	}
	stop := v.cancels[id]
	if stop == nil || r.State == "cancelling" {
		return r, nil
	}
	r.State = "cancelling"
	r.note("已收到取消请求")
	queued := slices.IndexFunc(v.queue, func(j job) bool { return j.id == id })
	if queued >= 0 {
		r.State = "cancelled"
	}
	// Keep the worker and queue intact if the durable cancellation fails.
	if err := v.store.SaveResult(context.WithoutCancel(ctx), p, "run", id, r, 200); err != nil {
		return Run{}, err
	}
	if queued >= 0 {
		v.queue = slices.Delete(v.queue, queued, queued+1)
		delete(v.cancels, id)
	}
	stop()
	return r, nil
}

// recoverLocal is only called on service startup. This engine runs in-process;
// no detached external computation can survive its process, so no resubmission.
func (v *service) recoverLocal(ctx context.Context) error {
	_, err := v.store.DB.ExecContext(ctx, `UPDATE resources SET body=CAST(json_set(CAST(body AS TEXT),'$.state','failed','$.digest','','$.error','本机执行器已中断，请检查输入后复制实验') AS BLOB)
 WHERE kind='run' AND json_extract(CAST(body AS TEXT),'$.state') IN ('queued','preparing','running','validating','cancelling')`)
	return err
}
