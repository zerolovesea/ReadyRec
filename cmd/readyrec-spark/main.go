// Command readyrec-spark 在受信提交节点校验和对账 YARN 尝试，按桶封存本地清单。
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
	"strings"
	"syscall"
	"time"

	"readyrec/internal/store"
	"readyrec/internal/warehouse"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := execute(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "作业未完成，请核对配置、摘要和远端状态。")
		if errors.Is(err, warehouse.ErrReconcile) {
			fmt.Fprintln(os.Stderr, "提交或回收待核实，请用 poll 按原 attempt_id 对账。")
		}
		if errors.Is(err, warehouse.ErrCoverage) {
			fmt.Fprintln(os.Stderr, "请确认所有尝试属于同一资源和计划，每个桶恰好出现一次。")
		}
		os.Exit(1)
	}
}

func read(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, (2<<20)+1))
}

// subjectFromInput 接受标准输入里单独的一行。拒绝额外内容，不把原始值带入错误。
func subjectFromInput(in io.Reader) (string, error) {
	const bound = 128*4 + 2
	raw, err := io.ReadAll(io.LimitReader(in, bound+1))
	if err != nil || len(raw) > bound {
		return "", errors.New("invalid preview input")
	}
	id := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if id == "" || strings.ContainsAny(id, "\r\n") {
		return "", errors.New("invalid preview input")
	}
	return id, nil
}

func execute(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("missing operation")
	}
	flags := flag.NewFlagSet("readyrec-spark", flag.ContinueOnError)
	if args[0] == "preview" {
		flags.SetOutput(io.Discard)
	}
	topK := flags.Int("top-k", 0, "预览条数，1 到 20")
	config := flags.String("config", "", "受信配置")
	recipe := flags.String("recipe", "", "编译生产封套的阶段配方 JSON 文件")
	path := flags.String("job", "", "提交封套")
	reviewer := flags.String("reviewer", "", "受信审核账号")
	id := flags.String("attempt", "", "已登记尝试编号")
	ids := flags.String("attempts", "", "封存所用的成功尝试编号，多个编号用英文逗号分隔")
	dir := flags.String("data", "", "本机尝试控制目录")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("extra parameters")
	}
	var raw []byte
	var err error
	var subject string
	if args[0] == "preview" {
		if *id == "" || *topK < 1 || *topK > 20 || *recipe != "" || *ids != "" || *path != "" || *reviewer != "" {
			return errors.New("invalid preview parameters")
		}
		subject, err = subjectFromInput(os.Stdin)
		if err != nil {
			return err
		}
	} else if *topK != 0 {
		return errors.New("top-k only valid for preview")
	}
	if args[0] == "plan" {
		if *recipe == "" || *path != "" || *id != "" || *ids != "" || *reviewer != "" {
			return errors.New("plan requires a recipe")
		}
		if raw, err = read(*recipe); err != nil {
			return err
		}
	} else if *recipe != "" {
		return errors.New("recipe only valid for plan")
	}
	if args[0] == "verify" || args[0] == "submit" {
		if raw, err = read(*path); err != nil {
			return err
		}
		job, err := warehouse.ParseJob(raw)
		if err != nil {
			return err
		}
		if args[0] == "verify" {
			return json.NewEncoder(out).Encode(map[string]string{"fingerprint": job.Fingerprint, "envelope_digest": job.EnvelopeDigest})
		}
	}
	if *dir == "" || *config == "" {
		return errors.New("missing config or data")
	}
	commands, err := warehouse.OpenCommands(*config)
	if err != nil {
		return err
	}
	db, err := store.Open(*dir)
	if err != nil {
		return err
	}
	defer db.Close()
	if args[0] != "result" && args[0] != "poll" {
		if err := db.RequireStandalone(ctx); err != nil {
			return err
		}
	}
	commands.Ledger = db.Dir
	coordinator := warehouse.Coordinator{Store: db, Config: commands.Config, Gateway: commands, Now: time.Now}
	var state warehouse.Attempt
	switch args[0] {
	case "preview":
		preview, err := coordinator.Preview(ctx, *id, subject, *topK)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(preview)
	case "plan":
		envelope, err := coordinator.Plan(ctx, raw)
		if err != nil {
			return err
		}
		_, err = out.Write(envelope)
		return err
	case "approve", "revoke", "publish", "rollback", "disable", "resume":
		decision, err := coordinator.Review(ctx, args[0], *id, *reviewer)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(decision)
	case "submit":
		state, err = coordinator.Submit(ctx, raw)
	case "poll":
		state, err = coordinator.Poll(ctx, *id)
	case "cancel":
		state, err = coordinator.Cancel(ctx, *id)
	case "result":
		result, err := coordinator.Result(ctx, *id)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	case "seal":
		report, err := coordinator.Seal(ctx, strings.Split(*ids, ","))
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(report)
	default:
		return errors.New("unknown command")
	}
	if state.ID != "" {
		if writeErr := json.NewEncoder(out).Encode(state); writeErr != nil {
			return writeErr
		}
	}
	return err
}
