// Command readyrec-handoff 在持有 Spark 控制库独占锁期间交付人工发布的名单。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"readyrec/internal/app/handoff"
	"readyrec/internal/sink"
	"readyrec/internal/store"
	"readyrec/internal/warehouse"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := execute(ctx, os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, handoff.ErrPending) {
			fmt.Fprintln(os.Stderr, handoff.ErrPending)
		} else if errors.Is(err, sink.ErrRejected) {
			fmt.Fprintln(os.Stderr, sink.ErrRejected)
		} else {
			fmt.Fprintln(os.Stderr, "交付未完成，请核对审批、代次、主体授权和接收端配置。")
		}
		os.Exit(1)
	}
}

func execute(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("readyrec-handoff", flag.ContinueOnError)
	var req handoff.Request
	lookup := flags.String("lookup", "", "只读核对既有交付号，不再次发送")
	dir := flags.String("data", "", "受信提交节点的 Spark 控制目录")
	config := flags.String("config", "", "Spark 部署配置")
	flags.StringVar(&req.Attempt, "attempt", "", "已发布的批推尝试号")
	flags.Int64Var(&req.Generation, "generation", 0, "预期发布代次")
	flags.IntVar(&req.TopK, "top-k", 0, "每人交付上限，省略时使用已发布名单的 K")
	flags.StringVar(&req.Sink, "sink", "", "目标登记编号")
	flags.StringVar(&req.Date, "date", "", "业务日期 YYYY-MM-DD")
	flags.StringVar(&req.Mode, "mode", "append", "登记的交付方式")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *dir == "" || *config == "" {
		return handoff.ErrDenied
	}
	specifiedK := false
	flags.Visit(func(f *flag.Flag) {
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
			_ = json.NewEncoder(out).Encode(map[string]string{"delivery_id": receipt.ID})
		}
		return err
	}
	return json.NewEncoder(out).Encode(receipt)
}
