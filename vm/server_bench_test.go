package vm

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"phpc/compiler"
	"phpc/parser"
)

func loadHandlerVM(b *testing.B, src string) *VM {
	b.Helper()
	prog, err := parser.Parse(src)
	if err != nil {
		b.Fatal(err)
	}
	bc, err := compiler.Compile(prog, "bench.php")
	if err != nil {
		b.Fatal(err)
	}
	return New(bc)
}

const simpleHandlerPHP = `<?php
function handleRequest($req) {
    return "hello " . ($req["query"]["name"] ?? "world");
}
`

const jsonHandlerPHP = `<?php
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
`

// reqProto 是一个可复用的请求对象（buildHTTPRequest 不修改它）。
func reqProto() *http.Request {
	r := httptest.NewRequest("GET", "http://example.com/hello?name=bench", nil)
	r.Header.Set("User-Agent", "bench")
	r.Header.Set("Accept", "*/*")
	r.Header.Set("Accept-Encoding", "gzip")
	r.Header.Set("Connection", "keep-alive")
	return r
}

type httpBench struct {
	vm       *VM
	st       *httpServerState
	req      *http.Request
	reqArr   any
	recorder *httptest.ResponseRecorder
}

func newHTTPBench(b *testing.B, src string) *httpBench {
	b.Helper()
	vm := loadHandlerVM(b, src)
	st := &httpServerState{vm: vm, addr: "127.0.0.1:0", handler: &phpFuncRef{name: "handleRequest"}}
	return &httpBench{vm: vm, st: st, req: reqProto()}
}

// ---- 1. 请求对象 → PHP 数组 ----

func Benchmark1_BuildRequest(b *testing.B) {
	hb := newHTTPBench(b, simpleHandlerPHP)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = buildHTTPRequest(hb.req, "")
	}
}

// ---- 2. 调用 PHP handler（已持有锁，不计锁开销）----

func Benchmark2_CallPHP_Simple(b *testing.B) {
	hb := newHTTPBench(b, simpleHandlerPHP)
	hb.reqArr = buildHTTPRequest(hb.req, "")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := hb.vm.callPHPCallback(hb.st.handler, hb.reqArr); err != nil {
			b.Fatal(err)
		}
	}
}

func Benchmark2_CallPHP_JSON(b *testing.B) {
	hb := newHTTPBench(b, jsonHandlerPHP)
	hb.reqArr = buildHTTPRequest(hb.req, "")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := hb.vm.callPHPCallback(hb.st.handler, hb.reqArr); err != nil {
			b.Fatal(err)
		}
	}
}

// ---- 3. 响应转换（PHP 返回值 → httpResponse）----

func Benchmark3_CoerceResponse_Simple(b *testing.B) {
	hb := newHTTPBench(b, simpleHandlerPHP)
	hb.reqArr = buildHTTPRequest(hb.req, "")
	val, _ := hb.vm.callPHPCallback(hb.st.handler, hb.reqArr)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = coerceHTTPResponse(hb.vm, val)
	}
}

func Benchmark3_CoerceResponse_JSON(b *testing.B) {
	hb := newHTTPBench(b, jsonHandlerPHP)
	hb.reqArr = buildHTTPRequest(hb.req, "")
	val, _ := hb.vm.callPHPCallback(hb.st.handler, hb.reqArr)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = coerceHTTPResponse(hb.vm, val)
	}
}

// ---- 4. 完整 handler 路径（含构建请求 + 加锁 + 调 PHP + 转换响应 + 写 recorder）----

func Benchmark4_FullHandler_Simple(b *testing.B) {
	hb := newHTTPBench(b, simpleHandlerPHP)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		hb.st.handleHTTPRequest(rec, hb.req)
	}
}

func Benchmark4_FullHandler_JSON(b *testing.B) {
	hb := newHTTPBench(b, jsonHandlerPHP)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		hb.st.handleHTTPRequest(rec, hb.req)
	}
}

// ---- 5. 纯 Go 等价 handler（只做同样的字符串拼接/写响应）----

func Benchmark5_NativeSimple(b *testing.B) {
	req := reqProto()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		name := req.URL.Query().Get("name")
		if name == "" {
			name = "world"
		}
		rec.Header().Set("Content-Type", "text/html; charset=utf-8")
		rec.WriteHeader(200)
		rec.WriteString("hello " + name)
	}
}

// ---- 6. 无 httptest 开销：仅构造 PHP 请求 + 调 PHP（不含 recorder）----

func Benchmark6_RequestAndPHP_Simple(b *testing.B) {
	hb := newHTTPBench(b, simpleHandlerPHP)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reqArr := buildHTTPRequest(hb.req, "")
		if _, err := hb.vm.callPHPCallback(hb.st.handler, reqArr); err != nil {
			b.Fatal(err)
		}
	}
}

func Benchmark6_RequestAndPHP_JSON(b *testing.B) {
	hb := newHTTPBench(b, jsonHandlerPHP)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reqArr := buildHTTPRequest(hb.req, "")
		if _, err := hb.vm.callPHPCallback(hb.st.handler, reqArr); err != nil {
			b.Fatal(err)
		}
	}
}
