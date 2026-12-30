// Package ast 定义 PHP 子集的抽象语法树（AST）节点。
// 语法分析器（parser）产出 AST，编译器（compiler）遍历 AST 生成字节码。
package ast

// Pos 表示源码位置，用于报错。
type Pos struct {
	Line int
}

// Node 是所有 AST 节点的公共接口。
type Node interface {
	Pos() int // 返回节点所在行号
}

// Stmt 表示语句节点。
type Stmt interface {
	Node
	stmtNode()
}

// Expr 表示表达式节点。
type Expr interface {
	Node
	exprNode()
}

// base 提供行号字段，被所有节点内嵌。
type base struct {
	Line int
}

// Pos 返回节点行号。
func (b base) Pos() int { return b.Line }

// ---------- 语句节点 ----------

// Program 是整棵语法树的根节点。
type Program struct {
	Stmts []Stmt
}

// Pos 返回程序起始行。
func (p *Program) Pos() int { return 1 }

// ExprStmt 表达式语句（如函数调用）。
type ExprStmt struct {
	base
	X Expr
}

func (*ExprStmt) stmtNode() {}

// EchoStmt echo 语句。
type EchoStmt struct {
	base
	Exprs []Expr
}

func (*EchoStmt) stmtNode() {}

// BlockStmt 代码块 { ... }。
type BlockStmt struct {
	base
	Stmts []Stmt
}

func (*BlockStmt) stmtNode() {}

// IfStmt if / elseif / else 语句。
type IfStmt struct {
	base
	Cond      Expr
	Then      Stmt
	ElseIfs   []ElseIf // elseif 分支列表
	Else      Stmt     // else 分支，可为 nil
}

// ElseIf 表示一个 elseif 分支。
type ElseIf struct {
	Cond Expr
	Body Stmt
}

func (*IfStmt) stmtNode() {}

// WhileStmt while 循环。
type WhileStmt struct {
	base
	Cond Expr
	Body Stmt
}

func (*WhileStmt) stmtNode() {}

// DoWhileStmt do ... while 循环。
type DoWhileStmt struct {
	base
	Body Stmt
	Cond Expr
}

func (*DoWhileStmt) stmtNode() {}

// ForStmt for 循环。三个部分都可以是多个表达式。
type ForStmt struct {
	base
	Init []Expr
	Cond []Expr
	Step []Expr
	Body Stmt
}

func (*ForStmt) stmtNode() {}

// ForeachStmt foreach 循环。
type ForeachStmt struct {
	base
	Subject Expr
	KeyVar  string // 可空
	ValVar  string // 值变量名
	ByRef   bool   // 是否按引用遍历 as &$v
	Body    Stmt
}

func (*ForeachStmt) stmtNode() {}

// SwitchStmt switch 语句。
type SwitchStmt struct {
	base
	Subject Expr
	Cases   []SwitchCase
}

// SwitchCase 表示一个 case 或 default 分支。
type SwitchCase struct {
	Cond  Expr // nil 表示 default
	Stmts []Stmt
}

func (*SwitchStmt) stmtNode() {}

// BreakStmt break 语句（支持 break n）。
type BreakStmt struct {
	base
	Level int
}

func (*BreakStmt) stmtNode() {}

// ContinueStmt continue 语句（支持 continue n）。
type ContinueStmt struct {
	base
	Level int
}

func (*ContinueStmt) stmtNode() {}

// ReturnStmt return 语句。
type ReturnStmt struct {
	base
	X Expr // 可为 nil
}

func (*ReturnStmt) stmtNode() {}

// FuncDecl 函数或方法的定义。
type FuncDecl struct {
	base
	Name    string // 函数名（小写保留原名），匿名函数时为空
	Params  []Param
	Body    []Stmt
	ByRef   bool // 返回值是否按引用
	IsMethod bool // 是否是类方法
	PromotedProps []string // 构造函数提升参数（public $x 形式的参数名）
}

// Param 表示函数参数。
type Param struct {
	Name    string
	ByRef   bool
	Default Expr // 默认值，可为 nil
	Variadic bool // 是否可变参数 ...$args
}

func (*FuncDecl) stmtNode() {}

// ClassDecl 类或接口的定义。
type ClassDecl struct {
	base
	Name      string
	Parent    string // 父类名，可空
	Implements []string
	IsAbstract bool
	IsInterface bool
	IsFinal   bool
	Traits    []string // 使用的 trait 名称列表
	Methods   []*FuncDecl
	Props     []ClassProp
	Consts    []ClassConst
}

// ClassProp 表示类属性。
type ClassProp struct {
	Name    string
	Default Expr
	Static  bool
	Public  bool
	Private bool
	Protected bool
	Type    string
}

// ClassConst 表示类常量。
type ClassConst struct {
	Name string
	Expr Expr
}

func (*ClassDecl) stmtNode() {}

// GlobalStmt global $a, $b; 语句。
type GlobalStmt struct {
	base
	Names []string
}

func (*GlobalStmt) stmtNode() {}

// StaticStmt static $a = 1; 函数内静态变量语句。
type StaticStmt struct {
	base
	Vars []StaticVar
}

// StaticVar 表示一个静态变量声明。
type StaticVar struct {
	Name string
	Init Expr // 可空
}

func (*StaticStmt) stmtNode() {}

// UnsetStmt unset($a, $b); 语句。
type UnsetStmt struct {
	base
	Vars []Expr
}

func (*UnsetStmt) stmtNode() {}

// ConstStmt const A = 1; 语句。
type ConstStmt struct {
	base
	Name string
	Expr Expr
}

func (*ConstStmt) stmtNode() {}

// ThrowStmt throw 语句（PHP 8 中是表达式，这里按语句处理）。
type ThrowStmt struct {
	base
	X Expr
}

func (*ThrowStmt) stmtNode() {}

// TryStmt try/catch/finally 语句。
type TryStmt struct {
	base
	Body    []Stmt
	Catches []CatchClause
	Finally []Stmt
}

// CatchClause 表示一个 catch 分支。
type CatchClause struct {
	Type string // 异常类名（简化：仅保留首个类型）
	Var  string
	Body []Stmt
}

func (*TryStmt) stmtNode() {}

// NamespaceStmt 用于处理 namespace 声明（本编译器忽略命名空间，只保留内容）。
type NamespaceStmt struct {
	base
	Name  string
	Stmts []Stmt
}

func (*NamespaceStmt) stmtNode() {}

// UseStmt use 语句（本编译器忽略，仅解析掉）。
type UseStmt struct {
	base
	Items []string
}

func (*UseStmt) stmtNode() {}

// ---------- 表达式节点 ----------

// IntLit 整数字面量。
type IntLit struct {
	base
	Val int64
}

func (*IntLit) exprNode() {}

// FloatLit 浮点数字面量。
type FloatLit struct {
	base
	Val float64
}

func (*FloatLit) exprNode() {}

// StringLit 字符串字面量。
type StringLit struct {
	base
	Val string
}

func (*StringLit) exprNode() {}

// InterpString 含插值的字符串（"a $x b"）。
type InterpString struct {
	base
	Parts []Expr // 各部分是字面量或表达式
}

func (*InterpString) exprNode() {}

// VarExpr 变量表达式。
type VarExpr struct {
	base
	Name string
}

func (*VarExpr) exprNode() {}

// ConstExpr 常量表达式（如 true、false、null、PHP_EOL）。
type ConstExpr struct {
	base
	Name string
}

func (*ConstExpr) exprNode() {}

// UnaryExpr 一元运算：- + ! ~ @。
type UnaryExpr struct {
	base
	Op string
	X  Expr
}

func (*UnaryExpr) exprNode() {}

// CastExpr 类型转换：(int) (string) (array) 等。
type CastExpr struct {
	base
	Type string // int, float, string, bool, array, unset
	X    Expr
}

func (*CastExpr) exprNode() {}

// BinaryExpr 二元运算（含逻辑、比较、算术、连接、?? 等）。
type BinaryExpr struct {
	base
	Op string
	L  Expr
	R  Expr
}

func (*BinaryExpr) exprNode() {}

// AssignExpr 赋值表达式（=、+=、??= 等）。Op 为 "=" 或复合赋值运算符。
type AssignExpr struct {
	base
	Op     string
	Target Expr
	Value  Expr
}

func (*AssignExpr) exprNode() {}

// IncDecExpr 自增/自减表达式（前置或后置）。
type IncDecExpr struct {
	base
	Op   string // "++" 或 "--"
	X    Expr
	Post bool // 是否后置
}

func (*IncDecExpr) exprNode() {}

// TernaryExpr 三元表达式 cond ? a : b；IfNil 为 true 表示简写 cond ?: b。
type TernaryExpr struct {
	base
	Cond  Expr
	Then  Expr // 可为 nil
	Else  Expr
	IfNil bool
}

func (*TernaryExpr) exprNode() {}

// CallExpr 函数调用。Callee 可以是 VarExpr（普通函数）或 MemberExpr（方法调用）。
type CallExpr struct {
	base
	Callee Expr
	Args   []Expr
}

func (*CallExpr) exprNode() {}

// IndexExpr 下标访问 a[b]。Index 为 nil 时表示 $a[]（追加）。
type IndexExpr struct {
	base
	X     Expr
	Index Expr
}

func (*IndexExpr) exprNode() {}

// MemberExpr 属性访问 $obj->name 或 nullsafe 访问 $obj?->name。
type MemberExpr struct {
	base
	X       Expr
	Name    string // 属性/方法名
	Nullsafe bool
}

func (*MemberExpr) exprNode() {}

// StaticExpr 静态成员访问 Class::member（成员名保存在 Name，可为属性或常量）。
type StaticExpr struct {
	base
	Class  string
	Name   string
	IsConst bool
	IsMethod bool
}

func (*StaticExpr) exprNode() {}

// ArrayLit 数组字面量 [k => v, ...]。Items 中 Key 可为 nil（自动下标）。
type ArrayLit struct {
	base
	Items []ArrayItem
}

// ArrayItem 数组字面量的一项。
type ArrayItem struct {
	Key    Expr // 可空
	Value  Expr
	ByRef  bool // 是否按引用（&$v）
	Spread bool // 是否展开（...$arr）
}

// ThrowExpr throw 表达式（PHP 8 起 throw 可以作为表达式使用）。
type ThrowExpr struct {
	base
	X Expr
}

func (*ThrowExpr) exprNode() {}

func (*ArrayLit) exprNode() {}

// ClosureExpr 匿名函数 / 箭头函数。
// 注：异步执行通过 Coroutine::run() 启动，闭包本身不需要 async 标记。
type ClosureExpr struct {
	base
	Func     *FuncDecl
	Uses     []string // use ($a, $b) 捕获的变量
	UseByRef []bool   // 对应捕获变量是否按引用
	IsArrow  bool
	ArrowExpr Expr // 箭头函数体（单表达式）
}

func (*ClosureExpr) exprNode() {}

// NewExpr new Class(...) 表达式。
type NewExpr struct {
	base
	Class string
	Args  []Expr
}

func (*NewExpr) exprNode() {}

// InstanceofExpr instanceof 表达式。
type InstanceofExpr struct {
	base
	X     Expr
	Class string
}

func (*InstanceofExpr) exprNode() {}

// IssetExpr isset($a, $b)。
type IssetExpr struct {
	base
	Vars []Expr
}

func (*IssetExpr) exprNode() {}

// EmptyExpr empty($a)。
type EmptyExpr struct {
	base
	X Expr
}

func (*EmptyExpr) exprNode() {}

// IncludeExpr include/require 表达式。
type IncludeExpr struct {
	base
	Kind string // include, include_once, require, require_once
	X    Expr
}

func (*IncludeExpr) exprNode() {}

// MatchExpr match(...) { ... }（PHP 8 语法糖，可选支持）。
type MatchExpr struct {
	base
	Subject Expr
	Arms    []MatchArm
}

// MatchArm match 分支。
type MatchArm struct {
	Conds []Expr // nil 表示 default
	Body  Expr
}

func (*MatchExpr) exprNode() {}

// CloneExpr clone $x。
type CloneExpr struct {
	base
	X Expr
}

func (*CloneExpr) exprNode() {}

// EvalExpr 仅用于 eval 报错提示。
type EvalExpr struct {
	base
	X Expr
}

func (*EvalExpr) exprNode() {}

// ListExpr list($a, $b) = ... 或 [$a, $b] = ... 解构赋值。
type ListExpr struct {
	base
	Items []Expr // 每项可以是变量、下标、属性，或 nil 表示跳过
}

func (*ListExpr) exprNode() {}
