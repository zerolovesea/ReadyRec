// Command readyrec-studio starts the v3 personal edition on IPv4 loopback.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"readyrec/internal/studio/compute"
	"readyrec/internal/studio/control"
	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
	"readyrec/internal/studio/delivery"
	"readyrec/internal/studio/graph"
	"readyrec/internal/studio/trainer"
	"readyrec/web"
	"runtime"
	"syscall"
	"time"
)

func main() {
	root := flag.String("data", ".readyrec-studio", "个人工作区私有目录")
	port := flag.Int("port", 0, "本机回环端口，默认由系统分配")
	movie := flag.String("movies", ".rr-private/ml-100k.zip", "MovieLens 100K 数据包")
	gateway := flag.String("gateway", ".rr-private/studio-gateway.json", "受信提交端的私有连接文件")
	open := flag.Bool("open", true, "自动打开浏览器")
	flag.Parse()
	if err := run(*root, *port, *movie, *gateway, *open); err != nil {
		fmt.Fprintln(os.Stderr, "启动失败", err)
		os.Exit(1)
	}
}
func run(root string, port int, movie, gateway string, open bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := core.Open(root)
	if err != nil {
		return err
	}
	defer st.Close()
	lock, err := os.OpenFile(filepath.Join(root, "instance.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	addr := ""
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		b, e := os.ReadFile(filepath.Join(root, "address"))
		if e != nil {
			return e
		}
		addr = string(b)
		host, _, e := net.SplitHostPort(addr)
		if e != nil || host != "127.0.0.1" {
			return fmt.Errorf("请核对运行中的工作区")
		}
		return launch(ctx, st, addr, open)
	}
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	defer l.Close()
	addr = l.Addr().String()
	if err = os.WriteFile(filepath.Join(root, "address"), []byte(addr), 0600); err != nil {
		return err
	}
	fi, err := os.Stat(movie)
	h := control.New(st, addr, web.FS, err == nil && fi.Mode().IsRegular(), gateway)
	if !st.HistoryOnly {
		compute.Register(h.Mux, st)
		stopGraph, enabled := graph.Register(ctx, h.Mux, st, movie)
		h.SparkGraph = enabled
		defer stopGraph()
		data.Register(h.Mux, st, movie)
		stopTrainer := trainer.RegisterScheduled(ctx, h.Mux, st)
		defer stopTrainer()
		stopDelivery := delivery.RegisterContext(ctx, h.Mux, st)
		defer stopDelivery()
	}
	server := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := server.Shutdown(c); err != nil {
			_ = server.Close()
		}
	}()
	if err = launch(ctx, st, addr, open); err != nil {
		return err
	}
	if err = server.Serve(l); err != http.ErrServerClosed {
		return err
	}
	<-stopped
	return nil
}
func launch(ctx context.Context, s *core.Store, host string, open bool) error {
	u, err := control.LaunchURL(ctx, s, host)
	if err != nil {
		return err
	}
	fmt.Printf("ReadyRec Studio  http://%s/\n", host)
	if open {
		name := "xdg-open"
		if runtime.GOOS == "darwin" {
			name = "open"
		}
		if exec.CommandContext(ctx, name, u).Run() == nil {
			return nil
		}
	}
	return os.WriteFile(filepath.Join(filepath.Dir(s.Dir("launcher")), "launch.url"), []byte(u), 0600)
}
