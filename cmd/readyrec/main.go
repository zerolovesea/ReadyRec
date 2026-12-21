// Command readyrec 启动工作台和后端，并提供服务、运维及批处理命令。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"readyrec/internal/cli"
	"readyrec/internal/cli/handoff"
	"readyrec/internal/cli/refresh"
	"readyrec/internal/cli/serve"
	"readyrec/internal/cli/serverbackup"
	"readyrec/internal/cli/spark"
	"readyrec/internal/cli/sparkrefresh"
	"readyrec/internal/cli/studio"
	sparkjob "readyrec/internal/sparkrefresh"
)

// Release builds inject the package version after building the web assets.
var version = "dev"

var commands = []struct {
	name, summary string
	run           func(context.Context, *cli.Command, []string) error
}{
	{"studio", "启动工作台和本机后端（默认）", studio.Run},
	{"serve", "启动 v1/v2 服务，需要 RR_ADMIN_TOKEN", serve.Run},
	{"backup", "备份已停止的工作台", studio.Backup},
	{"restore", "将工作台历史恢复到新的只读目录", studio.Restore},
	{"server-backup", "备份或恢复 v1/v2 服务数据", serverbackup.Run},
	{"refresh", "按业务日刷新课程名单", refresh.Run},
	{"spark", "管理 Spark 作业、尝试和交付清单", spark.Run},
	{"spark-refresh", "按业务日刷新 Spark 课程任务", sparkrefresh.Run},
	{"handoff", "交付或核对已发布的 Spark 名单", handoff.Run},
	{"version", "显示版本（-v 或 --version）", showVersion},
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func usage(out io.Writer) {
	fmt.Fprintln(out, "用法  readyrec [工作台参数] 或 readyrec <命令> [参数]")
	fmt.Fprintln(out)
	for _, c := range commands {
		fmt.Fprintf(out, "  %-15s %s\n", c.name, c.summary)
	}
	fmt.Fprintln(out, "\n运行 readyrec help <命令> 查看参数，例如 readyrec help studio。")
}

func showVersion(_ context.Context, cmd *cli.Command, args []string) error {
	if err := cmd.Parse(args); err != nil {
		return err
	}
	_, err := fmt.Fprintln(cmd.Out, "readyrec", version)
	return err
}

func run(ctx context.Context, args []string, out, stderr io.Writer) int {
	name := "studio"
	if len(args) > 0 {
		switch args[0] {
		case "help", "-h", "--help":
			if len(args) == 1 {
				usage(out)
				return 0
			}
			if len(args) != 2 || args[0] != "help" {
				usage(stderr)
				return 2
			}
			name, args = args[1], []string{"-h"}
		case "-v", "--version":
			name, args = "version", args[1:]
		default:
			if !strings.HasPrefix(args[0], "-") {
				name, args = args[0], args[1:]
			}
		}
	}
	for _, entry := range commands {
		if entry.name != name {
			continue
		}
		cmd := cli.New(name, out, stderr)
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			cmd.SetOutput(out)
		}
		err := entry.run(ctx, cmd, args)
		switch {
		case err == nil, errors.Is(err, flag.ErrHelp):
			return 0
		case errors.Is(err, cli.ErrUsage):
			return 2
		default:
			fmt.Fprintln(stderr, err)
			if errors.Is(err, sparkjob.ErrInput) {
				return 3
			}
			return 1
		}
	}
	fmt.Fprintf(stderr, "未知命令 %q。运行 readyrec --help 查看可用命令。\n", name)
	return 2
}
