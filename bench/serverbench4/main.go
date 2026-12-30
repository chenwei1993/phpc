// Command bench_big 测试 HttpServer 返回较大响应体时的吞吐（1KB JSON 与 64KB 文本）。
// 用法：./bench_big.exe [phpc.exe]
package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

func main() {
	phpc := "phpc.exe"
	if len(os.Args) > 1 {
		phpc = os.Args[1]
	}
	phpc, _ = filepath.Abs(phpc)

	script := filepath.Join("testdata", "serve_bench_big.php")
	os.WriteFile(script, []byte(`<?php
function handleRequest($req) {
    if ($req["path"] === "/1kb") {
        return ["status" => 200, "headers" => ["Content-Type" => "application/json"],
                "body" => json_encode(["data" => str_repeat("x", 1024), "n" => 1024])];
    }
    if ($req["path"] === "/64kb") {
        return ["status" => 200, "headers" => ["Content-Type" => "text/plain"],
                "body" => str_repeat("abcdefgh", 8192)];
    }
    return "ok";
}
`), 0644)
	defer os.Remove(script)

	cmd := exec.Command(phpc, "serve", script, "127.0.0.1:18098")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()

	// 等待就绪
	for i := 0; i < 100; i++ {
		if resp, err := http.Get("http://127.0.0.1:18098/"); err == nil {
			resp.Body.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	run("1KB JSON", "http://127.0.0.1:18098/1kb", 16, 1000)
	run("64KB text", "http://127.0.0.1:18098/64kb", 16, 300)
}

func run(name, url string, conc, per int) {
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: conc, MaxConnsPerHost: conc}}
	// 预热
	for i := 0; i < 10; i++ {
		if resp, err := client.Get(url); err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}
	var mu sync.Mutex
	var lats []time.Duration
	var bytesTotal int64
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < conc; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < per; j++ {
				t0 := time.Now()
				resp, err := client.Get(url)
				if err == nil {
					n, _ := io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
					mu.Lock()
					bytesTotal += n
					mu.Unlock()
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
	ms := func(q float64) string {
		i := int(float64(len(lats)) * q)
		if i >= len(lats) {
			i = len(lats) - 1
		}
		return fmt.Sprintf("%.2f", float64(lats[i].Microseconds())/1000)
	}
	n := len(lats)
	fmt.Printf("%-12s %6d req  %8.0f req/s  %6.1f MB/s  p50=%sms p99=%sms\n",
		name, n, float64(n)/el.Seconds(), float64(bytesTotal)/el.Seconds()/1e6, ms(0.5), ms(0.99))
}
