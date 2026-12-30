package vm

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"phpc/bytecode"
	"phpc/value"
)

// 本文件实现多 VM 模式（phpc serve --workers N）：
//
//   - 一个共享的 Go 监听器（net/http）接收所有连接，分发到 N 个互相独立的 VM（worker）；
//   - 每个 worker VM 有自己的 vm.mu / globals / 类 / 静态变量；
//   - 每个 worker 在创建时以 bootstrap 模式执行一遍脚本顶层，得到归属自己的 handler；
//   - 连接 goroutine 把请求解析为纯 Go 结构（RequestInfo，不含 VM 对象），按当前在途请求数
//     选择最空闲的 worker，然后在 worker 自己的锁内把请求转成 PHP 数组、调用 handler、转换响应；
//   - 因为各 worker 的锁独立，不同 worker 上的 PHP 代码可以真正并行执行（多核）；
//   - 同一个 worker 内的多个请求仍然和单 VM 一样：在 sleep/file_get_contents/Coroutine::await
//     等阻塞点释放锁，让同 worker 的其他请求继续运行。
//
// 注意：全局变量、静态属性、define() 常量在每个 worker 中各有一份（状态不跨 worker 共享）。

// RequestInfo 是 Go 层的请求数据（纯值，不持有任何 VM 对象，可跨 goroutine 传递）。
type RequestInfo struct {
	Method  string
	URI     string
	Path    string
	RawQuery string
	Headers []KV
	Body    string
	Remote  string
}

// KV 是请求头键值对。
type KV struct {
	Key, Val string
}

// parseRequestInfo 从 Go 的 *http.Request 提取 RequestInfo（不持锁，可在连接 goroutine 中调用）。
func parseRequestInfo(r *http.Request, body string) *RequestInfo {
	info := &RequestInfo{
		Method:   r.Method,
		URI:      r.RequestURI,
		Path:     r.URL.Path,
		RawQuery: r.URL.RawQuery,
		Body:     body,
		Remote:   r.RemoteAddr,
	}
	// 请求头（键统一小写）
	if len(r.Header) > 0 {
		info.Headers = make([]KV, 0, len(r.Header))
		for k, vs := range r.Header {
			if len(vs) > 0 {
				info.Headers = append(info.Headers, KV{Key: strings.ToLower(k), Val: vs[0]})
			}
		}
	}
	return info
}

// buildRequestArray 在 worker 的锁内把 RequestInfo 转成 PHP 关联数组。
func buildRequestArray(info *RequestInfo) *value.Array {
	req := value.NewArray()
	req.Set("method", info.Method)
	req.Set("uri", info.URI)
	req.Set("path", info.Path)
	req.Set("body", info.Body)
	req.Set("remote", info.Remote)

	// 解析查询字符串（?a=1&b=2 -> ['a' => '1', 'b' => '2']）
	query := value.NewArray()
	for _, pair := range strings.Split(info.RawQuery, "&") {
		if pair == "" {
			continue
		}
		k, v := pair, ""
		if i := strings.IndexByte(pair, '='); i >= 0 {
			k, v = pair[:i], pair[i+1:]
		}
		kd, _ := urlDecode(k, true)
		vd, _ := urlDecode(v, true)
		query.Set(kd, vd)
	}
	req.Set("query", query)

	headers := value.NewArray()
	for _, kv := range info.Headers {
		headers.Set(kv.Key, kv.Val)
	}
	req.Set("headers", headers)
	return req
}

// workerVM 是一个独立的 VM worker。
type workerVM struct {
	vm      *VM
	handler any           // 该 VM 的 PHP handler（闭包 / phpFuncRef）
	inflight atomic.Int64 // 当前正在处理 + 排队等待该 worker 的请求数
}

// WorkerPool 管理 N 个 worker VM，并通过一个共享的 Go 监听器分发请求。
type WorkerPool struct {
	workers   []*workerVM
	next      atomic.Uint64 // 轮询起点（负载相同时用它打散请求）
	addr      string
	actual    string
	ln        net.Listener
	srv       *http.Server
	stopCh    chan struct{}
	stopOnce  sync.Once
	stats     serverStats
	accessLog bool
	timeout   time.Duration
	vm        *VM // 主 VM（用于日志/共享 logger）
}

// ServeHTTPWithWorkers 跑脚本顶层、创建 N 个 worker VM 并启动 HTTP 服务器，阻塞直到退出。
// 返回进程退出码。
//
// 多 VM 的地址来源优先级：命令行显式指定（addrOverride=true）> 脚本里 new HttpServer(addr) 的地址 > 默认 127.0.0.1:8080。
func ServeHTTPWithWorkers(prog *bytecode.Program, addr, handlerName string, workers int, addrOverride bool) int {
	// 第一个 VM 先跑顶层，用于确定监听地址与 handler（脚本可能自己在顶层 new HttpServer(...)->onRequest(...)）
	// 它同样使用 bootstrapListening 模式：只记录 addr/handler、不真正监听，避免阻塞。
	first := New(prog)
	first.bootstrapListening = true
	if first.Run() != 0 {
		return 1
	}
	var handler any
	scriptAddr := ""
	if first.bootstrapServer != nil {
		handler = first.bootstrapServer.handler
		scriptAddr = first.bootstrapServer.addr
	} else {
		low := strings.ToLower(handlerName)
		if _, ok := first.funcs[low]; !ok {
			fmt.Fprintln(first.errOut, "phpc serve: 脚本中未定义函数 "+handlerName+"($req)，也没有创建 HttpServer")
			return 1
		}
		handler = &phpFuncRef{name: handlerName}
	}
	// 确定监听地址
	listenAddr := addr
	if scriptAddr != "" && !addrOverride {
		listenAddr = scriptAddr
	}

	pool := &WorkerPool{
		stopCh:  make(chan struct{}),
		timeout: defaultHandlerTimeout,
		vm:      first,
		addr:    listenAddr,
	}
	if first.bootstrapServer != nil {
		if first.bootstrapServer.timeout > 0 {
			pool.timeout = first.bootstrapServer.timeout
		}
		pool.accessLog = first.bootstrapServer.accessLog
	}
	// 其余 worker 各自 New + 顶层初始化（各自拥有独立状态）。
	// worker 0 用前面已经初始化好的 first；其余用 bootstrapListening 模式重新执行顶层。
	for i := 0; i < workers; i++ {
		var m *VM
		var wHandler any
		if i == 0 {
			m = first
			wHandler = handler
		} else {
			m = New(prog)
			// bootstrapListening 模式：脚本顶层里的 start()/listen() 只记录地址与 handler、不绑定端口，
			// 真正监听交给 WorkerPool 的共享监听器。
			m.bootstrapListening = true
			if code := m.Run(); code != 0 {
				return code
			}
			if m.bootstrapServer != nil {
				wHandler = m.bootstrapServer.handler
			} else {
				wHandler = &phpFuncRef{name: handlerName}
			}
		}
		m.pool = pool
		pool.workers = append(pool.workers, &workerVM{vm: m, handler: wHandler})
	}

	// 绑定共享监听器
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		fmt.Fprintln(pool.vm.errOut, "phpc serve: 无法监听 "+listenAddr+":", err)
		return 1
	}
	pool.ln = ln
	pool.actual = ln.Addr().String()
	pool.srv = &http.Server{
		Handler:           http.HandlerFunc(pool.handleHTTPRequest),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	pool.vm.registerServer(pool)
	go func() {
		if err := pool.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			pool.vm.logf("HttpServer serve error: %v", err)
		}
	}()
	fmt.Fprintf(pool.vm.out, "phpc serve: listening on http://%s (workers=%d)\n", pool.actual, len(pool.workers))

	// 阻塞直到退出信号 / stop
	<-pool.stopCh
	return 0
}

// newWorkerPoolFromProgram 根据当前 VM 的配置创建 N 个 worker VM 的池。
// 用于脚本内 new HttpServer($addr, ["workers" => N])->onRequest(...)->start() / listen() 的写法：
// 每个 worker VM 都会以 bootstrapListening 模式重新执行一遍脚本顶层，得到自己的 handler（闭包不能跨 VM）。
func newWorkerPoolFromProgram(prog *bytecode.Program, addr string, workers int, timeout time.Duration, accessLog bool) (*WorkerPool, error) {
	if workers < 1 {
		workers = 1
	}
	pool := &WorkerPool{
		stopCh:    make(chan struct{}),
		timeout:   timeout,
		addr:      addr,
		accessLog: accessLog,
	}
	if pool.timeout <= 0 {
		pool.timeout = defaultHandlerTimeout
	}
	// 创建 N 个 worker VM，各自执行顶层（bootstrapListening：start()/listen() 不真正监听）
	for i := 0; i < workers; i++ {
		m := New(prog)
		m.bootstrapListening = true
		if code := m.Run(); code != 0 {
			return nil, fmt.Errorf("worker %d 初始化失败（退出码 %d）", i, code)
		}
		if m.bootstrapServer == nil {
			return nil, fmt.Errorf("worker %d：脚本顶层没有创建 HttpServer", i)
		}
		pool.workers = append(pool.workers, &workerVM{vm: m, handler: m.bootstrapServer.handler})
		if i == 0 {
			pool.vm = m
		}
	}
	// 绑定共享监听器
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		pool.Shutdown()
		return nil, err
	}
	pool.ln = ln
	pool.actual = ln.Addr().String()
	pool.srv = &http.Server{
		Handler:           http.HandlerFunc(pool.handleHTTPRequest),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	for _, w := range pool.workers {
		w.vm.pool = pool
	}
	pool.vm.registerServer(pool)
	go func() {
		if err := pool.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			pool.vm.logf("HttpServer serve error: %v", err)
		}
	}()
	return pool, nil
}

// Workers 返回 worker 数量。
func (p *WorkerPool) Workers() int { return len(p.workers) }

// Addr 返回实际监听地址。
func (p *WorkerPool) Addr() string { return p.actual }

// pickWorker 选择当前在途请求数最少的 worker；负载相同时按轮询打散。
func (p *WorkerPool) pickWorker() *workerVM {
	n := len(p.workers)
	start := int(p.next.Add(1) % uint64(n))
	best := p.workers[start]
	bestLoad := best.inflight.Load()
	for i := 1; i < n; i++ {
		w := p.workers[(start+i)%n]
		if l := w.inflight.Load(); l < bestLoad {
			best, bestLoad = w, l
		}
	}
	return best
}

// handleHTTPRequest 是共享监听器的入口：解析请求 → 选 worker → 在该 worker 的锁内执行 → 写响应。
func (p *WorkerPool) handleHTTPRequest(w http.ResponseWriter, r *http.Request) {
	startTime := time.Now()
	p.stats.requests.Add(1)
	p.stats.active.Add(1)
	defer p.stats.active.Add(-1)
	// 防御 panic 导致整个进程退出
	defer func() {
		if rec := recover(); rec != nil {
			p.stats.errors.Add(1)
			p.vm.logf("PANIC in http dispatcher %s %s: %v\n%s", r.Method, r.URL.Path, rec, debug.Stack())
			http.Error(w, "internal server error", http.StatusInternalServerError)
		}
	}()
	// 读取请求体（限制 64MB）
	body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	info := parseRequestInfo(r, string(body))

	// 按在途请求数选择最空闲的 worker（inflight 在选完之后、执行之前自增，避免竞争空洞）
	wv := p.pickWorker()
	wv.inflight.Add(1)
	defer wv.inflight.Add(-1)

	resp := p.runOnWorker(wv, info)

	// 写回响应（不持任何 VM 锁）
	for k, v := range resp.headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(resp.status)
	if resp.body != "" {
		_, _ = io.WriteString(w, resp.body)
	}
	if p.accessLog {
		p.vm.logAccess(r.RemoteAddr, r.Method, r.RequestURI, resp.status, len(resp.body), time.Since(startTime))
	}
}

// runOnWorker 在一个 worker VM 上执行 handler（只获取该 VM 自己的锁）。
func (p *WorkerPool) runOnWorker(wv *workerVM, info *RequestInfo) httpResponse {
	m := wv.vm
	m.mu.Lock()
	// 若 handler 内发生 Go panic（下面的 recover），保证 vm.mu 一定释放，否则该 worker 死锁
	unlocked := false
	defer func() {
		if !unlocked {
			m.clearDeadline()
			m.mu.Unlock()
		}
	}()
	var resp httpResponse
	defer func() {
		if rec := recover(); rec != nil {
			p.stats.errors.Add(1)
			m.logf("PANIC in http handler: %v\n%s", rec, debug.Stack())
			resp = httpResponse{status: 500, headers: map[string]string{"Content-Type": "text/plain; charset=utf-8"}, body: "Internal Server Error"}
		}
	}()
	if wv.handler == nil {
		p.stats.errors.Add(1)
		resp = httpResponse{status: 500, headers: map[string]string{"Content-Type": "text/plain; charset=utf-8"}, body: "HttpServer: no request handler registered"}
		unlocked = true
		m.mu.Unlock()
		return resp
	}
	reqArr := buildRequestArray(info)
	timeout := p.timeout
	if timeout <= 0 {
		timeout = defaultHandlerTimeout
	}
	m.setDeadline(timeout)
	val, err := m.callPHPCallback(wv.handler, reqArr)
	m.clearDeadline()
	if err != nil {
		p.stats.errors.Add(1)
		m.logf("ERROR %s %s: %s", info.Method, info.Path, errText(err))
		resp = httpResponse{status: 500, headers: map[string]string{"Content-Type": "text/plain; charset=utf-8"}, body: "Internal Server Error: " + errText(err)}
	} else {
		resp = coerceHTTPResponse(m, val)
	}
	unlocked = true
	m.mu.Unlock()
	return resp
}

// Shutdown 实现 serverHandle：优雅关闭监听器（等待在途请求）并停止所有 worker。
func (p *WorkerPool) Shutdown() {
	p.stopOnce.Do(func() {
		if p.srv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = p.srv.Shutdown(ctx)
		} else if p.ln != nil {
			_ = p.ln.Close()
		}
		close(p.stopCh)
	})
}

// statsSnapshot 返回聚合统计（供 HttpServer::stats() 使用）。
func (p *WorkerPool) statsSnapshot() *value.Array {
	res := value.NewArray()
	res.Set("requests", p.stats.requests.Load())
	res.Set("errors", p.stats.errors.Load())
	res.Set("active", p.stats.active.Load())
	res.Set("workers", int64(len(p.workers)))
	return res
}
