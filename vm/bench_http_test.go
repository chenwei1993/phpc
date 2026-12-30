package vm_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"phpc/compiler"
	"phpc/parser"
	"phpc/vm"
)

// benchHTTPServer 启动一个内置 HttpServer，等待就绪后返回地址和停止函数。
func benchHTTPServer(b *testing.B, phpSrc string) (string, func()) {
	b.Helper()
	prog, err := parser.Parse(phpSrc)
	if err != nil {
		b.Fatal(err)
	}
	bc, err := compiler.Compile(prog, "bench.php")
	if err != nil {
		b.Fatal(err)
	}
	var out bytes.Buffer
	machine := vm.New(bc)
	machine.SetOutput(&out)
	done := make(chan int, 1)
	go func() { done <- machine.Run() }()

	// 从输出中读取 "READY <addr>"
	deadline := time.Now().Add(5 * time.Second)
	var addr string
	for time.Now().Before(deadline) {
		s := out.String()
		if strings.HasPrefix(s, "READY ") {
			addr = strings.TrimSpace(strings.TrimPrefix(s, "READY "))
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if addr == "" {
		b.Fatal("server did not start")
	}
	return "http://" + addr, func() { /* 进程结束时丢失 */ }
}

// BenchmarkHTTPServerSimple 测试简单回显的 HTTP 请求路径（含 net/http 与 VM 回调）。
func BenchmarkHTTPServerSimple(b *testing.B) {
	base, _ := benchHTTPServer(b, `<?php
$s = new HttpServer("127.0.0.1:0");
$s->onRequest(function($req) {
    return "hello " . ($req["query"]["name"] ?? "world");
});
$s->listen();
echo "READY ", $s->addr();
sleep(60);
`)
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 16, MaxConnsPerHost: 16}}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			resp, err := client.Get(base + "/hello?name=bench")
			if err != nil {
				b.Fatal(err)
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	})
}

// BenchmarkHTTPServerJSON 测试真实 JSON 处理路径。
func BenchmarkHTTPServerJSON(b *testing.B) {
	base, _ := benchHTTPServer(b, `<?php
$s = new HttpServer("127.0.0.1:0");
$s->onRequest(function($req) {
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
});
$s->listen();
echo "READY ", $s->addr();
sleep(60);
`)
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 16, MaxConnsPerHost: 16}}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			resp, err := client.Get(base + "/api/user?name=bench")
			if err != nil {
				b.Fatal(err)
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	})
}

var _ = fmt.Sprintf
