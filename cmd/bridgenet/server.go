package main

// 网页服务模式：虚拟时钟由后台 goroutine 按真实时间推进，
// HTTP API 与模拟对象之间用互斥锁保护，前端定时拉取快照。

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"math/rand"
	"net/http"
	"os"
	"sync"
	"time"

	"bridgenet/internal/sim"
)

//go:embed web/*
var webFS embed.FS

type server struct {
	mu  sync.Mutex
	sim *sim.Sim
}

func runServe() {
	fs2 := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs2.String("addr", ":8080", "HTTP 监听地址")
	seed := fs2.Int64("seed", 20261202, "随机种子")
	devices := fs2.Int("devices", 30, "机柜/交换设备数量")
	_ = fs2.Parse(os.Args[2:])

	rng := rand.New(rand.NewSource(*seed))
	s := sim.NewSim(rng)
	sim.BuildBridge(s, *devices)
	s.Start()

	srv := &server{sim: s}

	// 后台推进虚拟时钟：每 50ms 真实时间推进 200ms 逻辑时间（4 倍速）。
	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		for range ticker.C {
			srv.mu.Lock()
			s.Clock.Run(s.Clock.Now() + 200)
			srv.mu.Unlock()
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/snapshot", srv.handleSnapshot)
	mux.HandleFunc("/api/fault/inject", srv.handleInject)
	mux.HandleFunc("/api/fault/clear", srv.handleClear)
	mux.HandleFunc("/api/trace", srv.handleTrace)
	mux.HandleFunc("/api/loop", srv.handleLoop)

	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServer(http.FS(sub)))

	fmt.Printf("跨海大桥二层运维管理模拟已启动：http://localhost%s\n", *addr)
	fmt.Println("打开浏览器查看维护域、连通状态、告警、追踪与环回结果。")
	if err := http.ListenAndServe(*addr, mux); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func (srv *server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	writeJSON(w, srv.sim.Snapshot())
}

func (srv *server) handleInject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Kind string `json:"kind"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	var f *sim.InjectedFault
	if req.Kind == "random" || req.Kind == "" {
		f = srv.sim.RandomFault()
	} else {
		f = srv.sim.InjectFault(req.Kind)
	}
	writeJSON(w, f)
}

func (srv *server) handleClear(w http.ResponseWriter, r *http.Request) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.sim.ClearFault()
	writeJSON(w, map[string]string{"status": "cleared"})
}

func (srv *server) handleTrace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Level    int `json:"level"`
		SourceID int `json:"sourceId"`
		TargetID int `json:"targetId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	srv.mu.Lock()
	tr := srv.sim.Trace(req.Level, req.SourceID, req.TargetID)
	srv.mu.Unlock()
	// 等逻辑 1.2 秒（追踪 deadline 1 秒）后返回收口结果。
	time.Sleep(400 * time.Millisecond)
	srv.mu.Lock()
	defer srv.mu.Unlock()
	writeJSON(w, srv.sim.TraceResult(tr.ID))
}

func (srv *server) handleLoop(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Level     int   `json:"level"`
		SourceID  int   `json:"sourceId"`
		Priority  int   `json:"priority"`
		TargetIDs []int `json:"targetIds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	srv.mu.Lock()
	lr := srv.sim.Loop(req.Level, req.SourceID, req.Priority, req.TargetIDs)
	srv.mu.Unlock()
	time.Sleep(400 * time.Millisecond)
	srv.mu.Lock()
	defer srv.mu.Unlock()
	writeJSON(w, srv.sim.LoopResult(lr.ID))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}
