// Package compiler 把 AST 编译为字节码（bytecode.Program）。
//
// 设计要点：
//   - 每个函数（包括主程序）拥有自己的常量池、槽位表与指令序列；
//   - 局部变量按作用域映射到帧槽位（slot），槽位在编译期分配；
//   - 控制流（if/while/for/foreach/switch/break/continue/try）全部翻译为跳转指令；
//   - 函数内声明的函数、类在编译期收集，程序启动时统一注册（支持前向调用）。
package compiler

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"phpc/ast"
	"phpc/bytecode"
	"phpc/value"
)

// Compiler 编译器状态。
type Compiler struct {
	prog      *bytecode.Program
	fileName  string
	funcStack []*funcState // 函数编译栈（当前正在编译的函数）
	loopStack []loopCtx    // 循环/switch 上下文（用于 break/continue）
	tryStack  []tryCtx     // try 上下文（用于 finally 中的 return/break/continue）
	globalVar map[string]int32 // 主程序中的变量名 -> 槽位（用于函数内 global 与顶层代码识别）
	// 类定义索引：类名 -> 已编译的类
	classes map[string]*bytecode.Class
	// 函数名 -> 函数编号（用于提前知道函数是否存在，支持前向调用）
	funcIndex map[string]int32
	// funcDecls 保存用户函数的 AST 声明（用于调用时判断哪些参数是按引用传递）
	funcDecls map[string]*ast.FuncDecl
}

// funcState 表示一个正在编译的函数的上下文。
type funcState struct {
	fn       *bytecode.Function
	// scopes 作用域栈：每个作用域是 变量名 -> 槽位号。
	// 同一个函数体内 PHP 只有函数级作用域，但为了支持块级重复声明与闭包捕获，这里用栈管理。
	scopes   []map[string]int32
	// curClass 当前所属类名（方法体或类内闭包）
	curClass string
	// inClosure 是否正在编译闭包
	isClosure bool
	// closureOuter 闭包外层变量名 -> 外层槽位号（用于自动捕获与 use 捕获）
	closureOuter map[string]int32
	// closureUse 显式 use 的变量名集合
	closureUse map[string]bool
	// selfSlot 闭包自身所在槽位（用于递归匿名函数 $fn = function() use (&$fn){}）
	// nextSlot 下一个可分配的槽位号
	nextSlot int32
	// staticVars 函数内静态变量：变量名 -> 常量池下标（保存名字用于静态表索引）
	staticVars map[string]int32
	// classCtx 当前类定义上下文（用于 $this 与 self::）
	// 函数体是否是方法（用于 $this 语义）
	isMethod bool
	// funcName 函数名（主程序为 "{main}"）
	funcName string
}

// loopCtx 描述一个循环或 switch，用于 break/continue 跳转回填。
type loopCtx struct {
	isSwitch     bool
	breakJumps   []int // 待回填的 break 跳转指令位置
	continueJumps []int // 待回填的 continue 跳转指令位置
	// continueTarget 为 -1 表示 continue 跳转到 continueJumps 回填位置（由外层循环决定）
	continueLabel int // 循环的 continue 目标指令（在解析完 body 后设置），-1 表示用回填
	// breakLabel 同理，-1 表示用回填
	breakLabel int
	// finallyDepth 进入该循环时的 try 深度，用于 break/continue 穿过 finally
	finallyDepth int
	// 是否在 switch 中（continue 在 switch 中等价于 break）
	loopDepth int
}

// tryCtx 描述一个 try 块，用于 finally 处理。
type tryCtx struct {
	// finallyJumps 记录需要在 finally 块之后跳转的指令（如 return 的值处理）
	hasFinally bool
	finallyPC  int
	// pendingValue 保存 return 值的栈位置约定：return 时把值压栈，finally 结束后 OpEndFinally 处理
	// return 跳转指令列表（在 finally 中会重新抛出或跳转）
	returnJumps []int
	// 是否正在编译 finally 块本身
	inFinally bool
}

// Compile 编译程序 AST，返回可序列化的字节码程序。
func Compile(prog *ast.Program, fileName string) (*bytecode.Program, error) {
	c := &Compiler{
		prog: &bytecode.Program{
			MainFile: fileName,
		},
		fileName:  fileName,
		globalVar: make(map[string]int32),
		classes:   make(map[string]*bytecode.Class),
		funcIndex: make(map[string]int32),
		funcDecls: make(map[string]*ast.FuncDecl),
	}
	// 先扫描顶层（含嵌套）的具名函数与类声明，预先注册，支持前向调用
	if err := c.predeclare(prog.Stmts); err != nil {
		return nil, err
	}
	// 编译主程序为 0 号函数（保证主程序编号为 0，预注册函数顺延）
	mainFn := &bytecode.Function{
		Name:     "{main}",
		IsMain:   true,
		Line:     1,
		FileName: fileName,
	}
	c.prog.Functions = append([]*bytecode.Function{mainFn}, c.prog.Functions...)
	// 函数编号整体后移 1
	for k, v := range c.funcIndex {
		c.funcIndex[k] = v + 1
	}
	c.prog.Entry = 0
	c.funcStack = append(c.funcStack, newFuncState(mainFn, "{main}"))
	if err := c.compileStmts(prog.Stmts); err != nil {
		return nil, err
	}
	c.emit(bytecode.OpNil)
	c.emit(bytecode.OpReturn)
	// 保存主程序变量槽位信息
	mainFn.NumSlots = int(c.cur().nextSlot)
	mainFn.SlotNames = buildSlotNames(c.cur())
	return c.prog, nil
}

// newFuncState 创建一个新的函数编译上下文。
func newFuncState(fn *bytecode.Function, name string) *funcState {
	return &funcState{
		fn:           fn,
		scopes:       []map[string]int32{make(map[string]int32)},
		funcName:     name,
		staticVars:   make(map[string]int32),
		closureOuter: make(map[string]int32),
		closureUse:   make(map[string]bool),
	}
}

// buildSlotNames 根据作用域映射生成 槽位号 -> 变量名 的数组。
func buildSlotNames(fs *funcState) []string {
	names := make([]string, fs.nextSlot)
	for _, sc := range fs.scopes {
		for name, slot := range sc {
			if int(slot) < len(names) {
				names[slot] = name
			}
		}
	}
	return names
}

// cur 返回当前正在编译的函数上下文。
func (c *Compiler) cur() *funcState { return c.funcStack[len(c.funcStack)-1] }

// enclosing 返回指定层数之上的函数上下文（0 表示当前函数，1 表示外层函数）。
func (c *Compiler) enclosing(up int) *funcState {
	i := len(c.funcStack) - 1 - up
	if i < 0 {
		return nil
	}
	return c.funcStack[i]
}

// outerLookup 在指定函数上下文中查找变量名对应的槽位。
func outerLookup(fs *funcState, name string) (int32, bool) {
	if fs == nil {
		return 0, false
	}
	for i := len(fs.scopes) - 1; i >= 0; i-- {
		if slot, ok := fs.scopes[i][name]; ok {
			return slot, true
		}
	}
	return 0, false
}

// emit 追加一条指令（A/B/C 默认 0），返回其位置。
func (c *Compiler) emit(op bytecode.Op, args ...int) int {
	fs := c.cur()
	var a, b, cc int
	if len(args) > 0 {
		a = args[0]
	}
	if len(args) > 1 {
		b = args[1]
	}
	if len(args) > 2 {
		cc = args[2]
	}
	line := int32(0)
	if len(fs.fn.Code) > 0 {
		line = fs.fn.Code[len(fs.fn.Code)-1].Line
	}
	fs.fn.Code = append(fs.fn.Code, bytecode.Instr{Op: op, A: int32(a), B: int32(b), C: int32(cc), Line: line})
	return len(fs.fn.Code) - 1
}

// emitLine 追加一条带行号的指令。
func (c *Compiler) emitLine(line int, op bytecode.Op, a, b, cc int) int {
	fs := c.cur()
	fs.fn.Code = append(fs.fn.Code, bytecode.Instr{Op: op, A: int32(a), B: int32(b), C: int32(cc), Line: int32(line)})
	return len(fs.fn.Code) - 1
}

// patch 回填跳转指令的目标地址（A 字段）。
func (c *Compiler) patch(pos, target int) {
	c.cur().fn.Code[pos].A = int32(target)
}

// here 返回下一条指令的位置。
func (c *Compiler) here() int { return len(c.cur().fn.Code) }

// addConst 向当前函数常量池添加常量，返回下标（相同值会复用）。
func (c *Compiler) addConst(v any) int {
	fs := c.cur()
	// 简单去重：按类型和值比较
	for i, existing := range fs.fn.Consts {
		if constEqual(existing, v) {
			return i
		}
	}
	fs.fn.Consts = append(fs.fn.Consts, v)
	return len(fs.fn.Consts) - 1
}

// constEqual 比较两个常量是否相同（用于常量池去重）。
func constEqual(a, b any) bool {
	switch av := a.(type) {
	case int64:
		bv, ok := b.(int64)
		return ok && av == bv
	case float64:
		bv, ok := b.(float64)
		return ok && av == bv
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case nil:
		return b == nil
	}
	return false
}

// ---------- 作用域与变量 ----------

// pushScope 进入一个新的块级作用域（变量仍然在函数级可见，这里只是便于闭包捕获分析）。
func (c *Compiler) pushScope() {
	fs := c.cur()
	fs.scopes = append(fs.scopes, make(map[string]int32))
}

// popScope 退出块级作用域，把其中声明的变量合并到外层（PHP 只有函数级作用域）。
func (c *Compiler) popScope() {
	fs := c.cur()
	top := fs.scopes[len(fs.scopes)-1]
	fs.scopes = fs.scopes[:len(fs.scopes)-1]
	if len(fs.scopes) == 0 {
		fs.scopes = append(fs.scopes, top)
		return
	}
	outer := fs.scopes[len(fs.scopes)-1]
	for name, slot := range top {
		if _, exists := outer[name]; !exists {
			outer[name] = slot
		}
	}
}

// lookupVar 在当前函数作用域中查找变量名对应的槽位。
func (c *Compiler) lookupVar(name string) (int32, bool) {
	fs := c.cur()
	for i := len(fs.scopes) - 1; i >= 0; i-- {
		if slot, ok := fs.scopes[i][name]; ok {
			return slot, true
		}
	}
	return 0, false
}

// allocSlot 为变量名分配新槽位。
func (c *Compiler) allocSlot(name string) int32 {
	fs := c.cur()
	slot := fs.nextSlot
	fs.nextSlot++
	fs.scopes[len(fs.scopes)-1][name] = slot
	return slot
}

// resolveVar 解析变量名到槽位，必要时创建。
// 注意：闭包使用独立的槽位表（参数与 use 捕获的变量由 compileClosure 预先分配），
// 所以这里不跨越函数边界查找外层变量——闭包中未声明的变量会作为局部槽位创建。
func (c *Compiler) resolveVar(name string) int32 {
	if slot, ok := c.lookupVar(name); ok {
		return slot
	}
	return c.allocSlot(name)
}

// ---------- 预声明：函数与类 ----------

// predeclare 扫描语句，预先注册具名函数与类（编译期只登记编号/占位）。
func (c *Compiler) predeclare(stmts []ast.Stmt) error {
	for _, st := range stmts {
		switch s := st.(type) {
		case *ast.FuncDecl:
			if _, exists := c.funcIndex[strings.ToLower(s.Name)]; !exists {
				fn := &bytecode.Function{Name: s.Name, FileName: c.fileName, Line: int32(s.Line)}
				c.prog.Functions = append(c.prog.Functions, fn)
				c.funcIndex[strings.ToLower(s.Name)] = int32(len(c.prog.Functions) - 1)
			}
			if _, exists := c.funcDecls[strings.ToLower(s.Name)]; !exists {
				c.funcDecls[strings.ToLower(s.Name)] = s
			}
		case *ast.ClassDecl:
			if _, exists := c.classes[s.Name]; !exists {
				cls := &bytecode.Class{Name: s.Name, Parent: s.Parent, FileName: c.fileName}
				c.classes[s.Name] = cls
				c.prog.Classes = append(c.prog.Classes, cls)
			}
		case *ast.IfStmt:
			if err := c.predeclare([]ast.Stmt{s.Then}); err != nil {
				return err
			}
			for _, e := range s.ElseIfs {
				if err := c.predeclare([]ast.Stmt{e.Body}); err != nil {
					return err
				}
			}
			if s.Else != nil {
				if err := c.predeclare([]ast.Stmt{s.Else}); err != nil {
					return err
				}
			}
		case *ast.BlockStmt:
			if err := c.predeclare(s.Stmts); err != nil {
				return err
			}
		case *ast.NamespaceStmt:
			if err := c.predeclare(s.Stmts); err != nil {
				return err
			}
		case *ast.WhileStmt:
			if err := c.predeclare([]ast.Stmt{s.Body}); err != nil {
				return err
			}
		case *ast.DoWhileStmt:
			if err := c.predeclare([]ast.Stmt{s.Body}); err != nil {
				return err
			}
		case *ast.ForStmt:
			if err := c.predeclare([]ast.Stmt{s.Body}); err != nil {
				return err
			}
		case *ast.ForeachStmt:
			if err := c.predeclare([]ast.Stmt{s.Body}); err != nil {
				return err
			}
		case *ast.TryStmt:
			if err := c.predeclare(s.Body); err != nil {
				return err
			}
			for _, cc := range s.Catches {
				if err := c.predeclare(cc.Body); err != nil {
					return err
				}
			}
			if err := c.predeclare(s.Finally); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---------- 语句编译 ----------

// compileStmts 编译语句列表。
func (c *Compiler) compileStmts(stmts []ast.Stmt) error {
	for _, st := range stmts {
		if err := c.compileStmt(st); err != nil {
			return err
		}
	}
	return nil
}

// compileStmt 编译单条语句。
func (c *Compiler) compileStmt(st ast.Stmt) error {
	switch s := st.(type) {
	case *ast.ExprStmt:
		return c.compileExprStmt(s)
	case *ast.EchoStmt:
		return c.compileEcho(s)
	case *ast.BlockStmt:
		c.pushScope()
		err := c.compileStmts(s.Stmts)
		c.popScope()
		return err
	case *ast.IfStmt:
		return c.compileIf(s)
	case *ast.WhileStmt:
		return c.compileWhile(s)
	case *ast.DoWhileStmt:
		return c.compileDoWhile(s)
	case *ast.ForStmt:
		return c.compileFor(s)
	case *ast.ForeachStmt:
		return c.compileForeach(s)
	case *ast.SwitchStmt:
		return c.compileSwitch(s)
	case *ast.BreakStmt:
		return c.compileBreakContinue(s.Level, true)
	case *ast.ContinueStmt:
		return c.compileBreakContinue(s.Level, false)
	case *ast.ReturnStmt:
		return c.compileReturn(s)
	case *ast.FuncDecl:
		return c.compileFuncDecl(s)
	case *ast.ClassDecl:
		return c.compileClassDecl(s)
	case *ast.GlobalStmt:
		return c.compileGlobal(s)
	case *ast.StaticStmt:
		return c.compileStaticStmt(s)
	case *ast.UnsetStmt:
		return c.compileUnset(s)
	case *ast.ConstStmt:
		return c.compileConstStmt(s)
	case *ast.ThrowStmt:
		return c.compileThrowStmt(s)
	case *ast.TryStmt:
		return c.compileTry(s)
	case *ast.NamespaceStmt:
		return c.compileStmts(s.Stmts)
	case *ast.UseStmt:
		return nil // 忽略
	}
	return fmt.Errorf("第 %d 行：不支持的语句类型 %T", st.Pos(), st)
}

// compileExprStmt 编译表达式语句（结果丢弃）。
func (c *Compiler) compileExprStmt(s *ast.ExprStmt) error {
	// 特殊处理：解构赋值 list($a, $b) = $arr 或 [$a, $b] = $arr
	if as, ok := s.X.(*ast.AssignExpr); ok && as.Op == "=" {
		if le, ok := as.Target.(*ast.ListExpr); ok {
			if err := c.compileListAssign(le, as.Value); err != nil {
				return err
			}
			c.emit(bytecode.OpPop)
			return nil
		}
		if al, ok := as.Target.(*ast.ArrayLit); ok {
			if err := c.compileArrayDestruct(al, as.Value); err != nil {
				return err
			}
			c.emit(bytecode.OpPop)
			return nil
		}
	}
	if err := c.compileExpr(s.X); err != nil {
		return err
	}
	c.emit(bytecode.OpPop)
	return nil
}

// compileListAssign 编译解构赋值：list($a, $b) = $arr。
// 注意：赋值表达式的结果就是右侧数组，因此数组保留在栈上作为表达式结果。
func (c *Compiler) compileListAssign(le *ast.ListExpr, value ast.Expr) error {
	// 先求值右侧数组
	if err := c.compileExpr(value); err != nil {
		return err
	}
	// 逐项按下标取出并赋值
	for i, item := range le.Items {
		if item == nil {
			continue
		}
		c.emit(bytecode.OpDup)
		c.emit(bytecode.OpConst, c.addConst(int64(i)), 0, 0)
		c.emit(bytecode.OpIndexGetQuiet)
		if err := c.assignTo(item); err != nil {
			return err
		}
	}
	return nil
}

// compileArrayDestruct 编译数组字面量形式的解构赋值：[$a, "k" => $b] = $arr。
func (c *Compiler) compileArrayDestruct(al *ast.ArrayLit, value ast.Expr) error {
	if err := c.compileExpr(value); err != nil {
		return err
	}
	for i, item := range al.Items {
		if item.Value == nil {
			continue
		}
		c.emit(bytecode.OpDup)
		if item.Key != nil {
			if err := c.compileExpr(item.Key); err != nil {
				return err
			}
		} else {
			c.emit(bytecode.OpConst, c.addConst(int64(i)), 0, 0)
		}
		c.emit(bytecode.OpIndexGetQuiet)
		if err := c.assignTo(item.Value); err != nil {
			return err
		}
	}
	return nil
}

// compileEcho 编译 echo 语句。
func (c *Compiler) compileEcho(s *ast.EchoStmt) error {
	for _, e := range s.Exprs {
		if err := c.compileExpr(e); err != nil {
			return err
		}
		c.emit(bytecode.OpEcho)
	}
	return nil
}

// compileIf 编译 if / elseif / else。
func (c *Compiler) compileIf(s *ast.IfStmt) error {
	var endJumps []int
	// 条件为假时跳到下一个分支
	if err := c.compileExpr(s.Cond); err != nil {
		return err
	}
	jFalse := c.emit(bytecode.OpJmpIfFalse, 0, 0, 0)
	if err := c.compileStmt(s.Then); err != nil {
		return err
	}
	endJumps = append(endJumps, c.emit(bytecode.OpJmp, 0, 0, 0))
	c.patch(jFalse, c.here())
	// elseif 链
	for _, ei := range s.ElseIfs {
		if err := c.compileExpr(ei.Cond); err != nil {
			return err
		}
		jf := c.emit(bytecode.OpJmpIfFalse, 0, 0, 0)
		if err := c.compileStmt(ei.Body); err != nil {
			return err
		}
		endJumps = append(endJumps, c.emit(bytecode.OpJmp, 0, 0, 0))
		c.patch(jf, c.here())
	}
	// else 分支
	if s.Else != nil {
		if err := c.compileStmt(s.Else); err != nil {
			return err
		}
	}
	end := c.here()
	for _, j := range endJumps {
		c.patch(j, end)
	}
	return nil
}

// pushLoop 进入一个循环/switch 上下文。
func (c *Compiler) pushLoop(isSwitch bool) {
	c.loopStack = append(c.loopStack, loopCtx{isSwitch: isSwitch, finallyDepth: len(c.tryStack)})
}

// popLoop 退出循环上下文，回填 break/continue 跳转，返回该上下文。
func (c *Compiler) popLoop(breakTarget, continueTarget int) loopCtx {
	ctx := c.loopStack[len(c.loopStack)-1]
	c.loopStack = c.loopStack[:len(c.loopStack)-1]
	for _, j := range ctx.breakJumps {
		c.patch(j, breakTarget)
	}
	for _, j := range ctx.continueJumps {
		c.patch(j, continueTarget)
	}
	return ctx
}

// compileWhile 编译 while 循环。
func (c *Compiler) compileWhile(s *ast.WhileStmt) error {
	start := c.here()
	if err := c.compileExpr(s.Cond); err != nil {
		return err
	}
	jFalse := c.emit(bytecode.OpJmpIfFalse, 0, 0, 0)
	c.pushLoop(false)
	if err := c.compileStmt(s.Body); err != nil {
		return err
	}
	c.emit(bytecode.OpJmp, start, 0, 0)
	end := c.here()
	c.patch(jFalse, end)
	c.popLoop(end, start)
	return nil
}

// compileDoWhile 编译 do ... while 循环。
func (c *Compiler) compileDoWhile(s *ast.DoWhileStmt) error {
	start := c.here()
	c.pushLoop(false)
	if err := c.compileStmt(s.Body); err != nil {
		return err
	}
	condPos := c.here()
	if err := c.compileExpr(s.Cond); err != nil {
		return err
	}
	c.emit(bytecode.OpJmpIfTrue, start, 0, 0)
	end := c.here()
	c.popLoop(end, condPos)
	return nil
}

// compileFor 编译 for 循环。
func (c *Compiler) compileFor(s *ast.ForStmt) error {
	c.pushScope()
	// 初始化
	for _, e := range s.Init {
		if err := c.compileExpr(e); err != nil {
			return err
		}
		c.emit(bytecode.OpPop)
	}
	condPos := c.here()
	var jFalse int = -1
	if len(s.Cond) > 0 {
		// 多个条件用逗号分隔时，最后一个作为条件
		for i, e := range s.Cond {
			if err := c.compileExpr(e); err != nil {
				return err
			}
			if i < len(s.Cond)-1 {
				c.emit(bytecode.OpPop)
			}
		}
		jFalse = c.emit(bytecode.OpJmpIfFalse, 0, 0, 0)
	}
	c.pushLoop(false)
	if err := c.compileStmt(s.Body); err != nil {
		return err
	}
	// 步进
	stepPos := c.here()
	for _, e := range s.Step {
		if err := c.compileExpr(e); err != nil {
			return err
		}
		c.emit(bytecode.OpPop)
	}
	c.emit(bytecode.OpJmp, condPos, 0, 0)
	end := c.here()
	if jFalse >= 0 {
		c.patch(jFalse, end)
	}
	c.popLoop(end, stepPos)
	c.popScope()
	return nil
}

// compileForeach 编译 foreach 循环。
func (c *Compiler) compileForeach(s *ast.ForeachStmt) error {
	// 对数组表达式求值。按引用遍历且源是变量时，压入变量单元以支持写回（PHP 的深层写时复制语义用克隆模拟）
	if s.ByRef {
		if ve, ok := s.Subject.(*ast.VarExpr); ok {
			slot := c.resolveVar(ve.Name)
			c.emit(bytecode.OpRefLoad, int(slot), 0, 0)
			// 直接遍历克隆后的数组副本：PHP 中 foreach ($arr as &$v) 会作用于 $arr 的副本（写时分离）
			c.emit(bytecode.OpIterInit, 1, 0, 0)
		} else {
			if err := c.compileExpr(s.Subject); err != nil {
				return err
			}
			c.emit(bytecode.OpIterInit, 1, 0, 0)
		}
	} else {
		if err := c.compileExpr(s.Subject); err != nil {
			return err
		}
		c.emit(bytecode.OpIterInit, 0, 0, 0)
	}
	c.pushLoop(false)
	loopStart := c.here()
	// 检查是否还有元素：[iter] -> [iter, bool]
	c.emit(bytecode.OpIterValid)
	jDone := c.emit(bytecode.OpJmpIfFalse, 0, 0, 0)
	// 取键：OpIterKey 压入键但保留迭代器；OpStore 会弹出键并压回（赋值表达式结果），需弹出
	if s.KeyVar != "" {
		c.emit(bytecode.OpIterKey) // [iter, key]
		c.emit(bytecode.OpStore, int(c.resolveVar(s.KeyVar)), 0, 0)
		c.emit(bytecode.OpPop)
	}
	// 取值：OpIterVal 压入值但保留迭代器；随后赋值或绑定引用
	c.emit(bytecode.OpIterVal) // [iter, val]
	if s.ByRef {
		// 按引用遍历：值是一个变量单元引用，绑定到值变量
		c.emit(bytecode.OpBindRef, int(c.resolveVar(s.ValVar)), 0, 0)
	} else {
		c.emit(bytecode.OpStore, int(c.resolveVar(s.ValVar)), 0, 0)
		c.emit(bytecode.OpPop)
	}
	// 循环体
	if err := c.compileStmt(s.Body); err != nil {
		return err
	}
	// continue 目标：迭代下一个
	nextPos := c.here()
	c.emit(bytecode.OpIterNext)
	c.emit(bytecode.OpJmp, loopStart, 0, 0)
	end := c.here()
	c.patch(jDone, end)
	c.emit(bytecode.OpIterClose)
	c.popLoop(end, nextPos)
	return nil
}

// compileSwitch 编译 switch 语句。
func (c *Compiler) compileSwitch(s *ast.SwitchStmt) error {
	// 计算 subject，保存在栈上贯穿整个 switch
	if err := c.compileExpr(s.Subject); err != nil {
		return err
	}
	c.pushLoop(true)
	// 记录每个 case 的跳转位置（比较失败时跳到下一个判断）
	var caseJumps []int     // 匹配成功时跳转到 case 体的位置
	var defaultIdx = -1     // default 分支下标
	var fallthroughJumps []int // 上一个 case 体结束后跳转到下一个 case 体的位置
	// 逐个生成比较代码
	for i, cs := range s.Cases {
		if cs.Cond == nil {
			defaultIdx = i
			caseJumps = append(caseJumps, -1)
			continue
		}
		// 复制栈顶 subject，与 case 值比较
		c.emit(bytecode.OpDup)
		if err := c.compileExpr(cs.Cond); err != nil {
			return err
		}
		c.emit(bytecode.OpIdentical)
		j := c.emit(bytecode.OpJmpIfTrue, 0, 0, 0)
		caseJumps = append(caseJumps, j)
	}
	// 所有 case 都不匹配：跳转到 default 或结束
	if defaultIdx >= 0 {
		c.emit(bytecode.OpPop) // 弹出 subject
		jDef := c.emit(bytecode.OpJmp, 0, 0, 0)
		caseJumps[defaultIdx] = jDef
	} else {
		c.emit(bytecode.OpPop)
		// 跳到 switch 末尾
		jm := c.emit(bytecode.OpJmp, 0, 0, 0)
		caseJumps = append(caseJumps, jm)
	}
	// 生成 case 体，每个 case 体开头是前面比较的跳转目标
	// 匹配成功时 subject 仍在栈上，需要在进入 case 体前弹出
	// 为了让跳转目标一致，把“弹出 subject”放在每个 case 体开头
	var bodyJumps []int // 匹配跳转需要指向 body 开头
	_ = bodyJumps
	// 先为每个 case 体记录入口位置
	var entries []int
	for i, cs := range s.Cases {
		entries = append(entries, c.here())
		if caseJumps[i] >= 0 && s.Cases[i].Cond != nil {
			// 匹配成功跳转：subject 在栈上
			c.patch(caseJumps[i], c.here())
		}
		// 弹出 subject（匹配成功路径）；default 跳转已弹出
		if cs.Cond != nil {
			c.emit(bytecode.OpPop)
		}
		if err := c.compileStmts(cs.Stmts); err != nil {
			return err
		}
	}
	// default 跳转目标（已在比较结束后弹出 subject）
	if defaultIdx >= 0 {
		c.patch(caseJumps[defaultIdx], entries[defaultIdx])
	}
	// 无 default 时，未匹配跳转指向末尾
	if defaultIdx < 0 && len(caseJumps) > 0 {
		c.patch(caseJumps[len(caseJumps)-1], c.here())
	}
	end := c.here()
	c.popLoop(end, end) // switch 中 continue 等价于 break
	_ = fallthroughJumps
	return nil
}

// compileBreakContinue 编译 break / continue（支持层级参数）。
func (c *Compiler) compileBreakContinue(level int, isBreak bool) error {
	if level < 1 {
		level = 1
	}
	// 找到对应层级的循环上下文
	idx := len(c.loopStack) - 1
	for i := 0; i < level-1; i++ {
		if idx <= 0 {
			return fmt.Errorf("break/continue 层级超出嵌套深度")
		}
		idx--
	}
	// switch 中的 continue 等价于 break
	if !isBreak && c.loopStack[idx].isSwitch {
		isBreak = true
	}
	// 如果跨越了 try/finally，需要特殊处理：简单起见这里直接跳转（finally 会被跳过），
	// 对于带 finally 的循环，生成内联的 finally 执行比较复杂，这里给出明确错误。
	if c.loopStack[idx].finallyDepth != len(c.tryStack) {
		// 简化处理：允许跳出，但 finally 不会执行——为保持语义正确，报错提示
		// （如果 try 没有 finally 则无影响）
		hasFinally := false
		for _, tc := range c.tryStack[c.loopStack[idx].finallyDepth:] {
			if tc.hasFinally {
				hasFinally = true
			}
		}
		if hasFinally {
			return fmt.Errorf("暂不支持在带 finally 的 try 块内使用 break/continue 跳出")
		}
	}
	pos := c.emit(bytecode.OpJmp, 0, 0, 0)
	if isBreak {
		c.loopStack[idx].breakJumps = append(c.loopStack[idx].breakJumps, pos)
	} else {
		c.loopStack[idx].continueJumps = append(c.loopStack[idx].continueJumps, pos)
	}
	return nil
}

// compileReturn 编译 return 语句。
func (c *Compiler) compileReturn(s *ast.ReturnStmt) error {
	if s.X != nil {
		if err := c.compileExpr(s.X); err != nil {
			return err
		}
	} else {
		c.emit(bytecode.OpNil)
	}
	// 如果当前在 try 块内且有 finally，需要先执行 finally
	if len(c.tryStack) > 0 {
		tc := c.tryStack[len(c.tryStack)-1]
		if tc.hasFinally && !tc.inFinally {
			// 把返回值存在栈上，跳到 finally 块；finally 结束后通过 OpEndFinally 返回
			// 这里用简单方案：记录一个待返回跳转，finally 结束后由 OpEndFinally 检查。
			// 但 finally 可能有多个出口（正常结束 / return / break），这里简化为：
			// 直接跳转到 finally 块开始，由 OpEndFinally 在 finally 结束后执行返回。
			j := c.emit(bytecode.OpJmp, tc.finallyPC, 0, 0)
			// 返回值在栈上，finally 块执行时会保留它（finally 内表达式都会平衡栈）
			_ = j
			return nil
		}
	}
	c.emit(bytecode.OpReturn)
	return nil
}

// compileFuncDecl 编译具名函数定义（函数体在编译期已预注册，这里填充实现）。
func (c *Compiler) compileFuncDecl(s *ast.FuncDecl) error {
	// 顶层或嵌套的函数定义：查找预注册的函数编号
	key := strings.ToLower(s.Name)
	idx, ok := c.funcIndex[key]
	if !ok {
		// 嵌套在运行期才可达的声明（如条件内声明）
		fn := &bytecode.Function{Name: s.Name, FileName: c.fileName, Line: int32(s.Line)}
		c.prog.Functions = append(c.prog.Functions, fn)
		idx = int32(len(c.prog.Functions) - 1)
		c.funcIndex[key] = idx
	}
	if c.prog.Functions[idx].IsMain {
		return nil
	}
	// 已编译过（重复声明）则跳过
	if c.prog.Functions[idx].NumSlots > 0 || len(c.prog.Functions[idx].Code) > 0 {
		return nil
	}
	return c.compileFunctionBody(c.prog.Functions[idx], s, "", false)
}

// compileFunctionBody 编译函数体到指定的 Function 结构。
func (c *Compiler) compileFunctionBody(fn *bytecode.Function, decl *ast.FuncDecl, className string, isClosure bool) error {
	fn.IsClosure = isClosure
	fn.Class = className
	fn.Line = int32(decl.Line)
	fn.FileName = c.fileName
	fs := newFuncState(fn, decl.Name)
	fs.isClosure = isClosure
	fs.curClass = className
	fs.isMethod = decl.IsMethod
	// 参数：分配槽位并记录参数信息
	for _, p := range decl.Params {
		slot := fs.nextSlot
		fs.nextSlot++
		fs.scopes[0][p.Name] = slot
		param := bytecode.Param{Name: p.Name, ByRef: p.ByRef, Variadic: p.Variadic}
		if p.Default != nil {
			// 默认值在函数编译上下文中的常量池求值
			param.HasDefault = true
			param.Default = -1 // 占位，稍后填充
		}
		fn.Params = append(fn.Params, param)
	}
	// 类方法：隐式 $this 槽位（0 号槽位固定为 $this，由虚拟机传入）
	if className != "" && decl.IsMethod {
		// $this 使用专门的槽位名，由虚拟机在调用时填充
		slot := fs.nextSlot
		fs.nextSlot++
		fs.scopes[0]["this"] = slot
		fs.isMethod = true
	}
	// 参数默认值需要在函数上下文中编译（先入栈）
	c.funcStack = append(c.funcStack, fs)
	// 编译参数默认值表达式为常量（要求是字面量或常量表达式）
	for i, p := range decl.Params {
		if p.Default != nil {
			v, err := c.evalConstExpr(p.Default)
			if err != nil {
				// 默认值不是常量表达式：退化为运行时默认（这里报错更安全）
				c.funcStack = c.funcStack[:len(c.funcStack)-1]
				return fmt.Errorf("第 %d 行：参数 $%s 的默认值必须是常量表达式: %v", decl.Line, p.Name, err)
			}
			fn.Params[i].Default = int32(c.addConst(v))
		}
	}
	if isClosure {
		// 闭包体由调用方（compileClosure）负责设置捕获与编译
		c.funcStack = c.funcStack[:len(c.funcStack)-1]
		return nil
	}
	// 构造函数提升参数：在函数体开头注入 $this->prop = $param
	for _, pn := range decl.PromotedProps {
		// $this 槽位
		thisSlot, ok := fs.scopes[0]["this"]
		if !ok {
			continue
		}
		c.emit(bytecode.OpLoad, int(thisSlot), 0, 0)
		paramSlot, ok := fs.scopes[0][pn]
		if !ok {
			continue
		}
		c.emit(bytecode.OpLoad, int(paramSlot), 0, 0)
		c.emit(bytecode.OpPropSet, c.addConst(pn), 0, 0)
		c.emit(bytecode.OpPop)
	}
	if err := c.compileStmts(decl.Body); err != nil {
		c.funcStack = c.funcStack[:len(c.funcStack)-1]
		return err
	}
	// 隐式 return null
	c.emit(bytecode.OpNil)
	c.emit(bytecode.OpReturn)
	fn.NumSlots = int(fs.nextSlot)
	fn.SlotNames = buildSlotNames(fs)
	c.funcStack = c.funcStack[:len(c.funcStack)-1]
	return nil
}

// compileClassDecl 编译类定义（方法体、属性默认值、常量）。
func (c *Compiler) compileClassDecl(s *ast.ClassDecl) error {
	cls, ok := c.classes[s.Name]
	if !ok {
		cls = &bytecode.Class{Name: s.Name, FileName: c.fileName}
		c.classes[s.Name] = cls
		c.prog.Classes = append(c.prog.Classes, cls)
	}
	cls.Parent = s.Parent
	cls.Interfaces = s.Implements
	cls.Traits = s.Traits
	cls.IsAbstract = s.IsAbstract && len(s.Traits) == 0 && !strings.HasPrefix(s.Name, "__trait__")
	cls.IsInterface = s.IsInterface
	cls.IsTrait = !s.IsInterface && s.IsAbstract && !strings.Contains(s.Name, "") && false
	// 判断是否是 trait：解析器用 IsAbstract 标记 trait，这里通过一个额外约定区分：
	// trait 由 parseTraitDecl 设置，Name 无特殊标记，但 IsInterface 为 false 且被解析为 trait 时
	// 编译器无法直接区分 abstract class 与 trait，因此解析器给 trait 名字加上标记。
	if strings.HasPrefix(s.Name, "trait:") {
		cls.Name = strings.TrimPrefix(s.Name, "trait:")
		cls.IsTrait = true
	}
	// 属性定义
	for _, p := range s.Props {
		pd := bytecode.PropDef{Name: p.Name, Static: p.Static}
		if p.Default != nil {
			v, err := c.evalConstExpr(p.Default)
			if err != nil {
				return fmt.Errorf("第 %d 行：属性 $%s 的默认值必须是常量表达式: %v", s.Line, p.Name, err)
			}
			pd.HasDefault = true
			pd.Default = v
		}
		cls.Props = append(cls.Props, pd)
	}
	// 类常量
	for _, k := range s.Consts {
		v, err := c.evalConstExpr(k.Expr)
		if err != nil {
			return fmt.Errorf("第 %d 行：类常量 %s 的值必须是常量表达式: %v", s.Line, k.Name, err)
		}
		cls.Consts = append(cls.Consts, bytecode.ConstDef{Name: k.Name, Val: v})
	}
	// 方法
	for _, m := range s.Methods {
		fn := &bytecode.Function{Name: s.Name + "::" + m.Name, FileName: c.fileName, Line: int32(m.Line)}
		idx := int32(len(c.prog.Functions))
		c.prog.Functions = append(c.prog.Functions, fn)
		// 方法可以访问 $this，即使声明时没标记 IsMethod
		decl := *m
		decl.IsMethod = true
		if err := c.compileFunctionBody(fn, &decl, s.Name, false); err != nil {
			return err
		}
		cls.Methods = append(cls.Methods, bytecode.Method{
			Name:     m.Name,
			FuncIdx:  idx,
			Abstract: len(m.Body) == 0,
			Public:   true,
		})
	}
	return nil
}

// compileGlobal 编译 global $a, $b; 语句。
func (c *Compiler) compileGlobal(s *ast.GlobalStmt) error {
	for _, name := range s.Names {
		slot := c.resolveVar(name)
		nameIdx := c.addConst(name)
		c.emit(bytecode.OpBindGlobal, int(slot), nameIdx, 0)
	}
	return nil
}

// compileStaticStmt 编译函数内 static $a = 1; 语句。
func (c *Compiler) compileStaticStmt(s *ast.StaticStmt) error {
	fs := c.cur()
	for _, v := range s.Vars {
		slot := c.resolveVar(v.Name)
		// 静态变量的初始值：在首次执行时求值（简单起见要求常量表达式）
		var initVal any = nil
		if v.Init != nil {
			val, err := c.evalConstExpr(v.Init)
			if err != nil {
				return fmt.Errorf("第 %d 行：static 变量 $%s 的初始值必须是常量表达式", s.Pos(), v.Name)
			}
			initVal = val
		}
		// 静态变量表：以 "函数名::变量名" 为键。这里把初值放到常量池，虚拟机会在首次绑定时使用。
		key := fs.funcName + "::" + v.Name
		initIdx := c.addConst(initVal)
		_ = key
		nameIdx := c.addConst(fs.funcName + "\x00" + v.Name)
		c.emit(bytecode.OpBindStatic, int(slot), nameIdx, initIdx)
	}
	return nil
}

// compileUnset 编译 unset($a, $b[$i], $obj->prop)。
func (c *Compiler) compileUnset(s *ast.UnsetStmt) error {
	for _, v := range s.Vars {
		switch t := v.(type) {
		case *ast.VarExpr:
			c.emit(bytecode.OpUnset, int(c.resolveVar(t.Name)), 0, 0)
		case *ast.IndexExpr:
			if err := c.compileExpr(t.X); err != nil {
				return err
			}
			if t.Index == nil {
				return fmt.Errorf("unset 不支持空下标")
			}
			if err := c.compileExpr(t.Index); err != nil {
				return err
			}
			c.emit(bytecode.OpUnsetIndex)
		case *ast.MemberExpr:
			if err := c.compileExpr(t.X); err != nil {
				return err
			}
			c.emit(bytecode.OpPropUnset, c.addConst(t.Name), 0, 0)
		case *ast.StaticExpr:
			c.emit(bytecode.OpStaticPropUnset, c.addConst(t.Class), c.addConst(t.Name), 0)
		default:
			return fmt.Errorf("第 %d 行：unset 的参数必须是变量、数组元素或属性", s.Pos())
		}
	}
	return nil
}

// compileConstStmt 编译 const A = 1; 语句。
func (c *Compiler) compileConstStmt(s *ast.ConstStmt) error {
	// 常量在运行期求值并定义
	if err := c.compileExpr(s.Expr); err != nil {
		return err
	}
	c.emit(bytecode.OpDefineConst, c.addConst(s.Name), 0, 0)
	return nil
}

// compileThrowStmt 编译 throw 语句。
func (c *Compiler) compileThrowStmt(s *ast.ThrowStmt) error {
	if err := c.compileExpr(s.X); err != nil {
		return err
	}
	c.emit(bytecode.OpThrow)
	return nil
}

// compileTry 编译 try / catch / finally。
//
// 运行时结构：
//
//	PushHandler catchPC, finallyPC, stackDepth
//	<try body>
//	PopHandler                      // 正常结束：弹出处理器
//	Jmp toFinallyOrAfter
//	catchPC:                        // 虚拟机把异常值压栈后跳到这里
//	  逐个 catch：比较类型，匹配则绑定变量并执行 catch 体，然后 Jmp catchDone
//	  无匹配则 Rethrow
//	catchDone:
//	  CatchHandled                  // 清除待处理异常（有 finally 时保留处理器用于 finally 后清理）
//	  Jmp toFinallyOrAfter
//	finallyPC:
//	  <finally body>
//	  EndFinally                    // 处理待重新抛出的异常并弹出处理器
//	after:
func (c *Compiler) compileTry(s *ast.TryStmt) error {
	hasFinally := len(s.Finally) > 0
	// 预留 PushHandler 指令，稍后回填 catchPC/finallyPC
	pushPos := c.emit(bytecode.OpPushHandler, 0, 0, 0)
	// 编译 try 体
	if err := c.compileStmts(s.Body); err != nil {
		return err
	}
	// 正常路径：弹出处理器
	c.emit(bytecode.OpPopHandler)
	jAfterBody := c.emit(bytecode.OpJmp, 0, 0, 0)

	// catch 部分
	catchPC := c.here()
	var catchDoneJumps []int
	if len(s.Catches) > 0 {
		for _, cc := range s.Catches {
			// 异常值由虚拟机压入栈中，栈顶就是异常对象。
			// 调用 __catch_matches(exc, typeName, className)：
			// 目标栈布局（调用前）：[exc(保留), exc(参数), typeName, className]
			c.emit(bytecode.OpDup)      // [exc, exc]
			c.emit(bytecode.OpDup)      // [exc, exc, exc]
			c.emit(bytecode.OpGetClass) // [exc, exc, className]
			c.emit(bytecode.OpConst, c.addConst(cc.Type), 0, 0) // [exc, exc, className, typeName]
			c.emit(bytecode.OpSwap)                             // [exc, exc, typeName, className]
			c.emit(bytecode.OpCall, c.addConst("__catch_matches"), 3) // [exc, bool]
			jNo := c.emit(bytecode.OpJmpIfFalse, 0, 0, 0)             // [exc]
			// 匹配成功：栈顶是原始异常值，存入 catch 变量（或丢弃）
			if cc.Var != "" {
				slot := c.resolveVar(cc.Var)
				c.emit(bytecode.OpStore, int(slot), 0, 0) // 写入变量，栈上留下值
				c.emit(bytecode.OpPop)
			} else {
				c.emit(bytecode.OpPop)
			}
			if err := c.compileStmts(cc.Body); err != nil {
				return err
			}
			catchDoneJumps = append(catchDoneJumps, c.emit(bytecode.OpJmp, 0, 0, 0))
			c.patch(jNo, c.here())
		}
		// 没有匹配的 catch：重新抛出
		c.emit(bytecode.OpRethrow)
	}
	// catch 体正常结束：清除待处理异常，弹出处理器（有 finally 时处理器保留到 EndFinally 清理）
	catchDone := c.here()
	for _, j := range catchDoneJumps {
		c.patch(j, catchDone)
	}
	if len(s.Catches) > 0 {
		c.emit(bytecode.OpCatchHandled)
	}
	// 预分配 finally 跳转占位（如果存在 finally）
	// 结构顺序：catch 结束 -> (Jmp finally 或 PopHandler) -> finally 块 -> after
	if len(s.Catches) > 0 && !hasFinally {
		// 无 finally：catch 正常结束后弹出处理器
		c.emit(bytecode.OpPopHandler)
	}
	jCatchToFinally := -1
	if len(s.Catches) > 0 && hasFinally {
		jCatchToFinally = c.emit(bytecode.OpJmp, 0, 0, 0)
	}

	// finally 部分
	finallyPC := -1
	if hasFinally {
		finallyPC = c.here()
		// 进入 finally：把处理器标记为 finally 阶段（虚拟机据此决定是否在 finally 结束后重新抛出）
		c.emit(bytecode.OpEnterFinally)
		if err := c.compileStmts(s.Finally); err != nil {
			return err
		}
		c.emit(bytecode.OpEndFinally)
	}
	after := c.here()
	// 回填跳转
	target := after
	if hasFinally {
		target = finallyPC
	}
	c.patch(jAfterBody, target)
	if jCatchToFinally >= 0 {
		c.patch(jCatchToFinally, target)
	}
	// 回填 PushHandler
	c.cur().fn.Code[pushPos].A = int32(catchPC)
	c.cur().fn.Code[pushPos].B = int32(finallyPC)
	if len(s.Catches) == 0 {
		// 没有 catch 时异常不进入 catch 代码，直接走 finally（由虚拟机 raise 处理）
		c.cur().fn.Code[pushPos].A = int32(finallyPC)
	}
	return nil
}

// ---------- 表达式编译 ----------

// compileExpr 编译表达式，结果压入栈顶。
func (c *Compiler) compileExpr(e ast.Expr) error {
	switch x := e.(type) {
	case *ast.IntLit:
		c.emit(bytecode.OpConst, c.addConst(x.Val), 0, 0)
	case *ast.FloatLit:
		c.emit(bytecode.OpConst, c.addConst(x.Val), 0, 0)
	case *ast.StringLit:
		c.emit(bytecode.OpConst, c.addConst(x.Val), 0, 0)
	case *ast.InterpString:
		return c.compileInterp(x)
	case *ast.VarExpr:
		return c.compileVar(x)
	case *ast.ConstExpr:
		return c.compileConstExpr(x)
	case *ast.UnaryExpr:
		return c.compileUnary(x)
	case *ast.CastExpr:
		return c.compileCast(x)
	case *ast.BinaryExpr:
		return c.compileBinary(x)
	case *ast.AssignExpr:
		return c.compileAssign(x)
	case *ast.IncDecExpr:
		return c.compileIncDec(x)
	case *ast.TernaryExpr:
		return c.compileTernary(x)
	case *ast.CallExpr:
		return c.compileCall(x)
	case *ast.IndexExpr:
		return c.compileIndexGet(x)
	case *ast.MemberExpr:
		return c.compileMemberGet(x)
	case *ast.StaticExpr:
		return c.compileStaticExpr(x)
	case *ast.ArrayLit:
		return c.compileArrayLit(x)
	case *ast.ClosureExpr:
		return c.compileClosure(x)
	case *ast.NewExpr:
		return c.compileNew(x)
	case *ast.InstanceofExpr:
		if err := c.compileExpr(x.X); err != nil {
			return err
		}
		c.emit(bytecode.OpInstanceof, c.addConst(x.Class), 0, 0)
	case *ast.IssetExpr:
		return c.compileIsset(x)
	case *ast.EmptyExpr:
		return c.compileEmpty(x)
	case *ast.IncludeExpr:
		if err := c.compileExpr(x.X); err != nil {
			return err
		}
		c.emit(bytecode.OpInclude, c.addConst(x.Kind), 0, 0)
	case *ast.MatchExpr:
		return c.compileMatch(x)
	case *ast.CloneExpr:
		if err := c.compileExpr(x.X); err != nil {
			return err
		}
		c.emit(bytecode.OpClone)
	case *ast.ThrowExpr:
		if err := c.compileExpr(x.X); err != nil {
			return err
		}
		c.emit(bytecode.OpThrow)
	case *ast.EvalExpr:
		return fmt.Errorf("第 %d 行：eval 无法编译为静态字节码", x.Pos())
	default:
		return fmt.Errorf("第 %d 行：不支持的表达式类型 %T", e.Pos(), e)
	}
	return nil
}

// compileInterp 编译字符串插值：把各部分转成字符串并连接。
func (c *Compiler) compileInterp(x *ast.InterpString) error {
	if len(x.Parts) == 0 {
		c.emit(bytecode.OpConst, c.addConst(""), 0, 0)
		return nil
	}
	for i, part := range x.Parts {
		if err := c.compileExpr(part); err != nil {
			return err
		}
		// 插值中非字符串部分需要转字符串
		if _, isStr := part.(*ast.StringLit); !isStr {
			c.emit(bytecode.OpCast, bytecode.CastString, 0, 0)
		}
		if i > 0 {
			c.emit(bytecode.OpConcat)
		}
	}
	return nil
}

// compileVar 编译变量读取。
func (c *Compiler) compileVar(x *ast.VarExpr) error {
	slot := c.resolveVar(x.Name)
	c.emit(bytecode.OpLoad, int(slot), 0, 0)
	return nil
}

// ensureBuiltinVar 为特殊内置变量（如 $http_response_header）确保分配槽位。
// 这些变量由虚拟机在执行某些内置函数时写入当前帧，因此必须在编译期就拥有静态槽位。
func (c *Compiler) ensureBuiltinVar(name string) int32 {
	return c.resolveVar(name)
}

// ensureClosureCapture 在闭包内自动捕获外层变量（保留给需要按引用捕获的场景）。
// 箭头函数的捕获已在 compileClosure 中完成，这里不再重复处理。
func (c *Compiler) ensureClosureCapture(name string, byRef bool) error {
	return nil
}

// compileConstExpr 编译常量表达式（true/false/null 或内置常量）。
func (c *Compiler) compileConstExpr(x *ast.ConstExpr) error {
	switch strings.ToLower(x.Name) {
	case "true":
		c.emit(bytecode.OpTrue)
		return nil
	case "false":
		c.emit(bytecode.OpFalse)
		return nil
	case "null":
		c.emit(bytecode.OpNil)
		return nil
	}
	// 内置常量在编译期直接内联
	if v, ok := value.BuiltinConst(x.Name); ok {
		c.emit(bytecode.OpConst, c.addConst(v), 0, 0)
		return nil
	}
	// 其它常量在运行期查找（支持 define 与类常量）
	c.emit(bytecode.OpConstName, c.addConst(x.Name), 0, 0)
	return nil
}

// compileUnary 编译一元表达式。
func (c *Compiler) compileUnary(x *ast.UnaryExpr) error {
	switch x.Op {
	case "+":
		if err := c.compileExpr(x.X); err != nil {
			return err
		}
		c.emit(bytecode.OpPlus)
	case "-":
		if err := c.compileExpr(x.X); err != nil {
			return err
		}
		c.emit(bytecode.OpNeg)
	case "!":
		if err := c.compileExpr(x.X); err != nil {
			return err
		}
		c.emit(bytecode.OpNot)
	case "~":
		if err := c.compileExpr(x.X); err != nil {
			return err
		}
		c.emit(bytecode.OpBitNot)
	case "@":
		// 错误抑制：忽略内部求值（不做错误抑制的精细实现）
		return c.compileExpr(x.X)
	case "$":
		// 变量变量：$$x
		if err := c.compileExpr(x.X); err != nil {
			return err
		}
		c.emit(bytecode.OpCast, bytecode.CastString, 0, 0)
		c.emit(bytecode.OpLoadVarName)
	case "...":
		return fmt.Errorf("第 %d 行：展开运算符只支持在函数调用或数组中使用", x.Pos())
	case "&":
		// 引用运算符在赋值/数组上下文中处理，这里直接求值
		return c.compileExpr(x.X)
	default:
		return fmt.Errorf("第 %d 行：不支持的一元运算符 %s", x.Pos(), x.Op)
	}
	return nil
}

// compileCast 编译类型转换。
func (c *Compiler) compileCast(x *ast.CastExpr) error {
	if err := c.compileExpr(x.X); err != nil {
		return err
	}
	cast := bytecode.CastInt
	switch x.Type {
	case "int", "integer":
		cast = bytecode.CastInt
	case "float", "double", "real":
		cast = bytecode.CastFloat
	case "string", "binary":
		cast = bytecode.CastString
	case "bool", "boolean":
		cast = bytecode.CastBool
	case "array":
		cast = bytecode.CastArray
	case "unset":
		cast = bytecode.CastUnset
	case "object":
		// 转为对象：简化处理为保持不变
		return nil
	}
	c.emit(bytecode.OpCast, cast, 0, 0)
	return nil
}

// compileBinary 编译二元表达式。
func (c *Compiler) compileBinary(x *ast.BinaryExpr) error {
	// 逻辑运算短路求值
	switch x.Op {
	case "&&", "and":
		if err := c.compileExpr(x.L); err != nil {
			return err
		}
		j := c.emit(bytecode.OpJmpIfFalseKeep, 0, 0, 0)
		c.emit(bytecode.OpPop)
		if err := c.compileExpr(x.R); err != nil {
			return err
		}
		c.emit(bytecode.OpCast, bytecode.CastBool, 0, 0)
		c.patch(j, c.here())
		// 左值为假时栈顶是左值（已为假值），统一转为 bool
		c.emit(bytecode.OpCast, bytecode.CastBool, 0, 0)
		return nil
	case "||", "or":
		if err := c.compileExpr(x.L); err != nil {
			return err
		}
		j := c.emit(bytecode.OpJmpIfTrueKeep, 0, 0, 0)
		c.emit(bytecode.OpPop)
		if err := c.compileExpr(x.R); err != nil {
			return err
		}
		c.emit(bytecode.OpCast, bytecode.CastBool, 0, 0)
		c.patch(j, c.here())
		c.emit(bytecode.OpCast, bytecode.CastBool, 0, 0)
		return nil
	case "??":
		// 空合并：左值为 null 或未定义时取右值
		if err := c.compileExprQuiet(x.L); err != nil {
			return err
		}
		j := c.emit(bytecode.OpJmpIfIssetKeep, 0, 0, 0)
		c.emit(bytecode.OpPop)
		if err := c.compileExpr(x.R); err != nil {
			return err
		}
		c.patch(j, c.here())
		return nil
	case "print":
		if err := c.compileExpr(x.L); err != nil {
			return err
		}
		c.emit(bytecode.OpPrint)
		return nil
	}
	// 普通二元运算：先左后右
	if err := c.compileExpr(x.L); err != nil {
		return err
	}
	if err := c.compileExpr(x.R); err != nil {
		return err
	}
	op := map[string]bytecode.Op{
		"+": bytecode.OpAdd, "-": bytecode.OpSub, "*": bytecode.OpMul, "/": bytecode.OpDiv,
		"%": bytecode.OpMod, "**": bytecode.OpPow, ".": bytecode.OpConcat,
		"==": bytecode.OpEq, "!=": bytecode.OpNeq, "<>": bytecode.OpNeq,
		"===": bytecode.OpIdentical, "!==": bytecode.OpNotIdentical,
		"<": bytecode.OpLt, "<=": bytecode.OpLe, ">": bytecode.OpGt, ">=": bytecode.OpGe,
		"<=>": bytecode.OpSpaceship,
		"&": bytecode.OpBitAnd, "|": bytecode.OpBitOr, "^": bytecode.OpBitXor,
		"<<": bytecode.OpShl, ">>": bytecode.OpShr,
		"xor": bytecode.OpLogXor,
	}[x.Op]
	if op == 0 && x.Op != "+" {
		return fmt.Errorf("第 %d 行：不支持的二元运算符 %s", x.Pos(), x.Op)
	}
	c.emit(op)
	return nil
}

// compileExprQuiet 编译表达式，用于 isset/empty/?? 上下文：
// 访问未定义变量或数组元素时不报错，而是压入 Undefined 哨兵。
func (c *Compiler) compileExprQuiet(e ast.Expr) error {
	switch x := e.(type) {
	case *ast.VarExpr:
		slot := c.resolveVar(x.Name)
		c.emit(bytecode.OpLoadQuiet, int(slot), 0, 0)
		return nil
	case *ast.IndexExpr:
		if err := c.compileExprQuiet(x.X); err != nil {
			return err
		}
		if x.Index == nil {
			c.emit(bytecode.OpNil)
		} else if err := c.compileExpr(x.Index); err != nil {
			return err
		}
		c.emit(bytecode.OpIndexGetQuiet)
		return nil
	case *ast.MemberExpr:
		if err := c.compileExprQuiet(x.X); err != nil {
			return err
		}
		c.emit(bytecode.OpPropGetQuiet, c.addConst(x.Name), 0, 0)
		return nil
	case *ast.StaticExpr:
		return c.compileStaticExpr(x)
	}
	return c.compileExpr(e)
}

// compileAssign 编译赋值表达式（含复合赋值）。
func (c *Compiler) compileAssign(x *ast.AssignExpr) error {
	// 引用赋值 $a = &$b
	if x.Op == "=" {
		if u, ok := x.Value.(*ast.UnaryExpr); ok && u.Op == "&" {
			return c.compileRefAssign(x.Target, u.X)
		}
	}
	// 解构赋值作为表达式时也支持
	if x.Op == "=" {
		if le, ok := x.Target.(*ast.ListExpr); ok {
			return c.compileListAssign(le, x.Value)
		}
		if al, ok := x.Target.(*ast.ArrayLit); ok {
			return c.compileArrayDestruct(al, x.Value)
		}
	}
	switch t := x.Target.(type) {
	case *ast.VarExpr:
		slot := c.resolveVar(t.Name)
		if x.Op == "=" {
			if err := c.compileExpr(x.Value); err != nil {
				return err
			}
			c.emit(bytecode.OpStore, int(slot), 0, 0)
			return nil
		}
		if x.Op == "??=" {
			// $a ??= v 等价于 $a = $a ?? v
			c.emit(bytecode.OpLoadQuiet, int(slot), 0, 0)
			j := c.emit(bytecode.OpJmpIfIssetKeep, 0, 0, 0)
			c.emit(bytecode.OpPop)
			if err := c.compileExpr(x.Value); err != nil {
				return err
			}
			c.emit(bytecode.OpStore, int(slot), 0, 0)
			c.patch(j, c.here())
			return nil
		}
		// 字符串追加 .= ：走 OpConcatAppend 原地追加，避免每次复制整个字符串（O(n²)）
		if x.Op == ".=" {
			if err := c.compileExpr(x.Value); err != nil {
				return err
			}
			c.emit(bytecode.OpConcatAppend, int(slot), 0, 0)
			return nil
		}
		// 数组追加 [] / 其它复合赋值：读取当前值，运算，写回
		c.emit(bytecode.OpLoad, int(slot), 0, 0)
		if err := c.compileExpr(x.Value); err != nil {
			return err
		}
		if err := c.emitCompoundOp(x.Op); err != nil {
			return err
		}
		c.emit(bytecode.OpStore, int(slot), 0, 0)
		return nil
	case *ast.IndexExpr:
		return c.compileIndexAssign(t, x.Op, x.Value)
	case *ast.MemberExpr:
		if err := c.compileExpr(t.X); err != nil {
			return err
		}
		if x.Op == "=" {
			if err := c.compileExpr(x.Value); err != nil {
				return err
			}
			c.emit(bytecode.OpPropSet, c.addConst(t.Name), 0, 0)
			return nil
		}
		if x.Op == "??=" {
			// $obj->p ??= v：简化处理
			c.emit(bytecode.OpPropGetQuiet, c.addConst(t.Name), 0, 0)
			j := c.emit(bytecode.OpJmpIfIssetKeep, 0, 0, 0)
			c.emit(bytecode.OpPop)
			if err := c.compileExpr(x.Value); err != nil {
				return err
			}
			c.emit(bytecode.OpPropSet, c.addConst(t.Name), 0, 0)
			c.patch(j, c.here())
			return nil
		}
		// 复合赋值：$obj->p += v
		c.emit(bytecode.OpDup) // 复制对象引用，稍后设置属性
		c.emit(bytecode.OpPropGet, c.addConst(t.Name), 0, 0)
		if err := c.compileExpr(x.Value); err != nil {
			return err
		}
		if err := c.emitCompoundOp(x.Op); err != nil {
			return err
		}
		c.emit(bytecode.OpPropSet, c.addConst(t.Name), 0, 0)
		return nil
	case *ast.StaticExpr:
		// 静态属性赋值 Class::$prop = v
		if err := c.compileExpr(x.Value); err != nil {
			return err
		}
		c.emit(bytecode.OpStaticSet, c.addConst(t.Class), c.addConst(t.Name), 0)
		return nil
	case *ast.UnaryExpr:
		// 变量变量赋值：$$name = v
		if t.Op == "$" {
			if err := c.compileExpr(x.Value); err != nil {
				return err
			}
			// 先求值变量名，再压入值：栈布局 [value, name] -> 需要 [name, value]
			// 做法：编译变量名，交换
			if err := c.compileExpr(t.X); err != nil {
				return err
			}
			c.emit(bytecode.OpCast, bytecode.CastString, 0, 0)
			c.emit(bytecode.OpSwap)
			c.emit(bytecode.OpStoreVarName)
			return nil
		}
	}
	// 静态属性下标赋值：Class::$prop[k] = v 或 self::$settings[k] = v
	if t, ok := x.Target.(*ast.IndexExpr); ok {
		return c.compileIndexAssignOnStatic(t, x.Op, x.Value)
	}
	return fmt.Errorf("第 %d 行：赋值目标无效", x.Pos())
}

// compileIndexAssignOnStatic 编译静态属性数组的下标赋值：Class::$prop[k] = v。
// 静态属性是引用语义，直接读取数组、修改、写回静态属性即可。
func (c *Compiler) compileIndexAssignOnStatic(t *ast.IndexExpr, op string, value ast.Expr) error {
	// 检查根是否是静态属性
	var keys []ast.Expr
	var cur ast.Expr = t
	for {
		ix, ok := cur.(*ast.IndexExpr)
		if !ok {
			break
		}
		keys = append([]ast.Expr{ix.Index}, keys...)
		cur = ix.X
	}
	se, ok := cur.(*ast.StaticExpr)
	if !ok {
		return fmt.Errorf("第 %d 行：赋值目标无效", t.Pos())
	}
	// 读取静态属性数组到临时槽
	arrSlot := c.allocTempSlot()
	c.emit(bytecode.OpStaticGet, c.addConst(se.Class), c.addConst(se.Name), 0)
	c.emit(bytecode.OpStore, int(arrSlot), 0, 0)
	c.emit(bytecode.OpPop)
	// 逐层写回：从最外层键开始
	// 先计算键到临时槽
	keySlots := make([]int32, len(keys))
	for i, k := range keys {
		if k == nil {
			keySlots[i] = -1
			continue
		}
		if err := c.compileExpr(k); err != nil {
			return err
		}
		keySlots[i] = c.allocTempSlot()
		c.emit(bytecode.OpStore, int(keySlots[i]), 0, 0)
		c.emit(bytecode.OpPop)
	}
	// 读取旧值（复合赋值时）
	if op != "=" {
		c.emit(bytecode.OpLoad, int(arrSlot), 0, 0)
		for _, ks := range keySlots {
			if ks < 0 {
				c.emit(bytecode.OpNil)
			} else {
				c.emit(bytecode.OpLoad, int(ks), 0, 0)
			}
			c.emit(bytecode.OpIndexGet)
		}
		if err := c.compileExpr(value); err != nil {
			return err
		}
		if err := c.emitCompoundOp(op); err != nil {
			return err
		}
	} else {
		if err := c.compileExpr(value); err != nil {
			return err
		}
	}
	valSlot := c.allocTempSlot()
	c.emit(bytecode.OpStore, int(valSlot), 0, 0)
	c.emit(bytecode.OpPop)
	// 沿路径逐层写回：chain[i] = 访问 keys[0..i-1] 后的容器
	chain := make([]int32, len(keys))
	chain[0] = arrSlot
	for i := 1; i < len(keys); i++ {
		c.emit(bytecode.OpLoad, int(chain[i-1]), 0, 0)
		if keySlots[i-1] < 0 {
			c.emit(bytecode.OpNil)
		} else {
			c.emit(bytecode.OpLoad, int(keySlots[i-1]), 0, 0)
		}
		c.emit(bytecode.OpIndexGetForWrite)
		chain[i] = c.allocTempSlot()
		c.emit(bytecode.OpStore, int(chain[i]), 0, 0)
		c.emit(bytecode.OpPop)
	}
	// 最内层
	c.emit(bytecode.OpLoad, int(chain[len(keys)-1]), 0, 0)
	if keySlots[len(keys)-1] < 0 {
		c.emit(bytecode.OpNil)
	} else {
		c.emit(bytecode.OpLoad, int(keySlots[len(keys)-1]), 0, 0)
	}
	c.emit(bytecode.OpLoad, int(valSlot), 0, 0)
	c.emit(bytecode.OpIndexSet, 0, 0, 0)
	for i := len(keys) - 2; i >= 0; i-- {
		resSlot := c.allocTempSlot()
		c.emit(bytecode.OpStore, int(resSlot), 0, 0)
		c.emit(bytecode.OpPop)
		c.emit(bytecode.OpLoad, int(chain[i]), 0, 0)
		if keySlots[i] < 0 {
			c.emit(bytecode.OpNil)
		} else {
			c.emit(bytecode.OpLoad, int(keySlots[i]), 0, 0)
		}
		c.emit(bytecode.OpLoad, int(resSlot), 0, 0)
		c.emit(bytecode.OpIndexSet, 0, 0, 0)
	}
	// 写回静态属性
	c.emit(bytecode.OpStaticSet, c.addConst(se.Class), c.addConst(se.Name), 0)
	return nil
}

// compileRefAssign 编译引用赋值 $a = &$b。
func (c *Compiler) compileRefAssign(target, src ast.Expr) error {
	tv, ok := target.(*ast.VarExpr)
	if !ok {
		return fmt.Errorf("第 %d 行：引用赋值的目标必须是变量", target.Pos())
	}
	tslot := c.resolveVar(tv.Name)
	// 源可以是变量、下标、属性等，统一编译为“压入引用单元”
	switch s := src.(type) {
	case *ast.VarExpr:
		sslot := c.resolveVar(s.Name)
		c.emit(bytecode.OpRefLoad, int(sslot), 0, 0)
	case *ast.IndexExpr:
		// 数组元素引用：$a = &$arr[0]
		// 数组是值语义，不能直接共享数组内部的存储单元；这里把元素值复制到一个单元中，
		// 并让目标变量指向该单元（写回数组需要在后续赋值时处理，此处暂不支持完整语义）。
		if err := c.compileExpr(s.X); err != nil {
			return err
		}
		if s.Index == nil {
			c.emit(bytecode.OpNil)
		} else if err := c.compileExpr(s.Index); err != nil {
			return err
		}
		c.emit(bytecode.OpIndexGet)
		// 把值包装成变量单元
		tmp := c.allocTempSlot()
		c.emit(bytecode.OpStore, int(tmp), 0, 0)
		c.emit(bytecode.OpPop)
		c.emit(bytecode.OpRefLoad, int(tmp), 0, 0)
	case *ast.MemberExpr:
		if err := c.compileExpr(s.X); err != nil {
			return err
		}
		c.emit(bytecode.OpPropGetForWrite, c.addConst(s.Name), 0, 0)
		c.emit(bytecode.OpDup)
		c.emit(bytecode.OpPop)
	default:
		return fmt.Errorf("第 %d 行：不支持的引用赋值源", src.Pos())
	}
	c.emit(bytecode.OpBindRef, int(tslot), 0, 0)
	c.emit(bytecode.OpLoad, int(tslot), 0, 0)
	return nil
}

// emitCompoundOp 根据复合赋值运算符发出对应运算指令。
func (c *Compiler) emitCompoundOp(op string) error {
	m := map[string]bytecode.Op{
		"+=": bytecode.OpAdd, "-=": bytecode.OpSub, "*=": bytecode.OpMul, "/=": bytecode.OpDiv,
		"%=": bytecode.OpMod, "**=": bytecode.OpPow, ".=": bytecode.OpConcat,
		"&=": bytecode.OpBitAnd, "|=": bytecode.OpBitOr, "^=": bytecode.OpBitXor,
		"<<=": bytecode.OpShl, ">>=": bytecode.OpShr,
	}
	o, ok := m[op]
	if !ok {
		return fmt.Errorf("不支持的复合赋值运算符 %s", op)
	}
	c.emit(o)
	return nil
}

// compileIndexAssign 编译下标赋值 $a[i] = v、$a[] = v、$a[i][j] = v 以及复合赋值。
// 数组是值语义（写时复制），因此写回变量必须走 OpIndexSetVar 或显式的父容器写回链。
func (c *Compiler) compileIndexAssign(t *ast.IndexExpr, op string, value ast.Expr) error {
	// 展开嵌套下标路径：$a[k1][k2]... -> root=$a, keys=[k1, k2, ...]
	var keys []ast.Expr
	var cur ast.Expr = t
	for {
		ix, ok := cur.(*ast.IndexExpr)
		if !ok {
			break
		}
		keys = append([]ast.Expr{ix.Index}, keys...)
		cur = ix.X
	}
	rootVar, isVar := cur.(*ast.VarExpr)
	if !isVar {
		// 根可能是静态属性 Class::$prop[k] = v
		if _, ok := cur.(*ast.StaticExpr); ok {
			return c.compileIndexAssignOnStatic(t, op, value)
		}
		// 根是其他表达式（如 $obj->arr[i] = v）
		return c.compileIndexAssignGeneric(t, op, value)
	}
	rootSlot := c.resolveVar(rootVar.Name)
	// 单层且操作符为 "=" 时走快速路径：OpIndexSetVar 直接修改变量槽位
	if len(keys) == 1 && op == "=" {
		if keys[0] == nil {
			if err := c.compileExpr(value); err != nil {
				return err
			}
			c.emit(bytecode.OpIndexSetVar, int(rootSlot), 1, 0)
			return nil
		}
		if err := c.compileExpr(keys[0]); err != nil {
			return err
		}
		if err := c.compileExpr(value); err != nil {
			return err
		}
		c.emit(bytecode.OpIndexSetVar, int(rootSlot), 0, 0)
		return nil
	}
	// 通用路径：用临时槽位保存每一层容器与键，最后从内向外写回
	// 1) 计算每一层的键（先求值，避免副作用重复）
	keySlots := make([]int32, len(keys))
	for i, k := range keys {
		if k == nil {
			keySlots[i] = -1
			continue
		}
		if err := c.compileExpr(k); err != nil {
			return err
		}
		keySlots[i] = c.allocTempSlot()
		c.emit(bytecode.OpStore, int(keySlots[i]), 0, 0)
		c.emit(bytecode.OpPop)
	}
	// 2) 计算新值
	//    对于 "="：直接求值 value
	//    对于复合赋值：先读取旧值参与运算
	var newValSlot int32
	if op == "=" {
		if err := c.compileExpr(value); err != nil {
			return err
		}
		newValSlot = c.allocTempSlot()
		c.emit(bytecode.OpStore, int(newValSlot), 0, 0)
		c.emit(bytecode.OpPop)
	} else if op == "??=" {
		// 读取旧值：存在则跳过赋值
		c.emit(bytecode.OpLoad, int(rootSlot), 0, 0)
		for i, ks := range keySlots {
			if ks < 0 {
				c.emit(bytecode.OpNil)
			} else {
				c.emit(bytecode.OpLoad, int(ks), 0, 0)
			}
			_ = i
			c.emit(bytecode.OpIndexGetQuiet)
		}
		j := c.emit(bytecode.OpJmpIfIssetKeep, 0, 0, 0)
		c.emit(bytecode.OpPop)
		if err := c.compileExpr(value); err != nil {
			return err
		}
		newValSlot = c.allocTempSlot()
		c.emit(bytecode.OpStore, int(newValSlot), 0, 0)
		c.emit(bytecode.OpPop)
		c.patch(j, c.here())
		// 已存在：重新读取旧值作为表达式结果
		return nil
	} else {
		// 复合赋值：读取旧值
		c.emit(bytecode.OpLoad, int(rootSlot), 0, 0)
		for _, ks := range keySlots {
			if ks < 0 {
				c.emit(bytecode.OpNil)
			} else {
				c.emit(bytecode.OpLoad, int(ks), 0, 0)
			}
			c.emit(bytecode.OpIndexGet)
		}
		if err := c.compileExpr(value); err != nil {
			return err
		}
		if err := c.emitCompoundOp(op); err != nil {
			return err
		}
		newValSlot = c.allocTempSlot()
		c.emit(bytecode.OpStore, int(newValSlot), 0, 0)
		c.emit(bytecode.OpPop)
	}
	// 3) 计算每一层父容器（从根向下）
	contSlots := make([]int32, len(keys))
	// 第 0 层容器就是根变量本身
	for i := 0; i < len(keys)-1; i++ {
		// 取上一层容器中的下一层
		if i == 0 {
			c.emit(bytecode.OpLoad, int(rootSlot), 0, 0)
		} else {
			c.emit(bytecode.OpLoad, int(contSlots[i-1]), 0, 0)
		}
		if keySlots[i] < 0 {
			c.emit(bytecode.OpNil)
		} else {
			c.emit(bytecode.OpLoad, int(keySlots[i]), 0, 0)
		}
		c.emit(bytecode.OpIndexGetForWrite)
		contSlots[i+1] = c.allocTempSlot()
		c.emit(bytecode.OpStore, int(contSlots[i+1]), 0, 0)
		c.emit(bytecode.OpPop)
	}
	_ = contSlots
	// 4) 从最内层开始写回：逐层计算容器并保存到临时槽
	// chain[i] = 访问 keys[0..i-1] 后的容器（即 keys[i] 所在的容器）
	chain := make([]int32, len(keys))
	chain[0] = c.allocTempSlot()
	c.emit(bytecode.OpLoad, int(rootSlot), 0, 0)
	c.emit(bytecode.OpStore, int(chain[0]), 0, 0)
	c.emit(bytecode.OpPop)
	for i := 1; i < len(keys); i++ {
		c.emit(bytecode.OpLoad, int(chain[i-1]), 0, 0)
		if keySlots[i-1] < 0 {
			c.emit(bytecode.OpNil)
		} else {
			c.emit(bytecode.OpLoad, int(keySlots[i-1]), 0, 0)
		}
		c.emit(bytecode.OpIndexGetForWrite)
		chain[i] = c.allocTempSlot()
		c.emit(bytecode.OpStore, int(chain[i]), 0, 0)
		c.emit(bytecode.OpPop)
	}
	// 最内层：container=chain[len-1], key=keySlots[len-1], val=newValSlot
	c.emit(bytecode.OpLoad, int(chain[len(keys)-1]), 0, 0)
	if keySlots[len(keys)-1] < 0 {
		c.emit(bytecode.OpNil)
	} else {
		c.emit(bytecode.OpLoad, int(keySlots[len(keys)-1]), 0, 0)
	}
	c.emit(bytecode.OpLoad, int(newValSlot), 0, 0)
	c.emit(bytecode.OpIndexSet, 0, 0, 0)
	// 结果在栈顶：依次向上写回
	for i := len(keys) - 2; i >= 0; i-- {
		// 栈：[value]；需要 [container, key, value]
		// 先把 value 存进临时槽
		resSlot := c.allocTempSlot()
		c.emit(bytecode.OpStore, int(resSlot), 0, 0)
		c.emit(bytecode.OpPop)
		c.emit(bytecode.OpLoad, int(chain[i]), 0, 0)
		if keySlots[i] < 0 {
			c.emit(bytecode.OpNil)
		} else {
			c.emit(bytecode.OpLoad, int(keySlots[i]), 0, 0)
		}
		c.emit(bytecode.OpLoad, int(resSlot), 0, 0)
		c.emit(bytecode.OpIndexSet, 0, 0, 0)
	}
	// 最终结果写回根变量，并保留在栈上作为表达式结果
	c.emit(bytecode.OpStore, int(rootSlot), 0, 0)
	return nil
}

// compileIndexAssignGeneric 处理根不是简单变量的下标赋值（如 $obj->arr[i] = v、$this->data[$k] = $v）。
// 对象属性是引用语义，数组属性需要通过“读取属性 -> 修改 -> 写回属性”完成。
func (c *Compiler) compileIndexAssignGeneric(t *ast.IndexExpr, op string, value ast.Expr) error {
	// 展开路径
	var keys []ast.Expr
	var cur ast.Expr = t
	for {
		ix, ok := cur.(*ast.IndexExpr)
		if !ok {
			break
		}
		keys = append([]ast.Expr{ix.Index}, keys...)
		cur = ix.X
	}
	// 根是属性访问 $obj->prop[k] = v：读取属性数组到临时槽，修改后写回属性
	if me, ok := cur.(*ast.MemberExpr); ok {
		if err := c.compileExpr(me.X); err != nil {
			return err
		}
		// 保存对象到临时槽
		objSlot := c.allocTempSlot()
		c.emit(bytecode.OpStore, int(objSlot), 0, 0)
		c.emit(bytecode.OpPop)
		// 读取属性数组
		c.emit(bytecode.OpLoad, int(objSlot), 0, 0)
		c.emit(bytecode.OpPropGetForWrite, c.addConst(me.Name), 0, 0)
		arrSlot := c.allocTempSlot()
		c.emit(bytecode.OpStore, int(arrSlot), 0, 0)
		c.emit(bytecode.OpPop)
		// 用与变量下标赋值相同的写回逻辑，只是最终写回目标改为属性
		return c.compileIndexAssignChain(arrSlot, keys, op, value, func() error {
			// 把 arrSlot 的新值写回属性
			c.emit(bytecode.OpLoad, int(objSlot), 0, 0)
			c.emit(bytecode.OpLoad, int(arrSlot), 0, 0)
			c.emit(bytecode.OpPropSet, c.addConst(me.Name), 0, 0)
			return nil
		})
	}
	// 其他根表达式：求值到临时槽
	rootSlot := c.allocTempSlot()
	if err := c.compileExpr(cur); err != nil {
		return err
	}
	c.emit(bytecode.OpStore, int(rootSlot), 0, 0)
	c.emit(bytecode.OpPop)
	return c.compileIndexAssignChain(rootSlot, keys, op, value, nil)
}

// compileIndexAssignChain 对临时槽 rootSlot 中的数组按 keys 路径写入，op 为赋值运算符。
// writeBack 若不为 nil，则在写回根槽位之后调用（用于把结果写回属性）。
func (c *Compiler) compileIndexAssignChain(rootSlot int32, keys []ast.Expr, op string, value ast.Expr, writeBack func() error) error {
	// 计算所有键到临时槽
	keySlots := make([]int32, len(keys))
	for i, k := range keys {
		if k == nil {
			keySlots[i] = -1
			continue
		}
		if err := c.compileExpr(k); err != nil {
			return err
		}
		keySlots[i] = c.allocTempSlot()
		c.emit(bytecode.OpStore, int(keySlots[i]), 0, 0)
		c.emit(bytecode.OpPop)
	}
	// 读取旧值并计算新值
	if op == "=" {
		if err := c.compileExpr(value); err != nil {
			return err
		}
	} else {
		c.emit(bytecode.OpLoad, int(rootSlot), 0, 0)
		for _, ks := range keySlots {
			if ks < 0 {
				c.emit(bytecode.OpNil)
			} else {
				c.emit(bytecode.OpLoad, int(ks), 0, 0)
			}
			c.emit(bytecode.OpIndexGet)
		}
		if err := c.compileExpr(value); err != nil {
			return err
		}
		if err := c.emitCompoundOp(op); err != nil {
			return err
		}
	}
	valSlot := c.allocTempSlot()
	c.emit(bytecode.OpStore, int(valSlot), 0, 0)
	c.emit(bytecode.OpPop)
	// 沿路径读取容器
	chain := make([]int32, len(keys))
	chain[0] = rootSlot
	for i := 1; i < len(keys); i++ {
		c.emit(bytecode.OpLoad, int(chain[i-1]), 0, 0)
		if keySlots[i-1] < 0 {
			c.emit(bytecode.OpNil)
		} else {
			c.emit(bytecode.OpLoad, int(keySlots[i-1]), 0, 0)
		}
		c.emit(bytecode.OpIndexGetForWrite)
		chain[i] = c.allocTempSlot()
		c.emit(bytecode.OpStore, int(chain[i]), 0, 0)
		c.emit(bytecode.OpPop)
	}
	// 最内层写回
	c.emit(bytecode.OpLoad, int(chain[len(keys)-1]), 0, 0)
	if keySlots[len(keys)-1] < 0 {
		c.emit(bytecode.OpNil)
	} else {
		c.emit(bytecode.OpLoad, int(keySlots[len(keys)-1]), 0, 0)
	}
	c.emit(bytecode.OpLoad, int(valSlot), 0, 0)
	c.emit(bytecode.OpIndexSet, 0, 0, 0)
	for i := len(keys) - 2; i >= 0; i-- {
		resSlot := c.allocTempSlot()
		c.emit(bytecode.OpStore, int(resSlot), 0, 0)
		c.emit(bytecode.OpPop)
		c.emit(bytecode.OpLoad, int(chain[i]), 0, 0)
		if keySlots[i] < 0 {
			c.emit(bytecode.OpNil)
		} else {
			c.emit(bytecode.OpLoad, int(keySlots[i]), 0, 0)
		}
		c.emit(bytecode.OpLoad, int(resSlot), 0, 0)
		c.emit(bytecode.OpIndexSet, 0, 0, 0)
	}
	// 写回根槽位（结果留在栈上作为表达式结果）
	c.emit(bytecode.OpStore, int(rootSlot), 0, 0)
	if writeBack != nil {
		// 写回属性时先弹出表达式结果
		c.emit(bytecode.OpPop)
		if err := writeBack(); err != nil {
			return err
		}
		c.emit(bytecode.OpPop)
		c.emit(bytecode.OpLoad, int(rootSlot), 0, 0)
	}
	return nil
}

// compileIncDec 编译自增/自减。
func (c *Compiler) compileIncDec(x *ast.IncDecExpr) error {
	delta := 1
	if x.Op == "--" {
		delta = -1
	}
	switch t := x.X.(type) {
	case *ast.VarExpr:
		slot := c.resolveVar(t.Name)
		post := 0
		if x.Post {
			post = 1
		}
		c.emit(bytecode.OpInc, int(slot), post, delta)
		return nil
	case *ast.IndexExpr:
		// $a[i]++：读、加、写回，并保留旧值/新值。
		// 数组是值语义（写时复制），写回必须落到变量槽位：使用 OpIndexSetVar / 临时槽方案。
		if t.Index == nil {
			return fmt.Errorf("第 %d 行：$a[]++ 无效", x.Pos())
		}
		// 展开路径，支持 $a[i][j]++
		var keys []ast.Expr
		var cur ast.Expr = t
		for {
			ix, ok := cur.(*ast.IndexExpr)
			if !ok {
				break
			}
			keys = append([]ast.Expr{ix.Index}, keys...)
			cur = ix.X
		}
		rootVar, isVar := cur.(*ast.VarExpr)
		if !isVar {
			return fmt.Errorf("第 %d 行：暂不支持对非变量容器的下标自增", x.Pos())
		}
		rootSlot := c.resolveVar(rootVar.Name)
		// 计算所有键到临时槽
		keySlots := make([]int32, len(keys))
		for i, k := range keys {
			if err := c.compileExpr(k); err != nil {
				return err
			}
			keySlots[i] = c.allocTempSlot()
			c.emit(bytecode.OpStore, int(keySlots[i]), 0, 0)
			c.emit(bytecode.OpPop)
		}
		// 读取旧值
		c.emit(bytecode.OpLoad, int(rootSlot), 0, 0)
		for _, ks := range keySlots {
			c.emit(bytecode.OpLoad, int(ks), 0, 0)
			c.emit(bytecode.OpIndexGet)
		}
		// 栈：[old]
		oldSlot := c.allocTempSlot()
		if x.Post {
			// 后置：保存旧值作为结果
			c.emit(bytecode.OpDup)
			c.emit(bytecode.OpStore, int(oldSlot), 0, 0)
			c.emit(bytecode.OpPop)
		}
		c.emit(bytecode.OpIncValue, 0, 0, delta) // [new]
		newSlot := c.allocTempSlot()
		c.emit(bytecode.OpStore, int(newSlot), 0, 0)
		c.emit(bytecode.OpPop)
		// 沿路径写回：逐层读取容器
		chain := make([]int32, len(keys))
		chain[0] = rootSlot
		for i := 1; i < len(keys); i++ {
			c.emit(bytecode.OpLoad, int(chain[i-1]), 0, 0)
			c.emit(bytecode.OpLoad, int(keySlots[i-1]), 0, 0)
			c.emit(bytecode.OpIndexGetForWrite)
			chain[i] = c.allocTempSlot()
			c.emit(bytecode.OpStore, int(chain[i]), 0, 0)
			c.emit(bytecode.OpPop)
		}
		// 最内层写回
		c.emit(bytecode.OpLoad, int(chain[len(keys)-1]), 0, 0)
		c.emit(bytecode.OpLoad, int(keySlots[len(keys)-1]), 0, 0)
		c.emit(bytecode.OpLoad, int(newSlot), 0, 0)
		c.emit(bytecode.OpIndexSet, 0, 0, 0)
		// 向上写回
		for i := len(keys) - 2; i >= 0; i-- {
			resSlot := c.allocTempSlot()
			c.emit(bytecode.OpStore, int(resSlot), 0, 0)
			c.emit(bytecode.OpPop)
			c.emit(bytecode.OpLoad, int(chain[i]), 0, 0)
			c.emit(bytecode.OpLoad, int(keySlots[i]), 0, 0)
			c.emit(bytecode.OpLoad, int(resSlot), 0, 0)
			c.emit(bytecode.OpIndexSet, 0, 0, 0)
		}
		// 结果写回根变量，并压入表达式结果
		c.emit(bytecode.OpStore, int(rootSlot), 0, 0)
		if x.Post {
			c.emit(bytecode.OpPop)
			c.emit(bytecode.OpLoad, int(oldSlot), 0, 0)
		}
		return nil
	case *ast.MemberExpr:
		if err := c.compileExpr(t.X); err != nil {
			return err
		}
		c.emit(bytecode.OpDup)
		c.emit(bytecode.OpPropGet, c.addConst(t.Name), 0, 0)
		c.emit(bytecode.OpIncValue, 0, 0, delta)
		c.emit(bytecode.OpPropSet, c.addConst(t.Name), 0, 0)
		return nil
	case *ast.StaticExpr:
		c.emit(bytecode.OpStaticGet, c.addConst(t.Class), c.addConst(t.Name), 0)
		c.emit(bytecode.OpIncValue, 0, 0, delta)
		c.emit(bytecode.OpStaticSet, c.addConst(t.Class), c.addConst(t.Name), 0)
		return nil
	}
	return fmt.Errorf("第 %d 行：自增/自减的目标无效", x.Pos())
}

// compileIncDecIndexPost 已不再使用（下标自增已改为通用的路径写回实现）。
// 保留此函数以兼容旧调用点（当前没有调用方）。
func (c *Compiler) compileIncDecIndexPost(t *ast.IndexExpr, delta int, post bool) error {
	return fmt.Errorf("第 %d 行：暂不支持下标元素的后置自增作为表达式使用", t.Pos())
}

// compileTernary 编译三元表达式。
func (c *Compiler) compileTernary(x *ast.TernaryExpr) error {
	if x.IfNil {
		// cond ?: else —— 条件为真时返回条件本身的值
		if err := c.compileExpr(x.Cond); err != nil {
			return err
		}
		j := c.emit(bytecode.OpJmpIfTrueKeep, 0, 0, 0)
		c.emit(bytecode.OpPop)
		if err := c.compileExpr(x.Else); err != nil {
			return err
		}
		c.patch(j, c.here())
		return nil
	}
	if err := c.compileExpr(x.Cond); err != nil {
		return err
	}
	jFalse := c.emit(bytecode.OpJmpIfFalse, 0, 0, 0)
	if err := c.compileExpr(x.Then); err != nil {
		return err
	}
	jEnd := c.emit(bytecode.OpJmp, 0, 0, 0)
	c.patch(jFalse, c.here())
	if err := c.compileExpr(x.Else); err != nil {
		return err
	}
	c.patch(jEnd, c.here())
	return nil
}

// compileCall 编译函数调用（普通函数、方法、静态方法、闭包变量、动态调用）。
func (c *Compiler) compileCall(x *ast.CallExpr) error {
	// 普通函数名调用：Callee 是 ConstExpr
	if ce, ok := x.Callee.(*ast.ConstExpr); ok {
		name := strings.ToLower(ce.Name)
		// 内置函数在运行期按名字分发，参数数量在编译期已知。
		// 引用传递：若被调用的用户函数声明了引用参数，对应实参必须是变量，编译时压入变量单元。
		if decl, ok := c.funcDecls[name]; ok && len(decl.Params) > 0 {
			if err := c.compileUserCallArgs(decl, x.Args); err != nil {
				return err
			}
			c.emit(bytecode.OpCall, c.addConst(name), len(x.Args), 0)
			return nil
		}
		if byRefArgs, ok := refFuncs[name]; ok {
			// 按引用传递的内置函数：对应参数是变量时压入变量单元
			for i, a := range x.Args {
				if byRefArgs[i] {
					if ve, ok := a.(*ast.VarExpr); ok {
						slot := c.resolveVar(ve.Name)
						c.emit(bytecode.OpRefLoad, int(slot), 0, 0)
						continue
					}
				}
				if err := c.compileExpr(a); err != nil {
					return err
				}
			}
			c.emit(bytecode.OpCall, c.addConst(name), len(x.Args), 0)
			return nil
		}
		// 字符串/数组相关内置函数：返回新数组，不修改参数
		if err := c.compileArgs(x.Args); err != nil {
			return err
		}
		c.emit(bytecode.OpCall, c.addConst(name), len(x.Args), 0)
		return nil
	}
	// 方法调用：$obj->method(...)
	if me, ok := x.Callee.(*ast.MemberExpr); ok {
		if err := c.compileExpr(me.X); err != nil {
			return err
		}
		if err := c.compileArgs(x.Args); err != nil {
			return err
		}
		// OpCallMethod 需要栈上布局 [obj, args...]，参数个数由 B 指定
		c.emit(bytecode.OpCallMethod, c.addConst(me.Name), len(x.Args), boolInt(me.Nullsafe))
		return nil
	}
	// 静态方法调用：Class::method(...)
	if se, ok := x.Callee.(*ast.StaticExpr); ok {
		if err := c.compileArgs(x.Args); err != nil {
			return err
		}
		c.emit(bytecode.OpCallStatic, c.addConst(se.Class), c.addConst(se.Name), len(x.Args))
		return nil
	}
	// 其他可调用表达式：闭包变量、返回闭包的表达式等
	if err := c.compileExpr(x.Callee); err != nil {
		return err
	}
	if err := c.compileArgs(x.Args); err != nil {
		return err
	}
	c.emit(bytecode.OpCallDynamic, len(x.Args), 0, 0)
	return nil
}

// compileUserCallArgs 编译用户函数调用的实参。
// 对于按引用传递的参数（&$x），如果实参是变量则压入变量单元（Cell），让函数内修改直接生效；
// 若实参是其他表达式，则按值传递（与 PHP 报错行为不同，但更宽容）。
func (c *Compiler) compileUserCallArgs(decl *ast.FuncDecl, args []ast.Expr) error {
	for i, a := range args {
		byRef := i < len(decl.Params) && decl.Params[i].ByRef
		if byRef {
			if ve, ok := a.(*ast.VarExpr); ok {
				slot := c.resolveVar(ve.Name)
				c.emit(bytecode.OpRefLoad, int(slot), 0, 0)
				continue
			}
		}
		if err := c.compileExpr(a); err != nil {
			return err
		}
	}
	return nil
}

// refFuncs 是按引用修改参数的内置函数集合：函数名 -> 需要以变量单元传递的参数下标集合。
// 调用这些函数时，编译器会把指定参数作为变量单元（Cell）压栈，而不是值。
var refFuncs = map[string]map[int]bool{
	"sort":          {0: true},
	"rsort":         {0: true},
	"asort":         {0: true},
	"arsort":        {0: true},
	"ksort":         {0: true},
	"krsort":        {0: true},
	"usort":         {0: true},
	"uasort":        {0: true},
	"uksort":        {0: true},
	"natsort":       {0: true},
	"natcasesort":   {0: true},
	"shuffle":       {0: true},
	"array_push":    {0: true},
	"array_pop":     {0: true},
	"array_shift":   {0: true},
	"array_unshift": {0: true},
	"array_splice":  {0: true},
	"array_walk":    {0: true},
	"array_walk_recursive": {0: true},
	"settype":       {0: true},
	"preg_match":    {2: true},
	"preg_match_all": {2: true},
	"parse_str":     {1: true},
}

// boolInt 把 bool 转为 0/1。
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// compileArgs 编译调用参数（支持展开参数 ...$args）。
func (c *Compiler) compileArgs(args []ast.Expr) error {
	for _, a := range args {
		if u, ok := a.(*ast.UnaryExpr); ok && u.Op == "..." {
			// 展开参数：调用虚拟机的 __spread_args 生成参数数组，再展开压栈
			// 简化：把展开的参数当作普通参数压入，虚拟机会在 OpCall 中根据特殊标记展开。
			if err := c.compileExpr(u.X); err != nil {
				return err
			}
			c.emit(bytecode.OpCast, bytecode.CastArray, 0, 0)
			c.emit(bytecode.OpCall, c.addConst("__spread_marker"), 1, 0)
			continue
		}
		if err := c.compileExpr(a); err != nil {
			return err
		}
	}
	return nil
}

// compileIndexGet 编译下标读取 $a[i]。
func (c *Compiler) compileIndexGet(x *ast.IndexExpr) error {
	if err := c.compileExpr(x.X); err != nil {
		return err
	}
	if x.Index == nil {
		return fmt.Errorf("第 %d 行：读取时下标不能为空", x.Pos())
	}
	if err := c.compileExpr(x.Index); err != nil {
		return err
	}
	c.emit(bytecode.OpIndexGet)
	return nil
}

// compileMemberGet 编译属性读取 $obj->prop。
func (c *Compiler) compileMemberGet(x *ast.MemberExpr) error {
	if err := c.compileExpr(x.X); err != nil {
		return err
	}
	if x.Nullsafe {
		// $obj?->prop：对象为 null 时返回 null
		c.emit(bytecode.OpPropGetQuiet, c.addConst(x.Name), 0, 0)
		return nil
	}
	c.emit(bytecode.OpPropGet, c.addConst(x.Name), 0, 0)
	return nil
}

// compileStaticExpr 编译静态成员访问 Class::CONST 或 Class::$prop。
func (c *Compiler) compileStaticExpr(x *ast.StaticExpr) error {
	if x.IsMethod {
		return fmt.Errorf("第 %d 行：静态方法调用应通过 CallExpr 处理", x.Pos())
	}
	if x.IsConst {
		// 类常量（也可能是 ::class）
		c.emit(bytecode.OpClassConst, c.addConst(x.Class), c.addConst(x.Name), 0)
		return nil
	}
	c.emit(bytecode.OpStaticGet, c.addConst(x.Class), c.addConst(x.Name), 0)
	return nil
}

// compileArrayLit 编译数组字面量。
func (c *Compiler) compileArrayLit(x *ast.ArrayLit) error {
	c.emit(bytecode.OpArrayNew)
	for _, item := range x.Items {
		if item.Spread {
			if err := c.compileExpr(item.Value); err != nil {
				return err
			}
			c.emit(bytecode.OpArraySpread)
			continue
		}
		if item.Key != nil {
			if err := c.compileExpr(item.Key); err != nil {
				return err
			}
			if err := c.compileExpr(item.Value); err != nil {
				return err
			}
			c.emit(bytecode.OpArraySet, 0, 0, 0)
		} else {
			if err := c.compileExpr(item.Value); err != nil {
				return err
			}
			c.emit(bytecode.OpArraySet, 1, 0, 0)
		}
	}
	return nil
}

// compileClosure 编译闭包表达式（普通匿名函数与箭头函数）。
func (c *Compiler) compileClosure(x *ast.ClosureExpr) error {
	// 创建函数对象
	fn := &bytecode.Function{Name: "{closure}", FileName: c.fileName, Line: int32(x.Pos())}
	idx := int32(len(c.prog.Functions))
	c.prog.Functions = append(c.prog.Functions, fn)
	// 编译闭包体
	fs := newFuncState(fn, "{closure}")
	fs.isClosure = true
	fs.curClass = c.cur().curClass
	// 参数槽位
	for _, p := range x.Func.Params {
		slot := fs.nextSlot
		fs.nextSlot++
		fs.scopes[0][p.Name] = slot
		fn.Params = append(fn.Params, bytecode.Param{Name: p.Name, ByRef: p.ByRef, Variadic: p.Variadic})
	}
	// 闭包编译时当前函数上下文仍在外层（尚未压入闭包帧），
	// 因此外层上下文就是 c.cur()。
	outer := c.cur()
	var captures []bytecode.Capture
	for i, name := range x.Uses {
		byRef := x.UseByRef[i]
		outerSlot, ok := outerLookup(outer, name)
		if !ok {
			// 外层没有这个变量：在外层创建槽位（值为 null）
			outerSlot = outer.nextSlot
			outer.nextSlot++
			outer.scopes[len(outer.scopes)-1][name] = outerSlot
		}
		innerSlot := fs.nextSlot
		fs.nextSlot++
		fs.scopes[0][name] = innerSlot
		fs.closureUse[name] = true
		captures = append(captures, bytecode.Capture{Name: name, ByRef: byRef, Slot: outerSlot, Inner: innerSlot})
	}
	// 箭头函数：自动捕获函数体中引用的所有外层变量
	if x.IsArrow {
		// 先收集函数体中出现的变量名（不含参数与局部变量）
		used := collectVars(x.ArrowExpr)
		paramSet := map[string]bool{}
		for _, p := range x.Func.Params {
			paramSet[p.Name] = true
		}
		for name := range used {
			if paramSet[name] {
				continue
			}
			if _, exists := fs.closureUse[name]; exists {
				continue
			}
			// 在外层查找（包括外层闭包的捕获槽位与自动捕获槽位）
			if outerSlot, ok := outerLookup(outer, name); ok {
				innerSlot := fs.nextSlot
				fs.nextSlot++
				fs.scopes[0][name] = innerSlot
				fs.closureUse[name] = true
				captures = append(captures, bytecode.Capture{Name: name, ByRef: false, Slot: outerSlot, Inner: innerSlot})
			}
		}
	}
	// 参数默认值
	c.funcStack = append(c.funcStack, fs)
	for i, p := range x.Func.Params {
		if p.Default != nil {
			v, err := c.evalConstExpr(p.Default)
			if err != nil {
				c.funcStack = c.funcStack[:len(c.funcStack)-1]
				return fmt.Errorf("第 %d 行：闭包参数 $%s 的默认值必须是常量表达式", x.Pos(), p.Name)
			}
			fn.Params[i].HasDefault = true
			fn.Params[i].Default = int32(c.addConst(v))
		}
	}
	// 编译函数体
	if x.IsArrow {
		// 箭头函数体是单个表达式，自动 return
		if err := c.compileExpr(x.ArrowExpr); err != nil {
			c.funcStack = c.funcStack[:len(c.funcStack)-1]
			return err
		}
		c.emit(bytecode.OpReturn)
	} else {
		if err := c.compileStmts(x.Func.Body); err != nil {
			c.funcStack = c.funcStack[:len(c.funcStack)-1]
			return err
		}
		c.emit(bytecode.OpNil)
		c.emit(bytecode.OpReturn)
	}
	fn.NumSlots = int(fs.nextSlot)
	fn.SlotNames = buildSlotNames(fs)
	fn.IsClosure = true
	fn.Captures = captures
	c.funcStack = c.funcStack[:len(c.funcStack)-1]
	// 生成创建闭包的指令
	ci := bytecode.ClosureInfo{FuncIdx: idx, Captures: captures, Arrow: x.IsArrow}
	ciIdx := len(c.prog.Closures)
	c.prog.Closures = append(c.prog.Closures, ci)
	c.emit(bytecode.OpMakeClosure, ciIdx, 0, 0)
	return nil
}

// collectVars 收集表达式中引用的所有变量名（用于箭头函数自动捕获）。
func collectVars(e ast.Expr) map[string]bool {
	out := map[string]bool{}
	var walk func(ast.Expr)
	walk = func(e ast.Expr) {
		switch x := e.(type) {
		case nil:
			return
		case *ast.VarExpr:
			out[x.Name] = true
		case *ast.UnaryExpr:
			walk(x.X)
		case *ast.CastExpr:
			walk(x.X)
		case *ast.BinaryExpr:
			walk(x.L)
			walk(x.R)
		case *ast.AssignExpr:
			walk(x.Target)
			walk(x.Value)
		case *ast.IncDecExpr:
			walk(x.X)
		case *ast.TernaryExpr:
			walk(x.Cond)
			walk(x.Then)
			walk(x.Else)
		case *ast.CallExpr:
			walk(x.Callee)
			for _, a := range x.Args {
				walk(a)
			}
		case *ast.IndexExpr:
			walk(x.X)
			walk(x.Index)
		case *ast.MemberExpr:
			walk(x.X)
		case *ast.ArrayLit:
			for _, it := range x.Items {
				walk(it.Key)
				walk(it.Value)
			}
		case *ast.InterpString:
			for _, p := range x.Parts {
				walk(p)
			}
		case *ast.ClosureExpr:
			// 嵌套闭包不自动捕获外层变量
		case *ast.NewExpr:
			for _, a := range x.Args {
				walk(a)
			}
		case *ast.IssetExpr:
			for _, v := range x.Vars {
				walk(v)
			}
		case *ast.EmptyExpr:
			walk(x.X)
		case *ast.MatchExpr:
			walk(x.Subject)
			for _, arm := range x.Arms {
				for _, c := range arm.Conds {
					walk(c)
				}
				walk(arm.Body)
			}
		case *ast.CloneExpr:
			walk(x.X)
		case *ast.InstanceofExpr:
			walk(x.X)
		case *ast.ListExpr:
			for _, it := range x.Items {
				walk(it)
			}
		}
	}
	walk(e)
	return out
}

// compileNew 编译 new Class(...)。
func (c *Compiler) compileNew(x *ast.NewExpr) error {
	if err := c.compileArgs(x.Args); err != nil {
		return err
	}
	c.emit(bytecode.OpNew, c.addConst(x.Class), len(x.Args), 0)
	return nil
}

// compileIsset 编译 isset(...)。
func (c *Compiler) compileIsset(x *ast.IssetExpr) error {
	if len(x.Vars) == 0 {
		c.emit(bytecode.OpFalse)
		return nil
	}
	for i, v := range x.Vars {
		if err := c.compileExprQuiet(v); err != nil {
			return err
		}
		// 转为布尔：未定义哨兵或 null 为 false，其余为 true
		c.emit(bytecode.OpIssetValue)
		if i > 0 {
			c.emit(bytecode.OpBitAnd) // 逻辑与（两边都是 bool）
		}
	}
	return nil
}

// compileEmpty 编译 empty($x)。
func (c *Compiler) compileEmpty(x *ast.EmptyExpr) error {
	if err := c.compileExprQuiet(x.X); err != nil {
		return err
	}
	c.emit(bytecode.OpEmptyValue)
	return nil
}

// compileMatch 编译 match 表达式。
func (c *Compiler) compileMatch(x *ast.MatchExpr) error {
	// 计算 subject 保存在栈上
	if err := c.compileExpr(x.Subject); err != nil {
		return err
	}
	var endJumps []int
	var defaultArm = -1
	for i, arm := range x.Arms {
		if arm.Conds == nil {
			defaultArm = i
			continue
		}
		// 比较每个条件
		var armJumps []int
		for _, cond := range arm.Conds {
			c.emit(bytecode.OpDup)
			if err := c.compileExpr(cond); err != nil {
				return err
			}
			c.emit(bytecode.OpIdentical)
			armJumps = append(armJumps, c.emit(bytecode.OpJmpIfTrue, 0, 0, 0))
		}
		jNext := c.emit(bytecode.OpJmp, 0, 0, 0)
		for _, j := range armJumps {
			c.patch(j, c.here())
		}
		// 匹配：弹出 subject，计算结果
		c.emit(bytecode.OpPop)
		if err := c.compileExpr(arm.Body); err != nil {
			return err
		}
		endJumps = append(endJumps, c.emit(bytecode.OpJmp, 0, 0, 0))
		c.patch(jNext, c.here())
	}
	// default
	c.emit(bytecode.OpPop) // 弹出 subject
	if defaultArm >= 0 {
		if err := c.compileExpr(x.Arms[defaultArm].Body); err != nil {
			return err
		}
	} else {
		// 没有匹配：抛出 UnhandledMatchError
		c.emit(bytecode.OpConst, c.addConst("UnhandledMatchError"), 0, 0)
		c.emit(bytecode.OpConst, c.addConst("Unhandled match value"), 0, 0)
		c.emit(bytecode.OpCall, c.addConst("__throw"), 2, 0)
	}
	for _, j := range endJumps {
		c.patch(j, c.here())
	}
	return nil
}

// assignTo 把栈顶的值赋给一个左值表达式（用于解构赋值）。
// 栈顶的值被消耗；赋值表达式本身的结果不需要保留（由调用方处理）。
func (c *Compiler) assignTo(target ast.Expr) error {
	switch t := target.(type) {
	case *ast.VarExpr:
		slot := c.resolveVar(t.Name)
		c.emit(bytecode.OpStore, int(slot), 0, 0)
		c.emit(bytecode.OpPop) // 弹出赋值结果（值已存入变量）
		return nil
	case *ast.IndexExpr:
		// 栈顶是值；需要 [container, key, val]
		// 先弹出值到新临时槽，再编译 container/key，最后把值压回并写入
		tmp := c.allocTempSlot()
		c.emit(bytecode.OpStore, int(tmp), 0, 0) // 弹出 val 存入临时
		c.emit(bytecode.OpPop)
		if err := c.compileExpr(t.X); err != nil {
			return err
		}
		if t.Index == nil {
			c.emit(bytecode.OpNil)
		} else if err := c.compileExpr(t.Index); err != nil {
			return err
		}
		c.emit(bytecode.OpLoad, int(tmp), 0, 0)
		c.emit(bytecode.OpIndexSet, 0, 0, 0)
		c.emit(bytecode.OpPop)
		return nil
	case *ast.MemberExpr:
		tmp := c.allocTempSlot()
		c.emit(bytecode.OpStore, int(tmp), 0, 0)
		c.emit(bytecode.OpPop)
		if err := c.compileExpr(t.X); err != nil {
			return err
		}
		c.emit(bytecode.OpLoad, int(tmp), 0, 0)
		c.emit(bytecode.OpPropSet, c.addConst(t.Name), 0, 0)
		c.emit(bytecode.OpPop)
		return nil
	case *ast.ListExpr:
		// 嵌套解构：暂不支持
		return fmt.Errorf("嵌套解构赋值暂不支持")
	}
	return fmt.Errorf("解构赋值的目标无效")
}

// tempSlots 管理解构赋值用的临时槽位。
// 为了简单，这里直接在当前函数里分配新的槽位（每个临时槽只使用一次）。
func (c *Compiler) allocTempSlot() int32 {
	fs := c.cur()
	slot := fs.nextSlot
	fs.nextSlot++
	return slot
}

// evalConstExpr 在编译期求值常量表达式（用于参数默认值、属性默认值、类常量、static 初始值）。
func (c *Compiler) evalConstExpr(e ast.Expr) (any, error) {
	switch x := e.(type) {
	case *ast.IntLit:
		return x.Val, nil
	case *ast.FloatLit:
		return x.Val, nil
	case *ast.StringLit:
		return x.Val, nil
	case *ast.ConstExpr:
		switch strings.ToLower(x.Name) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		}
		if v, ok := value.BuiltinConst(x.Name); ok {
			return v, nil
		}
		return nil, fmt.Errorf("未知常量 %s", x.Name)
	case *ast.UnaryExpr:
		v, err := c.evalConstExpr(x.X)
		if err != nil {
			return nil, err
		}
		switch x.Op {
		case "-":
			switch n := v.(type) {
			case int64:
				return -n, nil
			case float64:
				return -n, nil
			}
		case "+":
			return v, nil
		case "!":
			return !toBool(v), nil
		case "~":
			if n, ok := v.(int64); ok {
				return ^n, nil
			}
		}
		return nil, fmt.Errorf("不支持的常量一元运算")
	case *ast.BinaryExpr:
		l, err := c.evalConstExpr(x.L)
		if err != nil {
			return nil, err
		}
		r, err := c.evalConstExpr(x.R)
		if err != nil {
			return nil, err
		}
		return evalConstBinary(x.Op, l, r)
	case *ast.ArrayLit:
		arr := value.NewArray()
		for _, it := range x.Items {
			if it.Spread {
				return nil, fmt.Errorf("数组展开不支持用于常量")
			}
			var key any = &value.AutoKey{}
			if it.Key != nil {
				k, err := c.evalConstExpr(it.Key)
				if err != nil {
					return nil, err
				}
				key = k
			}
			v, err := c.evalConstExpr(it.Value)
			if err != nil {
				return nil, err
			}
			if _, auto := key.(*value.AutoKey); auto {
				arr.Append(v)
			} else {
				arr.Set(key, v)
			}
		}
		return arr, nil
	}
	return nil, fmt.Errorf("非常量表达式")
}

// toBool 编译期布尔转换。
func toBool(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case int64:
		return x != 0
	case float64:
		return x != 0
	case string:
		return x != "" && x != "0"
	case *value.Array:
		return x.Len() > 0
	}
	return true
}

// evalConstBinary 在编译期计算常量二元运算（仅支持基础算术与比较）。
func evalConstBinary(op string, l, r any) (any, error) {
	li, lok := l.(int64)
	ri, rok := r.(int64)
	if lok && rok {
		switch op {
		case "+":
			return li + ri, nil
		case "-":
			return li - ri, nil
		case "*":
			return li * ri, nil
		case "/":
			if ri == 0 {
				return nil, fmt.Errorf("常量表达式除以零")
			}
			return float64(li) / float64(ri), nil
		case "%":
			if ri == 0 {
				return nil, fmt.Errorf("常量表达式取模零")
			}
			return li % ri, nil
		case "**":
			return int64(math.Pow(float64(li), float64(ri))), nil
		case ".":
			return strconv.FormatInt(li, 10) + strconv.FormatInt(ri, 10), nil
		case "|":
			return li | ri, nil
		case "&":
			return li & ri, nil
		case "^":
			return li ^ ri, nil
		case "<<":
			return li << uint(ri), nil
		case ">>":
			return li >> uint(ri), nil
		}
	}
	if ls, ok := l.(string); ok {
		if rs, ok := r.(string); ok && op == "." {
			return ls + rs, nil
		}
	}
	return nil, fmt.Errorf("不支持的常量表达式运算 %s", op)
}
