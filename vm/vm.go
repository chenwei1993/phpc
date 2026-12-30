// Package vm 是 PHP 子集字节码的虚拟机（Virtual Machine）。
// 它负责执行 compiler 生成的 bytecode.Program：值语义、对象模型、闭包、
// 异常处理、迭代器以及大量内置函数都在这里实现。
package vm

import (
	"bufio"
	"fmt"
	"io"
	"math/rand"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"phpc/bytecode"
	"phpc/value"
)

// Undefined 是“未定义”哨兵值：用于 isset / empty / ?? 的静默读取。
type Undefined struct{}

// Cell 是变量的存储单元。PHP 的引用（&$a）本质上是多个变量名共享同一个 Cell。
type Cell struct {
	Val any
}

// deref 如果值是 Cell 则取出其中的值。
func deref(v any) any {
	if c, ok := v.(*Cell); ok {
		return c.Val
	}
	return v
}

// Method 表示一个类方法（可以是字节码函数，也可以是内置原生方法）。
type Method struct {
	Name     string
	Fn       *bytecode.Function
	FuncIdx  int32
	Static   bool
	Abstract bool
	Native   func(vm *VM, this *Object, args []any) (any, error)
}

// Class 表示运行时的类（包括内置类与用户类）。
type Class struct {
	Name        string
	Parent      *Class
	Interfaces  []*Class
	Methods     map[string]*Method // 小写方法名 -> 方法
	Props       []bytecode.PropDef // 实例属性的默认值
	StaticProps map[string]*Cell
	Consts      map[string]any
	IsAbstract  bool
	IsInterface bool
	IsTrait     bool
	Builtin     bool
}

// lookupMethod 沿继承链查找方法（不区分大小写）。
func (c *Class) lookupMethod(name string) *Method {
	low := strings.ToLower(name)
	for cur := c; cur != nil; cur = cur.Parent {
		if m, ok := cur.Methods[low]; ok {
			return m
		}
	}
	return nil
}

// lookupConst 沿继承链查找类常量（含接口）。
func (c *Class) lookupConst(name string) (any, bool) {
	if strings.EqualFold(name, "class") {
		return c.Name, true
	}
	for cur := c; cur != nil; cur = cur.Parent {
		if v, ok := cur.Consts[name]; ok {
			return v, true
		}
		for _, iface := range cur.Interfaces {
			if v, ok := iface.lookupConst(name); ok {
				return v, true
			}
		}
	}
	return nil, false
}

// isSubclassOf 判断 c 是否是 target 的子类（或相同）。
func (c *Class) isSubclassOf(target *Class) bool {
	if target == nil {
		return false
	}
	for cur := c; cur != nil; cur = cur.Parent {
		if cur == target {
			return true
		}
	}
	return c.implementsInterface(target)
}

// implementsInterface 判断类是否实现了指定接口（递归检查父类与接口继承）。
func (c *Class) implementsInterface(target *Class) bool {
	for cur := c; cur != nil; cur = cur.Parent {
		for _, iface := range cur.Interfaces {
			if iface == target || iface.implementsInterface(target) {
				return true
			}
		}
	}
	return false
}

// Object 表示类实例。
type Object struct {
	Class *Class
	Props map[string]*Cell
	// Native 是 Go 侧原生对象（如 Coroutine 协程句柄）的负载，PHP 侧不可直接访问。
	Native any
	// vm 是创建该对象的虚拟机（用于 ToString 等无 VM 上下文场景下调用 __toString）。
	// 多 VM 并发时不依赖全局 activeVM，而是从对象自身找到所属 VM。
	vm *VM
}

// Closure 表示匿名函数值。
type Closure struct {
	Fn         *bytecode.Function
	FuncIdx    int32
	Captures   []*Cell
	This       *Object
	Class      *Class
	StaticVars map[string]*Cell
	Bound      bool
}

// Iter 是 foreach 的迭代器。
type Iter struct {
	arr        *value.Array
	keys       []any
	idx        int
	byRef      bool
	curCell    *Cell // 按引用遍历时，当前元素的变量单元
	curKey     any
	hasCur     bool
	sourceCell *Cell // 按引用遍历时，原数组所在的变量单元（用于写回）
}

// phpException 把 PHP 异常包装成 Go error，便于在 Go 调用栈中传播。
type phpException struct {
	obj *Object
}

func (e *phpException) Error() string { return "PHP exception" }

// exitSignal 表示脚本调用了 exit/die。
type exitSignal struct {
	code int
}

func (e *exitSignal) Error() string { return "exit" }

// handler 是一个 try 块在运行时的异常处理器。
type handler struct {
	catchPC    int
	finallyPC  int
	stackDepth int
	state      int // 0=try 体执行中 1=catch 体执行中 2=finally 体执行中
	pendingExc any // 待重新抛出的异常
	hasPending bool
	pendingRet bool
	pendingVal any
}

// Frame 是一个函数调用帧。
type Frame struct {
	fn        *bytecode.Function
	funcIdx   int32
	slots     []*Cell
	stack     []any
	handlers  []*handler
	this      *Object
	class     *Class
	closure   *Closure
	args      []any
	nameSlots map[string]int32 // 变量名 -> 槽位号（用于 $$x、$GLOBALS）
	co        *Coroutine       // 该帧所属的协程（主程序帧为 nil）
}

// VM 是虚拟机实例。
type VM struct {
	prog        *bytecode.Program
	globals     map[string]*Cell
	funcs       map[string]int32 // 小写函数名 -> 函数编号
	classes     map[string]*Class
	classOrder  []*Class
	staticStore map[string]*Cell              // 函数内 static 变量的存储
	funcStatic  map[int32]map[string]*Cell    // 闭包的静态变量
	consts      map[string]any                // 用户定义的常量
	out         io.Writer
	in          io.Reader
	errOut      io.Writer
	obStack     []*strings.Builder // 输出缓冲栈
	files       map[int]*os.File
	nextFd      int
	fileWriters map[int]*bufio.Writer
	fileReaders map[int]*bufio.Reader
	included    map[string]bool // include_once / require_once 记录
	rand        *rand.Rand
	now         time.Time
	tz          *time.Location
	depth       int
	maxDepth    int
	shutdownFns []*Closure
	curFrame    *Frame     // 当前正在执行的调用帧（用于 file_get_contents 等需要访问调用方变量的内置函数）
	mu          sync.Mutex // 保护字节码执行；协程在阻塞点（await/sleep/http）临时释放
	pendingCo   *Coroutine // 即将创建的帧所属的协程（由 Coroutine::run 启动的可调用对象使用）

	// 以下字段用于服务器生产化：执行超时（handler 防死循环）、日志、服务器注册与信号处理
	deadline    time.Time // 非零且 hasDeadline 为真时，字节码执行超过该时间返回超时错误
	hasDeadline bool
	logMu       sync.Mutex // 保护日志写入（并发 goroutine 共用一个 errOut）
	srvMu       sync.Mutex // 保护 servers 列表（信号处理 goroutine 与 VM 并发访问）
	servers     []serverHandle // 已启动的服务器，收到退出信号时统一优雅关闭
	signalOnce  sync.Once

	bootstrapMode      bool // 顶层执行时 HttpServer 不监听（只记录 addr/handler）
	bootstrapListening bool // 顶层执行时把监听地址交给 WorkerPool（多 VM 模式用）
	bootstrapServer    *httpServerState // bootstrap 模式下脚本创建的 HttpServer（记录 addr/handler）
	pool               *WorkerPool      // 所属的 worker 池（单 VM 模式为 nil）
}

// init 注入全局钩子：ToString 遇到带 __toString 的对象时调用其方法。
// 多 VM 并发时从对象自身携带的 vm 字段找到所属 VM（不依赖全局 activeVM）。
// 注意：ToString 通常在所属 VM 已持有 mu 的解释执行过程中被调用（如 echo 对象），
// 因此这里不能再加锁（Go 互斥锁不可重入）；值不跨 VM 传递，所以同一对象只会在自己的 VM 中使用。
func init() {
	toStringHook = func(o *Object) (string, bool) {
		if o == nil || o.Class == nil {
			return "", false
		}
		m := o.Class.lookupMethod("__toString")
		if m == nil {
			return "", false
		}
		target := o.vm
		if target == nil {
			target = activeVM.Load()
		}
		if target == nil {
			return "", false
		}
		r, err := target.invokeMethod(o, m, nil)
		if err != nil {
			return "", false
		}
		return ToString(r), true
	}
}

// activeVM 是单 VM CLI 场景下的当前虚拟机（多 VM 时用 Object.vm 定位，不依赖此变量）。
// 用 atomic.Pointer 避免多 VM 创建时的数据竞争。
var activeVM atomic.Pointer[VM]

// vmSeedCounter 用于区分同时创建的多个 VM 的随机数种子（避免多 worker 拿到相同种子）。
var vmSeedCounter atomic.Int64

// New 创建虚拟机并注册内置类、内置函数以及编译产物中的函数与类。
// 每个 VM 都拥有独立的 Program 切片副本（共享只读的 Function/Class 指针），
// 这样动态 include 向 Functions/Closures 追加时不会影响其他 VM（多 VM 并发安全）。
func New(prog *bytecode.Program) *VM {
	prog = cloneProgram(prog)
	vm := &VM{
		prog:        prog,
		globals:     make(map[string]*Cell),
		funcs:       make(map[string]int32),
		classes:     make(map[string]*Class),
		staticStore: make(map[string]*Cell),
		funcStatic:  make(map[int32]map[string]*Cell),
		consts:      make(map[string]any),
		out:         os.Stdout,
		in:          os.Stdin,
		errOut:      os.Stderr,
		files:       make(map[int]*os.File),
		fileWriters: make(map[int]*bufio.Writer),
		fileReaders: make(map[int]*bufio.Reader),
		included:    make(map[string]bool),
		rand:        rand.New(rand.NewSource(time.Now().UnixNano() + vmSeedCounter.Add(1)*7919)),
		now:         time.Now(),
		tz:          time.Local,
		maxDepth:    4096,
	}
	vm.registerBuiltinClasses()
	vm.registerCoroutineClass()
	vm.registerHttpServerClass()
	vm.registerTcpServerClass()
	vm.registerUdpServerClass()
	vm.registerPDOClasses()
	vm.registerRequestsClass()
	vm.registerProgram()
	vm.initSuperglobals()
	activeVM.Store(vm)
	return vm
}

// cloneProgram 复制 Program 的顶层切片（Functions/Classes/Closures），
// 使每个 VM 拥有独立的函数表，避免动态 include 追加时跨 VM 竞争。
func cloneProgram(p *bytecode.Program) *bytecode.Program {
	cp := *p
	cp.Functions = append([]*bytecode.Function(nil), p.Functions...)
	cp.Classes = append([]*bytecode.Class(nil), p.Classes...)
	cp.Closures = append([]bytecode.ClosureInfo(nil), p.Closures...)
	return &cp
}

// SetOutput 设置标准输出（用于测试时重定向）。
func (vm *VM) SetOutput(w io.Writer) { vm.out = w }

// SetInput 设置标准输入。
func (vm *VM) SetInput(r io.Reader) { vm.in = r }

// SetErrorOutput 设置标准错误输出。
func (vm *VM) SetErrorOutput(w io.Writer) { vm.errOut = w }

// SetArgs 设置命令行参数（$argv / $argc）。
func (vm *VM) SetArgs(args []string) {
	arr := value.NewArray()
	arr.Append("script")
	for _, a := range args {
		arr.Append(a)
	}
	vm.globals["argv"] = &Cell{Val: arr}
	vm.globals["argc"] = &Cell{Val: int64(len(args) + 1)}
}

// initSuperglobals 初始化超全局变量。
func (vm *VM) initSuperglobals() {
	vm.globals["_SERVER"] = &Cell{Val: value.NewArray()}
	vm.globals["_GET"] = &Cell{Val: value.NewArray()}
	vm.globals["_POST"] = &Cell{Val: value.NewArray()}
	vm.globals["_COOKIE"] = &Cell{Val: value.NewArray()}
	vm.globals["_FILES"] = &Cell{Val: value.NewArray()}
	vm.globals["_ENV"] = &Cell{Val: value.NewArray()}
	vm.globals["_REQUEST"] = &Cell{Val: value.NewArray()}
	if _, ok := vm.globals["argv"]; !ok {
		vm.globals["argv"] = &Cell{Val: value.NewArray()}
		vm.globals["argc"] = &Cell{Val: int64(1)}
	}
}

// registerProgram 注册编译产物中的类与函数。
func (vm *VM) registerProgram() {
	// 第一步：为所有类创建 Class 对象
	for _, bc := range vm.prog.Classes {
		if _, exists := vm.classes[strings.ToLower(bc.Name)]; exists {
			continue
		}
		c := &Class{
			Name:        bc.Name,
			Methods:     make(map[string]*Method),
			StaticProps: make(map[string]*Cell),
			Consts:      make(map[string]any),
			IsAbstract:  bc.IsAbstract,
			IsInterface: bc.IsInterface,
			IsTrait:     bc.IsTrait,
		}
		vm.classes[strings.ToLower(bc.Name)] = c
		vm.classOrder = append(vm.classOrder, c)
	}
	// 第二步：关联父类、接口、trait
	for _, bc := range vm.prog.Classes {
		c := vm.classes[strings.ToLower(bc.Name)]
		if bc.Parent != "" {
			if p, ok := vm.classes[strings.ToLower(bc.Parent)]; ok {
				c.Parent = p
			}
		}
		for _, in := range bc.Interfaces {
			if ic, ok := vm.classes[strings.ToLower(in)]; ok {
				c.Interfaces = append(c.Interfaces, ic)
			}
		}
		// trait：把 trait 的方法与属性复制进类
		for _, tn := range bc.Traits {
			if tr, ok := vm.classes[strings.ToLower(tn)]; ok && tr.IsTrait {
				for name, m := range tr.Methods {
					if _, exists := c.Methods[name]; !exists {
						c.Methods[name] = m
					}
				}
				c.Props = append(c.Props, tr.Props...)
			}
		}
	}
	// 第三步：注册方法、属性、常量
	for _, bc := range vm.prog.Classes {
		c := vm.classes[strings.ToLower(bc.Name)]
		for _, m := range bc.Methods {
			fnIdx := m.FuncIdx
			c.Methods[strings.ToLower(m.Name)] = &Method{
				Name:     m.Name,
				Fn:       vm.prog.Functions[fnIdx],
				FuncIdx:  fnIdx,
				Static:   m.Static,
				Abstract: m.Abstract,
			}
		}
		c.Props = append(c.Props, bc.Props...)
		for _, k := range bc.Consts {
			c.Consts[k.Name] = k.Val
		}
		// 静态属性：每个类有自己的存储；子类未重新声明时共享父类的
		for _, p := range bc.Props {
			if !p.Static {
				continue
			}
			var v any = nil
			if p.HasDefault {
				v = cloneVal(p.Default)
			}
			if c.Parent != nil {
				if parentCell, ok := c.Parent.StaticProps[p.Name]; ok {
					// 父类已声明同名静态属性：共享父类的存储单元（PHP 中继承的静态属性共享）
					c.StaticProps[p.Name] = parentCell
					continue
				}
			}
			c.StaticProps[p.Name] = &Cell{Val: v}
		}
	}
	// 函数名索引
	for i, fn := range vm.prog.Functions {
		if fn.Name != "" && !strings.HasPrefix(fn.Name, "{") && !strings.Contains(fn.Name, "::") {
			vm.funcs[strings.ToLower(fn.Name)] = int32(i)
		}
	}
}

// cloneVal 复制一个值：数组深拷贝，对象与闭包保持引用，Cell 取出内部值。
func cloneVal(v any) any {
	switch x := v.(type) {
	case *Cell:
		if x == nil {
			return nil
		}
		return cloneVal(x.Val)
	case *value.Array:
		return x.Clone()
	case *concatenationResult:
		// 值语义：复制一份片段切片（避免后续 .= 修改共享的底层数组）
		cp := make([]string, len(x.parts))
		copy(cp, x.parts)
		return &concatenationResult{parts: cp}
	case Undefined:
		return nil
	}
	return v
}

// globalCell 取得（或创建）全局变量单元。
func (vm *VM) globalCell(name string) *Cell {
	if c, ok := vm.globals[name]; ok {
		return c
	}
	c := &Cell{}
	vm.globals[name] = c
	return c
}

// Run 执行主程序，返回退出码。
func (vm *VM) Run() int {
	fn := vm.prog.Functions[vm.prog.Entry]
	// 主程序的局部变量直接绑定到全局变量单元（顶层代码即全局作用域）
	f, err := vm.newFrame(fn, vm.prog.Entry, nil, nil, nil)
	if err != nil {
		fmt.Fprintln(vm.errOut, "Fatal error:", err)
		return 255
	}
	// 主程序槽位与全局变量绑定
	for i, name := range fn.SlotNames {
		if name != "" {
			cell := vm.globalCell(name)
			f.slots[i] = cell
		}
	}
	vm.globals["GLOBALS"] = &Cell{Val: vm.globalsSnapshot()}
	// 主程序执行期间持有 VM 锁（协程通过 await 挂起时释放）
	vm.mu.Lock()
	_, err = vm.runFrame(f)
	vm.mu.Unlock()
	if err != nil {
		switch e := err.(type) {
		case *exitSignal:
			return e.code
		case *phpException:
			fmt.Fprintln(vm.errOut, vm.uncaughtMessage(e.obj))
			return 255
		default:
			fmt.Fprintln(vm.errOut, "Fatal error:", err.Error())
			return 255
		}
	}
	return 0
}

// globalsSnapshot 生成 $GLOBALS 的数组快照。
func (vm *VM) globalsSnapshot() *value.Array {
	arr := value.NewArray()
	for k, c := range vm.globals {
		if k == "GLOBALS" {
			continue
		}
		arr.Set(k, cloneVal(c.Val))
	}
	return arr
}

// uncaughtMessage 生成未捕获异常的报错文本。
func (vm *VM) uncaughtMessage(obj *Object) string {
	msg := "Fatal error: Uncaught " + obj.Class.Name
	if m, ok := obj.Props["message"]; ok {
		msg += ": " + ToString(m.Val)
	}
	if f, ok := obj.Props["file"]; ok {
		msg += " in " + ToString(f.Val)
	}
	if l, ok := obj.Props["line"]; ok {
		msg += ":" + ToString(l.Val)
	}
	msg += "\nStack trace:\n#0 {main}\n  thrown"
	return msg
}

// newFrame 为函数调用创建调用帧。
func (vm *VM) newFrame(fn *bytecode.Function, funcIdx int32, args []any, this *Object, closure *Closure) (*Frame, error) {
	f := &Frame{
		fn:      fn,
		funcIdx: funcIdx,
		slots:   make([]*Cell, fn.NumSlots),
		this:    this,
		closure: closure,
		args:    args,
	}
	for i := range f.slots {
		f.slots[i] = &Cell{}
	}
	// 建立变量名到槽位的索引（用于 $$var 等动态变量访问）。
	// 延迟创建：只有当函数体使用动态变量访问（$$var / $GLOBALS / 内置函数需要按名访问）时才需要；
	// 这里先检查 SlotNames 是否非空且确实需要（大多数函数只需要按槽位访问）。
	if funcNeedsNameSlots(fn) {
		f.nameSlots = make(map[string]int32, len(fn.SlotNames))
		for i, name := range fn.SlotNames {
			if name != "" {
				f.nameSlots[name] = int32(i)
			}
		}
	}
	// 类上下文
	if closure != nil && closure.Class != nil {
		f.class = closure.Class
	} else if fn.Class != "" {
		if c, ok := vm.classes[strings.ToLower(fn.Class)]; ok {
			f.class = c
		}
	}
	// 绑定 $this
	if this != nil && f.nameSlots != nil {
		if slot, ok := f.nameSlots["this"]; ok {
			f.slots[slot].Val = this
		}
	}
	// 绑定闭包捕获的变量
	if closure != nil {
		for i, c := range fn.Captures {
			if i < len(closure.Captures) && c.Inner < int32(len(f.slots)) {
				f.slots[c.Inner] = closure.Captures[i]
			}
		}
	}
	// 绑定参数
	argIdx := 0
	for i, p := range fn.Params {
		slot := f.slots[i]
		if p.Variadic {
			// 可变参数：收集剩余全部实参为数组
			rest := value.NewArray()
			for argIdx < len(args) {
				rest.Append(cloneArg(args[argIdx]))
				argIdx++
			}
			slot.Val = rest
			continue
		}
		if argIdx < len(args) {
			a := args[argIdx]
			argIdx++
			// 引用参数：调用方传入的是 Cell，直接共享单元
			if cell, ok := a.(*Cell); ok {
				f.slots[i] = cell
				continue
			}
			slot.Val = cloneArg(a)
			continue
		}
		// 没有实参：使用默认值
		if p.HasDefault && int(p.Default) < len(fn.Consts) {
			slot.Val = cloneVal(fn.Consts[p.Default])
		}
	}
	return f, nil
}

// funcNeedsNameSlots 判断函数是否需要建立“变量名 -> 槽位”的映射。
// 大多数函数只按槽位号访问变量，不需要映射；只有声明了 $this 槽位（类方法）
// 或存在特殊需求时才需要。这里为简单起见：当函数有类上下文或存在名字槽位时建立。
// 为性能优化：仅当存在动态变量访问相关需求（这里用保守判断：SlotNames 中含 "this" 或函数是主程序）时建立。
func funcNeedsNameSlots(fn *bytecode.Function) bool {
	if fn.IsMain {
		return true
	}
	// 仅当函数有类上下文（需要 $this 绑定）或存在捕获/动态访问变量时才需要。
	// 简化：没有 $this 槽位且非主程序 -> 不需要
	for _, name := range fn.SlotNames {
		if name == "this" {
			return true
		}
	}
	// 若函数体可能用到动态变量（名字槽位非空），仍然保守地按需建立——
	// 但为了性能，这里返回 false 让 nameSlots 保持 nil（动态访问时再惰性建立，见 ensureNameSlots）
	return false
}

// ensureNameSlots 惰性建立“变量名 -> 槽位”映射（当动态变量访问需要时调用）。
func (vm *VM) ensureNameSlots(f *Frame) {
	if f.nameSlots != nil {
		return
	}
	f.nameSlots = make(map[string]int32, len(f.fn.SlotNames))
	for i, name := range f.fn.SlotNames {
		if name != "" {
			f.nameSlots[name] = int32(i)
		}
	}
}

// cloneArg 实参按值传递时复制数组（保持 PHP 的值语义）。
func cloneArg(v any) any {
	switch x := v.(type) {
	case *Cell:
		return cloneVal(x.Val)
	case *value.Array:
		return x.Clone()
	case Undefined:
		return nil
	}
	return v
}

// callUser 调用一个用户函数（含方法、闭包）。
// 普通函数调用是同步的；异步执行通过 Coroutine::run() 启动。
func (vm *VM) callUser(fn *bytecode.Function, funcIdx int32, args []any, this *Object, closure *Closure) (any, error) {
	if vm.depth >= vm.maxDepth {
		return nil, fmt.Errorf("Maximum function nesting level reached")
	}
	vm.depth++
	defer func() { vm.depth-- }()
	f, err := vm.newFrame(fn, funcIdx, args, this, closure)
	if err != nil {
		return nil, err
	}
	// 若当前在协程中调用，把协程挂到帧上，便于阻塞点（sleep/httpGet）找到它：
	// 优先使用 pendingCo（协程的第一个帧），否则继承当前帧所属的协程（嵌套调用）
	if vm.pendingCo != nil {
		f.co = vm.pendingCo
		vm.pendingCo = nil
	} else if vm.curFrame != nil && vm.curFrame.co != nil {
		f.co = vm.curFrame.co
	}
	return vm.runFrame(f)
}

// resolveClass 解析类名（支持 self / static / parent）。
func (vm *VM) resolveClass(name string, f *Frame) (*Class, error) {
	low := strings.ToLower(name)
	switch low {
	case "self", "static":
		if f != nil && f.class != nil {
			return f.class, nil
		}
		return nil, fmt.Errorf("Cannot use %q when no class scope is active", name)
	case "parent":
		if f != nil && f.class != nil && f.class.Parent != nil {
			return f.class.Parent, nil
		}
		return nil, fmt.Errorf("Cannot use \"parent\" when current class scope has no parent")
	}
	if c, ok := vm.classes[low]; ok {
		return c, nil
	}
	return nil, fmt.Errorf("Class \"%s\" not found", name)
}

// findClass 按名字查找类（不报错）。
func (vm *VM) findClass(name string) *Class {
	return vm.classes[strings.ToLower(name)]
}

// newObject 创建一个类实例并初始化属性默认值。
func (vm *VM) newObject(c *Class, args []any) (*Object, error) {
	if c.IsInterface {
		return nil, vm.throwNew("Error", "Cannot instantiate interface "+c.Name)
	}
	if c.IsAbstract {
		return nil, vm.throwNew("Error", "Cannot instantiate abstract class "+c.Name)
	}
	obj := &Object{Class: c, Props: make(map[string]*Cell), vm: vm}
	// 按继承顺序初始化实例属性默认值
	var chain []*Class
	for cur := c; cur != nil; cur = cur.Parent {
		chain = append(chain, cur)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		for _, p := range chain[i].Props {
			if p.Static {
				continue
			}
			var v any = nil
			if p.HasDefault {
				v = cloneVal(p.Default)
			}
			obj.Props[p.Name] = &Cell{Val: v}
		}
	}
	// 调用构造函数
	if ctor := c.lookupMethod("__construct"); ctor != nil {
		if ctor.Native != nil {
			if _, err := ctor.Native(vm, obj, args); err != nil {
				return nil, err
			}
		} else {
			if _, err := vm.callUser(ctor.Fn, ctor.FuncIdx, args, obj, nil); err != nil {
				return nil, err
			}
		}
	}
	return obj, nil
}

// throwNew 创建一个 PHP 异常对象并返回为 phpException。
func (vm *VM) throwNew(className, message string) error {
	return &phpException{obj: vm.makeException(className, message, 0)}
}

// makeException 构造一个异常对象。
func (vm *VM) makeException(className, message string, code int64) *Object {
	c := vm.findClass(className)
	if c == nil {
		c = vm.findClass("Exception")
	}
	obj := &Object{Class: c, Props: make(map[string]*Cell), vm: vm}
	obj.Props["message"] = &Cell{Val: message}
	obj.Props["code"] = &Cell{Val: code}
	obj.Props["file"] = &Cell{Val: vm.prog.MainFile}
	obj.Props["line"] = &Cell{Val: int64(0)}
	obj.Props["previous"] = &Cell{Val: nil}
	return obj
}

// throwObj 把异常对象包装为 phpException。
func throwObj(obj *Object) error {
	return &phpException{obj: obj}
}

// callValue 调用一个“可调用值”（闭包、函数名字符串、[对象, 方法] 数组、带 __invoke 的对象）。
func (vm *VM) callValue(callee any, args []any) (any, error) {
	callee = deref(callee)
	switch c := callee.(type) {
	case *Closure:
		return vm.callUser(c.Fn, c.FuncIdx, args, c.This, c)
	case string:
		return vm.callByName(c, args)
	case *value.Array:
		// [对象或类名, 方法名]
		if c.Len() == 2 {
			vals := c.Vals()
			target := deref(vals[0])
			mname := ToString(deref(vals[1]))
			switch t := target.(type) {
			case *Object:
				return vm.callMethod(t, mname, args)
			case string:
				return vm.callStaticByName(t, mname, args)
			}
		}
		return nil, vm.throwNew("Error", "Array callback must have exactly two elements")
	case *Object:
		if m := c.Class.lookupMethod("__invoke"); m != nil {
			return vm.callMethod(c, "__invoke", args)
		}
		return nil, vm.throwNew("Error", "Object of class "+c.Class.Name+" is not callable")
	case *phpFuncRef:
		return vm.callByName(c.name, args)
	}
	return nil, vm.throwNew("Error", "Value is not callable")
}

// callByName 按名字调用用户函数或内置函数。
func (vm *VM) callByName(name string, args []any) (any, error) {
	low := strings.ToLower(strings.TrimPrefix(name, "\\"))
	if idx, ok := vm.funcs[low]; ok {
		fn := vm.prog.Functions[idx]
		return vm.callUser(fn, idx, args, nil, nil)
	}
	if bf, ok := builtinFuncs[low]; ok {
		return bf(vm, args)
	}
	// 内置函数可能不区分大小写，这里已统一小写
	return nil, vm.throwNew("Error", "Call to undefined function "+name+"()")
}

// callMethod 调用对象的方法（含魔术方法 __call）。
func (vm *VM) callMethod(obj *Object, name string, args []any) (any, error) {
	if obj == nil {
		return nil, vm.throwNew("Error", "Call to a member function "+name+"() on null")
	}
	m := obj.Class.lookupMethod(name)
	if m == nil {
		if magic := obj.Class.lookupMethod("__call"); magic != nil {
			argArr := value.NewArray()
			for _, a := range args {
				argArr.Append(cloneArg(a))
			}
			return vm.invokeMethod(obj, magic, []any{name, argArr})
		}
		return nil, vm.throwNew("Error", "Call to undefined method "+obj.Class.Name+"::"+name+"()")
	}
	return vm.invokeMethod(obj, m, args)
}

// invokeMethod 执行一个方法。
func (vm *VM) invokeMethod(obj *Object, m *Method, args []any) (any, error) {
	if m.Native != nil {
		return m.Native(vm, obj, args)
	}
	return vm.callUser(m.Fn, m.FuncIdx, args, obj, nil)
}

// callStaticByName 静态调用：Class::method()。
func (vm *VM) callStaticByName(className, method string, args []any) (any, error) {
	c := vm.findClass(className)
	if c == nil {
		return nil, vm.throwNew("Error", "Class \""+className+"\" not found")
	}
	return vm.callStaticClass(c, method, args)
}

// callStaticClass 在指定类上静态调用方法。
func (vm *VM) callStaticClass(c *Class, method string, args []any) (any, error) {
	m := c.lookupMethod(method)
	if m == nil {
		if magic := c.lookupMethod("__callStatic"); magic != nil {
			argArr := value.NewArray()
			for _, a := range args {
				argArr.Append(cloneArg(a))
			}
			return vm.callUser(magic.Fn, magic.FuncIdx, []any{method, argArr}, nil, nil)
		}
		return nil, vm.throwNew("Error", "Call to undefined method "+c.Name+"::"+method+"()")
	}
	if m.Native != nil {
		return m.Native(vm, nil, args)
	}
	// 非静态方法通过 Class::method() 调用时 $this 为 null
	return vm.callUser(m.Fn, m.FuncIdx, args, nil, nil)
}

// isInstanceOf 判断对象是否是某类的实例（含接口与继承）。
func (vm *VM) isInstanceOf(obj *Object, className string) bool {
	target := vm.findClass(className)
	if target == nil {
		return false
	}
	return obj.Class.isSubclassOf(target)
}

// callableArgs 把用户回调（Closure/字符串/数组）调用一次。
func (vm *VM) callableArgs(fn any, args ...any) (any, error) {
	return vm.callValue(fn, args)
}
