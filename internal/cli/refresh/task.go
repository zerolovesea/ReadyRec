package refresh

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"readyrec/docs/reference"
	"readyrec/internal/dataset/history"
)

type object = map[string]any

type task struct {
	history.Prepare
	Name     string `json:"name"`
	Scene    string `json:"scene"`
	K        int    `json:"top_k"`
	Plan     object `json:"model_plan"`
	Output   object `json:"output"`
	Schedule struct {
		Zone string `json:"zone"`
	} `json:"schedule"`
	version string
	scenes  []string
}

// 仅从二进制内的公开 Schema 解析模型引用，任务文件不能决定校验来源。
func validateTemplate(value any) error {
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	const base = "https://readyrec.invalid/api/"
	for _, name := range []string{"model-plan.schema.json", "course-task.schema.json"} {
		raw, err := reference.Assets.ReadFile("api/" + name)
		if err != nil {
			return err
		}
		var doc object
		if err = json.Unmarshal(raw, &doc); err != nil {
			return err
		}
		if err = c.AddResource(base+name, doc); err != nil {
			return err
		}
	}
	schema, err := c.Compile(base + "course-task.schema.json")
	if err != nil {
		return err
	}
	if schema.Validate(value) != nil {
		return errors.New("任务模板或模型计划不符合公开 Schema")
	}
	return nil
}

func loadTask(path, day string) (*task, error) {
	if filepath.Clean(path) != path || filepath.Ext(path) != ".json" {
		return nil, errors.New("请指定规范的任务 JSON 文件路径")
	}
	stat, err := os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() {
		return nil, errors.New("任务路径必须是可读的普通文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("无法读取任务模板")
	}
	defer f.Close()
	const maxSize = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(raw) > maxSize || !json.Valid(raw) {
		return nil, errors.New("任务模板必须是小于等于 2 MiB 的 JSON 对象")
	}
	var doc object
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&doc) != nil {
		return nil, errors.New("无法解析任务模板")
	}
	if err = validateTemplate(doc); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var t task
	decoder = json.NewDecoder(bytes.NewReader(canonical))
	decoder.UseNumber()
	if err = decoder.Decode(&t); err != nil {
		return nil, errors.New("任务字段无效")
	}
	if err = t.Prepare.Validate(); err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return nil, err
	}
	if t.Schedule.Zone != "Asia/Shanghai" || t.Output["business_date"] != day || t.Source.At.In(zone).Format(time.DateOnly) != day {
		return nil, errors.New("业务日须同时符合上海时区的 as_of 与 output.business_date")
	}
	scenes := t.Plan["scenes"].(object)
	if scenes[t.Scene] == nil || t.Plan["delivery"] != "batch" {
		return nil, errors.New("模型计划须包含交付场景并启用批推")
	}
	t.scenes = slices.Sorted(maps.Keys(scenes))
	var prev time.Time
	for _, key := range []string{"train_end", "valid_end", "test_end", "complete_through"} {
		end, err := time.Parse(time.RFC3339, t.Plan["split"].(object)[key].(string))
		if err != nil || end.After(t.Source.At) || end.Before(prev) || (key != "complete_through" && end.Equal(prev)) {
			return nil, errors.New("切分时点或完成水位无效")
		}
		prev = end
	}
	t.version = fmt.Sprintf("%x", sha256.Sum256(canonical))
	return &t, nil
}
