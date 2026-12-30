package compiler_test

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// startMultiVM 启动 phpc serve --workers N，等待就绪后返回日志里的地址。
func startMultiVM(t *testing.T, script string, workers int) (string, *exec.Cmd, *strings.Builder) {
	t.Helper()
	phpc, err := filepath.Abs(filepath.Join("..", "phpc.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(phpc); err != nil {
		t.Skip("phpc.exe 不存在，跳过")
	}
	cmd := exec.Command(phpc, "serve", script, "127.0.0.1:0", fmt.Sprintf("--workers=%d", workers))
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if i := strings.Index(out.String(), "listening on http://"); i >= 0 {
			rest := out.String()[i+len("listening on http://"):]
			if j := strings.IndexAny(rest, " \r\n"); j >= 0 {
				return rest[:j], cmd, &out
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	cmd.Process.Kill()
	t.Fatalf("多 VM 服务器未就绪: %s", out.String())
	return "", nil, nil
}

// TestMultiVMWorkersCount 确认 --workers 4 启动 4 个 worker 且能正常响应。
func TestMultiVMWorkersCount(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "basic.php")
	os.WriteFile(script, []byte(`<?php
function handleRequest($req) {
    return "ok:" . $req["path"];
}
`), 0644)
	addr, cmd, out := startMultiVM(t, script, 4)
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	if !strings.Contains(out.String(), "workers=4") {
		t.Errorf("启动输出未显示 workers=4: %s", out.String())
	}
	resp, err := http.Get("http://" + addr + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "ok:/hello" {
		t.Errorf("响应不匹配: %q", string(b))
	}
}

// TestMultiVMIsolation 确认不同 worker 拥有独立的全局状态（请求会落到不同 worker）。
func TestMultiVMIsolation(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "iso.php")
	os.WriteFile(script, []byte(`<?php
$token = bin2hex(random_bytes(4));
function handleRequest($req) {
    global $token;
    return $token;
}
`), 0644)
	addr, cmd, _ := startMultiVM(t, script, 4)
	defer func() { cmd.Process.Kill(); cmd.Wait() }()

	// 并发发一批请求，收集不同的 token 集合
	seen := map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get("http://" + addr + "/x")
			if err != nil {
				return
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			mu.Lock()
			seen[string(b)]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(seen) < 2 {
		t.Errorf("多 worker 未体现状态隔离：并发 40 请求只看到 %d 个 token（%v）", len(seen), seen)
	}
	t.Logf("观察到 %d 个不同 worker token：%v", len(seen), seen)
}

// TestMultiVMBootstrap 确认脚本自己在顶层创建 HttpServer 时，--workers 也能工作（bootstrap 模式）。
func TestMultiVMBootstrap(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "boot.php")
	os.WriteFile(script, []byte(`<?php
$s = new HttpServer("127.0.0.1:0");
$s->onRequest(function($req) {
    return "boot:" . $req["path"];
});
$s->start();
`), 0644)
	addr, cmd, _ := startMultiVM(t, script, 3)
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	resp, err := http.Get("http://" + addr + "/abc")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "boot:/abc" {
		t.Errorf("bootstrap 模式响应不匹配: %q", string(b))
	}
}
