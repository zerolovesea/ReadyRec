// Package main 装配 ReadyRec 单实例。授权与外部资源只从部署配置加载。
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"readyrec/internal/app"
	"readyrec/internal/httpapi"
	"readyrec/internal/model"
	"readyrec/internal/sink"
	"readyrec/internal/source"
	"readyrec/internal/store"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error("启动或关闭失败", "code", app.PublicError(err).Code)
		os.Exit(1)
	}
}

func run() error {
	addr := flag.String("addr", "127.0.0.1:8080", "监听地址")
	dir := flag.String("data", ".readyrec", "私有工作目录")
	var cfg app.Config
	flag.IntVar(&cfg.Protocol, "protocol", 1, "工作区协议 1 或 2")
	flag.StringVar(&cfg.BatchConfig, "batch-config", "", "受信的本地批处理配置文件")
	flag.StringVar(&cfg.SparkConfig, "spark-config", "", "协议 2 的受信 Spark 提交节点配置")
	flag.StringVar(&cfg.SparkProfile, "spark-profile", "", "协议 2 的 Spark 课程任务模板")
	flag.Parse()
	tokens := httpapi.Tokens{Admin: os.Getenv("RR_ADMIN_TOKEN"), Service: os.Getenv("RR_SERVICE_TOKEN"), Ingest: os.Getenv("RR_INGEST_TOKEN")}
	if tokens.Admin == "" {
		slog.Error("请设置 RR_ADMIN_TOKEN")
		return errors.New("missing admin token")
	}
	cfg.SubjectExport = os.Getenv("RR_SUBJECT_EXPORT") == "true"
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := store.Open(*dir)
	if err != nil {
		slog.Error("请检查目录锁、数据库版本和目录权限")
		return err
	}
	defer db.Close()
	if cfg.Protocol == 1 {
		if scenes := os.Getenv("RR_FEEDBACK_SCENES"); scenes != "" {
			valid := regexp.MustCompile("^[a-z][a-z0-9_]{0,31}$")
			for _, scene := range strings.Split(scenes, ",") {
				if !valid.MatchString(scene) || slices.Contains(cfg.FeedbackScenes, scene) || len(cfg.FeedbackScenes) >= 4 || tokens.Ingest == "" || tokens.Service == "" {
					return errors.New("invalid feedback configuration")
				}
				cfg.FeedbackScenes = append(cfg.FeedbackScenes, scene)
			}
		}
		if python := os.Getenv("RR_PYTHON"); python != "" {
			cfg.Trainer, err = model.Open(ctx, python)
			if err != nil {
				return err
			}
		}
		if path := os.Getenv("RR_SOURCES"); path != "" {
			cfg.Sources, err = source.OpenRegistry(ctx, path, time.Now)
			if err != nil {
				return err
			}
		}
	}
	if path := os.Getenv("RR_SINKS"); path != "" {
		cfg.Sinks, err = sink.OpenRegistry(ctx, path)
		if err != nil {
			return err
		}
	}
	service, err := app.New(ctx, db, cfg)
	if err != nil {
		return err
	}
	defer service.Close()
	handler, err := httpapi.New(service, tokens)
	if err != nil {
		return err
	}
	server := http.Server{Addr: *addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 45 * time.Second, WriteTimeout: 3 * time.Minute, IdleTimeout: time.Minute, MaxHeaderBytes: 16384}
	done := make(chan struct{})
	go func() { defer close(done); service.Maintain(ctx) }()
	defer func() { stop(); <-done }()
	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		slog.Error("请检查监听地址和端口占用")
		return err
	}
	result := make(chan error, 1)
	go func() { result <- server.Serve(listener) }()
	slog.Info("ReadyRec 已启动", "protocol", cfg.Protocol, "address", listener.Addr().String())
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}
