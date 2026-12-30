package compiler_test

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// runServerTest 启动一个 phpc 子进程运行 PHP 服务器脚本，等待端口就绪后返回清理函数。
// 因为服务器 start() 会阻塞，测试用 listen() + 无限 sleep 的方式在后台运行。
func runServerProcess(t *testing.T, phpSrc string) (addr string, cleanup func()) {
	t.Helper()
	// 找到项目根目录的 phpc.exe（测试运行时工作目录是 tests/）
	phpc, err := filepath.Abs(filepath.Join("..", "phpc.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(phpc); statErr != nil {
		t.Skip("phpc.exe 不存在，跳过服务器测试（先执行 go build -o phpc.exe .）")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "srv.php")
	os.WriteFile(script, []byte(phpSrc), 0644)
	cmd := exec.Command(phpc, "run", script)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// 从输出读取 "READY <addr>" 行
	reader := bufio.NewReader(stdout)
	lineCh := make(chan string, 1)
	go func() {
		line, _ := reader.ReadString('\n')
		lineCh <- strings.TrimSpace(line)
	}()
	select {
	case line := <-lineCh:
		if !strings.HasPrefix(line, "READY ") {
			cmd.Process.Kill()
			t.Fatalf("服务器未就绪: %q", line)
		}
		addr = strings.TrimPrefix(line, "READY ")
	case <-time.After(5 * time.Second):
		cmd.Process.Kill()
		t.Fatal("等待服务器就绪超时")
	}
	cleanup = func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	return addr, cleanup
}

// TestHttpServer 验证 HttpServer 能正确处理 GET/POST/查询参数/请求头/404/异常 500。
func TestHttpServer(t *testing.T) {
	if _, err := os.Stat(filepath.Join("..", "phpc.exe")); err != nil {
		t.Skip("phpc.exe 不存在，跳过服务器测试")
	}
	src := `<?php
$s = new HttpServer("127.0.0.1:0");
$s->onRequest(function($req) {
    if ($req["path"] === "/hello") {
        return "hello " . ($req["query"]["name"] ?? "world");
    }
    if ($req["path"] === "/json") {
        return ["status" => 200, "headers" => ["Content-Type" => "application/json"], "body" => json_encode(["method" => $req["method"], "x" => $req["headers"]["x-test"] ?? ""])];
    }
    if ($req["path"] === "/echo") {
        return ["status" => 201, "body" => $req["body"]];
    }
    if ($req["path"] === "/boom") {
        throw new RuntimeException("boom!");
    }
    return ["status" => 404, "body" => "not found"];
});
$s->listen();
echo "READY ", $s->addr(), "\n";
sleep(30);
`
	addr, cleanup := runServerProcess(t, src)
	defer cleanup()
	base := "http://" + addr

	// GET + query
	resp, err := http.Get(base + "/hello?name=phpc")
	if err != nil {
		t.Fatal(err)
	}
	b := readAll(t, resp)
	if resp.StatusCode != 200 || b != "hello phpc" {
		t.Errorf("GET /hello: %d %q", resp.StatusCode, b)
	}

	// GET + 请求头
	req, _ := http.NewRequest("GET", base+"/json", nil)
	req.Header.Set("X-Test", "yes")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b2 := readAll(t, resp2)
	if resp2.Header.Get("Content-Type") != "application/json" || !strings.Contains(b2, `"x":"yes"`) {
		t.Errorf("GET /json: ct=%q body=%q", resp2.Header.Get("Content-Type"), b2)
	}

	// POST + body
	resp3, err := http.Post(base+"/echo", "text/plain", strings.NewReader("payload-123"))
	if err != nil {
		t.Fatal(err)
	}
	b3 := readAll(t, resp3)
	if resp3.StatusCode != 201 || b3 != "payload-123" {
		t.Errorf("POST /echo: %d %q", resp3.StatusCode, b3)
	}

	// 404
	resp4, _ := http.Get(base + "/nope")
	if resp4.StatusCode != 404 {
		t.Errorf("GET /nope: %d", resp4.StatusCode)
	}

	// 处理函数抛异常 -> 500
	resp5, _ := http.Get(base + "/boom")
	b5 := readAll(t, resp5)
	if resp5.StatusCode != 500 || !strings.Contains(b5, "Internal Server Error") {
		t.Errorf("GET /boom: %d %q", resp5.StatusCode, b5)
	}
}

// TestHttpServerConcurrent 验证多个慢请求并发处理（handler 里的 sleep 释放 VM 锁）。
func TestHttpServerConcurrent(t *testing.T) {
	if _, err := os.Stat(filepath.Join("..", "phpc.exe")); err != nil {
		t.Skip("phpc.exe 不存在，跳过服务器测试")
	}
	src := `<?php
$s = new HttpServer("127.0.0.1:0");
$s->onRequest(function($req) {
    if ($req["path"] === "/slow") { sleep(1); return "slow"; }
    return "fast";
});
$s->listen();
echo "READY ", $s->addr(), "\n";
sleep(30);
`
	addr, cleanup := runServerProcess(t, src)
	defer cleanup()
	base := "http://" + addr

	start := time.Now()
	type res struct {
		body string
		err  error
	}
	ch := make(chan res, 3)
	for i := 0; i < 3; i++ {
		go func() {
			r, err := http.Get(base + "/slow")
			if err != nil {
				ch <- res{err: err}
				return
			}
			defer r.Body.Close()
			buf := make([]byte, 100)
			n, _ := r.Body.Read(buf)
			ch <- res{body: string(buf[:n])}
		}()
	}
	for i := 0; i < 3; i++ {
		r := <-ch
		if r.err != nil || r.body != "slow" {
			t.Fatalf("请求失败: %v %q", r.err, r.body)
		}
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("3 个 sleep(1) 请求似乎没有并发处理，耗时 %v", elapsed)
	}
}

// TestTcpServer 验证 TcpServer 的 echo 服务（onConnect + readLine/write）。
func TestTcpServer(t *testing.T) {
	if _, err := os.Stat(filepath.Join("..", "phpc.exe")); err != nil {
		t.Skip("phpc.exe 不存在，跳过服务器测试")
	}
	src := `<?php
$tcp = new TcpServer("127.0.0.1:0");
$tcp->onConnect(function($conn) {
    // 读两行，回两行，然后关闭
    for ($i = 0; $i < 2; $i++) {
        $line = $conn->readLine();
        if ($line === null) break;
        $conn->write("echo:" . $line . "\n");
    }
    $conn->close();
});
$tcp->listen();
echo "READY ", $tcp->addr(), "\n";
sleep(30);
`
	addr, cleanup := runServerProcess(t, src)
	defer cleanup()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "hello\nworld\n")
	rd := bufio.NewReader(conn)
	l1, _ := rd.ReadString('\n')
	l2, _ := rd.ReadString('\n')
	if strings.TrimSpace(l1) != "echo:hello" || strings.TrimSpace(l2) != "echo:world" {
		t.Errorf("TCP echo 输出不匹配: %q %q", l1, l2)
	}
}

// TestUdpServer 验证 UdpServer 收包并回复（onPacket + sendTo）。
func TestUdpServer(t *testing.T) {
	if _, err := os.Stat(filepath.Join("..", "phpc.exe")); err != nil {
		t.Skip("phpc.exe 不存在，跳过服务器测试")
	}
	src := `<?php
$udp = new UdpServer("127.0.0.1:0");
$udp->onPacket(function($data, $addr) use ($udp) {
    $udp->sendTo("reply:" . $data, $addr);
});
$udp->listen();
echo "READY ", $udp->addr(), "\n";
sleep(30);
`
	addr, cleanup := runServerProcess(t, src)
	defer cleanup()

	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:n]) != "reply:ping" {
		t.Errorf("UDP 回复不匹配: %q", string(buf[:n]))
	}
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	buf := make([]byte, 4096)
	n, _ := resp.Body.Read(buf)
	return string(buf[:n])
}

