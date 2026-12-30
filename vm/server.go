package vm

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"phpc/value"
)

// 本文件实现内置的网络服务器类：
//
//	HttpServer  HTTP 服务器：onRequest($handler) + start()/listen()
//	TcpServer   TCP 服务器：onConnect($handler) / onData($handler)
//	UdpServer   UDP 服务器：onPacket($handler) + sendTo($data, $addr)
//	TcpConn     TCP 连接对象：read / readLine / write / close / remoteAddr / isOpen
//
// 并发模型：Go 的监听循环每收到一个请求/连接/数据包就启动一个 goroutine；
// 该 goroutine 获取 vm.mu 后调用 PHP 回调。回调内的阻塞操作（sleep、
// file_get_contents、Coroutine::await 等）会通过 saveFrame/restoreFrame
// 释放锁，从而让其他请求/连接继续被处理（与 Swoole 单 worker 类似的协作式并发）。
//
// 非阻塞模式：listen() 只绑定端口并启动后台接收，立即返回；start() = listen() + 阻塞等待 stop()。
// 这样同一脚本里可以用 listen() 启动服务器后再发请求自测，也方便单元测试。

// ---------- 公共辅助 ----------

// newNativeObject 创建一个带 Go 侧原生负载的内置类实例。
func (vm *VM) newNativeObject(className string, payload any) *Object {
	cls := vm.findClass(className)
	if cls == nil {
		cls = &Class{Name: className, Methods: map[string]*Method{}}
	}
	return &Object{Class: cls, Props: make(map[string]*Cell), Native: payload, vm: vm}
}

// networkAddr 规范化监听地址：空地址默认 127.0.0.1:8080。
func networkAddr(args []any, def string) string {
	if len(args) == 0 || args[0] == nil {
		return def
	}
	s := strings.TrimSpace(argStr(args, 0))
	if s == "" {
		return def
	}
	return s
}

// waitStop 阻塞等待 stopCh 关闭：期间释放 VM 锁，让其他协程/服务器 goroutine 运行。
// 返回前重新获取锁并恢复当前帧。
func (vm *VM) waitStop(stopCh <-chan struct{}) {
	saved := vm.saveFrame()
	<-stopCh
	vm.restoreFrame(saved)
}

// ServeHTTP 供 phpc serve 命令使用：先执行脚本顶层（定义函数/类），
// 然后创建 HttpServer 并挂上指定的 handler 函数名，最后阻塞运行。
// 返回进程退出码。
func (vm *VM) ServeHTTP(addr, handlerName string) int {
	// 先跑脚本顶层（通常只包含函数/类定义与 HttpServer 配置）
	code := vm.Run()
	if code != 0 {
		return code
	}
	// 检查 handler 是否存在
	low := strings.ToLower(handlerName)
	_, ok := vm.funcs[low]
	if !ok {
		fmt.Fprintln(vm.errOut, "phpc serve: 脚本中未定义函数 "+handlerName+"($req)")
		return 1
	}
	// 构造 HttpServer 对象并启动
	cls := vm.findClass("HttpServer")
	if cls == nil {
		fmt.Fprintln(vm.errOut, "phpc serve: HttpServer 内置类不可用")
		return 1
	}
	obj := vm.newObjectRaw(cls)
	st := &httpServerState{vm: vm, addr: addr, handler: &phpFuncRef{name: handlerName}, stopCh: make(chan struct{})}
	obj.Native = st
	vm.mu.Lock()
	if err := st.listenLocked(); err != nil {
		vm.mu.Unlock()
		fmt.Fprintln(vm.errOut, "phpc serve: 无法监听 "+addr+":", err)
		return 1
	}
	vm.mu.Unlock()
	fmt.Fprintf(vm.out, "phpc serve: listening on http://%s\n", st.actual)
	vm.mu.Lock()
	vm.waitStop(st.stopCh)
	vm.mu.Unlock()
	return 0
}

// phpFuncRef 表示对一个用户函数的引用（供服务器 handler 通过 callValue 调用）。
type phpFuncRef struct {
	name string
}

// newObjectRaw 直接创建一个内置类实例（不调用构造函数）。
func (vm *VM) newObjectRaw(c *Class) *Object {
	return &Object{Class: c, Props: make(map[string]*Cell), vm: vm}
}

// callPHPCallback 在给定的 PHP 可调用对象上执行一次调用（需已持有 vm.mu）。
// 返回 PHP 侧抛出的错误（*phpException 等）。用于服务器 goroutine 回调 PHP。
func (vm *VM) callPHPCallback(callee any, args ...any) (any, error) {
	vm.depth++
	defer func() { vm.depth-- }()
	return vm.callValue(callee, args)
}

// ---------- HTTP 服务器 ----------

// httpServerState 保存 HttpServer 对象的内部状态。
type httpServerState struct {
	vm      *VM
	addr    string             // 请求的监听地址（构造时传入）
	actual  string             // 实际监听地址（addr() 返回值）
	handler any                // PHP 回调：function(array $req) : string|array
	ln      net.Listener       // 监听器
	srv     *http.Server       // Go HTTP 服务器
	stopCh  chan struct{}      // stop() 时关闭，用于解除 start() 阻塞
	stopOnce sync.Once
	started bool // 是否已经 listen
	stopped bool

	// 生产化配置与统计
	timeout   time.Duration // handler 执行超时（0 表示不限）
	accessLog bool          // 是否输出访问日志
	stats     serverStats   // 运行统计

	// 多 VM（worker 池）配置：由 new HttpServer($addr, ["workers" => N]) 或 setWorkers(N) 设置
	workers int // >1 时 --workers 未指定 / run 模式下自动启用多 VM 池
	pool    *WorkerPool // 该服务器对应的 worker 池（多 VM 模式）
}

// httpResponse 是转译后的 PHP 返回值（在锁内构造，解锁后再写出）。
type httpResponse struct {
	status  int
	headers map[string]string
	body    string
}

// buildHTTPRequest 把 Go 的 http.Request 转成 PHP 关联数组：
// method / uri / path / query（数组）/ headers（小写键）/ body / remote。
func buildHTTPRequest(r *http.Request, body string) *value.Array {
	req := value.NewArray()
	req.Set("method", r.Method)
	req.Set("uri", r.RequestURI)
	req.Set("path", r.URL.Path)
	req.Set("body", body)
	req.Set("remote", r.RemoteAddr)

	// 解析查询字符串（?a=1&b=2 -> ['a' => '1', 'b' => '2']）
	query := value.NewArray()
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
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

	// 请求头（键统一小写）
	headers := value.NewArray()
	for k, vs := range r.Header {
		if len(vs) > 0 {
			headers.Set(strings.ToLower(k), vs[0])
		}
	}
	req.Set("headers", headers)
	return req
}

// coerceHTTPResponse 把 PHP 回调的返回值转成 httpResponse。
// 支持：字符串（200，text/html）、数组（status/headers/body 键）、nil/其他（200 空响应）。
// 必须在持有 vm.mu 时调用（ToString 对带 __toString 的对象会调用 PHP 方法）。
func coerceHTTPResponse(vm *VM, val any) httpResponse {
	resp := httpResponse{status: 200, headers: map[string]string{}}
	switch x := deref(val).(type) {
	case nil:
		return resp
	case string:
		resp.headers["Content-Type"] = "text/html; charset=utf-8"
		resp.body = x
		return resp
	case *value.Array:
		if v, ok := x.Get("status"); ok {
			resp.status = int(ToInt(deref(v)))
		}
		if v, ok := x.Get("body"); ok {
			resp.body = ToString(deref(v))
		} else if resp.status != 204 && resp.status != 304 {
			resp.body = "Array"
		}
		if v, ok := x.Get("headers"); ok {
			if h, ok := deref(v).(*value.Array); ok {
				for _, k := range h.Keys() {
					hv, _ := h.Get(k)
					resp.headers[ToString(k)] = ToString(deref(hv))
				}
			}
		}
		return resp
	default:
		resp.headers["Content-Type"] = "text/html; charset=utf-8"
		resp.body = ToString(deref(val))
		return resp
	}
}

// handleHTTPRequest 由 Go 的 http.Server 在独立 goroutine 中调用。
// 它读取请求体（不持锁），然后获取 vm.mu 调用 PHP 回调，最后写回响应。
// 每次请求有独立的执行超时（s.timeout，默认 30s），防止死循环卡死整个服务器。
func (s *httpServerState) handleHTTPRequest(w http.ResponseWriter, r *http.Request) {
	startTime := time.Now()
	s.stats.requests.Add(1)
	s.stats.active.Add(1)
	defer s.stats.active.Add(-1)
	// 防御 Go handler 内部 panic 导致整个进程退出
	defer func() {
		if rec := recover(); rec != nil {
			s.stats.errors.Add(1)
			s.vm.logf("PANIC in http handler %s %s: %v\n%s", r.Method, r.URL.Path, rec, debug.Stack())
			http.Error(w, "internal server error", http.StatusInternalServerError)
		}
	}()
	// 读取请求体（限制 64MB 防御超大请求）
	body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	req := buildHTTPRequest(r, string(body))

	vm := s.vm
	vm.mu.Lock()
	// 如果 handler 内部发生 Go panic（recover 在上面），这里保证 vm.mu 一定被释放，否则整个服务器会死锁
	unlocked := false
	defer func() {
		if !unlocked {
			vm.clearDeadline()
			vm.mu.Unlock()
		}
	}()
	handler := s.handler
	var resp httpResponse
	if handler == nil {
		s.stats.errors.Add(1)
		resp = httpResponse{status: 500, headers: map[string]string{"Content-Type": "text/plain; charset=utf-8"}, body: "HttpServer: no request handler registered"}
	} else {
		// 为本次 handler 设置执行超时（默认 30 秒，可用 setTimeout 覆盖）
		timeout := s.timeout
		if timeout <= 0 {
			timeout = defaultHandlerTimeout
		}
		vm.setDeadline(timeout)
		val, err := vm.callPHPCallback(handler, req)
		vm.clearDeadline()
		if err != nil {
			s.stats.errors.Add(1)
			resp = httpResponse{status: 500, headers: map[string]string{"Content-Type": "text/plain; charset=utf-8"}, body: "Internal Server Error: " + errText(err)}
			vm.logf("ERROR %s %s: %s", r.Method, r.URL.Path, errText(err))
		} else {
			resp = coerceHTTPResponse(vm, val)
		}
	}
	unlocked = true
	vm.mu.Unlock()

	// 写回响应（此时不持锁）
	for k, v := range resp.headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(resp.status)
	if resp.body != "" {
		_, _ = io.WriteString(w, resp.body)
	}
	// 访问日志（可选）
	if s.accessLog {
		vm.logAccess(r.RemoteAddr, r.Method, r.RequestURI, resp.status, len(resp.body), time.Since(startTime))
	}
}

// Shutdown 实现 serverHandle：优雅关闭（等待在途请求结束，最多 10 秒）。
// 由信号处理 goroutine 调用，不持有 vm.mu。
func (s *httpServerState) Shutdown() {
	s.stopOnce.Do(func() {
		s.stopped = true
		if s.srv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := s.srv.Shutdown(ctx); err != nil {
				_ = s.srv.Close()
			}
		} else if s.ln != nil {
			_ = s.ln.Close()
		}
		close(s.stopCh)
	})
}

// errText 从错误中提取可读文本（用于 HTTP 500 响应体）。
func errText(err error) string {
	if pe, ok := err.(*phpException); ok {
		if m, ok := pe.obj.Props["message"]; ok {
			return ToString(m.Val)
		}
		return pe.obj.Class.Name
	}
	return err.Error()
}

// listenLocked 绑定端口并启动 HTTP 服务（非阻塞）。需持有 vm.mu。
func (s *httpServerState) listenLocked() error {
	if s.stopped || s.started {
		return nil
	}
	// 多 VM 的 bootstrap 模式：
	//   - bootstrapListening=true （worker VM 顶层）：不监听，只记录 addr/handler，交由 WorkerPool 共享监听
	//   - bootstrapMode=true（第一遍探测脚本配置用，已废弃，保留兼容）：同上
	if s.vm.bootstrapListening || s.vm.bootstrapMode {
		s.started = true
		s.actual = s.addr
		s.vm.bootstrapServer = s
		return nil
	}
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	s.ln = ln
	s.actual = ln.Addr().String()
	s.started = true
	// 生产化超时（防止慢连接 / slowloris 攻击）：
	//   - ReadHeaderTimeout: 读请求头超时（Go 官方建议必填，防慢速攻击）
	//   - ReadTimeout / WriteTimeout: 读整个请求 / 写响应的超时
	//   - IdleTimeout: keep-alive 空闲连接保留时间
	//   - MaxHeaderBytes: 请求头上限 1MB（默认）
	s.srv = &http.Server{
		Handler:           http.HandlerFunc(s.handleHTTPRequest),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	// 注册到 VM，收到 SIGINT/SIGTERM 时统一优雅关闭
	s.vm.registerServer(s)
	go func(srv *http.Server, ln net.Listener) {
		// Serve 会阻塞直到监听器被关闭（stop() 中 srv.Close() / Shutdown()）
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			s.vm.logf("HttpServer serve error: %v", err)
		}
	}(s.srv, ln)
	return nil
}

// stopLocked 停止 HTTP 服务并解除 start() 阻塞。需持有 vm.mu。
//
// 语义为「优雅关闭」：停止接受新连接，等待在途请求（包括调用 stop() 的当前 handler
// 写完响应）完成后再真正关闭连接，最后才关闭 stopCh 让 start() 返回。
// 因为 stop() 可能在 handler 内被调用（此时持有 vm.mu，阻塞会死锁），
// 所以等待逻辑放在独立 goroutine 中执行。
func (s *httpServerState) stopLocked() {
	s.stopOnce.Do(func() {
		s.stopped = true
		if s.srv != nil {
			srv := s.srv
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				// Shutdown 会阻塞直到所有在途请求处理完毕（或超时）
				_ = srv.Shutdown(ctx)
				close(s.stopCh)
			}()
		} else {
			if s.ln != nil {
				_ = s.ln.Close()
			}
			close(s.stopCh)
		}
	})
}

// startPoolFor 为一个设置了 workers>1 的 HttpServer 创建 WorkerPool。
// 每个 worker VM 都重新执行一遍脚本顶层（bootstrapListening 模式），各自得到自己的 handler。
// 注意：当前 vm 顶层已经执行过（st.handler 属于当前 vm），所以当前 vm 直接作为 worker 0；
// 其余 worker 新建 VM 并 bootstrapListening 执行顶层。
// 端口冲突规避：当前 vm 还没 listen（start()/listen() 在轮询前先处理多 VM 分支），
// 所以共享监听器直接绑定 st.addr 即可。
func (vm *VM) startPoolFor(st *httpServerState) error {
	workers := st.workers
	pool := &WorkerPool{
		stopCh:    make(chan struct{}),
		timeout:   st.timeout,
		accessLog: st.accessLog,
		addr:      st.addr,
		vm:        vm,
	}
	if pool.timeout <= 0 {
		pool.timeout = defaultHandlerTimeout
	}
	pool.workers = append(pool.workers, &workerVM{vm: vm, handler: st.handler})
	vm.pool = pool
	// 其余 worker：新建 VM 并 bootstrapListening 执行顶层
	for i := 1; i < workers; i++ {
		m := New(vm.prog)
		m.bootstrapListening = true
		if code := m.Run(); code != 0 {
			return vm.throwNew("RuntimeException", "worker 初始化失败（退出码 "+fmt.Sprintf("%d", code)+"）")
		}
		handler := any(&phpFuncRef{name: "handleRequest"})
		if m.bootstrapServer != nil {
			handler = m.bootstrapServer.handler
		}
		m.pool = pool
		pool.workers = append(pool.workers, &workerVM{vm: m, handler: handler})
	}
	ln, err := net.Listen("tcp", st.addr)
	if err != nil {
		return vm.throwNew("RuntimeException", "HttpServer::start() failed: "+err.Error())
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
	st.pool = pool
	st.actual = pool.actual
	return nil
}

// registerHttpServerClass 注册内置类 HttpServer。
func (vm *VM) registerHttpServerClass() {
	c := &Class{Name: "HttpServer", Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, Builtin: true}

	// __construct(string $addr = "127.0.0.1:8080", array $options = [])
	// 支持 options: ["workers" => N] 声明多 VM worker 数（等效于 --workers N）
	c.Methods["__construct"] = &Method{Name: "__construct", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st := &httpServerState{vm: vm, addr: networkAddr(args, "127.0.0.1:8080"), stopCh: make(chan struct{}), workers: 1}
		if len(args) > 1 {
			if opts, ok := deref(args[1]).(*value.Array); ok {
				if w, ok := opts.Get("workers"); ok {
					if n := int(ToInt(deref(w))); n > 0 {
						st.workers = n
					}
				}
				if v, ok := opts.Get("timeout"); ok {
					if ms := ToInt(deref(v)); ms > 0 {
						st.timeout = time.Duration(ms) * time.Millisecond
					}
				}
				if v, ok := opts.Get("access_log"); ok {
					st.accessLog = ToBool(deref(v))
				}
			}
		}
		this.Native = st
		return nil, nil
	}}

	// onRequest(callable $handler): $this
	c.Methods["onrequest"] = &Method{Name: "onRequest", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*httpServerState)
		if !ok {
			return nil, vm.throwNew("Error", "HttpServer: invalid internal state")
		}
		if len(args) == 0 {
			return nil, vm.throwNew("ArgumentCountError", "HttpServer::onRequest() expects 1 argument")
		}
		st.handler = deref(args[0])
		return this, nil
	}}

	// listen(): $this —— 绑定并开始接收（不阻塞）
	// 若 new HttpServer($addr, ["workers" => N]) 且 N > 1，则在单 VM 的 start()/listen() 里
	// 自动把监听权交给 WorkerPool（N 个独立 VM 共享同一端口）。
	c.Methods["listen"] = &Method{Name: "listen", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*httpServerState)
		if !ok {
			return nil, vm.throwNew("Error", "HttpServer: invalid internal state")
		}
		// bootstrapListening 模式（worker VM 重放顶层）：只记录配置，然后立即终止顶层执行，
		// 避免 listen() 之后的代码在多个 worker 里被重复执行（如 echo / sleep / stop 等）。
		if vm.bootstrapListening {
			if err := st.listenLocked(); err != nil {
				return nil, vm.throwNew("RuntimeException", "HttpServer::listen() failed: "+err.Error())
			}
			return nil, &exitSignal{code: 0}
		}
		// 多 VM 模式且非 bootstrap：改走 WorkerPool（N 个 worker 共享监听）
		if st.workers > 1 && !vm.bootstrapMode && vm.pool == nil {
			if err := vm.startPoolFor(st); err != nil {
				return nil, err
			}
			return this, nil
		}
		if err := st.listenLocked(); err != nil {
			return nil, vm.throwNew("RuntimeException", "HttpServer::listen() failed: "+err.Error())
		}
		return this, nil
	}}

	// start(): void —— listen() 后阻塞直到 stop() 被调用（或脚本被终止）
	c.Methods["start"] = &Method{Name: "start", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*httpServerState)
		if !ok {
			return nil, vm.throwNew("Error", "HttpServer: invalid internal state")
		}
		// bootstrapListening 模式（worker VM 重放顶层）：记录配置后立即终止顶层执行
		if vm.bootstrapListening {
			if err := st.listenLocked(); err != nil {
				return nil, vm.throwNew("RuntimeException", "HttpServer::start() failed: "+err.Error())
			}
			return nil, &exitSignal{code: 0}
		}
		// 多 VM 模式：创建 worker 池并阻塞等待
		if st.workers > 1 && !vm.bootstrapMode && vm.pool == nil {
			if err := vm.startPoolFor(st); err != nil {
				return nil, err
			}
			vm.waitStop(st.pool.stopCh)
			return nil, nil
		}
		if err := st.listenLocked(); err != nil {
			return nil, vm.throwNew("RuntimeException", "HttpServer::start() failed: "+err.Error())
		}
		// bootstrap 模式（多 VM）：顶层执行时 start() 立即返回，由 WorkerPool 负责真正运行
		if vm.bootstrapMode {
			return nil, nil
		}
		vm.waitStop(st.stopCh)
		return nil, nil
	}}

	// stop(): void —— 单 VM 模式：停止本服务器；多 VM 池模式：停止整个池
	c.Methods["stop"] = &Method{Name: "stop", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if vm.pool != nil {
			vm.pool.Shutdown()
			return nil, nil
		}
		st, ok := this.Native.(*httpServerState)
		if !ok {
			return nil, nil
		}
		if st.pool != nil {
			st.pool.Shutdown()
			return nil, nil
		}
		st.stopLocked()
		return nil, nil
	}}

	// addr(): string —— 实际监听地址（如 127.0.0.1:8080）
	c.Methods["addr"] = &Method{Name: "addr", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*httpServerState)
		if !ok {
			return "", nil
		}
		if st.actual != "" {
			return st.actual, nil
		}
		return st.addr, nil
	}}

	// setTimeout(int $milliseconds): $this —— 设置 handler 执行超时（默认 30000ms；0 表示使用默认 30s）
	c.Methods["settimeout"] = &Method{Name: "setTimeout", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*httpServerState)
		if !ok {
			return this, nil
		}
		ms := argInt(args, 0)
		if ms <= 0 {
			st.timeout = 0
		} else {
			st.timeout = time.Duration(ms) * time.Millisecond
		}
		return this, nil
	}}
	// setAccessLog(bool $enabled = true): $this —— 开启/关闭访问日志（输出到 stderr）
	c.Methods["setaccesslog"] = &Method{Name: "setAccessLog", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*httpServerState)
		if !ok {
			return this, nil
		}
		st.accessLog = true
		if len(args) > 0 {
			st.accessLog = ToBool(deref(args[0]))
		}
		return this, nil
	}}
	// stats(): array —— 返回 ['requests' => int, 'errors' => int, 'active' => int]
	// 多 VM 池模式下返回整个池的聚合统计（含 workers 数量）。
	c.Methods["stats"] = &Method{Name: "stats", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if vm.pool != nil {
			return vm.pool.statsSnapshot(), nil
		}
		st, ok := this.Native.(*httpServerState)
		if !ok {
			return value.NewArray(), nil
		}
		if st.pool != nil {
			return st.pool.statsSnapshot(), nil
		}
		res := value.NewArray()
		res.Set("requests", st.stats.requests.Load())
		res.Set("errors", st.stats.errors.Load())
		res.Set("active", st.stats.active.Load())
		res.Set("workers", int64(1))
		return res, nil
	}}

	// setWorkers(int $n): $this —— 设置多 VM worker 数（需在 start()/listen() 之前调用）
	c.Methods["setworkers"] = &Method{Name: "setWorkers", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*httpServerState)
		if !ok {
			return this, nil
		}
		if n := int(argInt(args, 0)); n > 0 {
			st.workers = n
		}
		return this, nil
	}}

	// 静态快捷方法：HttpServer::serve($addr, $handler) { $s = new HttpServer($addr); $s->onRequest($handler); $s->start(); }
	c.Methods["serve"] = &Method{Name: "serve", Static: true, Native: func(vm *VM, this *Object, args []any) (any, error) {
		if len(args) < 2 {
			return nil, vm.throwNew("ArgumentCountError", "HttpServer::serve() expects 2 arguments")
		}
		obj, err := vm.newObject(vm.findClass("HttpServer"), []any{args[0]})
		if err != nil {
			return nil, err
		}
		if _, err := vm.callMethod(obj, "onRequest", []any{args[1]}); err != nil {
			return nil, err
		}
		return vm.callMethod(obj, "start", nil)
	}}

	vm.classes["httpserver"] = c
	vm.classOrder = append(vm.classOrder, c)
}

// ---------- TCP 服务器 + TcpConn ----------

// tcpConnState 保存 TcpConn 对象的内部状态。
type tcpConnState struct {
	conn   net.Conn
	br     *bufio.Reader
	closed bool
}

// tcpServerState 保存 TcpServer 对象的内部状态。
type tcpServerState struct {
	vm        *VM
	addr      string
	actual    string
	onConnect any // function(TcpConn $conn)
	onData    any // function(TcpConn $conn, string $data) —— 简化模式：自动按块读取并回调
	ln        net.Listener
	stopCh    chan struct{}
	stopOnce  sync.Once
	mu        sync.Mutex // 保护 conns（accept 循环与 stop 并发访问）
	conns     map[net.Conn]struct{}
	started   bool
	stopped   bool
}

// listenLocked 绑定端口并启动 accept 循环（非阻塞）。需持有 vm.mu。
func (s *tcpServerState) listenLocked() error {
	if s.stopped || s.started {
		return nil
	}
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	s.ln = ln
	s.actual = ln.Addr().String()
	s.started = true
	s.conns = make(map[net.Conn]struct{})
	s.vm.registerServer(s)
	go func(ln net.Listener) {
		defer s.vm.recoverGoroutine("tcp accept")
		for {
			conn, err := ln.Accept()
			if err != nil {
				return // 监听器关闭
			}
			s.mu.Lock()
			s.conns[conn] = struct{}{}
			s.mu.Unlock()
			go s.handleConn(conn)
		}
	}(ln)
	return nil
}

// handleConn 处理一个 TCP 连接（独立 goroutine）：获取 vm.mu 后调用 PHP 回调。
func (s *tcpServerState) handleConn(conn net.Conn) {
	// 捕获 panic（PHP 回调里的 VM 内部错误等），避免整个进程崩溃
	defer func() {
		if rec := recover(); rec != nil {
			s.vm.logf("PANIC in tcp handler: %v\n%s", rec, debug.Stack())
		}
		_ = conn.Close()
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
	}()
	cs := &tcpConnState{conn: conn, br: bufio.NewReader(conn)}
	connObj := s.vm.newNativeObject("TcpConn", cs)

	s.vm.mu.Lock()
	// 若回调触发 Go panic（下面的 recover 捕获），保证 vm.mu 一定释放
	unlocked := false
	defer func() {
		if !unlocked {
			s.vm.clearDeadline()
			s.vm.mu.Unlock()
		}
	}()
	onConnect := s.onConnect
	onData := s.onData
	// 为连接处理设置执行超时（防止死循环独占 VM 锁）
	s.vm.setDeadline(defaultHandlerTimeout)
	if onConnect != nil {
		// 交给 PHP 回调完全接管该连接（回调返回或抛异常后连接关闭）
		if _, err := s.vm.callPHPCallback(onConnect, connObj); err != nil {
			s.vm.logf("TcpServer handler error (%s): %s", conn.RemoteAddr(), errText(err))
		}
	} else if onData != nil {
		// 简化模式：按块读取，每次都回调 onData($conn, $data)，直到对端关闭
		for {
			data, err := cs.readBlock(s.vm, 65536)
			if err != nil || data == nil {
				break
			}
			s.vm.setDeadline(defaultHandlerTimeout)
			if _, e := s.vm.callPHPCallback(onData, connObj, data); e != nil {
				s.vm.logf("TcpServer onData error (%s): %s", conn.RemoteAddr(), errText(e))
				break
			}
		}
	}
	s.vm.clearDeadline()
	unlocked = true
	s.vm.mu.Unlock()
}

// Shutdown 实现 serverHandle：优雅关闭 TCP 服务器（关闭监听器与活动连接）。
func (s *tcpServerState) Shutdown() {
	s.stopOnce.Do(func() {
		s.stopped = true
		if s.ln != nil {
			_ = s.ln.Close()
		}
		s.mu.Lock()
		for c := range s.conns {
			_ = c.Close()
		}
		s.conns = map[net.Conn]struct{}{}
		s.mu.Unlock()
		close(s.stopCh)
	})
}

// readBlock 读取一块数据（最多 n 字节）；阻塞期间释放 VM 锁。
// 返回 (数据, nil)；遇到 EOF 或错误时返回 (nil, err)。
func (cs *tcpConnState) readBlock(vm *VM, n int) (any, error) {
	if cs.closed {
		return nil, io.EOF
	}
	buf := make([]byte, n)
	saved := vm.saveFrame()
	nr, err := cs.br.Read(buf)
	vm.restoreFrame(saved)
	if nr > 0 {
		return string(buf[:nr]), nil
	}
	if err != nil {
		return nil, err
	}
	return "", nil
}

// readLine 读取一行（到 \n 为止，返回内容去掉结尾的 \r\n）。阻塞期间释放 VM 锁。
func (cs *tcpConnState) readLine(vm *VM) (any, error) {
	if cs.closed {
		return nil, io.EOF
	}
	saved := vm.saveFrame()
	line, err := cs.br.ReadString('\n')
	vm.restoreFrame(saved)
	if err != nil && line == "" {
		return nil, err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// stopLocked 停止 TCP 服务器：关闭监听器与所有活动连接。需持有 vm.mu。
func (s *tcpServerState) stopLocked() {
	s.stopOnce.Do(func() {
		s.stopped = true
		if s.ln != nil {
			_ = s.ln.Close()
		}
		s.mu.Lock()
		for c := range s.conns {
			_ = c.Close()
		}
		s.conns = map[net.Conn]struct{}{}
		s.mu.Unlock()
		close(s.stopCh)
	})
}

// registerTcpServerClass 注册内置类 TcpServer 与 TcpConn。
func (vm *VM) registerTcpServerClass() {
	// ---- TcpServer ----
	c := &Class{Name: "TcpServer", Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, Builtin: true}

	c.Methods["__construct"] = &Method{Name: "__construct", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st := &tcpServerState{vm: vm, addr: networkAddr(args, "127.0.0.1:9000"), stopCh: make(chan struct{})}
		this.Native = st
		return nil, nil
	}}
	// onConnect(callable $handler): $this —— 每个连接调用一次 handler(TcpConn $conn)
	c.Methods["onconnect"] = &Method{Name: "onConnect", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*tcpServerState)
		if !ok {
			return nil, vm.throwNew("Error", "TcpServer: invalid internal state")
		}
		if len(args) == 0 {
			return nil, vm.throwNew("ArgumentCountError", "TcpServer::onConnect() expects 1 argument")
		}
		st.onConnect = deref(args[0])
		return this, nil
	}}
	// onData(callable $handler): $this —— 简化模式：每收到一块数据调用 handler(TcpConn $conn, string $data)
	c.Methods["ondata"] = &Method{Name: "onData", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*tcpServerState)
		if !ok {
			return nil, vm.throwNew("Error", "TcpServer: invalid internal state")
		}
		if len(args) == 0 {
			return nil, vm.throwNew("ArgumentCountError", "TcpServer::onData() expects 1 argument")
		}
		st.onData = deref(args[0])
		return this, nil
	}}
	c.Methods["listen"] = &Method{Name: "listen", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*tcpServerState)
		if !ok {
			return nil, vm.throwNew("Error", "TcpServer: invalid internal state")
		}
		if err := st.listenLocked(); err != nil {
			return nil, vm.throwNew("RuntimeException", "TcpServer::listen() failed: "+err.Error())
		}
		return this, nil
	}}
	c.Methods["start"] = &Method{Name: "start", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*tcpServerState)
		if !ok {
			return nil, vm.throwNew("Error", "TcpServer: invalid internal state")
		}
		if err := st.listenLocked(); err != nil {
			return nil, vm.throwNew("RuntimeException", "TcpServer::start() failed: "+err.Error())
		}
		vm.waitStop(st.stopCh)
		return nil, nil
	}}
	c.Methods["stop"] = &Method{Name: "stop", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*tcpServerState)
		if !ok {
			return nil, nil
		}
		st.stopLocked()
		return nil, nil
	}}
	c.Methods["addr"] = &Method{Name: "addr", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*tcpServerState)
		if !ok {
			return "", nil
		}
		if st.actual != "" {
			return st.actual, nil
		}
		return st.addr, nil
	}}
	// 静态快捷方法：TcpServer::serve($addr, $handler) —— 等价于 onConnect($handler) + start()
	c.Methods["serve"] = &Method{Name: "serve", Static: true, Native: func(vm *VM, this *Object, args []any) (any, error) {
		if len(args) < 2 {
			return nil, vm.throwNew("ArgumentCountError", "TcpServer::serve() expects 2 arguments")
		}
		obj, err := vm.newObject(vm.findClass("TcpServer"), []any{args[0]})
		if err != nil {
			return nil, err
		}
		if _, err := vm.callMethod(obj, "onConnect", []any{args[1]}); err != nil {
			return nil, err
		}
		return vm.callMethod(obj, "start", nil)
	}}
	vm.classes["tcpserver"] = c
	vm.classOrder = append(vm.classOrder, c)

	// ---- TcpConn ----
	cc := &Class{Name: "TcpConn", Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, Builtin: true}

	// read(int $n = 65536): string|null —— 读取至多 $n 字节；对端关闭返回 null
	cc.Methods["read"] = &Method{Name: "read", Native: func(vm *VM, this *Object, args []any) (any, error) {
		cs, ok := this.Native.(*tcpConnState)
		if !ok {
			return nil, nil
		}
		n := int(argInt(args, 0))
		if n <= 0 {
			n = 65536
		}
		data, err := cs.readBlock(vm, n)
		if err != nil {
			return nil, nil // EOF / 连接关闭 -> null
		}
		return data, nil
	}}
	// readLine(): string|null —— 读取一行（去掉结尾 \r\n）；对端关闭返回 null
	cc.Methods["readline"] = &Method{Name: "readLine", Native: func(vm *VM, this *Object, args []any) (any, error) {
		cs, ok := this.Native.(*tcpConnState)
		if !ok {
			return nil, nil
		}
		line, err := cs.readLine(vm)
		if err != nil {
			return nil, nil
		}
		return line, nil
	}}
	// write(string $data): int —— 写入数据，返回写入字节数
	cc.Methods["write"] = &Method{Name: "write", Native: func(vm *VM, this *Object, args []any) (any, error) {
		cs, ok := this.Native.(*tcpConnState)
		if !ok || cs.closed {
			return false, nil
		}
		data := argStr(args, 0)
		n, err := cs.conn.Write([]byte(data))
		if err != nil {
			cs.closed = true
			return false, nil
		}
		return int64(n), nil
	}}
	cc.Methods["close"] = &Method{Name: "close", Native: func(vm *VM, this *Object, args []any) (any, error) {
		cs, ok := this.Native.(*tcpConnState)
		if !ok {
			return nil, nil
		}
		cs.closed = true
		_ = cs.conn.Close()
		return nil, nil
	}}
	cc.Methods["remoteaddr"] = &Method{Name: "remoteAddr", Native: func(vm *VM, this *Object, args []any) (any, error) {
		cs, ok := this.Native.(*tcpConnState)
		if !ok {
			return "", nil
		}
		return cs.conn.RemoteAddr().String(), nil
	}}
	cc.Methods["isopen"] = &Method{Name: "isOpen", Native: func(vm *VM, this *Object, args []any) (any, error) {
		cs, ok := this.Native.(*tcpConnState)
		if !ok {
			return false, nil
		}
		return !cs.closed, nil
	}}
	vm.classes["tcpconn"] = cc
	vm.classOrder = append(vm.classOrder, cc)
}

// ---------- UDP 服务器 ----------

// udpServerState 保存 UdpServer 对象的内部状态。
type udpServerState struct {
	vm       *VM
	addr     string
	actual   string
	handler  any // function(string $data, string $addr)
	conn     net.PacketConn
	stopCh   chan struct{}
	stopOnce sync.Once
	started  bool
	stopped  bool
}

// listenLocked 绑定 UDP 端口并启动收包循环（非阻塞）。需持有 vm.mu。
func (s *udpServerState) listenLocked() error {
	if s.stopped || s.started {
		return nil
	}
	conn, err := net.ListenPacket("udp", s.addr)
	if err != nil {
		return err
	}
	s.conn = conn
	s.actual = conn.LocalAddr().String()
	s.started = true
	s.vm.registerServer(s)
	go func() {
		defer s.vm.recoverGoroutine("udp read loop")
		buf := make([]byte, 65535)
		for {
			n, peer, err := conn.ReadFrom(buf)
			if err != nil {
				return // 关闭
			}
			data := string(buf[:n])
			addr := peer.String()
			// 每个数据包一个 goroutine：获取 vm.mu 后调用 PHP 回调。
			// 回调里的 sendTo 会用同一个 conn 写回。
			go s.handlePacket(data, addr)
		}
	}()
	return nil
}

// handlePacket 处理一个 UDP 数据包（独立 goroutine，带 panic 保护与执行超时）。
func (s *udpServerState) handlePacket(data, addr string) {
	defer s.vm.recoverGoroutine("udp handler")
	s.vm.mu.Lock()
	defer s.vm.mu.Unlock()
	h := s.handler
	if h == nil {
		return
	}
	s.vm.setDeadline(defaultHandlerTimeout)
	_, err := s.vm.callPHPCallback(h, data, addr)
	s.vm.clearDeadline()
	if err != nil {
		// 忽略网络关闭导致的错误；其它错误记日志
		msg := errText(err)
		if !strings.Contains(msg, "use of closed") {
			s.vm.logf("UdpServer handler error: %s", msg)
		}
	}
}

// Shutdown 实现 serverHandle：关闭 UDP 套接字。
func (s *udpServerState) Shutdown() {
	s.stopOnce.Do(func() {
		s.stopped = true
		if s.conn != nil {
			_ = s.conn.Close()
		}
		close(s.stopCh)
	})
}

// stopLocked 停止 UDP 服务器。需持有 vm.mu。
func (s *udpServerState) stopLocked() {
	s.stopOnce.Do(func() {
		s.stopped = true
		if s.conn != nil {
			_ = s.conn.Close()
		}
		close(s.stopCh)
	})
}

// registerUdpServerClass 注册内置类 UdpServer。
func (vm *VM) registerUdpServerClass() {
	c := &Class{Name: "UdpServer", Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, Builtin: true}

	c.Methods["__construct"] = &Method{Name: "__construct", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st := &udpServerState{vm: vm, addr: networkAddr(args, "127.0.0.1:9001"), stopCh: make(chan struct{})}
		this.Native = st
		return nil, nil
	}}
	// onPacket(callable $handler): $this —— handler(string $data, string $addr)
	c.Methods["onpacket"] = &Method{Name: "onPacket", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*udpServerState)
		if !ok {
			return nil, vm.throwNew("Error", "UdpServer: invalid internal state")
		}
		if len(args) == 0 {
			return nil, vm.throwNew("ArgumentCountError", "UdpServer::onPacket() expects 1 argument")
		}
		st.handler = deref(args[0])
		return this, nil
	}}
	c.Methods["listen"] = &Method{Name: "listen", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*udpServerState)
		if !ok {
			return nil, vm.throwNew("Error", "UdpServer: invalid internal state")
		}
		if err := st.listenLocked(); err != nil {
			return nil, vm.throwNew("RuntimeException", "UdpServer::listen() failed: "+err.Error())
		}
		return this, nil
	}}
	c.Methods["start"] = &Method{Name: "start", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*udpServerState)
		if !ok {
			return nil, vm.throwNew("Error", "UdpServer: invalid internal state")
		}
		if err := st.listenLocked(); err != nil {
			return nil, vm.throwNew("RuntimeException", "UdpServer::start() failed: "+err.Error())
		}
		vm.waitStop(st.stopCh)
		return nil, nil
	}}
	c.Methods["stop"] = &Method{Name: "stop", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*udpServerState)
		if !ok {
			return nil, nil
		}
		st.stopLocked()
		return nil, nil
	}}
	c.Methods["addr"] = &Method{Name: "addr", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*udpServerState)
		if !ok {
			return "", nil
		}
		if st.actual != "" {
			return st.actual, nil
		}
		return st.addr, nil
	}}
	// sendTo(string $data, string $addr): int|false —— 向指定地址发送 UDP 数据包
	c.Methods["sendto"] = &Method{Name: "sendTo", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*udpServerState)
		if !ok || st.conn == nil {
			return false, nil
		}
		data := argStr(args, 0)
		addr := argStr(args, 1)
		raddr, err := net.ResolveUDPAddr("udp", addr)
		if err != nil {
			return false, nil
		}
		n, err := st.conn.WriteTo([]byte(data), raddr)
		if err != nil {
			return false, nil
		}
		return int64(n), nil
	}}
	// 静态快捷方法：UdpServer::serve($addr, $handler)
	c.Methods["serve"] = &Method{Name: "serve", Static: true, Native: func(vm *VM, this *Object, args []any) (any, error) {
		if len(args) < 2 {
			return nil, vm.throwNew("ArgumentCountError", "UdpServer::serve() expects 2 arguments")
		}
		obj, err := vm.newObject(vm.findClass("UdpServer"), []any{args[0]})
		if err != nil {
			return nil, err
		}
		if _, err := vm.callMethod(obj, "onPacket", []any{args[1]}); err != nil {
			return nil, err
		}
		return vm.callMethod(obj, "start", nil)
	}}
	vm.classes["udpserver"] = c
	vm.classOrder = append(vm.classOrder, c)
}
