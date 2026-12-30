package compiler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMultiVMScriptDeclared 验证脚本内声明多 VM：new HttpServer($addr, ["workers" => 4])
// 或 $s->setWorkers(4)，无需命令行 --workers。
func TestMultiVMScriptDeclared(t *testing.T) {
	phpc, err := filepath.Abs(filepath.Join("..", "phpc.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(phpc); err != nil {
		t.Skip("phpc.exe 不存在，跳过")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "inline.php")
	os.WriteFile(script, []byte(`<?php
$token = bin2hex(random_bytes(4));
$s = new HttpServer("127.0.0.1:18129", ["workers" => 4]);
$s->onRequest(function($req) use ($token, $s) {
    if ($req["path"] === "/stats") {
        return json_encode($s->stats());
    }
    return $token;
});
$s->start();
`), 0644)
	cmd := exec.Command(phpc, "run", script)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	// 等待就绪
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get("http://127.0.0.1:18129/stats"); err == nil {
			resp.Body.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	// stats 应显示 workers=4
	resp, err := http.Get("http://127.0.0.1:18129/stats")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var st map[string]float64
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatalf("stats 解析失败: %v (%s)", err, string(b))
	}
	if st["workers"] != 4 {
		t.Errorf("workers 应为 4，得到 %v（%s）", st["workers"], string(b))
	}
	// 多次请求应看到多个不同 token（状态隔离）
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		r, err := http.Get("http://127.0.0.1:18129/x")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		seen[string(b)] = true
	}
	if len(seen) < 2 {
		t.Errorf("脚本内声明的多 VM 未生效：20 次请求只看到 %d 个 token", len(seen))
	}
}

// TestMultiVMSGserveFlag 验证 --workers 与脚本默认地址共存：脚本用固定端口，命令行不传地址。
func TestMultiVMSGserveFlag(t *testing.T) {
	phpc, err := filepath.Abs(filepath.Join("..", "phpc.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(phpc); err != nil {
		t.Skip("phpc.exe 不存在，跳过")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "s.php")
	os.WriteFile(script, []byte(`<?php
function handleRequest($req) { return "ok:" . $req["path"]; }
`), 0644)
	cmd := exec.Command(phpc, "serve", script, "127.0.0.1:18130", "--workers", "4")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	var resp *http.Response
	for time.Now().Before(deadline) {
		resp, err = http.Get("http://127.0.0.1:18130/hello")
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("服务器未就绪: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.TrimSpace(string(b)) != "ok:/hello" {
		t.Errorf("响应不匹配: %q", string(b))
	}
}
