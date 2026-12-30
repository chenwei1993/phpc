// Command bench_server 测试内置网络服务器的性能：
//   - HTTP 服务器（phpc serve）吞吐与延迟，对比 PHP 内置 web 服务器（php -S）
//   - TCP 服务器 echo 吞吐与延迟
//   - UDP 服务器文件回显吞吐与延迟
//
// 用法：go build -o bench_server.exe ./bench/serverbench
//       ./bench_server.exe [phpc.exe 路径] [并发数] [每并发请求数]
package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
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
	perConc := 200
	if len(os.Args) > 3 {
		perConc, _ = strconv.Atoi(os.Args[3])
	}
	phpc, _ = filepath.Abs(phpc)

	// ---- HTTP: phpc serve ----
	serveScript := filepath.Join("testdata", "serve_bench.php")
	os.WriteFile(serveScript, []byte(`<?php
function handleRequest($req) {
    return "hello " . ($req["query"]["name"] ?? "world");
}
`), 0644)
	phpServeScript := filepath.Join("testdata", "php_serve_bench.php")
	os.WriteFile(phpServeScript, []byte(`<?php
echo "hello " . ($_GET["name"] ?? "world");
`), 0644)

	phpcAddr, stopPhpc := startHTTPServer(phpc, "serve", serveScript, "127.0.0.1:18091")
	defer stopPhpc()
	phpAddr, stopPHP := startHTTPServer("php", "-S", "127.0.0.1:18092", "-t", "testdata", phpServeScript)
	defer stopPHP()

	// 等待就绪
	waitHTTP("http://" + phpcAddr + "/hello")
	waitHTTP("http://" + phpAddr + "/hello")

	runHTTP("phpc serve", "http://"+phpcAddr+"/hello?name=bench", conc, perConc)
	runHTTP("php -S", "http://"+phpAddr+"/hello?name=bench", conc, perConc)

	// ---- TCP echo ----
	tcpAddr, stopTCP := startTCP(phpc)
	defer stopTCP()
	runTCP("phpc TcpServer", tcpAddr, conc, perConc)

	// ---- UDP echo ----
	udpAddr, stopUDP := startUDP(phpc)
	defer stopUDP()
	runUDP("phpc UdpServer", udpAddr, conc, perConc)

	os.Remove(serveScript)
	os.Remove(phpServeScript)
}

func startHTTPServer(bin string, args ...string) (string, func()) {
	addr := args[len(args)-1]
	if strings.HasPrefix(addr, "-") {
		addr = args[len(args)-2]
	}
	// 找到 "127.0.0.1:port" 参数
	for _, a := range args {
		if strings.HasPrefix(a, "127.0.0.1:") {
			addr = a
		}
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "启动失败:", bin, err)
		os.Exit(1)
	}
	return addr, func() {
		cmd.Process.Kill()
		cmd.Wait()
	}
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
	fmt.Fprintln(os.Stderr, "服务器未就绪:", url)
	os.Exit(1)
}

func runHTTP(name, url string, conc, perConc int) {
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: conc, MaxConnsPerHost: conc}}
	// 预热
	for i := 0; i < 10; i++ {
		resp, err := client.Get(url)
		if err == nil {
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
				d := time.Since(t0)
				mu.Lock()
				latencies = append(latencies, d)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	report(name, latencyStats(latencies), conc, perConc, elapsed)
}

func runTCP(name, addr string, conc, perConc int) {
	var mu sync.Mutex
	var latencies []time.Duration
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < conc; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				return
			}
			defer conn.Close()
			rd := bufio.NewReader(conn)
			for j := 0; j < perConc; j++ {
				t0 := time.Now()
				if _, err := conn.Write([]byte("hello\n")); err != nil {
					return
				}
				if _, err := rd.ReadString('\n'); err != nil {
					return
				}
				d := time.Since(t0)
				mu.Lock()
				latencies = append(latencies, d)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	report(name, latencyStats(latencies), conc, perConc, elapsed)
}

func runUDP(name, addr string, conc, perConc int) {
	var mu sync.Mutex
	var latencies []time.Duration
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < conc; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			raddr, _ := net.ResolveUDPAddr("udp", addr)
			conn, err := net.DialUDP("udp", nil, raddr)
			if err != nil {
				return
			}
			defer conn.Close()
			buf := make([]byte, 256)
			for j := 0; j < perConc; j++ {
				t0 := time.Now()
				if _, err := conn.Write([]byte("ping")); err != nil {
					return
				}
				if _, err := conn.Read(buf); err != nil {
					return
				}
				d := time.Since(t0)
				mu.Lock()
				latencies = append(latencies, d)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	report(name, latencyStats(latencies), conc, perConc, elapsed)
}

type stats struct {
	p50, p90, p99, max time.Duration
}

func latencyStats(ds []time.Duration) stats {
	if len(ds) == 0 {
		return stats{}
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	p := func(q float64) time.Duration {
		idx := int(float64(len(ds)) * q)
		if idx >= len(ds) {
			idx = len(ds) - 1
		}
		return ds[idx]
	}
	return stats{p50: p(0.50), p90: p(0.90), p99: p(0.99), max: ds[len(ds)-1]}
}

func report(name string, st stats, conc, perConc int, elapsed time.Duration) {
	n := conc * perConc
	rps := float64(n) / elapsed.Seconds()
	ms := func(d time.Duration) string { return fmt.Sprintf("%.2f", float64(d.Microseconds())/1000) }
	fmt.Printf("%-18s %8d req  %8.0f req/s  total %6.0fms  p50=%sms p90=%sms p99=%sms max=%sms\n",
		name, n, rps, float64(elapsed.Milliseconds()), ms(st.p50), ms(st.p90), ms(st.p99), ms(st.max))
}

func startTCP(phpc string) (string, func()) {
	script := filepath.Join("testdata", "tcp_bench.php")
	os.WriteFile(script, []byte(`<?php
$tcp = new TcpServer("127.0.0.1:18093");
$tcp->onConnect(function($conn) {
    while (($line = $conn->readLine()) !== null) {
        $conn->write($line . "\n");
    }
    $conn->close();
});
$tcp->start();
`), 0644)
	cmd := exec.Command(phpc, "run", script)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	waitTCP("127.0.0.1:18093")
	return "127.0.0.1:18093", func() { cmd.Process.Kill(); cmd.Wait() }
}

func waitTCP(addr string) {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	fmt.Fprintln(os.Stderr, "TCP 服务器未就绪:", addr)
	os.Exit(1)
}

func startUDP(phpc string) (string, func()) {
	script := filepath.Join("testdata", "udp_bench.php")
	os.WriteFile(script, []byte(`<?php
$udp = new UdpServer("127.0.0.1:18094");
$udp->onPacket(function($data, $addr) use ($udp) {
    $udp->sendTo("echo:" . $data, $addr);
});
$udp->start();
`), 0644)
	cmd := exec.Command(phpc, "run", script)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	waitUDP("127.0.0.1:18094")
	return "127.0.0.1:18094", func() { cmd.Process.Kill(); cmd.Wait() }
}

func waitUDP(addr string) {
	raddr, _ := net.ResolveUDPAddr("udp", addr)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialUDP("udp", nil, raddr)
		if err == nil {
			c.SetDeadline(time.Now().Add(100 * time.Millisecond))
			c.Write([]byte("x"))
			buf := make([]byte, 10)
			if _, e := c.Read(buf); e == nil {
				c.Close()
				return
			}
			c.Close()
		}
		time.Sleep(50 * time.Millisecond)
	}
	fmt.Fprintln(os.Stderr, "UDP 服务器未就绪:", addr)
	os.Exit(1)
}

