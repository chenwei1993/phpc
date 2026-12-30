package vm

import (
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// 本文件实现服务器生产化所需的公共能力：
//   - 执行超时：给 handler 设置 deadline，字节码每执行若干条指令检查一次，
//     超时后抛出 RuntimeException（防止死循环把整个单 VM 服务器卡死）
//   - 日志：带时间戳、并发安全，写到 vm.errOut（可通过访问日志开关控制）
//   - 信号处理：收到 SIGINT/SIGTERM 时优雅关闭所有已启动的服务器
//   - 统计：请求数/活跃数/错误数（HttpServer::stats() 返回）

// serverHandle 是所有内置服务器的公共接口，便于统一关闭。
type serverHandle interface {
	Shutdown()
}

// serverStats 记录一个 HTTP 服务器的运行时统计。
type serverStats struct {
	requests atomic.Int64 // 已处理请求总数
	errors   atomic.Int64 // 处理中发生错误（500/异常/超时）的数量
	active   atomic.Int64 // 当前正在处理的请求数
}

// ---------- 执行超时 ----------

// execTimeout 是 handler 执行的兜底超时（秒）。0 表示不限制。
// 全局默认 30 秒；可在处理前用 setDeadline 覆盖（每个请求各自的超时由 server 的 timeout 设置）。
const defaultHandlerTimeout = 30 * time.Second

// setDeadline 设置当前 handler 的执行截止时间（在持有 vm.mu 时调用）。
// 0 表示清除。
func (vm *VM) setDeadline(d time.Duration) {
	if d <= 0 {
		vm.hasDeadline = false
		return
	}
	vm.deadline = time.Now().Add(d)
	vm.hasDeadline = true
}

// clearDeadline 清除执行截止时间。
func (vm *VM) clearDeadline() {
	vm.hasDeadline = false
}

// checkDeadline 检查是否超时。由 runFrame 周期调用（每 4096 条指令）。
// 返回 nil 表示未超时；否则返回一个可被 catchErr / raise 流程处理的 PHP 异常。
func (vm *VM) checkDeadline() error {
	if !vm.hasDeadline || time.Now().Before(vm.deadline) {
		return nil
	}
	vm.hasDeadline = false
	return vm.throwNew("RuntimeException", "Execution timeout: handler exceeded time limit")
}

// ---------- 日志 ----------

// logf 并发安全地写一行带时间戳的日志到 vm.errOut（服务器以 stderr 输出日志，不污染响应）。
func (vm *VM) logf(format string, args ...any) {
	vm.logMu.Lock()
	defer vm.logMu.Unlock()
	ts := time.Now().Format("2006-01-02 15:04:05.000")
	fmt.Fprintf(vm.errOut, "[%s] %s\n", ts, fmt.Sprintf(format, args...))
}

// recoverGoroutine 在服务器 goroutine 中捕获 panic，记录堆栈并返回 true，避免进程崩溃。
func (vm *VM) recoverGoroutine(context string) {
	if rec := recover(); rec != nil {
		vm.logf("PANIC in %s: %v\n%s", context, rec, debug.Stack())
	}
}

// ---------- 信号处理与服务器注册 ----------

// registerServer 登记一个已启动的服务器；收到 SIGINT/SIGTERM 时统一优雅关闭。
func (vm *VM) registerServer(h serverHandle) {
	vm.srvMu.Lock()
	vm.servers = append(vm.servers, h)
	vm.srvMu.Unlock()
	vm.signalOnce.Do(vm.installSignalHandler)
}

// installSignalHandler 监听 SIGINT/SIGTERM，收到后优雅关闭所有服务器。
func (vm *VM) installSignalHandler() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		sig := <-ch
		vm.logf("received signal %v, shutting down servers...", sig)
		vm.srvMu.Lock()
		servers := append([]serverHandle(nil), vm.servers...)
		vm.srvMu.Unlock()
		for _, s := range servers {
			s.Shutdown()
		}
	}()
}

// logAccess 写一条访问日志（格式接近 Nginx combined）。
func (vm *VM) logAccess(remote, method, uri string, status int, bytes int, elapsed time.Duration) {
	vm.logf("%s %q %d %d %.2fms", remote, method+" "+uri, status, bytes, float64(elapsed.Microseconds())/1000)
}

// trimSpace 小工具（避免额外 import 冲突）。
func trimSpace(s string) string { return strings.TrimSpace(s) }
