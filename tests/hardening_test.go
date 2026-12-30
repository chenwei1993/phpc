package compiler_test

import (
	"bufio"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestGracefulShutdown 验证优雅关闭：在途请求（sleep 300ms）不会被强制断开，
// 应等它完成后才关闭。
// 实现方式：PHP 脚本在 /slow 处理器里处理完 300ms 后主动调用 $s->stop()，
// 客户端应收到 200 与完整响应体。
func TestGracefulShutdown(t *testing.T) {
	phpc, err := filepath.Abs(filepath.Join("..", "phpc.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(phpc); err != nil {
		t.Skip("phpc.exe 不存在，跳过")
	}
	src := `<?php
$s = new HttpServer("127.0.0.1:0");
$s->onRequest(function($req) use ($s) {
    if ($req["path"] === "/slow") {
        usleep(300000);
        $s->stop();
        return "slow-completed";
    }
    return "ok";
});
$s->listen();
echo "READY ", $s->addr(), "\n";
$s->start();
echo "SHUTDOWN\n";
`
	dir := t.TempDir()
	script := filepath.Join(dir, "grace.php")
	os.WriteFile(script, []byte(src), 0644)
	cmd := exec.Command(phpc, "run", script)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()

	reader := bufio.NewReader(stdout)
	line, _ := reader.ReadString('\n')
	addr := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "READY "))
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("未就绪: %q", line)
	}

	// 发起 /slow 请求（会 sleep 300ms 后 stop 服务器）
	resp, err := http.Get("http://" + addr + "/slow")
	if err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 100)
	n, _ := resp.Body.Read(body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body[:n]) != "slow-completed" {
		t.Errorf("在途请求被中断: status=%d body=%q", resp.StatusCode, string(body[:n]))
	}
	// 服务器应随后停止（start() 返回，输出 SHUTDOWN）
	done := make(chan string, 1)
	go func() { l, _ := reader.ReadString('\n'); done <- strings.TrimSpace(l) }()
	select {
	case l := <-done:
		if l != "SHUTDOWN" {
			t.Errorf("期望 SHUTDOWN，得到 %q", l)
		}
	case <-time.After(3 * time.Second):
		t.Error("stop() 后 start() 未返回")
	}
}

// TestHandlerTimeout 验证 handler 死循环会被超时中断并返回 500，且后续请求仍能正常处理（锁被释放）。
func TestHandlerTimeout(t *testing.T) {
	phpc, err := filepath.Abs(filepath.Join("..", "phpc.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(phpc); err != nil {
		t.Skip("phpc.exe 不存在，跳过")
	}
	src := `<?php
$s = new HttpServer("127.0.0.1:0");
$s->setTimeout(300);
$s->onRequest(function($req) {
    if ($req["path"] === "/hang") {
        $x = 0;
        while (true) { $x++; }
    }
    return "ok";
});
$s->listen();
echo "READY ", $s->addr(), "\n";
sleep(30);
`
	dir := t.TempDir()
	script := filepath.Join(dir, "timeout.php")
	os.WriteFile(script, []byte(src), 0644)
	cmd := exec.Command(phpc, "run", script)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	reader := bufio.NewReader(stdout)
	line, _ := reader.ReadString('\n')
	addr := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "READY "))

	start := time.Now()
	resp, err := http.Get("http://" + addr + "/hang")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	elapsed := time.Since(start)
	if resp.StatusCode != 500 {
		t.Errorf("期望超时返回 500，得到 %d", resp.StatusCode)
	}
	if elapsed < 200*time.Millisecond || elapsed > 2*time.Second {
		t.Errorf("超时时间不符合预期（setTimeout=300ms）: %v", elapsed)
	}
	// 后续请求必须正常（锁没有泄漏）
	resp2, err := http.Get("http://" + addr + "/ok")
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 10)
	n, _ := resp2.Body.Read(b)
	resp2.Body.Close()
	if resp2.StatusCode != 200 || string(b[:n]) != "ok" {
		t.Errorf("超时后服务器不可用: status=%d body=%q", resp2.StatusCode, string(b[:n]))
	}
}

// TestHttpStats 验证 stats() 统计（requests/errors/active）。
func TestHttpStats(t *testing.T) {
	phpc, err := filepath.Abs(filepath.Join("..", "phpc.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(phpc); err != nil {
		t.Skip("phpc.exe 不存在，跳过")
	}
	src := `<?php
$s = new HttpServer("127.0.0.1:0");
$s->onRequest(function($req) use ($s) {
    if ($req["path"] === "/stats") {
        return json_encode($s->stats());
    }
    if ($req["path"] === "/boom") {
        throw new RuntimeException("boom");
    }
    return "ok";
});
$s->listen();
echo "READY ", $s->addr(), "\n";
sleep(30);
`
	dir := t.TempDir()
	script := filepath.Join(dir, "stats.php")
	os.WriteFile(script, []byte(src), 0644)
	cmd := exec.Command(phpc, "run", script)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	reader := bufio.NewReader(stdout)
	line, _ := reader.ReadString('\n')
	addr := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "READY "))

	for i := 0; i < 3; i++ {
		r, _ := http.Get("http://" + addr + "/x")
		r.Body.Close()
	}
	r, _ := http.Get("http://" + addr + "/boom")
	r.Body.Close()

	resp, _ := http.Get("http://" + addr + "/stats")
	buf := make([]byte, 256)
	n, _ := resp.Body.Read(buf)
	resp.Body.Close()
	got := string(buf[:n])
	if !strings.Contains(got, `"requests":5`) || !strings.Contains(got, `"errors":1`) {
		t.Errorf("stats 不符合预期: %s", got)
	}
}

// TestTCPPanicGuard 验证 TCP 回调触发异常时不会崩掉整个进程，后续连接仍可用。
func TestTCPPanicGuard(t *testing.T) {
	phpc, err := filepath.Abs(filepath.Join("..", "phpc.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(phpc); err != nil {
		t.Skip("phpc.exe 不存在，跳过")
	}
	src := `<?php
$tcp = new TcpServer("127.0.0.1:0");
$tcp->onConnect(function($conn) {
    $line = $conn->readLine();
    if ($line === "boom") {
        throw new RuntimeException("handler boom");
    }
    $conn->write("echo:" . $line . "\n");
    $conn->close();
});
$tcp->listen();
echo "READY ", $tcp->addr(), "\n";
sleep(30);
`
	dir := t.TempDir()
	script := filepath.Join(dir, "tcp_panic.php")
	os.WriteFile(script, []byte(src), 0644)
	cmd := exec.Command(phpc, "run", script)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	reader := bufio.NewReader(stdout)
	line, _ := reader.ReadString('\n')
	addr := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "READY "))

	// 1) 触发异常的连接
	c1, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	c1.Write([]byte("boom\n"))
	buf := make([]byte, 100)
	c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	c1.Read(buf) // 服务端会关闭连接
	c1.Close()

	// 2) 后续正常连接仍可用
	c2, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("异常后服务器不可用: %v", err)
	}
	defer c2.Close()
	c2.Write([]byte("hello\n"))
	c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _ := c2.Read(buf)
	if string(buf[:n]) != "echo:hello\n" {
		t.Errorf("正常连接响应异常: %q", string(buf[:n]))
	}
}
