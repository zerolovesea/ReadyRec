// Package sparkrefresh 供现有定时器按业务日触发 Spark 课程刷新。
package sparkrefresh

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"readyrec/internal/cli"
	"readyrec/internal/sparkrefresh"
)

func Run(ctx context.Context, cmd *cli.Command, args []string) error {
	var opts sparkrefresh.Options
	cmd.StringVar(&opts.Addr, "addr", "127.0.0.1:8080", "同机 ReadyRec 回环 IP 和端口")
	cmd.StringVar(&opts.Config, "spark-config", "", "与工作区相同的受信 Spark 配置")
	cmd.StringVar(&opts.Profile, "spark-profile", "", "与工作区相同的课程模板")
	cmd.StringVar(&opts.Task, "task", "", "可选，当日 course-task.json 配方，默认采用登记模板")
	cmd.StringVar(&opts.Day, "day", "", "上海业务日 YYYY-MM-DD，默认今天")
	cmd.StringVar(&opts.Until, "until", "predict", "最远执行到 prepare、fit 或 predict，模型待审时提前停止")
	timeout := cmd.Duration("timeout", time.Hour, "轮询总时限")
	if err := cmd.Parse(args); err != nil {
		return err
	}
	if *timeout <= 0 || opts.Config == "" || opts.Profile == "" {
		return cmd.Invalid()
	}
	opts.Token = os.Getenv("RR_ADMIN_TOKEN")
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	out, err := sparkrefresh.Run(ctx, opts)
	if err != nil {
		return err
	}
	return json.NewEncoder(cmd.Out).Encode(out)
}
