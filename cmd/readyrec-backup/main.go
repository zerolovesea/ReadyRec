// Command readyrec-backup 在服务停止后备份或恢复一个本机工作区。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"readyrec/internal/store"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := execute(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func execute(ctx context.Context, args []string) error {
	usage := errors.New("用法 readyrec-backup save|ledger|restore -data <目录> -ledger <拒绝记录> [-backup <备份目录>] [-key <独立密钥文件>]")
	if len(args) == 0 {
		return usage
	}
	flags := flag.NewFlagSet("readyrec-backup", flag.ContinueOnError)
	data := flags.String("data", "", "工作区目录，恢复时必须为新目录")
	backup := flags.String("backup", "", "备份目录")
	ledger := flags.String("ledger", "", "独立拒绝记录文件，恢复时必须提供最新的版本")
	key := flags.String("key", "", "独立保存的域密钥文件")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *data == "" || *ledger == "" {
		return usage
	}
	switch args[0] {
	case "save":
		if *backup == "" || *key != "" {
			return usage
		}
		return store.Backup(ctx, *data, *backup, *ledger)
	case "ledger":
		if *backup != "" || *key != "" {
			return usage
		}
		return store.SaveLedger(ctx, *data, *ledger)
	case "restore":
		if *backup == "" || *key == "" {
			return usage
		}
		if err := store.Restore(ctx, *backup, *data, *key, *ledger, time.Now()); err != nil {
			return err
		}
		fmt.Println("已恢复到新目录，服务保持停用。重新核对授权、有效期与停荐结果后再手工启用。")
		return nil
	default:
		return usage
	}
}
