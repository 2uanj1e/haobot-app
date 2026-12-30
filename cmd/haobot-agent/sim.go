package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

type simFlags struct {
	audio     func(imei, action string)
	assistant bool
	devices   int
	control   string
}

func registerSim(fs *flag.FlagSet) *simFlags {
	f := &simFlags{}
	fs.BoolVar(&f.assistant, "sim-assistant", false, "用固定台词模拟 AI 接听（仅限模拟模组）")
	fs.IntVar(&f.devices, "sim-devices", 1, "模拟模组数量（1 至 99）")
	fs.StringVar(&f.control, "sim-control", "127.0.0.1:9082", "模拟模组控制接口的本机监听地址")
	return f
}

func (f *simFlags) validateAssistant(kind string) error {
	if f.assistant && kind != transport.KindSim {
		return errors.New("-sim-assistant 只能和模拟模组一起用")
	}
	return nil
}

func (f *simFlags) start(ctx context.Context, kind string, log *slog.Logger) error {
	if kind != transport.KindSim {
		return nil
	}
	if f.devices < 1 || f.devices > 99 {
		return errors.New("-sim-devices 应在 1 至 99 之间")
	}
	host, _, err := net.SplitHostPort(f.control)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("-sim-control 只能监听本机地址（127.0.0.1 或 ::1）")
	}
	l, err := net.Listen("tcp", f.control)
	if err != nil {
		return err
	}
	hub := simmodem.NewHub(f.devices)
	srv := &http.Server{Handler: simmodem.ControlHandler(hub, f.audio), ReadHeaderTimeout: 10 * time.Second}
	simmodem.Default = hub
	stopClose := context.AfterFunc(ctx, func() { srv.Close() })
	go func() {
		defer stopClose()
		if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
			log.Error("模拟模组控制接口异常退出", "error", err)
		}
	}()
	log.Info("模拟模组控制接口已启动", "addr", l.Addr().String())
	return nil
}
