// Command bench_server2 测试带真实处理逻辑的 HTTP 服务器性能：
// 路由 + 查询参数 + JSON 响应（phpc serve vs php -S），以及慢请求并发能力。
//
// 用法：./bench_server2.exe [phpc.exe] [并发数] [每并发请求数]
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
	conc := 16
	if len(os.Args) > 2 {
		conc, _ = strconv.Atoi(os.Args[2])
	}
	perConc := 300
	if len(os.Args) > 3 {
		perConc, _ = strconv.Atoi(os.Args[3])
	}
	phpc, _ = filepath.Abs(phpc)

	// 真实一点的 handler：路由 + 数组/JSON 操作
	phpcScript := filepath.Join("testdata", "serve_bench2.php")
	os.WriteFile(phpcScript, []byte(`<?php
function handleRequest($req) {
    if ($req["path"] === "/api/user") {
        $name = $req["query"]["name"] ?? "guest";
        $user = [
            "id" => 42,
            "name" => $name,
            "roles" => ["admin", "user"],
            "meta" => ["created" => 2024, "active" => true],
        ];
        return [
            "status" => 200,
            "headers" => ["Content-Type" => "application/json"],
            "body" => json_encode($user),
        ];
    }
    return ["status" => 404, "body" => "not found"];
}
`), 0644)
	phpScript := filepath.Join("testdata", "php_serve_bench2.php")
	os.WriteFile(phpScript, []byte(`<?php
if (parse_url($_SERVER["REQUEST_URI"], PHP_URL_PATH) === "/api/user") {
    $name = $_GET["name"] ?? "guest";
    $user = [
        "id" => 42,
        "name" => $name,
        "roles" => ["admin", "user"],
        "meta" => ["created" => 2024, "active" => true],
    ];
    header("Content-Type: application/json");
    echo json_encode($user);
    return;
}
http_response_code(404);
echo "not found";
`), 0644)

	phpcAddr, stop1 := startServer(phpc, "serve", phpcScript, "127.0.0.1:18095")
	defer stop1()
	phpAddr, stop2 := startServer("php", "-S", "127.0.0.1:18096", "-t", "testdata", phpScript)
	defer stop2()
	waitHTTP("http://" + phpcAddr + "/api/user")
	waitHTTP("http://" + phpAddr + "/api/user")

	runHTTP("phpc serve (JSON)", "http://"+phpcAddr+"/api/user?name=bench", conc, perConc)
	runHTTP("php -S (JSON)", "http://"+phpAddr+"/api/user?name=bench", conc, perConc)

	// 慢请求并发：20 个 sleep(1) 请求，并发发起
	slowScript := filepath.Join("testdata", "serve_bench_slow.php")
	os.WriteFile(slowScript, []byte(`<?php
function handleRequest($req) {
    if ($req["path"] === "/slow") { sleep(1); return "slow done"; }
    return "fast";
}
`), 0644)
	slowAddr, stop3 := startServer(phpc, "serve", slowScript, "127.0.0.1:18097")
	defer stop3()
	waitHTTP("http://" + slowAddr + "/fast")
	t0 := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get("http://" + slowAddr + "/slow")
			if err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}()
	}
	wg.Wait()
	fmt.Printf("phpc serve 20 x sleep(1) 并发耗时: %.2fs (串行需 20s)\n", time.Since(t0).Seconds())

	os.Remove(phpcScript)
	os.Remove(phpScript)
	os.Remove(slowScript)
}

func startServer(bin string, args ...string) (string, func()) {
	addr := ""
	for _, a := range args {
		if strings.HasPrefix(a, "127.0.0.1:") {
			addr = a
		}
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	return addr, func() { cmd.Process.Kill(); cmd.Wait() }
}

func waitHTTP(url string) {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get(url); err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	panic("server not ready: " + url)
}

func runHTTP(name, url string, conc, perConc int) {
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: conc, MaxConnsPerHost: conc}}
	for i := 0; i < 10; i++ {
		if resp, err := client.Get(url); err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}
	var mu sync.Mutex
	var latencies []time.Duration
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < conc; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perConc; j++ {
				t0 := time.Now()
				resp, err := client.Get(url)
				if err == nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
				mu.Lock()
				latencies = append(latencies, time.Since(t0))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p := func(q float64) time.Duration {
		i := int(float64(len(latencies)) * q)
		if i >= len(latencies) {
			i = len(latencies) - 1
		}
		return latencies[i]
	}
	ms := func(d time.Duration) string { return fmt.Sprintf("%.2f", float64(d.Microseconds())/1000) }
	n := conc * perConc
	fmt.Printf("%-22s %7d req  %8.0f req/s  total %6.0fms  p50=%sms p90=%sms p99=%sms max=%sms\n",
		name, n, float64(n)/elapsed.Seconds(), float64(elapsed.Milliseconds()),
		ms(p(0.5)), ms(p(0.9)), ms(p(0.99)), ms(latencies[len(latencies)-1]))
}
