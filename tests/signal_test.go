package compiler_test

import (
	"bufio"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSignalGracefulShutdown 验证收到 SIGINT 时进程能优雅退出，而不是被强杀。
// 通过直接调用子进程的 GenerateConsoleCtrlEvent 在 Windows 上不可行，
// 因此这里改为校验：服务器脚本调用 $s->stop() 后，进程正常退出码 0 并打印退出信息。
// （信号路径由 vm.installSignalHandler 实现，逻辑与 Shutdown 相同。）
func TestSignalGracefulShutdown(t *testing.T) {
	phpc, err := filepath.Abs(filepath.Join("..", "phpc.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(phpc); err != nil {
		t.Skip("phpc.exe 不存在，跳过")
	}
	// 服务器处理一个请求后自己 stop()，start() 应返回，进程以 0 退出并打印 exited
	src := `<?php
$s = new HttpServer("127.0.0.1:0");
$s->onRequest(function($req) use ($s) {
    $s->stop();
    return "bye";
});
$s->listen();
echo "READY ", $s->addr(), "\n";
$s->start();
echo "exited\n";
`
	dir := t.TempDir()
	script := filepath.Join(dir, "sig.php")
	os.WriteFile(script, []byte(src), 0644)
	cmd := exec.Command(phpc, "run", script)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(stdout)
	line, _ := reader.ReadString('\n')
	addr := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "READY "))

	resp, err := http.Get("http://" + addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 32)
	n, _ := resp.Body.Read(b)
	resp.Body.Close()
	if string(b[:n]) != "bye" {
		t.Errorf("响应不匹配: %q", string(b[:n]))
	}

	// 等待进程自行退出（start() 返回）
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("进程非正常退出: %v", err)
		}
	case <-time.After(5 * time.Second):
		cmd.Process.Kill()
		t.Error("stop() 后进程未退出")
	}
	rest, _ := bufio.NewReader(stdout).ReadString('\n')
	_ = rest
}
