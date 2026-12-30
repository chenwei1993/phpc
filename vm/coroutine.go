package vm

import (
	"runtime"
	"strings"
	"sync"
	"time"

	"phpc/bytecode"
	"phpc/value"
)

// Coroutine 是一个异步任务的执行实例（Go 协程 + VM 全局互斥锁）。
//
// 协程在独立的 goroutine 中运行虚拟机指令；VM 用一把互斥锁保证同一时刻
// 只有一个协程在执行字节码，在阻塞点（await / sleep / HTTP 等）释放锁，
// 让其他协程得以运行。
//
// 对外 API（全部是普通 PHP 语法 + 内置类 Coroutine 的静态方法）：
//
//	$h = Coroutine::run(function() use ($url) { return file_get_contents($url); });
//	$h = Coroutine::run('task', "A", 1);          // callable 可以是闭包/函数名/[$obj,'m']/[类,'m']
//	$r = Coroutine::await($h);                     // 等待一个，异常在此抛出
//	$rs = Coroutine::all([$h1, $h2]);              // 等全部，保序返回结果数组
//	$rs = Coroutine::allSettled([$h1, $h2]);       // 等全部，返回每项的 ok/error
//	$r = Coroutine::race([$h1, $h2]);              // 等最先完成的一个
//	$b = Coroutine::isDone($h);                    // 非阻塞查询是否完成
type Coroutine struct {
	done      chan struct{} // 协程完成时关闭
	started   chan struct{} // 协程已运行到第一个阻塞点（或已结束）时关闭
	startOnce sync.Once
	// 以下字段由协程写入，等待方在 <-done 之后读取（同步由 channel 保证）
	val any   // 返回值
	err error // 未捕获异常或运行时错误
	// 调试信息
	fnName string
}

// signalStarted 通知父协程：本协程已经运行起来（到达第一个阻塞点或已结束）。
func (c *Coroutine) signalStarted() {
	c.startOnce.Do(func() { close(c.started) })
}

// Done 判断协程是否已经完成（非阻塞）。
func (c *Coroutine) Done() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// Wait 等待协程完成并返回结果（可能返回异常）。
func (c *Coroutine) Wait() (any, error) {
	<-c.done
	return c.val, c.err
}

// startCoroutine 在 Go 协程中启动一个用户函数调用，立即返回 Coroutine 句柄。
func (vm *VM) startCoroutine(fn *bytecode.Function, funcIdx int32, args []any, this *Object, closure *Closure) *Coroutine {
	co := &Coroutine{
		done:    make(chan struct{}),
		started: make(chan struct{}),
		fnName:  fn.Name,
	}
	// 拷贝参数，避免调用方后续修改影响协程
	argCopy := make([]any, len(args))
	copy(argCopy, args)
	go func() {
		defer close(co.done)
		// 获取 VM 锁后执行（父协程在创建后释放锁等待本协程启动）
		vm.mu.Lock()
		defer vm.mu.Unlock()
		// 注意：runFrame 内部在阻塞点会临时释放 vm.mu，返回时重新获取
		vm.depth++
		defer func() { vm.depth-- }()
		f, err := vm.newFrame(fn, funcIdx, argCopy, this, closure)
		if err != nil {
			co.err = err
			co.signalStarted()
			return
		}
		f.co = co
		// 协程内的未捕获异常包装成 phpException 传给等待方
		val, err := vm.runFrame(f)
		// 协程结束（无论成功/异常）也要通知父协程
		co.signalStarted()
		if err != nil {
			co.err = toCoErr(err)
			return
		}
		co.val = val
	}()
	// 让出执行权：父协程释放锁，等待新协程运行到第一个阻塞点（或结束）后再继续。
	vm.mu.Unlock()
	<-co.started
	vm.mu.Lock()
	return co
}

// toCoErr 把 runFrame 返回的错误规范成协程错误（保留 phpException 原样）。
func toCoErr(err error) error {
	switch e := err.(type) {
	case *phpException:
		return e
	case *exitSignal:
		return e
	default:
		return err
	}
}

// startCallableCoroutine 在 Go 协程中执行一个 callable（闭包 / 函数名 / [对象, 方法] / 可调用对象），
// 立即返回 Coroutine 句柄。用于 Coroutine::run()。
func (vm *VM) startCallableCoroutine(callee any, args []any) *Coroutine {
	co := &Coroutine{
		done:    make(chan struct{}),
		started: make(chan struct{}),
		fnName:  "Coroutine::run",
	}
	// 拷贝参数
	argCopy := make([]any, len(args))
	copy(argCopy, args)
	go func() {
		defer close(co.done)
		vm.mu.Lock()
		defer vm.mu.Unlock()
		vm.depth++
		defer func() { vm.depth-- }()
		val, err := vm.callValueInCoroutine(callee, argCopy, co)
		co.signalStarted()
		if err != nil {
			co.err = toCoErr(err)
			return
		}
		co.val = val
	}()
	vm.mu.Unlock()
	<-co.started
	vm.mu.Lock()
	return co
}

// callValueInCoroutine 在协程 co 的上下文中调用一个 callable。
// 通过 vm.pendingCo 把协程记录到即将创建的帧上，使协程内的阻塞点
// （sleep / httpGet / 嵌套 await）能通过 vm.curFrame.co 找到当前协程。
func (vm *VM) callValueInCoroutine(callee any, args []any, co *Coroutine) (any, error) {
	callee = deref(callee)
	switch c := callee.(type) {
	case *Closure:
		// 设置一个占位帧记录 co，供 callUser 内部 runFrame 继承
		vm.pendingCo = co
		defer func() { vm.pendingCo = nil }()
		return vm.callUser(c.Fn, c.FuncIdx, args, c.This, c)
	case string:
		low := strings.ToLower(strings.TrimPrefix(c, "\\"))
		if idx, ok := vm.funcs[low]; ok {
			vm.pendingCo = co
			defer func() { vm.pendingCo = nil }()
			return vm.callUser(vm.prog.Functions[idx], idx, args, nil, nil)
		}
		if bf, ok := builtinFuncs[low]; ok {
			return bf(vm, args)
		}
		return nil, vm.throwNew("Error", "Call to undefined function "+c+"()")
	case *value.Array:
		if c.Len() == 2 {
			vals := c.Vals()
			target := deref(vals[0])
			mname := ToString(deref(vals[1]))
			switch t := target.(type) {
			case *Object:
				vm.pendingCo = co
				defer func() { vm.pendingCo = nil }()
				return vm.callMethod(t, mname, args)
			case string:
				vm.pendingCo = co
				defer func() { vm.pendingCo = nil }()
				return vm.callStaticByName(t, mname, args)
			}
		}
		return nil, vm.throwNew("Error", "Array callback must have exactly two elements")
	case *Object:
		if m := c.Class.lookupMethod("__invoke"); m != nil {
			vm.pendingCo = co
			defer func() { vm.pendingCo = nil }()
			return vm.callMethod(c, "__invoke", args)
		}
		return nil, vm.throwNew("Error", "Object of class "+c.Class.Name+" is not callable")
	}
	return nil, vm.throwNew("Error", "Value is not callable")
}

// yieldLock 在协程的阻塞点释放 VM 锁，让其他协程得以运行。
// 同时通知父协程：本协程已经运行起来（到达第一个阻塞点）。
// 调用方必须在阻塞操作完成后自行调用 vm.mu.Lock() 重新获取锁，
// 并通过 restoreFrame 恢复当前帧（因为阻塞期间其他协程会改写 vm.curFrame）。
func (vm *VM) yieldLock(f *Frame) {
	if f != nil && f.co != nil {
		f.co.signalStarted()
	}
	vm.mu.Unlock()
	// 让调度器有机会运行其他协程
	runtime.Gosched()
}

// saveFrame 保存当前帧并释放 VM 锁，用于阻塞操作前。
// 返回保存的帧，阻塞结束后应调用 vm.restoreFrame(saved) 恢复并重新加锁。
func (vm *VM) saveFrame() *Frame {
	f := vm.curFrame
	vm.yieldLock(f)
	return f
}

// restoreFrame 重新获取 VM 锁并恢复当前帧（阻塞操作结束后调用）。
func (vm *VM) restoreFrame(f *Frame) {
	vm.mu.Lock()
	vm.curFrame = f
}

// awaitValue 等待一个协程完成并返回结果（异常则抛出）。
// 等待期间释放 VM 锁，让其他协程得以运行。
func (vm *VM) awaitValue(v any, f *Frame) (any, error) {
	co := asCoroutine(v)
	if co == nil {
		// 非协程值（如普通函数返回值）：直接返回该值
		return deref(v), nil
	}
	if co.Done() {
		return co.val, co.err
	}
	// 通知父协程本协程已启动（可能已经在 await 之前运行过一段代码）
	if f != nil && f.co != nil {
		f.co.signalStarted()
	}
	// 释放锁并等待协程完成；等待结束后恢复当前帧
	vm.mu.Unlock()
	<-co.done
	vm.mu.Lock()
	vm.curFrame = f
	return co.val, co.err
}

// asCoroutine 把 PHP 侧的 Coroutine 句柄（*Object 且 Class 为 Coroutine）或内部 *Coroutine 转成 *Coroutine。
func asCoroutine(v any) *Coroutine {
	v = deref(v)
	if co, ok := v.(*Coroutine); ok {
		return co
	}
	if obj, ok := v.(*Object); ok {
		if co, ok := obj.Native.(*Coroutine); ok {
			return co
		}
	}
	return nil
}

// wrapCoroutine 把内部 *Coroutine 包装成 PHP 侧的 Coroutine 实例（*Object）。
func (vm *VM) wrapCoroutine(co *Coroutine) *Object {
	cls := vm.findClass("Coroutine")
	obj := &Object{Class: cls, Props: make(map[string]*Cell), Native: co, vm: vm}
	obj.Props["__co"] = &Cell{Val: co} // 调试/内部访问用
	return obj
}

// ---------- 内置类 Coroutine ----------

// registerCoroutineClass 注册内置类 Coroutine 及其静态方法。
func (vm *VM) registerCoroutineClass() {
	c := &Class{
		Name:        "Coroutine",
		Methods:     map[string]*Method{},
		StaticProps: map[string]*Cell{},
		Consts:      map[string]any{},
		Builtin:     true,
	}

	// Coroutine::run(callable $fn, ...$args): Coroutine
	// 在协程中执行 callable，立即返回句柄（不阻塞当前协程）。
	c.Methods["run"] = &Method{Name: "run", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if len(args) == 0 {
			return nil, vm.throwNew("ArgumentCountError", "Coroutine::run() expects at least 1 argument")
		}
		callee := deref(args[0])
		co := vm.startCallableCoroutine(callee, args[1:])
		return vm.wrapCoroutine(co), nil
	}}

	// Coroutine::await(Coroutine $handle, int $timeoutMs = 0): mixed
	// 等待句柄完成并返回结果；异常在此抛出。$timeoutMs > 0 时超时抛 RuntimeException。
	c.Methods["await"] = &Method{Name: "await", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if len(args) == 0 {
			return nil, vm.throwNew("ArgumentCountError", "Coroutine::await() expects at least 1 argument")
		}
		f := vm.curFrame
		co := asCoroutine(args[0])
		if co == nil {
			// 非协程值：原样返回
			return deref(args[0]), nil
		}
		if i := argInt(args, 1); i > 0 && !co.Done() {
			return vm.awaitWithTimeout(co, f, time.Duration(i)*time.Millisecond)
		}
		return vm.awaitValue(co, f)
	}}

	// Coroutine::isDone(Coroutine $handle): bool
	c.Methods["isdone"] = &Method{Name: "isDone", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if len(args) == 0 {
			return false, nil
		}
		co := asCoroutine(args[0])
		if co == nil {
			return true, nil
		}
		return co.Done(), nil
	}}

	// Coroutine::all(array $handles): array
	// 等待全部句柄完成，按输入顺序返回结果数组；任一失败则抛异常。
	c.Methods["all"] = &Method{Name: "all", Native: func(vm *VM, this *Object, args []any) (any, error) {
		arr, ok := deref(argAt(args, 0)).(*value.Array)
		if !ok {
			return nil, vm.throwNew("TypeError", "Coroutine::all() expects an array of coroutine handles")
		}
		f := vm.curFrame
		results := make([]any, arr.Len())
		for i, k := range arr.Keys() {
			v, _ := arr.Get(k)
			r, err := vm.awaitValue(v, f)
			if err != nil {
				return nil, asPhpError(err)
			}
			results[i] = r
		}
		res := value.NewArray()
		for _, r := range results {
			res.Append(r)
		}
		return res, nil
	}}

	// Coroutine::allSettled(array $handles): array
	// 等待全部句柄完成，返回每项 ['ok' => bool, 'value' => mixed, 'error' => string]；不会抛异常。
	c.Methods["allsettled"] = &Method{Name: "allSettled", Native: func(vm *VM, this *Object, args []any) (any, error) {
		arr, ok := deref(argAt(args, 0)).(*value.Array)
		if !ok {
			return nil, vm.throwNew("TypeError", "Coroutine::allSettled() expects an array of coroutine handles")
		}
		f := vm.curFrame
		res := value.NewArray()
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			item := value.NewArray()
			r, err := vm.awaitValue(v, f)
			if err != nil {
				item.Set("ok", false)
				item.Set("value", nil)
				item.Set("error", errMessage(err))
			} else {
				item.Set("ok", true)
				item.Set("value", r)
				item.Set("error", "")
			}
			res.Append(item)
		}
		return res, nil
	}}

	// Coroutine::race(array $handles): mixed
	// 等待最先完成的那个句柄，返回其结果（若它抛异常则抛出）。
	c.Methods["race"] = &Method{Name: "race", Native: func(vm *VM, this *Object, args []any) (any, error) {
		arr, ok := deref(argAt(args, 0)).(*value.Array)
		if !ok || arr.Len() == 0 {
			return nil, vm.throwNew("TypeError", "Coroutine::race() expects a non-empty array of coroutine handles")
		}
		f := vm.curFrame
		cos := make([]*Coroutine, 0, arr.Len())
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			if co := asCoroutine(v); co != nil {
				cos = append(cos, co)
			}
		}
		if len(cos) == 0 {
			return nil, vm.throwNew("TypeError", "Coroutine::race() expects at least one coroutine handle")
		}
		if len(cos) == 1 {
			return vm.awaitValue(cos[0], f)
		}
		first := make(chan *Coroutine, len(cos))
		for _, co := range cos {
			go func(co *Coroutine) {
				<-co.done
				select {
				case first <- co:
				default:
				}
			}(co)
		}
		vm.mu.Unlock()
		winner := <-first
		vm.mu.Lock()
		vm.curFrame = f
		return winner.val, winner.err
	}}

	vm.classes["coroutine"] = c
	vm.classOrder = append(vm.classOrder, c)
}

// argAt 安全获取第 i 个参数（不解引用）。
func argAt(args []any, i int) any {
	if i < len(args) {
		return args[i]
	}
	return nil
}

// awaitWithTimeout 带超时地等待协程完成。超时返回 RuntimeException。
func (vm *VM) awaitWithTimeout(co *Coroutine, f *Frame, timeout time.Duration) (any, error) {
	if f != nil && f.co != nil {
		f.co.signalStarted()
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	vm.mu.Unlock()
	select {
	case <-co.done:
		vm.mu.Lock()
		vm.curFrame = f
		return co.val, co.err
	case <-timer.C:
		vm.mu.Lock()
		vm.curFrame = f
		return nil, vm.throwNew("RuntimeException", "Coroutine::await() timed out after "+timeout.String())
	}
}

// asPhpError 把协程错误转为可向上抛出的错误（保留 phpException）。
func asPhpError(err error) error {
	if pe, ok := err.(*phpException); ok {
		return pe
	}
	return err
}

// errMessage 从错误中提取消息文本（用于 allSettled）。
func errMessage(err error) string {
	if pe, ok := err.(*phpException); ok {
		if m, ok := pe.obj.Props["message"]; ok {
			return ToString(m.Val)
		}
		return pe.obj.Class.Name
	}
	return err.Error()
}
