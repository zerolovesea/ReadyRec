// Package handoff 在持有 Spark 控制库独占锁期间交付人工发布的名单。
package handoff

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"time"

	"readyrec/internal/app/handoff"
	"readyrec/internal/cli"
	"readyrec/internal/sink"
	"readyrec/internal/store"
	"readyrec/internal/warehouse"
)

func Run(ctx context.Context, cmd *cli.Command, args []string) error {
	err := execute(ctx, cmd, args)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp), errors.Is(err, cli.ErrUsage):
		return err
	case errors.Is(err, handoff.ErrPending):
		return handoff.ErrPending
	case errors.Is(err, sink.ErrRejected):
		return sink.ErrRejected
	default:
		return errors.New("交付未完成，请核对审批、代次、主体授权和接收端配置。")
	}
}

func execute(ctx context.Context, cmd *cli.Command, args []string) error {
	var req handoff.Request
	lookup := cmd.String("lookup", "", "只读核对既有交付号，不再次发送")
	dir := cmd.String("data", "", "受信提交节点的 Spark 控制目录")
	config := cmd.String("config", "", "Spark 部署配置")
	cmd.StringVar(&req.Attempt, "attempt", "", "已发布的批推尝试号")
	cmd.Int64Var(&req.Generation, "generation", 0, "预期发布代次")
	cmd.IntVar(&req.TopK, "top-k", 0, "每人交付上限，省略时使用已发布名单的 K")
	cmd.StringVar(&req.Sink, "sink", "", "目标登记编号")
	cmd.StringVar(&req.Date, "date", "", "业务日期 YYYY-MM-DD")
	cmd.StringVar(&req.Mode, "mode", "append", "登记的交付方式")
	if err := cmd.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *config == "" {
		return handoff.ErrDenied
	}
	specifiedK := false
	cmd.Visit(func(f *flag.Flag) {
		if f.Name == "top-k" {
			specifiedK = true
		}
	})
	if specifiedK && (req.TopK < 1 || req.TopK > 20 || *lookup != "") {
		return handoff.ErrDenied
	}
	if *lookup != "" {
		if req.Attempt != "" || req.Generation != 0 || req.Sink != "" || req.Date != "" || req.Mode != "append" {
			return handoff.ErrDenied
		}
	} else if req.Generation < 1 || req.Attempt == "" || req.Sink == "" || req.Date == "" || os.Getenv("RR_SUBJECT_EXPORT") != "true" {
		return handoff.ErrDenied
	}
	commands, err := warehouse.OpenCommands(*config)
	if err != nil {
		return handoff.ErrDenied
	}
	db, err := store.Open(*dir)
	if err != nil {
		return err
	}
	defer db.Close()
	if *lookup == "" {
		if err := db.RequireStandalone(ctx); err != nil {
			return err
		}
	}
	registry, err := sink.OpenRegistry(ctx, os.Getenv("RR_SINKS"))
	if err != nil {
		return err
	}
	c := warehouse.Coordinator{Store: db, Config: commands.Config, Now: time.Now}
	var receipt handoff.Receipt
	if *lookup != "" {
		receipt, err = handoff.Lookup(ctx, registry, db.Dir, *lookup)
	} else {
		receipt, err = handoff.Deliver(ctx, &c, registry, req)
	}
	if err != nil {
		if receipt.ID != "" {
			_ = json.NewEncoder(cmd.Out).Encode(map[string]string{"delivery_id": receipt.ID})
		}
		return err
	}
	return json.NewEncoder(cmd.Out).Encode(receipt)
}
