package studio

import (
	"context"
	"fmt"

	"readyrec/internal/cli"
	"readyrec/internal/studio/archive"
)

func Backup(ctx context.Context, cmd *cli.Command, args []string) error {
	src := cmd.String("from", ".readyrec-studio", "已停止的个人工作区目录")
	dest := cmd.String("to", "", "新的备份目录")
	if err := cmd.Parse(args); err != nil {
		return err
	}
	if *src == "" || *dest == "" {
		return cmd.Invalid()
	}
	hash, err := archive.Transfer(ctx, "snapshot", *src, *dest, "")
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.Out, "已核实历史副本，请单独保管清单 SHA-256\n%s\n", hash)
	return nil
}

func Restore(ctx context.Context, cmd *cli.Command, args []string) error {
	src := cmd.String("from", "", "备份目录")
	dest := cmd.String("to", "", "保存只读历史副本的新目录")
	proof := cmd.String("sha256", "", "独立保管的清单 SHA-256")
	if err := cmd.Parse(args); err != nil {
		return err
	}
	if *src == "" || *dest == "" || *proof == "" {
		return cmd.Invalid()
	}
	if _, err := archive.Transfer(ctx, "restore", *src, *dest, *proof); err != nil {
		return err
	}
	fmt.Fprintln(cmd.Out, "已恢复只读历史副本。")
	return nil
}
