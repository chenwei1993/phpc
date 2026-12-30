// Command bench_workers 对比 phpc serve 在 1/2/4/8 个 worker 下的 HTTP 吞吐。
// 用法：./bench_workers.exe [phpc.exe] [并发] [每并发请求数]
package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func main() {
	phpc := "phpc.exe"
	if len(os.Args) > 1 {
		phpc = os.Args[1]
	}
	conc := 32
	if len(os.Args) > 2 {
		conc, _ = strconv.Atoi(os.Args[2])
	}
	perConc := 500
	if len(os.Args) > 3 {
		perConc, _ = strconv.Atoi(os.Args[3])
	}
	phpc, _ = filepath.Abs(phpc)

	dir, _ := os.MkdirTemp("", "phpc-wb-*")
	defer os.RemoveAll(dir)
	script := filepath.Join(dir, "worker_bench.php")
	os.WriteFile(script, []byte(`<?php
function handleRequest($req) {
    $user = [
        "id" => 42,
        "name" => $req["query"]["name"] ?? "guest",
        "roles" => ["admin", "user"],
        "meta" => ["created" => 2024, "active" => true],
    ];
    return [
        "status" => 200,
        "headers" => ["Content-Type" => "application/json"],
        "body" => json_encode($user),
    ];
}
`), 0644)

	fmt.Printf("并发 %d，每并发 %d 请求，handler = JSON 响应（路由+数组+json_encode）\n", conc, perConc)
	fmt.Printf("%-10s %12s %12s %10s %12s\n", "workers", "req/s", "total(ms)", "p50(ms)", "p99(ms)")
	fmt.Println(strings.Repeat("-", 60))
	for _, workers := range []int{1, 2, 4, 8} {
		run(phpc, script, workers, conc, perConc)
	}
}

func run(phpc, script string, workers, conc, perConc int) {
	addr := fmt.Sprintf("127.0.0.1:%d", 18200+workers)
	args := []string{"serve", script, addr}
	if workers > 1 {
		args = append(args, fmt.Sprintf("--workers=%d", workers))
	}
	cmd := exec.Command(phpc, args...)
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		fmt.Println("start failed:", err)
		return
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	// 等待就绪
	base := "http://" + addr
	for i := 0; i < 100; i++ {
		if resp, err := http.Get(base + "/api"); err == nil {
			resp.Body.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: conc, MaxConnsPerHost: conc}}
	// 预热
	for i := 0; i < 50; i++ {
		if resp, err := client.Get(base + "/api?name=bench"); err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}
	var mu sync.Mutex
	var lats []time.Duration
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < conc; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perConc; j++ {
				t0 := time.Now()
				resp, err := client.Get(base + "/api?name=bench")
				if err == nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
				mu.Lock()
				lats = append(lats, time.Since(t0))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	el := time.Since(start)
	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	p := func(q float64) float64 {
		i := int(float64(len(lats)) * q)
		if i >= len(lats) {
			i = len(lats) - 1
		}
		return float64(lats[i].Microseconds()) / 1000
	}
	n := len(lats)
	fmt.Printf("%-10d %12.0f %12.0f %10.2f %12.2f\n", workers, float64(n)/el.Seconds(), float64(el.Milliseconds()), p(0.5), p(0.99))
}
