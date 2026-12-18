// Command readyrec-studio-backup takes verified offline history snapshots.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"readyrec/internal/studio/archive"
)

func main() {
	mode := flag.String("mode", "snapshot", "snapshot 生成离线备份，restore 恢复为只读副本")
	src := flag.String("from", ".readyrec-studio", "工作区或备份目录")
	dest := flag.String("to", "", "新的目标目录")
	proof := flag.String("sha256", "", "恢复时提供独立保管的清单摘要")
	flag.Parse()
	hash, err := archive.Transfer(context.Background(), *mode, *src, *dest, *proof)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("已核实历史副本，请单独保管清单 SHA-256\n%s\n", hash)
}
