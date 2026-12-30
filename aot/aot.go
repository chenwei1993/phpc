// Package aot 实现 PHP 子集到 Go 源码的静态编译（AOT 原型 P0）。
//
// P0 支持范围：
//   - 局部变量与函数参数的类型推断（int / float / string / bool / null）
//   - 算术 / 比较 / 逻辑 / 位运算 / 字符串连接 / 三目 / 自增自减 / 复合赋值
//   - if / while / do-while / for / break / continue
//   - 用户函数定义与调用（递归、默认参数、类型转换）
//   - echo / return
//   - 少量内置函数：strlen / intval / floatval / strval / boolval
//
// 实现思路：两遍扫描。
//  1. 类型推断（inference）：对每个函数/主程序迭代推断变量、参数、返回值类型，直到收敛；
//  2. 代码生成（gen）：按推断出的类型直接生成强类型 Go 代码（int64/float64/string/bool）。
package aot

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"phpc/ast"
	"phpc/parser"
	"phpc/value"
)

// ---------- 类型系统 ----------

// Type 表示静态推断出的 PHP 值类型。
type Type int

const (
	TyUnknown Type = iota // 尚未推断
	TyNull                // null
	TyBool                // bool
	TyInt                 // int64
	TyFloat               // float64
	TyString              // string
	TyDynamic             // 类型冲突/无法静态确定
)

func (t Type) String() string {
	switch t {
	case TyUnknown:
		return "unknown"
	case TyNull:
		return "null"
	case TyBool:
		return "bool"
	case TyInt:
		return "int"
	case TyFloat:
		return "float"
	case TyString:
		return "string"
	case TyDynamic:
		return "dynamic"
	}
	return "?"
}

// goType 返回对应的 Go 类型名；null/unknown/dynamic 返回空串。
func (t Type) goType() string {
	switch t {
	case TyBool:
		return "bool"
	case TyInt:
		return "int64"
	case TyFloat:
		return "float64"
	case TyString:
		return "string"
	}
	return ""
}

func isNum(t Type) bool { return t == TyInt || t == TyFloat }

// isScalarForStr 判断类型是否可安全用于字符串连接（PHP 会做隐式转换）。
func isScalarForStr(t Type) bool {
	return t == TyInt || t == TyFloat || t == TyString || t == TyBool || t == TyNull
}

// joinType 合并两个类型（取“最通用”的类型）：
// unknown 与 null 不参与合并；int/float 合并成 float；其余冲突变成 dynamic。
func joinType(a, b Type) Type {
	if a == TyUnknown {
		return b
	}
	if b == TyUnknown {
		return a
	}
	if a == TyDynamic || b == TyDynamic {
		return TyDynamic
	}
	if a == TyNull {
		return b
	}
	if b == TyNull {
		return a
	}
	if a == b {
		return a
	}
	if isNum(a) && isNum(b) {
		return TyFloat
	}
	return TyDynamic
}

// zeroValue 返回类型的 Go 零值字面量。
func zeroValue(t Type) string {
	switch t {
	case TyBool:
		return "false"
	case TyInt:
		return "0"
	case TyFloat:
		return "0"
	case TyString:
		return `""`
	}
	return ""
}

// varName 把 PHP 变量名变成 Go 标识符（加 v_ 前缀避免与关键字冲突）。
func varName(name string) string {
	var sb strings.Builder
	sb.WriteString("v_")
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r > 127 {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	return sb.String()
}

// funcName 把 PHP 函数名变成 Go 函数名（加 fn_ 前缀避免与 main 或关键字冲突）。
func funcName(name string) string {
	var sb strings.Builder
	sb.WriteString("fn_")
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r > 127 {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	return sb.String()
}

// ---------- 函数签名与推断结果 ----------

// funcSig 保存一个用户函数的签名（可被迭代更新）。
type funcSig struct {
	decl   *ast.FuncDecl
	params []Type
	ret    Type
	goName string
}

// funcResult 保存一次函数/主程序的推断结果，供代码生成使用。
type funcResult struct {
	vars      map[string]Type   // 变量名 -> 类型
	exprTypes map[ast.Expr]Type // 表达式节点 -> 类型
}

// inference 是类型推断器的全局状态。
type inference struct {
	funcs     map[string]*funcSig
	order     []string
	mainVars  map[string]Type
	varsBySig map[*funcSig]map[string]Type

	// 最终结果（record 阶段填充）
	mainRes *funcResult
	results map[*funcSig]*funcResult
}

func newInference() *inference {
	return &inference{
		funcs:     map[string]*funcSig{},
		varsBySig: map[*funcSig]map[string]Type{},
		results:   map[*funcSig]*funcResult{},
	}
}

// collect 递归收集顶层（及块内）的函数声明。
func (in *inference) collect(stmts []ast.Stmt) {
	for _, st := range stmts {
		switch n := st.(type) {
		case *ast.FuncDecl:
			key := strings.ToLower(n.Name)
			if _, ok := in.funcs[key]; !ok {
				in.funcs[key] = &funcSig{
					decl:   n,
					params: make([]Type, len(n.Params)),
					goName: funcName(n.Name),
				}
				in.order = append(in.order, key)
			}
		case *ast.BlockStmt:
			in.collect(n.Stmts)
		case *ast.IfStmt:
			in.collect([]ast.Stmt{n.Then})
			for _, ei := range n.ElseIfs {
				in.collect([]ast.Stmt{ei.Body})
			}
			if n.Else != nil {
				in.collect([]ast.Stmt{n.Else})
			}
		case *ast.WhileStmt:
			in.collect([]ast.Stmt{n.Body})
		case *ast.DoWhileStmt:
			in.collect([]ast.Stmt{n.Body})
		case *ast.ForStmt:
			in.collect([]ast.Stmt{n.Body})
		case *ast.SwitchStmt:
			for _, c := range n.Cases {
				in.collect(c.Stmts)
			}
		}
	}
}

func mapsEqual(a, b map[string]Type) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func sliceEqual(a, b []Type) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type sigSnap struct {
	params []Type
	ret    Type
}

// run 迭代推断直到收敛（最多 32 轮）。
func (in *inference) run(prog *ast.Program) {
	for iter := 0; iter < 32; iter++ {
		before := map[string]sigSnap{}
		for k, s := range in.funcs {
			before[k] = sigSnap{params: append([]Type(nil), s.params...), ret: s.ret}
		}

		// 主程序
		w := &walker{in: in, env: map[string]Type{}}
		w.walkStmts(prog.Stmts)
		mainChanged := !mapsEqual(w.env, in.mainVars)
		if mainChanged {
			in.mainVars = w.env
		}

		// 每个函数
		funcChanged := false
		for _, key := range in.order {
			sig := in.funcs[key]
			w := &walker{in: in, sig: sig, env: map[string]Type{}}
			for i, p := range sig.decl.Params {
				w.env[p.Name] = sig.params[i]
			}
			w.walkStmts(sig.decl.Body)
			if !mapsEqual(w.env, in.varsBySig[sig]) {
				in.varsBySig[sig] = w.env
				funcChanged = true
			}
		}
		sigChanged := false
		for k, s := range in.funcs {
			b := before[k]
			if !sliceEqual(b.params, s.params) || b.ret != s.ret {
				sigChanged = true
				break
			}
		}
		if !mainChanged && !funcChanged && !sigChanged {
			break
		}
	}
}

// record 做最后一次遍历并记录表达式类型与变量类型，供代码生成使用。
func (in *inference) record(prog *ast.Program) {
	{
		w := &walker{in: in, env: map[string]Type{}, record: map[ast.Expr]Type{}}
		w.walkStmts(prog.Stmts)
		in.mainVars = w.env
		in.mainRes = &funcResult{vars: w.env, exprTypes: w.record}
	}
	for _, key := range in.order {
		sig := in.funcs[key]
		w := &walker{in: in, sig: sig, env: map[string]Type{}, record: map[ast.Expr]Type{}}
		for i, p := range sig.decl.Params {
			w.env[p.Name] = sig.params[i]
		}
		w.walkStmts(sig.decl.Body)
		in.results[sig] = &funcResult{vars: w.env, exprTypes: w.record}
	}
}

// ---------- 类型推断遍历器 ----------

type walker struct {
	in     *inference
	sig    *funcSig // 当前函数（主程序为 nil）
	env    map[string]Type
	record map[ast.Expr]Type // 非 nil 时记录每个表达式节点的类型
}

func (w *walker) assignVar(name string, t Type) {
	w.env[name] = joinType(w.env[name], t)
}

func (w *walker) walkStmts(stmts []ast.Stmt) {
	for _, s := range stmts {
		w.walkStmt(s)
	}
}

func (w *walker) walkStmt(s ast.Stmt) {
	switch n := s.(type) {
	case *ast.EchoStmt:
		for _, e := range n.Exprs {
			w.walkExpr(e)
		}
	case *ast.ExprStmt:
		w.walkExpr(n.X)
	case *ast.BlockStmt:
		w.walkStmts(n.Stmts)
	case *ast.IfStmt:
		w.walkExpr(n.Cond)
		w.walkStmt(n.Then)
		for _, ei := range n.ElseIfs {
			w.walkExpr(ei.Cond)
			w.walkStmt(ei.Body)
		}
		if n.Else != nil {
			w.walkStmt(n.Else)
		}
	case *ast.WhileStmt:
		w.walkExpr(n.Cond)
		w.walkStmt(n.Body)
	case *ast.DoWhileStmt:
		w.walkStmt(n.Body)
		w.walkExpr(n.Cond)
	case *ast.ForStmt:
		for _, e := range n.Init {
			w.walkExpr(e)
		}
		for _, e := range n.Cond {
			w.walkExpr(e)
		}
		for _, e := range n.Step {
			w.walkExpr(e)
		}
		w.walkStmt(n.Body)
	case *ast.BreakStmt, *ast.ContinueStmt:
	case *ast.ReturnStmt:
		if n.X != nil {
			t := w.walkExpr(n.X)
			if w.sig != nil {
				w.sig.ret = joinType(w.sig.ret, t)
			}
		} else if w.sig != nil {
			w.sig.ret = joinType(w.sig.ret, TyNull)
		}
	case *ast.FuncDecl:
		// 函数体由各自的遍历处理
	case *ast.ConstStmt:
		t := w.walkExpr(n.Expr)
		w.assignVar(n.Name, t)
	}
}

func (w *walker) walkExpr(e ast.Expr) Type {
	t := w.walkExprInner(e)
	if w.record != nil {
		w.record[e] = t
	}
	return t
}

func (w *walker) walkExprInner(e ast.Expr) Type {
	switch n := e.(type) {
	case *ast.IntLit:
		return TyInt
	case *ast.FloatLit:
		return TyFloat
	case *ast.StringLit:
		return TyString
	case *ast.InterpString:
		for _, p := range n.Parts {
			w.walkExpr(p)
		}
		return TyString
	case *ast.VarExpr:
		return w.env[n.Name]
	case *ast.ConstExpr:
		if t, ok := builtinConstType(n.Name); ok {
			return t
		}
		return TyDynamic
	case *ast.UnaryExpr:
		xt := w.walkExpr(n.X)
		switch n.Op {
		case "!":
			return TyBool
		case "+", "-", "~", "@":
			return xt
		}
		return TyDynamic
	case *ast.CastExpr:
		w.walkExpr(n.X)
		switch strings.ToLower(n.Type) {
		case "int", "integer":
			return TyInt
		case "float", "double", "real":
			return TyFloat
		case "string", "binary":
			return TyString
		case "bool", "boolean":
			return TyBool
		}
		return TyDynamic
	case *ast.BinaryExpr:
		return w.binaryType(n)
	case *ast.AssignExpr:
		return w.assignType(n)
	case *ast.IncDecExpr:
		return w.walkExpr(n.X)
	case *ast.TernaryExpr:
		ct := w.walkExpr(n.Cond)
		if n.IfNil {
			et := w.walkExpr(n.Else)
			return joinType(ct, et)
		}
		tt := w.walkExpr(n.Then)
		et := w.walkExpr(n.Else)
		return joinType(tt, et)
	case *ast.CallExpr:
		return w.callType(n)
	case *ast.IssetExpr:
		for _, v := range n.Vars {
			w.walkExpr(v)
		}
		return TyBool
	case *ast.EmptyExpr:
		w.walkExpr(n.X)
		return TyBool
	case *ast.ArrayLit:
		for _, it := range n.Items {
			if it.Key != nil {
				w.walkExpr(it.Key)
			}
			w.walkExpr(it.Value)
		}
		return TyDynamic
	case *ast.IndexExpr:
		w.walkExpr(n.X)
		if n.Index != nil {
			w.walkExpr(n.Index)
		}
		return TyDynamic
	}
	return TyDynamic
}

// binaryType 推断二元表达式的结果类型。
func (w *walker) binaryType(n *ast.BinaryExpr) Type {
	lt := w.walkExpr(n.L)
	rt := w.walkExpr(n.R)
	switch n.Op {
	case "+", "-", "*":
		if lt == TyInt && rt == TyInt {
			return TyInt
		}
		if isNum(lt) && isNum(rt) {
			return TyFloat
		}
		return TyDynamic
	case "/":
		if isNum(lt) && isNum(rt) {
			return TyFloat
		}
		return TyDynamic
	case "%", "&", "|", "^", "<<", ">>":
		if lt == TyInt && rt == TyInt {
			return TyInt
		}
		return TyDynamic
	case "**":
		if isNum(lt) && isNum(rt) {
			return TyFloat
		}
		return TyDynamic
	case ".":
		if isScalarForStr(lt) && isScalarForStr(rt) {
			return TyString
		}
		return TyDynamic
	case "==", "!=", "===", "!==", "<", "<=", ">", ">=", "<=>":
		return TyBool
	case "&&", "||", "and", "or", "xor":
		return TyBool
	case "??":
		return joinType(lt, rt)
	}
	return TyDynamic
}

// assignType 推断赋值表达式，并更新目标变量的类型。
func (w *walker) assignType(n *ast.AssignExpr) Type {
	ve, ok := n.Target.(*ast.VarExpr)
	if !ok {
		w.walkExpr(n.Value)
		return TyDynamic
	}
	vt := w.walkExpr(n.Value)
	if n.Op == "=" {
		w.assignVar(ve.Name, vt)
		return w.env[ve.Name]
	}
	cur := w.env[ve.Name]
	var result Type
	switch n.Op {
	case ".=":
		result = TyString
	case "+=", "-=", "*=":
		if cur == TyUnknown {
			cur = vt
		}
		if cur == TyInt && vt == TyInt {
			result = TyInt
		} else if isNum(cur) && isNum(vt) {
			result = TyFloat
		} else {
			result = TyDynamic
		}
	case "/=":
		result = TyFloat
	case "%=", "&=", "|=", "^=", "<<=", ">>=":
		if (cur == TyInt || cur == TyUnknown) && vt == TyInt {
			result = TyInt
		} else {
			result = TyDynamic
		}
	case "??=":
		result = joinType(cur, vt)
	default:
		result = TyDynamic
	}
	w.assignVar(ve.Name, result)
	return result
}

// callType 推断函数调用：用户函数更新其参数/返回类型；内置函数查表。
func (w *walker) callType(n *ast.CallExpr) Type {
	ce, ok := n.Callee.(*ast.ConstExpr)
	if !ok {
		for _, a := range n.Args {
			w.walkExpr(a)
		}
		return TyDynamic
	}
	name := strings.ToLower(ce.Name)
	argTypes := make([]Type, len(n.Args))
	for i, a := range n.Args {
		argTypes[i] = w.walkExpr(a)
	}
	if sig, ok := w.in.funcs[name]; ok {
		for i, at := range argTypes {
			if i < len(sig.params) {
				sig.params[i] = joinType(sig.params[i], at)
			}
		}
		return sig.ret
	}
	if t, ok := builtinCallType(name, argTypes); ok {
		return t
	}
	return TyDynamic
}

// builtinConstType 返回内置常量（true/false/null/PHP_EOL/...）的类型。
func builtinConstType(name string) (Type, bool) {
	switch strings.ToLower(name) {
	case "true", "false":
		return TyBool, true
	case "null":
		return TyNull, true
	}
	v, ok := value.BuiltinConst(name)
	if !ok {
		return TyUnknown, false
	}
	switch v.(type) {
	case int64:
		return TyInt, true
	case float64:
		return TyFloat, true
	case string:
		return TyString, true
	case bool:
		return TyBool, true
	}
	return TyUnknown, false
}

// builtinCallType 返回 P0 支持的内置函数的返回类型。
func builtinCallType(name string, args []Type) (Type, bool) {
	switch name {
	case "strlen", "intval", "count":
		if name == "strlen" && (len(args) != 1 || args[0] != TyString) {
			return TyUnknown, false
		}
		return TyInt, true
	case "floatval":
		return TyFloat, true
	case "strval":
		return TyString, true
	case "boolval":
		return TyBool, true
	}
	return TyUnknown, false
}

// ---------- 入口 ----------

// Options 控制代码生成。
type Options struct {
	PackageName string // Go 包名，默认 main
}

// Generate 把 PHP 源码编译为 Go 源码。
func Generate(src string, opts Options) (string, error) {
	prog, err := parser.Parse(src)
	if err != nil {
		return "", err
	}
	return GenerateProgram(prog, opts)
}

// GenerateProgram 把 AST 编译为 Go 源码。
func GenerateProgram(prog *ast.Program, opts Options) (string, error) {
	if opts.PackageName == "" {
		opts.PackageName = "main"
	}
	inf := newInference()
	inf.collect(prog.Stmts)
	inf.run(prog)
	inf.record(prog)

	g := &gen{
		inf:     inf,
		imports: map[string]bool{},
		b:       &strings.Builder{},
	}
	// 先做类型完整性检查
	if err := g.checkMain(inf); err != nil {
		return "", err
	}
	for _, key := range inf.order {
		sig := inf.funcs[key]
		if err := g.checkFunc(sig); err != nil {
			return "", err
		}
	}
	// 生成用户函数与 main
	for _, key := range inf.order {
		if err := g.genFunc(inf.funcs[key]); err != nil {
			return "", err
		}
	}
	if err := g.genMain(prog); err != nil {
		return "", err
	}
	return g.assemble(opts.PackageName), nil
}

// ---------- 代码生成 ----------

type gen struct {
	b       *strings.Builder
	ind     int
	inf     *inference
	res     *funcResult
	sig     *funcSig
	imports map[string]bool
	inMain  bool
}

func (g *gen) use(pkg string) { g.imports[pkg] = true }

func (g *gen) line(format string, args ...any) {
	for i := 0; i < g.ind; i++ {
		g.b.WriteByte('\t')
	}
	if len(args) == 0 {
		g.b.WriteString(format)
	} else {
		fmt.Fprintf(g.b, format, args...)
	}
	g.b.WriteByte('\n')
}

func (g *gen) errf(node ast.Node, format string, args ...any) error {
	line := 0
	if node != nil {
		line = node.Pos()
	}
	return fmt.Errorf("AOT 编译失败（第 %d 行）：%s", line, fmt.Sprintf(format, args...))
}

// checkMain 检查主程序所有变量类型都已确定。
func (g *gen) checkMain(inf *inference) error {
	return g.checkVars(inf.mainRes.vars, "主程序")
}

// checkFunc 检查函数的参数、返回值、局部变量类型。
func (g *gen) checkFunc(sig *funcSig) error {
	res := infResult(g.inf, sig)
	for i, p := range sig.decl.Params {
		pt := sig.params[i]
		if pt == TyUnknown || pt == TyDynamic {
			return g.errf(sig.decl, "无法推断函数 %s() 的参数 $%s 的类型", sig.decl.Name, p.Name)
		}
		if p.ByRef {
			return g.errf(sig.decl, "AOT P0 暂不支持引用参数 &$%s", p.Name)
		}
	}
	if sig.ret == TyDynamic {
		return g.errf(sig.decl, "无法推断函数 %s() 的返回类型", sig.decl.Name)
	}
	if sig.ret == TyUnknown {
		// 没有任何 return 语句：视为无返回值
		sig.ret = TyNull
	}
	return g.checkVars(res.vars, "函数 "+sig.decl.Name)
}

func infResult(inf *inference, sig *funcSig) *funcResult {
	if r, ok := inf.results[sig]; ok {
		return r
	}
	return &funcResult{vars: map[string]Type{}, exprTypes: map[ast.Expr]Type{}}
}

func (g *gen) checkVars(vars map[string]Type, where string) error {
	for name, t := range vars {
		if t == TyDynamic {
			return fmt.Errorf("AOT 编译失败：%s 中变量 $%s 的类型无法静态确定（可能是数组/对象/引用/类型混用，P0 原型暂不支持）", where, name)
		}
	}
	return nil
}

// genFunc 生成一个用户函数。
func (g *gen) genFunc(sig *funcSig) error {
	g.res = infResult(g.inf, sig)
	g.sig = sig
	g.inMain = false

	var params []string
	for i, p := range sig.decl.Params {
		pt := sig.params[i]
		if pt.goType() == "" {
			return g.errf(sig.decl, "函数 %s() 的参数 $%s 类型无效", sig.decl.Name, p.Name)
		}
		params = append(params, varName(p.Name)+" "+pt.goType())
	}
	retT := sig.ret
	if retT == TyNull || retT == TyUnknown {
		retT = TyNull
	}
	header := "func " + sig.goName + "(" + strings.Join(params, ", ") + ")"
	if gt := retT.goType(); gt != "" {
		header += " " + gt
	}
	g.line("%s {", header)
	g.ind++

	// 局部变量声明
	if err := g.declareLocals(sig.decl.Params, g.res.vars); err != nil {
		return err
	}
	g.declareParamBuilders(sig.decl.Params, g.res.vars)
	// 函数体
	if err := g.stmts(sig.decl.Body); err != nil {
		return err
	}
	// Go 要求有返回值的函数在所有路径上返回：补一个不可达的 return
	if retT.goType() != "" {
		g.line("return %s", zeroValue(retT))
	}
	g.ind--
	g.line("}")
	g.line("")
	return nil
}

// genMain 生成 main 函数（对应 PHP 顶层代码）。
func (g *gen) genMain(prog *ast.Program) error {
	g.res = g.inf.mainRes
	g.sig = nil
	g.inMain = true
	g.line("func main() {")
	g.ind++
	if err := g.declareLocals(nil, g.res.vars); err != nil {
		return err
	}
	if err := g.stmts(prog.Stmts); err != nil {
		return err
	}
	g.ind--
	g.line("}")
	return nil
}

// declareLocals 声明函数的局部变量（params 中已有的不重复声明）。
// 对每个 string 变量额外声明一个 strings.Builder（用于 .= 快速追加）。
func (g *gen) declareLocals(params []ast.Param, vars map[string]Type) error {
	paramSet := map[string]bool{}
	for _, p := range params {
		paramSet[p.Name] = true
	}
	names := make([]string, 0, len(vars))
	for n := range vars {
		if !paramSet[n] {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		t := vars[n]
		if t == TyUnknown || t == TyNull {
			// 未赋值或 null 的变量不声明（若被读取会在 expr 阶段报错）
			continue
		}
		gt := t.goType()
		if gt == "" {
			continue
		}
		g.line("var %s %s", varName(n), gt)
		g.line("_ = %s", varName(n))
		if t == TyString {
			g.line("var %s_b strings.Builder", varName(n))
			g.line("_ = %s_b", varName(n))
		}
	}
	return nil
}

// declareParamBuilders 为 string 参数补一个 strings.Builder（参数在函数签名里已声明）。
func (g *gen) declareParamBuilders(params []ast.Param, vars map[string]Type) {
	for _, p := range params {
		if vars[p.Name] == TyString {
			g.line("var %s_b strings.Builder", varName(p.Name))
			g.line("_ = %s_b", varName(p.Name))
		}
	}
}

// stmts 生成语句序列。
func (g *gen) stmts(stmts []ast.Stmt) error {
	for _, s := range stmts {
		if err := g.stmt(s); err != nil {
			return err
		}
	}
	return nil
}

// stmt 生成单条语句。
func (g *gen) stmt(s ast.Stmt) error {
	switch n := s.(type) {
	case *ast.EchoStmt:
		return g.genEcho(n)
	case *ast.ExprStmt:
		return g.exprStmt(n.X)
	case *ast.BlockStmt:
		return g.stmts(n.Stmts)
	case *ast.IfStmt:
		return g.genIf(n)
	case *ast.WhileStmt:
		cond, t, err := g.expr(n.Cond)
		if err != nil {
			return err
		}
		g.line("for %s {", g.truthy(cond, t))
		g.ind++
		if err := g.stmt(n.Body); err != nil {
			return err
		}
		g.ind--
		g.line("}")
		return nil
	case *ast.DoWhileStmt:
		g.line("for {")
		g.ind++
		if err := g.stmt(n.Body); err != nil {
			return err
		}
		cond, t, err := g.expr(n.Cond)
		if err != nil {
			return err
		}
		g.line("if !(%s) { break }", g.truthy(cond, t))
		g.ind--
		g.line("}")
		return nil
	case *ast.ForStmt:
		return g.genFor(n)
	case *ast.BreakStmt:
		g.line("break")
		return nil
	case *ast.ContinueStmt:
		g.line("continue")
		return nil
	case *ast.ReturnStmt:
		return g.genReturn(n)
	case *ast.FuncDecl:
		return nil // 函数已单独生成
	case *ast.ConstStmt:
		return g.genConstStmt(n)
	}
	return g.errf(s, "AOT P0 暂不支持语句 %T", s)
}

func (g *gen) genEcho(n *ast.EchoStmt) error {
	var parts []string
	for _, e := range n.Exprs {
		code, t, err := g.expr(e)
		if err != nil {
			return err
		}
		switch t {
		case TyBool:
			parts = append(parts, "phpBoolStr("+code+")")
		case TyFloat:
			// PHP 的 float 转字符串使用 precision=14，与 Go 默认的 %v 不同
			parts = append(parts, "phpFloatStr("+code+")")
		case TyNull:
			parts = append(parts, `""`)
		case TyUnknown, TyDynamic:
			return g.errf(e, "echo 的表达式类型无法确定")
		default:
			parts = append(parts, code)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	g.use("fmt")
	g.line("fmt.Print(%s)", strings.Join(parts, ", "))
	return nil
}

func (g *gen) genIf(n *ast.IfStmt) error {
	cond, t, err := g.expr(n.Cond)
	if err != nil {
		return err
	}
	g.line("if %s {", g.truthy(cond, t))
	g.ind++
	if err := g.stmt(n.Then); err != nil {
		return err
	}
	g.ind--
	for _, ei := range n.ElseIfs {
		c, ct, err := g.expr(ei.Cond)
		if err != nil {
			return err
		}
		g.line("} else if %s {", g.truthy(c, ct))
		g.ind++
		if err := g.stmt(ei.Body); err != nil {
			return err
		}
		g.ind--
	}
	if n.Else != nil {
		g.line("} else {")
		g.ind++
		if err := g.stmt(n.Else); err != nil {
			return err
		}
		g.ind--
	}
	g.line("}")
	return nil
}

func (g *gen) genFor(n *ast.ForStmt) error {
	// 初始化表达式
	for _, e := range n.Init {
		if err := g.exprStmt(e); err != nil {
			return err
		}
	}
	var condStr string
	if len(n.Cond) > 0 {
		cond, t, err := g.expr(n.Cond[len(n.Cond)-1])
		if err != nil {
			return err
		}
		condStr = g.truthy(cond, t)
	}
	var stepStr string
	if len(n.Step) > 0 {
		if len(n.Step) == 1 {
			s, err := g.simpleStmt(n.Step[0])
			if err != nil {
				return err
			}
			stepStr = s
		} else {
			// 多个步进表达式：用函数字面量包起来（Go 的 for post 只能是单条简单语句）
			var sb strings.Builder
			sub := g.subGen(&sb)
			for _, e := range n.Step {
				if err := sub.exprStmt(e); err != nil {
					return err
				}
			}
			stepStr = "func() { " + flattenStmt(&sb) + " }()"
		}
	}
	g.line("for ; %s; %s {", condStr, stepStr)
	g.ind++
	if err := g.stmt(n.Body); err != nil {
		return err
	}
	g.ind--
	g.line("}")
	return nil
}

// flattenStmt 把多行语句压成一行（用于函数字面量内嵌）。
func flattenStmt(sb *strings.Builder) string {
	s := strings.ReplaceAll(sb.String(), "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.TrimSpace(s)
}

// subGen 复制当前生成器状态，但输出到另一个缓冲区（共享 imports、inf 等）。
func (g *gen) subGen(b *strings.Builder) *gen {
	sub := *g
	sub.b = b
	sub.ind = 0
	return &sub
}

func (g *gen) genReturn(n *ast.ReturnStmt) error {
	if n.X == nil {
		if g.sig == nil || g.sig.ret == TyNull || g.sig.ret == TyUnknown {
			g.line("return")
			return nil
		}
		g.line("return %s", zeroValue(g.sig.ret))
		return nil
	}
	code, t, err := g.expr(n.X)
	if err != nil {
		return err
	}
	if g.sig == nil || g.sig.ret == TyNull || g.sig.ret == TyUnknown {
		if g.inMain {
			// 顶层 return：退出脚本；若返回 int 则作为退出码
			if t == TyInt {
				g.use("os")
				g.line("os.Exit(int(%s))", code)
				return nil
			}
			g.line("return")
			return nil
		}
		g.line("_ = %s", code)
		g.line("return")
		return nil
	}
	// 类型转换（例如返回类型 float64 而表达式是 int64）
	retT := g.sig.ret
	code, t = convertTo(code, t, retT)
	if t != retT {
		return g.errf(n, "return 的类型 %s 与函数返回类型 %s 不匹配", t, retT)
	}
	g.line("return %s", code)
	return nil
}

func (g *gen) genConstStmt(n *ast.ConstStmt) error {
	code, t, err := g.expr(n.Expr)
	if err != nil {
		return err
	}
	name := varName(n.Name)
	if t.goType() == "" {
		return g.errf(n, "常量 %s 的类型无法确定", n.Name)
	}
	g.line("%s = %s", name, code)
	return nil
}

// exprStmt 生成表达式语句。
func (g *gen) exprStmt(e ast.Expr) error {
	switch n := e.(type) {
	case *ast.AssignExpr:
		return g.genAssign(n)
	case *ast.IncDecExpr:
		ve, ok := n.X.(*ast.VarExpr)
		if !ok {
			return g.errf(n, "自增/自减只支持变量")
		}
		if t := g.res.vars[ve.Name]; !isNum(t) {
			return g.errf(n, "AOT P0 的自增/自减只支持数字变量（$%s 是 %s）", ve.Name, t)
		}
		g.line("%s%s", varName(ve.Name), n.Op)
		return nil
	case *ast.CallExpr:
		code, _, err := g.expr(n)
		if err != nil {
			return err
		}
		g.line("%s", code)
		return nil
	}
	code, _, err := g.expr(e)
	if err != nil {
		return err
	}
	g.line("_ = %s", code)
	return nil
}

// genAssign 生成赋值语句（目标必须是变量）。
func (g *gen) genAssign(n *ast.AssignExpr) error {
	ve, ok := n.Target.(*ast.VarExpr)
	if !ok {
		return g.errf(n, "AOT P0 赋值目标只支持变量")
	}
	name := varName(ve.Name)
	targetT := g.res.vars[ve.Name]
	valCode, vt, err := g.expr(n.Value)
	if err != nil {
		return err
	}
	if n.Op == "=" {
		if targetT == TyUnknown || targetT == TyNull || targetT.goType() == "" {
			return g.errf(n, "变量 $%s 的类型无法确定", ve.Name)
		}
		valCode, vt = convertTo(valCode, vt, targetT)
		if vt != targetT {
			return g.errf(n, "无法把 %s 赋给 %s 类型的变量 $%s", vt, targetT, ve.Name)
		}
		if targetT == TyString {
			// 赋值后清空 .= 累积（valCode 先求值；若右侧引用了 $s，phpStrGet 会先物化合并）
			g.line("%s = %s", name, valCode)
			g.line("%s_b.Reset()", name)
			return nil
		}
		g.line("%s = %s", name, valCode)
		return nil
	}
	// 复合赋值
	switch n.Op {
	case ".=":
		valCode, vt = g.toStr(valCode, vt)
		if vt != TyString {
			return g.errf(n, ".= 右侧类型 %s 无法转成字符串", vt)
		}
		// 追加到 strings.Builder（O(1)），读取时再合并，避免 O(n²) 复制
		g.line("%s_b.WriteString(%s)", name, valCode)
		return nil
	case "+=", "-=", "*=":
		if targetT == TyFloat && vt == TyInt {
			valCode = "float64(" + valCode + ")"
		}
		if targetT == TyInt && vt == TyFloat {
			valCode = "int64(" + valCode + ")"
		}
		g.line("%s %s %s", name, n.Op, valCode)
		return nil
	case "/=":
		g.line("%s = float64(%s) / float64(%s)", name, name, valCode)
		return nil
	case "%=", "&=", "|=", "^=", "<<=", ">>=":
		g.line("%s %s %s", name, n.Op, valCode)
		return nil
	}
	return g.errf(n, "AOT P0 暂不支持复合赋值 %s", n.Op)
}

// simpleStmt 把表达式转成 Go 的单条简单语句字符串（用于 for 的 post 语句）。
func (g *gen) simpleStmt(e ast.Expr) (string, error) {
	switch n := e.(type) {
	case *ast.IncDecExpr:
		if ve, ok := n.X.(*ast.VarExpr); ok {
			if !isNum(g.res.vars[ve.Name]) {
				return "", g.errf(n, "for 步进中的自增/自减只支持数字变量")
			}
			return varName(ve.Name) + n.Op, nil
		}
		return "", g.errf(n, "for 步进中的自增/自减只支持变量")
	case *ast.AssignExpr:
		if ve, ok := n.Target.(*ast.VarExpr); !ok {
			return "", g.errf(n, "for 步进中的赋值只支持变量")
		} else {
			_ = ve
		}
		var sb strings.Builder
		sub := g.subGen(&sb)
		if err := sub.genAssign(n); err != nil {
			return "", err
		}
		return flattenStmt(&sb), nil
	case *ast.CallExpr:
		code, _, err := g.expr(n)
		if err != nil {
			return "", err
		}
		return code, nil
	}
	return "", g.errf(e, "for 步进只支持自增/赋值/函数调用")
}

// ---------- 表达式生成 ----------

// expr 生成表达式代码，返回 Go 表达式与类型。
func (g *gen) expr(e ast.Expr) (string, Type, error) {
	t := g.exprType(e)
	switch n := e.(type) {
	case *ast.IntLit:
		return strconv.FormatInt(n.Val, 10), TyInt, nil
	case *ast.FloatLit:
		return floatLit(n.Val), TyFloat, nil
	case *ast.StringLit:
		return strconv.Quote(n.Val), TyString, nil
	case *ast.InterpString:
		return g.genInterp(n)
	case *ast.VarExpr:
		vt, ok := g.res.vars[n.Name]
		if !ok || vt == TyUnknown || vt == TyNull || vt.goType() == "" {
			return "", TyUnknown, g.errf(n, "变量 $%s 未定义或类型无法确定", n.Name)
		}
		if vt == TyString {
			// 字符串变量可能用 .= 累积在 strings.Builder 中，读取时先合并
			return "phpStrGet(&" + varName(n.Name) + ", &" + varName(n.Name) + "_b)", TyString, nil
		}
		return varName(n.Name), vt, nil
	case *ast.ConstExpr:
		return g.genConst(n)
	case *ast.UnaryExpr:
		return g.genUnary(n)
	case *ast.CastExpr:
		return g.genCast(n)
	case *ast.BinaryExpr:
		return g.genBinary(n)
	case *ast.TernaryExpr:
		return g.genTernary(n)
	case *ast.CallExpr:
		return g.genCall(n)
	case *ast.IncDecExpr:
		return g.genIncDecExpr(n)
	case *ast.AssignExpr:
		return g.genAssignExpr(n)
	}
	return "", t, g.errf(e, "AOT P0 暂不支持表达式 %T", e)
}

func (g *gen) exprType(e ast.Expr) Type {
	if g.res != nil {
		if t, ok := g.res.exprTypes[e]; ok {
			return t
		}
	}
	return TyUnknown
}

func floatLit(v float64) string {
	if math.IsNaN(v) {
		return "math.NaN()"
	}
	if math.IsInf(v, 1) {
		return "math.Inf(1)"
	}
	if math.IsInf(v, -1) {
		return "math.Inf(-1)"
	}
	s := strconv.FormatFloat(v, 'g', -1, 64)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	// 用 float64(...) 变成有类型的常量，避免 int64(3.9) 这类转换在常量层面报错
	return "float64(" + s + ")"
}

func (g *gen) genInterp(n *ast.InterpString) (string, Type, error) {
	var parts []string
	for _, p := range n.Parts {
		code, t, err := g.expr(p)
		if err != nil {
			return "", TyUnknown, err
		}
		code, t = g.toStr(code, t)
		if t != TyString {
			return "", TyUnknown, g.errf(p, "字符串插值中无法转换类型 %s", t)
		}
		parts = append(parts, code)
	}
	if len(parts) == 0 {
		return `""`, TyString, nil
	}
	if len(parts) == 1 {
		return parts[0], TyString, nil
	}
	return "(" + strings.Join(parts, " + ") + ")", TyString, nil
}

func (g *gen) genConst(n *ast.ConstExpr) (string, Type, error) {
	switch strings.ToLower(n.Name) {
	case "true":
		return "true", TyBool, nil
	case "false":
		return "false", TyBool, nil
	case "null":
		return "nil", TyNull, nil
	}
	v, ok := value.BuiltinConst(n.Name)
	if !ok {
		return "", TyUnknown, g.errf(n, "AOT P0 暂不支持常量 %s", n.Name)
	}
	switch x := v.(type) {
	case int64:
		return strconv.FormatInt(x, 10), TyInt, nil
	case float64:
		return floatLit(x), TyFloat, nil
	case string:
		return strconv.Quote(x), TyString, nil
	case bool:
		if x {
			return "true", TyBool, nil
		}
		return "false", TyBool, nil
	}
	return "", TyUnknown, g.errf(n, "AOT P0 暂不支持常量 %s 的值类型", n.Name)
}

func (g *gen) genUnary(n *ast.UnaryExpr) (string, Type, error) {
	code, t, err := g.expr(n.X)
	if err != nil {
		return "", TyUnknown, err
	}
	switch n.Op {
	case "!":
		return "!(" + g.truthy(code, t) + ")", TyBool, nil
	case "-":
		if !isNum(t) {
			return "", TyUnknown, g.errf(n, "一元负号只支持数字")
		}
		return "-" + code, t, nil
	case "+":
		if !isNum(t) {
			return "", TyUnknown, g.errf(n, "一元正号只支持数字")
		}
		return "+" + code, t, nil
	case "~":
		if t != TyInt {
			return "", TyUnknown, g.errf(n, "按位取反只支持整数")
		}
		return "^" + code, TyInt, nil
	case "@":
		return code, t, nil
	}
	return "", TyUnknown, g.errf(n, "AOT P0 暂不支持一元运算符 %s", n.Op)
}

func (g *gen) genCast(n *ast.CastExpr) (string, Type, error) {
	code, t, err := g.expr(n.X)
	if err != nil {
		return "", TyUnknown, err
	}
	switch strings.ToLower(n.Type) {
	case "int", "integer":
		return g.castToInt(code, t, n)
	case "float", "double", "real":
		return g.castToFloat(code, t, n)
	case "string", "binary":
		code, _ = g.toStr(code, t)
		return code, TyString, nil
	case "bool", "boolean":
		return g.truthy(code, t), TyBool, nil
	}
	return "", TyUnknown, g.errf(n, "AOT P0 暂不支持类型转换 (%s)", n.Type)
}

func (g *gen) castToInt(code string, t Type, n ast.Node) (string, Type, error) {
	switch t {
	case TyInt:
		return code, TyInt, nil
	case TyFloat:
		// 通过辅助函数转换，避免 Go 在常量层面拒绝 int64(3.9)
		return "phpFloatToInt(" + code + ")", TyInt, nil
	case TyBool:
		return "phpBoolToInt(" + code + ")", TyInt, nil
	case TyString:
		g.use("strconv")
		return "phpStrToInt(" + code + ")", TyInt, nil
	}
	return "", TyUnknown, g.errf(n, "无法把 %s 转成 int", t)
}

func (g *gen) castToFloat(code string, t Type, n ast.Node) (string, Type, error) {
	switch t {
	case TyInt, TyFloat:
		return "float64(" + code + ")", TyFloat, nil
	case TyBool:
		return "phpBoolToFloat(" + code + ")", TyFloat, nil
	case TyString:
		g.use("strconv")
		return "phpStrToFloat(" + code + ")", TyFloat, nil
	}
	return "", TyUnknown, g.errf(n, "无法把 %s 转成 float", t)
}

func (g *gen) genBinary(n *ast.BinaryExpr) (string, Type, error) {
	lc, lt, err := g.expr(n.L)
	if err != nil {
		return "", TyUnknown, err
	}
	rc, rt, err := g.expr(n.R)
	if err != nil {
		return "", TyUnknown, err
	}
	switch n.Op {
	case "+", "-", "*":
		if lt == TyInt && rt == TyInt {
			return lc + " " + n.Op + " " + rc, TyInt, nil
		}
		if isNum(lt) && isNum(rt) {
			return "float64(" + lc + ") " + n.Op + " float64(" + rc + ")", TyFloat, nil
		}
		return "", TyUnknown, g.errf(n, "运算符 %s 的操作数类型不支持（%s, %s）", n.Op, lt, rt)
	case "/":
		if !isNum(lt) || !isNum(rt) {
			return "", TyUnknown, g.errf(n, "除法只支持数字")
		}
		return "float64(" + lc + ") / float64(" + rc + ")", TyFloat, nil
	case "%":
		if lt != TyInt || rt != TyInt {
			return "", TyUnknown, g.errf(n, "取模只支持整数")
		}
		return lc + " % " + rc, TyInt, nil
	case ".":
		lc2, _ := g.toStr(lc, lt)
		rc2, _ := g.toStr(rc, rt)
		return "(" + lc2 + " + " + rc2 + ")", TyString, nil
	case "&", "|", "^", "<<", ">>":
		if lt != TyInt || rt != TyInt {
			return "", TyUnknown, g.errf(n, "位运算只支持整数")
		}
		return lc + " " + n.Op + " " + rc, TyInt, nil
	case "==", "!=", "===", "!==", "<", "<=", ">", ">=":
		return g.genCompare(n.Op, lc, lt, rc, rt, n)
	case "&&", "and":
		return "(" + g.truthy(lc, lt) + ") && (" + g.truthy(rc, rt) + ")", TyBool, nil
	case "||", "or":
		return "(" + g.truthy(lc, lt) + ") || (" + g.truthy(rc, rt) + ")", TyBool, nil
	case "xor":
		return "(" + g.truthy(lc, lt) + ") != (" + g.truthy(rc, rt) + ")", TyBool, nil
	case "??":
		return g.genNullCoalesce(lc, lt, rc, rt, n)
	}
	return "", TyUnknown, g.errf(n, "AOT P0 暂不支持二元运算符 %s", n.Op)
}

func (g *gen) genCompare(op, lc string, lt Type, rc string, rt Type, n ast.Node) (string, Type, error) {
	goOp := op
	switch op {
	case "===":
		goOp = "=="
	case "!==":
		goOp = "!="
	case "==", "!=":
	default:
	}
	if !isNum(lt) && !isNum(rt) && lt != rt {
		return "", TyUnknown, g.errf(n, "比较运算的操作数类型不兼容（%s %s %s）", lt, op, rt)
	}
	if isNum(lt) && isNum(rt) && lt != rt {
		return "float64(" + lc + ") " + goOp + " float64(" + rc + ")", TyBool, nil
	}
	if lt == TyNull || rt == TyNull {
		return "", TyUnknown, g.errf(n, "AOT P0 暂不支持与 null 的比较")
	}
	return lc + " " + goOp + " " + rc, TyBool, nil
}

func (g *gen) genNullCoalesce(lc string, lt Type, rc string, rt Type, n ast.Node) (string, Type, error) {
	if lt == TyNull || lt == TyUnknown {
		return rc, rt, nil
	}
	// 非 null 类型：?? 的结果就是左侧值
	return lc, lt, nil
}

func (g *gen) genTernary(n *ast.TernaryExpr) (string, Type, error) {
	cc, ct, err := g.expr(n.Cond)
	if err != nil {
		return "", TyUnknown, err
	}
	var tc, ec string
	var tt, et Type
	if n.IfNil {
		tc, tt = cc, ct
	} else {
		tc, tt, err = g.expr(n.Then)
		if err != nil {
			return "", TyUnknown, err
		}
	}
	ec, et, err = g.expr(n.Else)
	if err != nil {
		return "", TyUnknown, err
	}
	rt := joinType(tt, et)
	if rt == TyDynamic || rt.goType() == "" {
		return "", TyUnknown, g.errf(n, "三元表达式两侧类型不兼容（%s / %s）", tt, et)
	}
	tc, tt = convertTo(tc, tt, rt)
	ec, et = convertTo(ec, et, rt)
	return "func() " + rt.goType() + " { if " + g.truthy(cc, ct) + " { return " + tc + " }; return " + ec + " }()", rt, nil
}

func (g *gen) genCall(n *ast.CallExpr) (string, Type, error) {
	ce, ok := n.Callee.(*ast.ConstExpr)
	if !ok {
		return "", TyUnknown, g.errf(n, "AOT P0 暂不支持该调用形式")
	}
	name := strings.ToLower(ce.Name)
	// 用户函数
	if sig, ok := g.inf.funcs[name]; ok {
		args := make([]string, 0, len(n.Args))
		for i, a := range n.Args {
			ac, at, err := g.expr(a)
			if err != nil {
				return "", TyUnknown, err
			}
			if i < len(sig.params) {
				pt := sig.params[i]
				ac, at = convertTo(ac, at, pt)
				if at != pt {
					return "", TyUnknown, g.errf(a, "参数 %d 类型不匹配：期望 %s，实际 %s", i+1, pt, at)
				}
			}
			args = append(args, ac)
		}
		// 默认参数补全
		for i := len(n.Args); i < len(sig.decl.Params); i++ {
			p := sig.decl.Params[i]
			if p.Default == nil {
				return "", TyUnknown, g.errf(n, "函数 %s() 缺少第 %d 个参数 $%s", ce.Name, i+1, p.Name)
			}
			dc, dt, err := g.expr(p.Default)
			if err != nil {
				return "", TyUnknown, err
			}
			pt := sig.params[i]
			dc, dt = convertTo(dc, dt, pt)
			if dt != pt {
				return "", TyUnknown, g.errf(a2node(p.Default), "默认参数类型不匹配")
			}
			args = append(args, dc)
		}
		rt := sig.ret
		if rt == TyNull || rt == TyUnknown {
			return sig.goName + "(" + strings.Join(args, ", ") + ")", TyNull, nil
		}
		return sig.goName + "(" + strings.Join(args, ", ") + ")", rt, nil
	}
	// 内置函数
	switch name {
	case "strlen":
		if len(n.Args) != 1 {
			return "", TyUnknown, g.errf(n, "strlen() 需要 1 个参数")
		}
		ac, at, err := g.expr(n.Args[0])
		if err != nil {
			return "", TyUnknown, err
		}
		if at != TyString {
			return "", TyUnknown, g.errf(n, "strlen() 参数必须是字符串，实际是 %s", at)
		}
		return "int64(len(" + ac + "))", TyInt, nil
	case "intval":
		ac, at, err := g.expr(n.Args[0])
		if err != nil {
			return "", TyUnknown, err
		}
		return g.castToInt(ac, at, n)
	case "floatval":
		ac, at, err := g.expr(n.Args[0])
		if err != nil {
			return "", TyUnknown, err
		}
		return g.castToFloat(ac, at, n)
	case "strval":
		ac, at, err := g.expr(n.Args[0])
		if err != nil {
			return "", TyUnknown, err
		}
		ac, _ = g.toStr(ac, at)
		return ac, TyString, nil
	case "boolval":
		ac, at, err := g.expr(n.Args[0])
		if err != nil {
			return "", TyUnknown, err
		}
		return g.truthy(ac, at), TyBool, nil
	}
	return "", TyUnknown, g.errf(n, "AOT P0 暂不支持函数 %s()", ce.Name)
}

func a2node(e ast.Expr) ast.Node { return e }

func (g *gen) genIncDecExpr(n *ast.IncDecExpr) (string, Type, error) {
	ve, ok := n.X.(*ast.VarExpr)
	if !ok {
		return "", TyUnknown, g.errf(n, "自增/自减只支持变量")
	}
	t := g.res.vars[ve.Name]
	if t.goType() == "" {
		return "", TyUnknown, g.errf(n, "变量 $%s 类型无法确定", ve.Name)
	}
	if !isNum(t) {
		return "", TyUnknown, g.errf(n, "AOT P0 的自增/自减只支持数字变量（$%s 是 %s）", ve.Name, t)
	}
	name := varName(ve.Name)
	gt := t.goType()
	if !n.Post {
		return "func() " + gt + " { " + name + n.Op + "; return " + name + " }()", t, nil
	}
	return "func() " + gt + " { old := " + name + "; " + name + n.Op + "; return old }()", t, nil
}

func (g *gen) genAssignExpr(n *ast.AssignExpr) (string, Type, error) {
	ve, ok := n.Target.(*ast.VarExpr)
	if !ok {
		return "", TyUnknown, g.errf(n, "赋值表达式只支持变量目标")
	}
	t := g.res.vars[ve.Name]
	if t.goType() == "" {
		return "", TyUnknown, g.errf(n, "变量 $%s 类型无法确定", ve.Name)
	}
	var sb strings.Builder
	sub := g.subGen(&sb)
	if err := sub.genAssign(n); err != nil {
		return "", TyUnknown, err
	}
	read := varName(ve.Name)
	if t == TyString {
		read = "phpStrGet(&" + varName(ve.Name) + ", &" + varName(ve.Name) + "_b)"
	}
	return "func() " + t.goType() + " { " + flattenStmt(&sb) + " return " + read + " }()", t, nil
}

// ---------- 类型转换与辅助 ----------

// toStr 把表达式转成 Go 字符串表达式（PHP 的字符串转换规则）。
func (g *gen) toStr(code string, t Type) (string, Type) {
	switch t {
	case TyString:
		return code, TyString
	case TyInt:
		g.use("strconv")
		return "strconv.FormatInt(" + code + ", 10)", TyString
	case TyFloat:
		g.use("strconv")
		return "strconv.FormatFloat(" + code + ", 'G', 14, 64)", TyString
	case TyBool:
		return "phpBoolStr(" + code + ")", TyString
	case TyNull:
		return `""`, TyString
	}
	return code, t
}

// convertTo 把表达式从 from 类型转成 to 类型（数值提升 / 字符串 / 布尔）。
func convertTo(code string, from, to Type) (string, Type) {
	if from == to || to == TyUnknown || to == TyNull {
		return code, from
	}
	if to == TyFloat {
		switch from {
		case TyInt:
			return "float64(" + code + ")", TyFloat
		case TyFloat:
			return code, TyFloat
		}
	}
	if to == TyInt && from == TyFloat {
		// 用辅助函数避免 Go 常量转换报错（如 int64(3.9)）
		return "phpFloatToInt(" + code + ")", TyInt
	}
	return code, from
}

// truthy 把表达式转成 Go 的 bool 表达式（PHP 真值规则）。
func (g *gen) truthy(code string, t Type) string {
	switch t {
	case TyBool:
		return code
	case TyInt, TyFloat:
		return "(" + code + " != 0)"
	case TyString:
		return `(` + code + ` != "" && ` + code + ` != "0")`
	case TyNull:
		return "false"
	}
	return "(" + code + " != nil)"
}

// ---------- 组装输出 ----------

// helpers 是生成代码中始终会附带的辅助函数（未被调用也不会报错；引用到的包 import 会被视为已使用）。
// phpStrGet 用于读取“可能被 .= 追加过”的字符串变量：先把 strings.Builder
// 中累积的内容并入变量，再返回变量的值。这样循环里的 `$s .= "x"` 是 O(1) 追加，
// 避免 Go 字符串不可变导致的 O(n²) 复制。
const helpers = `func phpBoolStr(v bool) string {
	if v {
		return "1"
	}
	return ""
}

func phpIntStr(v int64) string { return strconv.FormatInt(v, 10) }

func phpFloatStr(v float64) string { return strconv.FormatFloat(v, 'G', 14, 64) }

func phpStrGet(v *string, b *strings.Builder) string {
	if b.Len() > 0 {
		*v += b.String()
		b.Reset()
	}
	return *v
}

func phpBoolToInt(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

func phpBoolToFloat(v bool) float64 {
	if v {
		return 1
	}
	return 0
}

func phpStrToInt(s string) int64 {
	// 与 PHP 一致：解析前导数字部分（忽略尾部非数字字符）
	s = strings.TrimSpace(s)
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	start := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == start {
		return 0
	}
	n, err := strconv.ParseInt(s[:i], 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func phpFloatToInt(f float64) int64 {
	return int64(f)
}

func phpStrToFloat(s string) float64 {
	// 与 PHP 一致：解析前导数字部分
	s = strings.TrimSpace(s)
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	start := i
	seenDot := false
	for i < len(s) {
		c := s[i]
		if c >= '0' && c <= '9' {
			i++
		} else if c == '.' && !seenDot {
			seenDot = true
			i++
		} else if (c == 'e' || c == 'E') && i > start {
			i++
			if i < len(s) && (s[i] == '+' || s[i] == '-') {
				i++
			}
		} else {
			break
		}
	}
	if i == start {
		return 0
	}
	f, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0
	}
	return f
}

`

func (g *gen) assemble(pkgName string) string {
	var out strings.Builder
	out.WriteString("// Code generated by phpc aot (P0 prototype); DO NOT EDIT.\n\n")
	out.WriteString("package " + pkgName + "\n\n")

	// import：fmt 按需；strconv 与 strings 被 helpers 引用，总是需要
	g.imports["strconv"] = true
	g.imports["strings"] = true
	names := make([]string, 0, len(g.imports))
	for n := range g.imports {
		names = append(names, n)
	}
	sort.Strings(names)
	out.WriteString("import (\n")
	for _, n := range names {
		out.WriteString("\t\"" + n + "\"\n")
	}
	out.WriteString(")\n\n")
	out.WriteString(helpers)
	out.WriteString(g.b.String())
	return out.String()
}
