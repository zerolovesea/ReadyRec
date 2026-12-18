// Command readyrec-spark-refresh 供现有定时器按业务日触发 Spark 课程刷新。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"readyrec/internal/sparkrefresh"
)

func main() {
	var opts sparkrefresh.Options
	flag.StringVar(&opts.Addr, "addr", "127.0.0.1:8080", "同机 ReadyRec 回环 IP 和端口")
	flag.StringVar(&opts.Config, "spark-config", "", "与工作区相同的受信 Spark 配置")
	flag.StringVar(&opts.Profile, "spark-profile", "", "与工作区相同的课程模板")
	flag.StringVar(&opts.Task, "task", "", "可选，当日 course-task.json 配方，默认采用登记模板")
	flag.StringVar(&opts.Day, "day", "", "上海业务日 YYYY-MM-DD，默认今天")
	flag.StringVar(&opts.Until, "until", "predict", "最远执行到 prepare、fit 或 predict，模型待审时提前停止")
	timeout := flag.Duration("timeout", time.Hour, "轮询总时限")
	flag.Parse()
	if flag.NArg() != 0 || *timeout <= 0 || opts.Config == "" || opts.Profile == "" {
		flag.Usage()
		os.Exit(2)
	}
	opts.Token = os.Getenv("RR_ADMIN_TOKEN")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	out, err := sparkrefresh.Run(ctx, opts)
	cancel()
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, sparkrefresh.ErrInput) {
			os.Exit(3)
		}
		os.Exit(1)
	}
	if json.NewEncoder(os.Stdout).Encode(out) != nil {
		fmt.Fprintln(os.Stderr, "无法写入刷新结果")
		os.Exit(1)
	}
}
