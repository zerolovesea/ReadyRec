// Package serverbackup 在服务停止后备份或恢复一个本机工作区。
package serverbackup

import (
	"context"
	"fmt"
	"time"

	"readyrec/internal/cli"
	"readyrec/internal/store"
)

func Run(ctx context.Context, cmd *cli.Command, args []string) error {
	data := cmd.String("data", "", "工作区目录，恢复时必须为新目录")
	backup := cmd.String("backup", "", "备份目录")
	ledger := cmd.String("ledger", "", "独立拒绝记录文件，恢复时必须提供最新的版本")
	key := cmd.String("key", "", "独立保存的域密钥文件")
	op, err := cmd.ParseOperation(args, "save", "ledger", "restore")
	if err != nil {
		return err
	}
	if *data == "" || *ledger == "" {
		return cmd.Invalid()
	}
	switch op {
	case "save":
		if *backup == "" || *key != "" {
			return cmd.Invalid()
		}
		return store.Backup(ctx, *data, *backup, *ledger)
	case "ledger":
		if *backup != "" || *key != "" {
			return cmd.Invalid()
		}
		return store.SaveLedger(ctx, *data, *ledger)
	case "restore":
		if *backup == "" || *key == "" {
			return cmd.Invalid()
		}
		if err := store.Restore(ctx, *backup, *data, *key, *ledger, time.Now()); err != nil {
			return err
		}
		fmt.Fprintln(cmd.Out, "已恢复到新目录，服务保持停用。重新核对授权、有效期与停荐结果后再手工启用。")
		return nil
	default:
		return cmd.Invalid()
	}
}
