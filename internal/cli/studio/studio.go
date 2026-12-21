// Package studio 启动个人工作台，浏览器仅使用 IPv4 回环地址。
package studio

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"readyrec/internal/cli"
	"readyrec/internal/studio/compute"
	"readyrec/internal/studio/control"
	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
	"readyrec/internal/studio/delivery"
	"readyrec/internal/studio/graph"
	"readyrec/internal/studio/trainer"
	"readyrec/web"
)

type options struct {
	root, movie, gateway     string
	port                     int
	open, container, urlOnly bool
}

func Run(ctx context.Context, cmd *cli.Command, args []string) error {
	var o options
	cmd.StringVar(&o.root, "data", ".readyrec-studio", "个人工作区私有目录")
	cmd.IntVar(&o.port, "port", 0, "本机回环端口，默认由系统分配")
	cmd.StringVar(&o.movie, "movies", ".rr-private/ml-100k.zip", "已有 MovieLens 100K 数据包的只读路径")
	cmd.StringVar(&o.gateway, "gateway", ".rr-private/studio-gateway.json", "受信提交端的私有连接文件")
	cmd.BoolVar(&o.open, "open", true, "自动打开浏览器")
	cmd.BoolVar(&o.container, "container", false, "仅限隔离容器网络。容器内监听所有 IPv4 接口，主机只映射 127.0.0.1 同端口")
	cmd.BoolVar(&o.urlOnly, "url", false, "为已运行的工作区输出一次性登录链接，请勿分享或写入日志")
	if err := cmd.Parse(args); err != nil {
		return err
	}
	if err := run(ctx, o, cmd.Out); err != nil {
		return fmt.Errorf("启动失败 %w", err)
	}
	return nil
}

func (o options) listenAddress() (string, error) {
	bind := "127.0.0.1"
	if o.container {
		if o.port < 1 || o.port > 65535 {
			return "", fmt.Errorf("容器模式需要通过 -port 指定主机和容器共用的映射端口")
		}
		bind = "0.0.0.0"
	}
	return net.JoinHostPort(bind, strconv.Itoa(o.port)), nil
}

// Docker 只转发 TCP。会话绑定的 Host 和 Origin 始终属于主机回环地址。
func browserAddress(port int) string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}

func run(ctx context.Context, o options, out io.Writer) error {
	bind, err := o.listenAddress()
	if err != nil {
		return err
	}
	if o.urlOnly {
		if _, err := os.Stat(filepath.Join(o.root, "instance.lock")); err != nil {
			return fmt.Errorf("请先启动指定工作区")
		}
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	st, err := core.Open(o.root)
	if err != nil {
		return err
	}
	defer st.Close()
	lock, err := os.OpenFile(filepath.Join(o.root, "instance.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if err != syscall.EWOULDBLOCK {
			return err
		}
		b, e := os.ReadFile(filepath.Join(o.root, "address"))
		if e != nil {
			return e
		}
		addr := string(b)
		_, portText, e := net.SplitHostPort(addr)
		port, parseErr := strconv.ParseUint(portText, 10, 16)
		if e != nil || parseErr != nil || port == 0 || addr != browserAddress(int(port)) {
			return fmt.Errorf("请核对运行中的工作区")
		}
		if o.urlOnly {
			u, err := control.LaunchURL(ctx, st, addr)
			if err == nil {
				fmt.Fprintln(out, u)
			}
			return err
		}
		return launch(ctx, out, st, addr, o.open && !o.container)
	}
	if o.urlOnly {
		return fmt.Errorf("指定工作区未运行，请先启动")
	}
	l, err := net.Listen("tcp4", bind)
	if err != nil {
		return err
	}
	defer l.Close()
	addr := browserAddress(l.Addr().(*net.TCPAddr).Port)
	if err = os.WriteFile(filepath.Join(o.root, "address"), []byte(addr), 0600); err != nil {
		return err
	}
	fi, err := os.Stat(o.movie)
	h := control.New(st, addr, web.FS, err == nil && fi.Mode().IsRegular(), o.gateway)
	if !st.HistoryOnly {
		compute.Register(h.Mux, st)
		stopGraph, enabled := graph.Register(ctx, h.Mux, st, o.movie)
		h.SparkGraph = enabled
		defer stopGraph()
		data.Register(h.Mux, st, o.movie)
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
	if o.container {
		fmt.Fprintf(out, "ReadyRec Studio  http://%s/\n在容器内执行 readyrec -url 获取一次性链接。\n", addr)
	} else if err = launch(ctx, out, st, addr, o.open); err != nil {
		return err
	}
	if err = server.Serve(l); err != http.ErrServerClosed {
		return err
	}
	<-stopped
	return nil
}

func launch(ctx context.Context, out io.Writer, s *core.Store, host string, open bool) error {
	u, err := control.LaunchURL(ctx, s, host)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "ReadyRec Studio  http://%s/\n", host)
	if open {
		name := "xdg-open"
		if runtime.GOOS == "darwin" {
			name = "open"
		}
		if exec.CommandContext(ctx, name, u).Run() == nil {
			return nil
		}
	}
	file := filepath.Join(filepath.Dir(s.Dir("launcher")), "launch.url")
	if err := os.WriteFile(file, []byte(u), 0600); err != nil {
		return err
	}
	fmt.Fprintf(out, "请打开私有文件 %s 中的一次性链接，或用 -url 获取新链接。\n", file)
	return nil
}
