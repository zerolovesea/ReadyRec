// Package main 供外部定时器逐阶段刷新课程名单，审批和发布始终由管理员执行。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"reflect"
	"syscall"
	"time"
	_ "time/tzdata"

	"readyrec/internal/dataset/history"
)

type options struct {
	stage, model, build, baseline string
	generation                    int64
}

func main() {
	var opt options
	addr := flag.String("addr", "127.0.0.1:8080", "同机 ReadyRec 地址")
	path := flag.String("task", "", "受信的课程任务 JSON 文件")
	day := flag.String("day", "", "上海业务日 YYYY-MM-DD，默认今天")
	timeout := flag.Duration("timeout", time.Hour, "等待作业的总时限")
	flag.StringVar(&opt.stage, "stage", "prepare", "prepare、experiment、production、predict 或 delivery")
	flag.StringVar(&opt.model, "model-id", "", "已批准的生产模型编号，批推必填")
	flag.StringVar(&opt.baseline, "baseline-id", "", "生产拟合可选的对照实验编号")
	flag.StringVar(&opt.build, "build-id", "", "人工发布的名单编号，交付必填")
	flag.Int64Var(&opt.generation, "generation", -1, "人工确认的在线代次，交付必填")
	flag.Parse()
	if flag.NArg() != 0 || *timeout <= 0 {
		flag.Usage()
		os.Exit(2)
	}
	if *day == "" {
		zone, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			fail(err)
		}
		*day = time.Now().In(zone).Format(time.DateOnly)
	}
	t, err := loadTask(*path, *day)
	if err != nil {
		fail(err)
	}
	c, err := newClient(*addr, os.Getenv("RR_ADMIN_TOKEN"))
	if err != nil {
		fail(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	job, err := c.refresh(ctx, t, opt)
	if err != nil {
		fail(err)
	}
	// 仅输出续跑和人工审核需要的字段，响应中的源配置、明细和回执不进入定时器日志。
	summary := object{"stage": opt.stage, "day": *day}
	for _, key := range []string{"dataset_id", "model_id", "build_id", "delivery_id", "status", "approval", "row_count"} {
		if value, ok := job[key]; ok {
			summary[key] = value
		}
	}
	if err = json.NewEncoder(os.Stdout).Encode(summary); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}

func (c client) refresh(ctx context.Context, t *task, opt options) (object, error) {
	c.version = t.version
	switch opt.stage {
	case "prepare", "experiment":
	case "production", "predict", "delivery":
		if t.Source.Evidence != "historical" {
			return nil, errors.New("仅允许已登记的历史批次")
		}
	default:
		return nil, errors.New("未知刷新阶段")
	}
	if opt.stage == "delivery" {
		return c.deliver(ctx, t, opt)
	}
	if opt.stage == "production" && opt.baseline != "" && !validID.MatchString(opt.baseline) {
		return nil, errors.New("实验编号无效")
	}
	if opt.stage == "predict" {
		if !validID.MatchString(opt.model) {
			return nil, errors.New("请指定已审批模型编号")
		}
		m, err := c.request(ctx, "models/"+opt.model, "", nil)
		if err != nil {
			return nil, err
		}
		if m["model_id"] != opt.model || m["status"] != "ready" || m["kind"] != "production" || m["approval"] != "approved" {
			return nil, errors.New("指定的生产模型尚未获准批推")
		}
	}
	ds, err := c.job(ctx, "prepare", "datasets", "datasets", "dataset_id", t.Prepare)
	if err != nil || opt.stage == "prepare" {
		return ds, err
	}
	if opt.stage == "predict" {
		body := object{"dataset_id": ds["dataset_id"], "model_id": opt.model, "top_k": t.K, "as_of": t.Source.At, "scenes": t.scenes}
		return c.job(ctx, opt.stage, "predictions", "builds", "build_id", body)
	}
	plan := maps.Clone(t.Plan)
	plan["dataset_id"] = ds["dataset_id"]
	fit := object{"plan": plan, "kind": opt.stage, "training_cutoff": plan["split"].(object)["train_end"], "evaluation_k": t.K}
	if opt.stage == "production" {
		fit["training_cutoff"] = t.Source.At
		if opt.baseline != "" {
			fit["baseline_id"] = opt.baseline
		}
	}
	return c.job(ctx, opt.stage, "models", "models", "model_id", fit)
}

func (c *client) deliver(ctx context.Context, t *task, opt options) (object, error) {
	if !validID.MatchString(opt.build) || opt.generation < 1 {
		return nil, errors.New("交付须指定名单和在线代次")
	}
	ws, err := c.request(ctx, "workspace", "", nil)
	if err != nil {
		return nil, err
	}
	live, _ := ws["live"].(object)
	if live["enabled"] != true || live["active_id"] != opt.build || live["generation"] != float64(opt.generation) {
		return nil, errors.New("名单尚未发布、已暂停或在线代次改变")
	}
	build, err := c.request(ctx, "builds/"+opt.build, "", nil)
	if err != nil {
		return nil, err
	}
	id, _ := build["dataset_id"].(string)
	if build["status"] != "ready" || build["build_id"] != opt.build || !validID.MatchString(id) {
		return nil, errors.New("未取得发布名单的输入批次")
	}
	ds, err := c.request(ctx, "datasets/"+id, "", nil)
	if err != nil {
		return nil, err
	}
	var source history.Source
	raw, err := json.Marshal(ds["source"])
	if err != nil || ds["status"] != "ready" || ds["dataset_id"] != id || json.Unmarshal(raw, &source) != nil || !reflect.DeepEqual(source, t.Source) {
		return nil, errors.New("名单的输入批次与当前模板不符")
	}
	output := maps.Clone(t.Output)
	output["scene"], output["top_k"] = t.Scene, t.K
	output["build_id"], output["expected_generation"] = opt.build, opt.generation
	return c.job(ctx, opt.stage, "deliveries", "deliveries", "delivery_id", output)
}
