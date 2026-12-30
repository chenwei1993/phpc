// Package parser 实现 PHP 子集的语法分析器：把 Token 序列解析成 AST。
package parser

import (
	"fmt"
	"strconv"
	"strings"

	"phpc/ast"
	"phpc/lexer"
)

// Parser 语法分析器。
type Parser struct {
	toks []lexer.Token
	pos  int
}

// Parse 解析源码，返回程序 AST。
func Parse(src string) (*ast.Program, error) {
	toks, err := lexer.Tokenize(src)
	if err != nil {
		return nil, err
	}
	p := &Parser{toks: toks}
	stmts, err := p.parseStmts("")
	if err != nil {
		return nil, err
	}
	return &ast.Program{Stmts: stmts}, nil
}

// peek 返回当前位置的 Token（不移动）。
func (p *Parser) peek() lexer.Token { return p.toks[p.pos] }

// peekAt 返回相对当前位置偏移 n 的 Token。
func (p *Parser) peekAt(n int) lexer.Token {
	i := p.pos + n
	if i >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[i]
}

// next 消耗并返回当前 Token。
func (p *Parser) next() lexer.Token {
	t := p.toks[p.pos]
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}

// is 判断当前 Token 是否是指定类型且（对标识符/运算符）值匹配。
func (p *Parser) is(kind, val string) bool {
	t := p.peek()
	if t.Kind != kind {
		return false
	}
	if kind == lexer.IDENT {
		return strings.EqualFold(t.Val, val)
	}
	return t.Val == val
}

// isOp 判断当前是否是运算符 op。
func (p *Parser) isOp(op string) bool { return p.is(lexer.OP, op) }

// isIdent 判断当前是否是标识符（不区分大小写）。
func (p *Parser) isIdent(name string) bool { return p.is(lexer.IDENT, name) }

// accept 如果当前匹配则消耗并返回 true。
func (p *Parser) accept(kind, val string) bool {
	if p.is(kind, val) {
		p.next()
		return true
	}
	return false
}

// expect 要求当前 Token 匹配，否则返回错误。
func (p *Parser) expect(kind, val string) error {
	if !p.is(kind, val) {
		return p.errAt(p.peek(), fmt.Sprintf("期望 %q，实际得到 %q", val, p.peek().Raw))
	}
	p.next()
	return nil
}

// errAt 构造带行号的错误。
func (p *Parser) errAt(t lexer.Token, msg string) error {
	return fmt.Errorf("第 %d 行：语法错误：%s", t.Line, msg)
}

// err 在当前 Token 位置构造错误。
func (p *Parser) err(msg string) error { return p.errAt(p.peek(), msg) }

// atEOF 判断是否到达文件结尾。
func (p *Parser) atEOF() bool { return p.peek().Kind == lexer.EOF }

// skipSemi 消耗一个可选的分号。
func (p *Parser) skipSemi() {
	if p.isOp(";") {
		p.next()
	}
}

// parseStmts 解析语句序列，直到遇到结束标记 stop（如 "}"、"endif" 等）或 EOF。
func (p *Parser) parseStmts(stop string) ([]ast.Stmt, error) {
	var stmts []ast.Stmt
	for !p.atEOF() {
		if stop == "}" && p.isOp("}") {
			break
		}
		if p.isOp(";") {
			p.next()
			continue
		}
		st, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		if st != nil {
			stmts = append(stmts, st)
		}
	}
	return stmts, nil
}

// parseStmtsUntil 解析语句直到遇到指定关键字之一（用于替代语法）。
func (p *Parser) parseStmtsUntil(stops []string) ([]ast.Stmt, error) {
	var stmts []ast.Stmt
	for !p.atEOF() {
		if p.peek().Kind == lexer.IDENT {
			low := strings.ToLower(p.peek().Val)
			for _, s := range stops {
				if low == s {
					return stmts, nil
				}
			}
		}
		st, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		if st != nil {
			stmts = append(stmts, st)
		}
	}
	return stmts, nil
}

// parseBlockOrSingle 解析花括号代码块或单条语句。
func (p *Parser) parseBlockOrSingle() (ast.Stmt, error) {
	if p.isOp("{") {
		p.next()
		stmts, err := p.parseStmts("}")
		if err != nil {
			return nil, err
		}
		if err := p.expect(lexer.OP, "}"); err != nil {
			return nil, err
		}
		return &ast.BlockStmt{Stmts: stmts}, nil
	}
	return p.parseStmt()
}

// parseStmt 解析一条语句。
func (p *Parser) parseStmt() (ast.Stmt, error) {
	t := p.peek()
	// 内联 HTML 直接转为 echo
	if t.Kind == lexer.HTML {
		p.next()
		return &ast.EchoStmt{Exprs: []ast.Expr{&ast.StringLit{Val: t.Val}}}, nil
	}
	if t.Kind == lexer.IDENT {
		kw := strings.ToLower(t.Val)
		switch kw {
		case "echo":
			return p.parseEcho()
		case "if":
			return p.parseIf()
		case "while":
			return p.parseWhile()
		case "do":
			return p.parseDoWhile()
		case "for":
			return p.parseFor()
		case "foreach":
			return p.parseForeach()
		case "switch":
			return p.parseSwitch()
		case "break":
			return p.parseBreakContinue(true)
		case "continue":
			return p.parseBreakContinue(false)
		case "return":
			return p.parseReturn()
		case "function":
			// 区分函数定义与匿名函数表达式：function name( 才是定义
			if p.peekAt(1).Kind == lexer.IDENT || (p.peekAt(1).Val == "&" && p.peekAt(2).Kind == lexer.IDENT) {
				return p.parseFuncDecl()
			}
		case "abstract", "final", "class":
			return p.parseClassDecl()
		case "interface":
			return p.parseInterfaceDecl()
		case "trait":
			return p.parseTraitDecl()
		case "global":
			return p.parseGlobal()
		case "static":
			// static $x = 1; 或 static function / static:: 表达式
			if p.peekAt(1).Kind == lexer.VAR {
				return p.parseStaticStmt()
			}
		case "unset":
			return p.parseUnset()
		case "const":
			return p.parseConstStmt()
		case "throw":
			p.next()
			x, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			p.skipSemi()
			return &ast.ThrowStmt{X: x}, nil
		case "try":
			return p.parseTry()
		case "namespace":
			return p.parseNamespace()
		case "use":
			return p.parseUse()
		case "declare":
			return p.parseDeclare()
		case "goto":
			return nil, p.err("不支持 goto 语句")
		}
	}
	// 表达式语句
	x, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	p.skipSemi()
	return &ast.ExprStmt{X: x}, nil
}

// parseEcho 解析 echo 语句。
func (p *Parser) parseEcho() (ast.Stmt, error) {
	p.next()
	var exprs []ast.Expr
	for {
		x, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		exprs = append(exprs, x)
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	p.skipSemi()
	return &ast.EchoStmt{Exprs: exprs}, nil
}

// parseIf 解析 if / elseif / else 语句，同时支持花括号与冒号替代语法。
func (p *Parser) parseIf() (ast.Stmt, error) {
	p.next()
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, ")"); err != nil {
		return nil, err
	}
	// 判断是否使用冒号替代语法
	alt := false
	if p.isOp(":") {
		p.next()
		alt = true
		if p.isOp(";") {
			p.next() // 跳过 : 之后多余的语句结束符（如 <?php if (x): ?> 产生的分号）
		}
	}
	var then ast.Stmt
	if alt {
		stmts, err := p.parseStmtsUntil([]string{"elseif", "else", "endif"})
		if err != nil {
			return nil, err
		}
		then = &ast.BlockStmt{Stmts: stmts}
	} else {
		then, err = p.parseBlockOrSingle()
		if err != nil {
			return nil, err
		}
	}
	stmt := &ast.IfStmt{Cond: cond, Then: then}
	// 解析 elseif 链
	for p.isIdent("elseif") || (alt && p.isIdent("else") && p.peekAt(1).Kind == lexer.IDENT && strings.EqualFold(p.peekAt(1).Val, "if")) {
		p.next()
		if p.isIdent("if") {
			p.next()
		}
		if err := p.expect(lexer.OP, "("); err != nil {
			return nil, err
		}
		c, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expect(lexer.OP, ")"); err != nil {
			return nil, err
		}
		var body ast.Stmt
		if alt {
			if err := p.expect(lexer.OP, ":"); err != nil {
				return nil, err
			}
			if p.isOp(";") {
				p.next()
			}
			stmts, err := p.parseStmtsUntil([]string{"elseif", "else", "endif"})
			if err != nil {
				return nil, err
			}
			body = &ast.BlockStmt{Stmts: stmts}
		} else {
			body, err = p.parseBlockOrSingle()
			if err != nil {
				return nil, err
			}
		}
		stmt.ElseIfs = append(stmt.ElseIfs, ast.ElseIf{Cond: c, Body: body})
	}
	// 解析 else
	if p.isIdent("else") {
		p.next()
		if alt {
			if err := p.expect(lexer.OP, ":"); err != nil {
				return nil, err
			}
			if p.isOp(";") {
				p.next()
			}
			stmts, err := p.parseStmtsUntil([]string{"endif"})
			if err != nil {
				return nil, err
			}
			stmt.Else = &ast.BlockStmt{Stmts: stmts}
		} else {
			e, err := p.parseBlockOrSingle()
			if err != nil {
				return nil, err
			}
			stmt.Else = e
		}
	}
	if alt {
		if !p.isIdent("endif") {
			return nil, p.err("缺少 endif")
		}
		p.next()
		p.skipSemi()
	}
	return stmt, nil
}

// parseWhile 解析 while 循环。
func (p *Parser) parseWhile() (ast.Stmt, error) {
	p.next()
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, ")"); err != nil {
		return nil, err
	}
	var body ast.Stmt
	if p.isOp(":") {
		p.next()
		stmts, err := p.parseStmtsUntil([]string{"endwhile"})
		if err != nil {
			return nil, err
		}
		if !p.isIdent("endwhile") {
			return nil, p.err("缺少 endwhile")
		}
		p.next()
		p.skipSemi()
		body = &ast.BlockStmt{Stmts: stmts}
	} else {
		body, err = p.parseBlockOrSingle()
		if err != nil {
			return nil, err
		}
	}
	return &ast.WhileStmt{Cond: cond, Body: body}, nil
}

// parseDoWhile 解析 do ... while 循环。
func (p *Parser) parseDoWhile() (ast.Stmt, error) {
	p.next()
	body, err := p.parseBlockOrSingle()
	if err != nil {
		return nil, err
	}
	if !p.isIdent("while") {
		return nil, p.err("do 语句缺少 while")
	}
	p.next()
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, ")"); err != nil {
		return nil, err
	}
	p.skipSemi()
	return &ast.DoWhileStmt{Body: body, Cond: cond}, nil
}

// parseExprList 解析逗号分隔的表达式列表（可为空）。
func (p *Parser) parseExprList(end string) ([]ast.Expr, error) {
	var list []ast.Expr
	if p.isOp(end) {
		return list, nil
	}
	for {
		x, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		list = append(list, x)
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	return list, nil
}

// parseFor 解析 for 循环。
func (p *Parser) parseFor() (ast.Stmt, error) {
	p.next()
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	init, err := p.parseExprList(";")
	if err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, ";"); err != nil {
		return nil, err
	}
	cond, err := p.parseExprList(";")
	if err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, ";"); err != nil {
		return nil, err
	}
	step, err := p.parseExprList(")")
	if err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, ")"); err != nil {
		return nil, err
	}
	var body ast.Stmt
	if p.isOp(":") {
		p.next()
		stmts, err := p.parseStmtsUntil([]string{"endfor"})
		if err != nil {
			return nil, err
		}
		if !p.isIdent("endfor") {
			return nil, p.err("缺少 endfor")
		}
		p.next()
		p.skipSemi()
		body = &ast.BlockStmt{Stmts: stmts}
	} else {
		body, err = p.parseBlockOrSingle()
		if err != nil {
			return nil, err
		}
	}
	return &ast.ForStmt{Init: init, Cond: cond, Step: step, Body: body}, nil
}

// parseForeach 解析 foreach ($arr as $k => $v) 循环。
func (p *Parser) parseForeach() (ast.Stmt, error) {
	p.next()
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	subj, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if !p.isIdent("as") {
		return nil, p.err("foreach 缺少 as")
	}
	p.next()
	// 解析第一个变量（可能是键，也可能是值）
	first, byRef, err := p.parseForeachVar()
	if err != nil {
		return nil, err
	}
	var keyVar, valVar string
	if p.accept(lexer.OP, "=>") {
		keyVar = first
		valVar, byRef, err = p.parseForeachVar()
		if err != nil {
			return nil, err
		}
	} else {
		valVar = first
	}
	if err := p.expect(lexer.OP, ")"); err != nil {
		return nil, err
	}
	var body ast.Stmt
	if p.isOp(":") {
		p.next()
		stmts, err := p.parseStmtsUntil([]string{"endforeach"})
		if err != nil {
			return nil, err
		}
		if !p.isIdent("endforeach") {
			return nil, p.err("缺少 endforeach")
		}
		p.next()
		p.skipSemi()
		body = &ast.BlockStmt{Stmts: stmts}
	} else {
		body, err = p.parseBlockOrSingle()
		if err != nil {
			return nil, err
		}
	}
	return &ast.ForeachStmt{Subject: subj, KeyVar: keyVar, ValVar: valVar, ByRef: byRef, Body: body}, nil
}

// parseForeachVar 解析 foreach 中的变量（允许 &$v）。
func (p *Parser) parseForeachVar() (string, bool, error) {
	byRef := p.accept(lexer.OP, "&")
	if p.peek().Kind != lexer.VAR {
		return "", false, p.err("foreach 中期望变量")
	}
	name := p.next().Val
	return name, byRef, nil
}

// parseSwitch 解析 switch 语句。
func (p *Parser) parseSwitch() (ast.Stmt, error) {
	p.next()
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	subj, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, ")"); err != nil {
		return nil, err
	}
	alt := false
	if p.isOp(":") {
		p.next()
		alt = true
	} else if err := p.expect(lexer.OP, "{"); err != nil {
		return nil, err
	}
	stmt := &ast.SwitchStmt{Subject: subj}
	for !p.atEOF() {
		if !alt && p.isOp("}") {
			p.next()
			break
		}
		if alt && p.isIdent("endswitch") {
			p.next()
			p.skipSemi()
			break
		}
		if p.isOp(";") {
			p.next()
			continue
		}
		var cond ast.Expr
		if p.isIdent("case") {
			p.next()
			cond, err = p.parseExpr()
			if err != nil {
				return nil, err
			}
		} else if p.isIdent("default") {
			p.next()
		} else {
			return nil, p.err("switch 中期望 case 或 default")
		}
		if p.isOp(":") || p.isOp(";") {
			p.next()
		} else {
			return nil, p.err("case 后期望冒号")
		}
		// 收集该分支的语句，直到下一个 case/default/} 或 endswitch
		var body []ast.Stmt
		for !p.atEOF() {
			if p.isIdent("case") || p.isIdent("default") || p.isOp("}") || p.isIdent("endswitch") {
				break
			}
			st, err := p.parseStmt()
			if err != nil {
				return nil, err
			}
			if st != nil {
				body = append(body, st)
			}
		}
		stmt.Cases = append(stmt.Cases, ast.SwitchCase{Cond: cond, Stmts: body})
	}
	return stmt, nil
}

// parseBreakContinue 解析 break / continue 语句。
func (p *Parser) parseBreakContinue(isBreak bool) (ast.Stmt, error) {
	p.next()
	level := 1
	if p.peek().Kind == lexer.INT {
		n, _ := strconv.Atoi(p.next().Val)
		level = n
	}
	p.skipSemi()
	if isBreak {
		return &ast.BreakStmt{Level: level}, nil
	}
	return &ast.ContinueStmt{Level: level}, nil
}

// parseReturn 解析 return 语句。
func (p *Parser) parseReturn() (ast.Stmt, error) {
	p.next()
	if p.isOp(";") || p.isOp("}") || p.atEOF() {
		p.skipSemi()
		return &ast.ReturnStmt{}, nil
	}
	x, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	p.skipSemi()
	return &ast.ReturnStmt{X: x}, nil
}

// parseFuncDecl 解析具名函数定义：function name(params) { ... }。
func (p *Parser) parseFuncDecl() (ast.Stmt, error) {
	p.next() // function
	byRef := p.accept(lexer.OP, "&")
	if p.peek().Kind != lexer.IDENT {
		return nil, p.err("函数定义缺少函数名")
	}
	name := p.next().Val
	params, err := p.parseParams()
	if err != nil {
		return nil, err
	}
	// 跳过可选的返回类型声明：: type
	if p.accept(lexer.OP, ":") {
		if err := p.skipTypeHint(); err != nil {
			return nil, err
		}
	}
	if err := p.expect(lexer.OP, "{"); err != nil {
		return nil, err
	}
	body, err := p.parseStmts("}")
	if err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, "}"); err != nil {
		return nil, err
	}
	return &ast.FuncDecl{Name: name, Params: params, Body: body, ByRef: byRef}, nil
}

// parseParams 解析函数参数列表，支持类型声明、引用参数、默认值与可变参数。
// 构造函数提升参数（如 __construct(private string $name)）由编译器通过
// FuncDecl.PromotedProps 处理（见下方 parseParamsPromoted）。
func (p *Parser) parseParams() ([]ast.Param, error) {
	return p.parseParamsInternal(nil)
}

// parseParamsInternal 解析参数列表；promoted 若不为 nil，则把带修饰符的提升参数名追加进去。
func (p *Parser) parseParamsInternal(promoted *[]string) ([]ast.Param, error) {
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	var params []ast.Param
	for !p.isOp(")") {
		var param ast.Param
		// 构造函数提升参数：public/private/protected/readonly 修饰符
		isPromoted := false
		for p.isIdent("public") || p.isIdent("private") || p.isIdent("protected") || p.isIdent("readonly") {
			isPromoted = true
			p.next()
		}
		if err := p.skipTypeHintOptional(); err != nil {
			return nil, err
		}
		if p.accept(lexer.OP, "&") {
			param.ByRef = true
		}
		if p.accept(lexer.OP, "...") {
			param.Variadic = true
		}
		if p.peek().Kind != lexer.VAR {
			return nil, p.err("参数列表期望变量名")
		}
		param.Name = p.next().Val
		if p.accept(lexer.OP, "=") {
			def, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			param.Default = def
		}
		if isPromoted && promoted != nil {
			*promoted = append(*promoted, param.Name)
		}
		params = append(params, param)
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	if err := p.expect(lexer.OP, ")"); err != nil {
		return nil, err
	}
	return params, nil
}

// skipTypeHintOptional 跳过参数前可选的类型声明（若存在）。
func (p *Parser) skipTypeHintOptional() error {
	if p.peek().Kind == lexer.VAR || p.isOp("&") || p.isOp("...") {
		return nil
	}
	// 构造函数提升参数：public/private/protected/readonly 修饰符
	p.parseParamModifiers()
	if p.peek().Kind == lexer.VAR || p.isOp("&") || p.isOp("...") {
		return nil
	}
	return p.skipTypeHint()
}

// skipTypeHint 跳过类型声明，如 int、?string、array|int、\Foo\Bar。
func (p *Parser) skipTypeHint() error {
	start := p.pos
	for {
		if p.accept(lexer.OP, "?") {
			continue
		}
		if p.peek().Kind == lexer.IDENT {
			p.next()
		} else {
			return p.err("类型声明格式不正确")
		}
		for p.isOp("\\") {
			p.next()
			if p.peek().Kind == lexer.IDENT {
				p.next()
			}
		}
		if p.isOp("|") {
			p.next()
			continue
		}
		if p.isOp("&") {
			// & 后面紧跟变量或 ... 时是引用符号，不是类型的一部分
			if p.peekAt(1).Kind == lexer.VAR || p.peekAt(1).Val == "..." {
				break
			}
			p.next()
			continue
		}
		break
	}
	if p.pos == start {
		return p.err("类型声明格式不正确")
	}
	return nil
}

// parseParamModifiers 跳过构造函数提升参数前的修饰符（public/private/protected/readonly）。
func (p *Parser) parseParamModifiers() {
	for p.isIdent("public") || p.isIdent("private") || p.isIdent("protected") || p.isIdent("readonly") {
		p.next()
	}
}

// parseClassDecl 解析 class 定义（可带 abstract/final 修饰）。
func (p *Parser) parseClassDecl() (ast.Stmt, error) {
	decl := &ast.ClassDecl{}
	for p.isIdent("abstract") || p.isIdent("final") || p.isIdent("readonly") {
		if p.isIdent("abstract") {
			decl.IsAbstract = true
		}
		if p.isIdent("final") {
			decl.IsFinal = true
		}
		p.next()
	}
	if !p.isIdent("class") {
		return nil, p.err("期望 class")
	}
	p.next()
	if p.peek().Kind != lexer.IDENT {
		return nil, p.err("class 缺少类名")
	}
	decl.Name = p.next().Val
	if p.isIdent("extends") {
		p.next()
		decl.Parent = p.next().Val
	}
	if p.isIdent("implements") {
		p.next()
		for {
			decl.Implements = append(decl.Implements, p.next().Val)
			if !p.accept(lexer.OP, ",") {
				break
			}
		}
	}
	if err := p.parseClassBody(decl); err != nil {
		return nil, err
	}
	return decl, nil
}

// parseInterfaceDecl 解析 interface 定义。
func (p *Parser) parseInterfaceDecl() (ast.Stmt, error) {
	p.next()
	decl := &ast.ClassDecl{IsInterface: true}
	decl.Name = p.next().Val
	if p.isIdent("extends") {
		p.next()
		for {
			decl.Implements = append(decl.Implements, p.next().Val)
			if !p.accept(lexer.OP, ",") {
				break
			}
		}
	}
	if err := p.parseClassBody(decl); err != nil {
		return nil, err
	}
	return decl, nil
}

// parseTraitDecl 解析 trait 定义。
func (p *Parser) parseTraitDecl() (ast.Stmt, error) {
	p.next()
	decl := &ast.ClassDecl{}
	decl.Name = p.next().Val
	if err := p.parseClassBody(decl); err != nil {
		return nil, err
	}
	// 用特殊标记区分 trait 与普通类
	decl.IsAbstract = true
	decl.Traits = []string{"\x00trait"}
	return decl, nil
}

// parseClassBody 解析类体 { ... } 中的属性、常量与方法。
func (p *Parser) parseClassBody(decl *ast.ClassDecl) error {
	if err := p.expect(lexer.OP, "{"); err != nil {
		return err
	}
	for !p.isOp("}") && !p.atEOF() {
		if p.isOp(";") {
			p.next()
			continue
		}
		// trait use
		if p.isIdent("use") {
			p.next()
			for {
				if p.peek().Kind == lexer.IDENT {
					decl.Traits = append(decl.Traits, p.next().Val)
				}
				if !p.accept(lexer.OP, ",") {
					break
				}
			}
			if p.isOp("{") {
				depth := 1
				p.next()
				for !p.atEOF() && depth > 0 {
					if p.isOp("{") {
						depth++
					} else if p.isOp("}") {
						depth--
					}
					p.next()
				}
			} else {
				p.skipSemi()
			}
			continue
		}
		// 修饰符
		isPublic, isPrivate, isProtected, isStatic, isAbstract := false, false, false, false, false
		for p.isIdent("public") || p.isIdent("private") || p.isIdent("protected") || p.isIdent("static") || p.isIdent("abstract") || p.isIdent("final") || p.isIdent("readonly") || p.isIdent("var") {
			kw := strings.ToLower(p.next().Val)
			switch kw {
			case "public", "var":
				isPublic = true
			case "private":
				isPrivate = true
			case "protected":
				isProtected = true
			case "static":
				isStatic = true
			case "abstract":
				isAbstract = true
			}
		}
		// 类常量
		if p.isIdent("const") {
			p.next()
			if p.peek().Kind == lexer.IDENT && p.peekAt(1).Kind == lexer.IDENT {
				p.next()
			}
			for {
				name := p.next().Val
				if err := p.expect(lexer.OP, "="); err != nil {
					return err
				}
				e, err := p.parseExpr()
				if err != nil {
					return err
				}
				decl.Consts = append(decl.Consts, ast.ClassConst{Name: name, Expr: e})
				if !p.accept(lexer.OP, ",") {
					break
				}
			}
			p.skipSemi()
			continue
		}
		// 方法
		if p.isIdent("function") {
			p.next()
			byRef := p.accept(lexer.OP, "&")
			name := p.next().Val
			var promoted []string
			params, err := p.parseParamsInternal(&promoted)
			if err != nil {
				return err
			}
			// 构造函数提升参数：同时声明为类属性
			if strings.EqualFold(name, "__construct") {
				for _, pn := range promoted {
					decl.Props = append(decl.Props, ast.ClassProp{Name: pn, Public: true})
				}
			}
			if p.accept(lexer.OP, ":") {
				if err := p.skipTypeHint(); err != nil {
					return err
				}
			}
			fd := &ast.FuncDecl{Name: name, Params: params, ByRef: byRef, IsMethod: true}
			// 记录提升参数名（编译器在构造函数体中注入 $this->name = $name）
			fd.PromotedProps = promoted
			if p.isOp(";") {
				p.next()
			} else {
				if err := p.expect(lexer.OP, "{"); err != nil {
					return err
				}
				body, err := p.parseStmts("}")
				if err != nil {
					return err
				}
				if err := p.expect(lexer.OP, "}"); err != nil {
					return err
				}
				fd.Body = body
			}
			_, _, _, _, _ = isPublic, isPrivate, isProtected, isStatic, isAbstract
			decl.Methods = append(decl.Methods, fd)
			continue
		}
		// 属性声明：可选类型 + $name [= default] (, $name2 ...) ;
		if p.peek().Kind == lexer.IDENT {
			if err := p.skipTypeHint(); err != nil {
				return err
			}
		}
		for {
			if p.peek().Kind != lexer.VAR {
				return p.err("类体中期望属性名")
			}
			pname := p.next().Val
			var def ast.Expr
			if p.accept(lexer.OP, "=") {
				var err error
				def, err = p.parseExpr()
				if err != nil {
					return err
				}
			}
			decl.Props = append(decl.Props, ast.ClassProp{Name: pname, Default: def, Static: isStatic, Public: isPublic, Private: isPrivate, Protected: isProtected})
			if !p.accept(lexer.OP, ",") {
				break
			}
		}
		p.skipSemi()
	}
	return p.expect(lexer.OP, "}")
}

// parseGlobal 解析 global $a, $b; 语句。
func (p *Parser) parseGlobal() (ast.Stmt, error) {
	p.next()
	var names []string
	for {
		if p.peek().Kind != lexer.VAR {
			return nil, p.err("global 后期望变量名")
		}
		names = append(names, p.next().Val)
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	p.skipSemi()
	return &ast.GlobalStmt{Names: names}, nil
}

// parseStaticStmt 解析函数内的 static $a = 1; 语句。
func (p *Parser) parseStaticStmt() (ast.Stmt, error) {
	p.next() // static
	var vars []ast.StaticVar
	for {
		if p.peek().Kind != lexer.VAR {
			return nil, p.err("static 后期望变量名")
		}
		v := ast.StaticVar{Name: p.next().Val}
		if p.accept(lexer.OP, "=") {
			init, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			v.Init = init
		}
		vars = append(vars, v)
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	p.skipSemi()
	return &ast.StaticStmt{Vars: vars}, nil
}

// parseUnset 解析 unset($a, $b); 语句。
func (p *Parser) parseUnset() (ast.Stmt, error) {
	p.next()
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	var vars []ast.Expr
	for !p.isOp(")") {
		x, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		vars = append(vars, x)
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	if err := p.expect(lexer.OP, ")"); err != nil {
		return nil, err
	}
	p.skipSemi()
	return &ast.UnsetStmt{Vars: vars}, nil
}

// parseConstStmt 解析 const A = 1, B = 2; 语句。
func (p *Parser) parseConstStmt() (ast.Stmt, error) {
	p.next()
	var stmts []ast.Stmt
	for {
		name := p.next().Val
		if err := p.expect(lexer.OP, "="); err != nil {
			return nil, err
		}
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, &ast.ConstStmt{Name: name, Expr: e})
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	p.skipSemi()
	if len(stmts) == 1 {
		return stmts[0], nil
	}
	return &ast.BlockStmt{Stmts: stmts}, nil
}

// parseTry 解析 try / catch / finally 语句。
func (p *Parser) parseTry() (ast.Stmt, error) {
	p.next()
	if err := p.expect(lexer.OP, "{"); err != nil {
		return nil, err
	}
	body, err := p.parseStmts("}")
	if err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, "}"); err != nil {
		return nil, err
	}
	stmt := &ast.TryStmt{Body: body}
	for p.isIdent("catch") {
		p.next()
		if err := p.expect(lexer.OP, "("); err != nil {
			return nil, err
		}
		var types []string
		for {
			tname := ""
			for p.peek().Kind == lexer.IDENT || p.isOp("\\") {
				tname += p.next().Val
			}
			types = append(types, tname)
			if !p.accept(lexer.OP, "|") {
				break
			}
		}
		var varName string
		if p.peek().Kind == lexer.VAR {
			varName = p.next().Val
		}
		if err := p.expect(lexer.OP, ")"); err != nil {
			return nil, err
		}
		if err := p.expect(lexer.OP, "{"); err != nil {
			return nil, err
		}
		cbody, err := p.parseStmts("}")
		if err != nil {
			return nil, err
		}
		if err := p.expect(lexer.OP, "}"); err != nil {
			return nil, err
		}
		typ := "*"
		if len(types) > 0 {
			typ = types[0]
		}
		stmt.Catches = append(stmt.Catches, ast.CatchClause{Type: typ, Var: varName, Body: cbody})
	}
	if p.isIdent("finally") {
		p.next()
		if err := p.expect(lexer.OP, "{"); err != nil {
			return nil, err
		}
		fbody, err := p.parseStmts("}")
		if err != nil {
			return nil, err
		}
		if err := p.expect(lexer.OP, "}"); err != nil {
			return nil, err
		}
		stmt.Finally = fbody
	}
	return stmt, nil
}

// parseNamespace 解析 namespace 声明（本编译器忽略命名空间语义）。
func (p *Parser) parseNamespace() (ast.Stmt, error) {
	p.next()
	var name string
	for p.peek().Kind == lexer.IDENT || p.isOp("\\") {
		name += p.next().Val
	}
	ns := &ast.NamespaceStmt{Name: name}
	if p.isOp("{") {
		p.next()
		stmts, err := p.parseStmts("}")
		if err != nil {
			return nil, err
		}
		if err := p.expect(lexer.OP, "}"); err != nil {
			return nil, err
		}
		ns.Stmts = stmts
		return ns, nil
	}
	p.skipSemi()
	stmts, err := p.parseStmts("")
	if err != nil {
		return nil, err
	}
	ns.Stmts = stmts
	return ns, nil
}

// parseUse 解析 use 语句（忽略其语义，只解析掉）。
func (p *Parser) parseUse() (ast.Stmt, error) {
	p.next()
	var items []string
	for {
		if p.isIdent("function") || p.isIdent("const") {
			p.next()
		}
		name := ""
		for p.peek().Kind == lexer.IDENT || p.isOp("\\") {
			name += p.next().Val
		}
		if p.isIdent("as") {
			p.next()
			p.next()
		}
		if p.isOp("{") {
			p.next()
			for !p.isOp("}") && !p.atEOF() {
				p.next()
			}
			p.next()
		}
		items = append(items, name)
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	p.skipSemi()
	return &ast.UseStmt{Items: items}, nil
}

// parseDeclare 解析 declare(...); 语句（忽略其内容）。
func (p *Parser) parseDeclare() (ast.Stmt, error) {
	p.next()
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	depth := 1
	for !p.atEOF() && depth > 0 {
		if p.isOp("(") {
			depth++
		} else if p.isOp(")") {
			depth--
		}
		p.next()
	}
	if p.isOp("{") {
		p.next()
		stmts, err := p.parseStmts("}")
		if err != nil {
			return nil, err
		}
		if err := p.expect(lexer.OP, "}"); err != nil {
			return nil, err
		}
		return &ast.BlockStmt{Stmts: stmts}, nil
	}
	p.skipSemi()
	return nil, nil
}

// ---------- 表达式解析（优先级爬升） ----------

// binaryPrec 是二元运算符优先级表：值越大优先级越高。
var binaryPrec = map[string]int{
	"or": 1, "xor": 2, "and": 3,
	"=": 4, "+=": 4, "-=": 4, "*=": 4, "/=": 4, ".=": 4, "%=": 4,
	"**=": 4, "&=": 4, "|=": 4, "^=": 4, "<<=": 4, ">>=": 4, "??=": 4,
	"??": 6,
	"||": 7,
	"&&": 8,
	"|":  9,
	"^":  10,
	"&":  11,
	"==": 12, "!=": 12, "===": 12, "!==": 12, "<>": 12, "<=>": 12,
	"<": 13, "<=": 13, ">": 13, ">=": 13,
	"<<": 14, ">>": 14,
	"+": 15, "-": 15, ".": 15,
	"*": 16, "/": 16, "%": 16,
	"instanceof": 17,
	"**":         18,
}

// assignOps 是所有赋值运算符集合。
var assignOps = map[string]bool{
	"=": true, "+=": true, "-=": true, "*=": true, "/=": true, ".=": true, "%=": true,
	"**=": true, "&=": true, "|=": true, "^=": true, "<<=": true, ">>=": true, "??=": true,
}

// parseExpr 解析表达式（最低优先级）。
func (p *Parser) parseExpr() (ast.Expr, error) {
	return p.parseBinary(1)
}

// parseBinary 按优先级解析二元表达式（含赋值、三元）。
func (p *Parser) parseBinary(minPrec int) (ast.Expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		op := ""
		if t.Kind == lexer.OP {
			op = t.Val
		} else if t.Kind == lexer.IDENT {
			low := strings.ToLower(t.Val)
			if low == "and" || low == "or" || low == "xor" || low == "instanceof" {
				op = low
			}
		}
		if op == "" {
			break
		}
		prec, ok := binaryPrec[op]
		if !ok || prec < minPrec {
			break
		}
		if op == "instanceof" {
			p.next()
			cls := ""
			for p.peek().Kind == lexer.IDENT || p.isOp("\\") {
				cls += p.next().Val
			}
			if cls == "" {
				return nil, p.err("instanceof 后期望类名")
			}
			left = &ast.InstanceofExpr{X: left, Class: cls}
			continue
		}
		p.next()
		// 赋值运算符：右结合
		if assignOps[op] {
			right, err := p.parseBinary(prec)
			if err != nil {
				return nil, err
			}
			left = &ast.AssignExpr{Op: op, Target: left, Value: right}
			continue
		}
		// 幂运算右结合
		nextMin := prec + 1
		if op == "**" {
			nextMin = prec
		}
		right, err := p.parseBinary(nextMin)
		if err != nil {
			return nil, err
		}
		left = &ast.BinaryExpr{Op: op, L: left, R: right}
	}
	// 三元运算符（优先级 5）
	if minPrec <= 5 {
		if p.isOp("?") {
			if p.peekAt(1).Val == "->" {
				return left, nil
			}
			p.next()
			if p.isOp(":") {
				// 简写 ?:
				p.next()
				els, err := p.parseBinary(4)
				if err != nil {
					return nil, err
				}
				return &ast.TernaryExpr{Cond: left, Else: els, IfNil: true}, nil
			}
			then, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expect(lexer.OP, ":"); err != nil {
				return nil, err
			}
			els, err := p.parseBinary(4)
			if err != nil {
				return nil, err
			}
			return &ast.TernaryExpr{Cond: left, Then: then, Else: els}, nil
		}
	}
	return left, nil
}

// parseUnary 解析一元表达式。
func (p *Parser) parseUnary() (ast.Expr, error) {
	t := p.peek()
	if t.Kind == lexer.OP {
		switch t.Val {
		case "-", "+", "!", "~", "@":
			p.next()
			x, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			return &ast.UnaryExpr{Op: t.Val, X: x}, nil
		case "++", "--":
			p.next()
			x, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			return &ast.IncDecExpr{Op: t.Val, X: x}, nil
		case "&":
			// 引用运算符：保留节点，由赋值语句/数组字面量处理（如 $a = &$b）
			p.next()
			x, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			return &ast.UnaryExpr{Op: "&", X: x}, nil
		case "(":
			// 类型转换 (int) (string) ...
			if p.peekAt(1).Kind == lexer.IDENT {
				cast := strings.ToLower(p.peekAt(1).Val)
				if isCastType(cast) && p.peekAt(2).Val == ")" {
					p.next()
					p.next()
					p.next()
					x, err := p.parseUnary()
					if err != nil {
						return nil, err
					}
					return &ast.CastExpr{Type: cast, X: x}, nil
				}
			}
		}
	}
	if t.Kind == lexer.IDENT {
		low := strings.ToLower(t.Val)
		switch low {
		case "print":
			p.next()
			x, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			return &ast.BinaryExpr{Op: "print", L: x}, nil
		case "clone":
			p.next()
			x, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			return &ast.CloneExpr{X: x}, nil
		case "new":
			return p.parseNew()
		case "throw":
			p.next()
			x, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			return &ast.ThrowExpr{X: x}, nil
		}
	}
	return p.parsePostfix()
}

// isCastType 判断标识符是否是类型转换关键字。
func isCastType(s string) bool {
	switch s {
	case "int", "integer", "float", "double", "real", "string", "binary", "bool", "boolean", "array", "object", "unset":
		return true
	}
	return false
}

// parseNew 解析 new Class(...) 表达式。
func (p *Parser) parseNew() (ast.Expr, error) {
	p.next() // new
	cls := ""
	for p.peek().Kind == lexer.IDENT || p.isOp("\\") {
		cls += p.next().Val
	}
	if cls == "" {
		return nil, p.err("new 后期望类名")
	}
	var args []ast.Expr
	if p.isOp("(") {
		var err error
		args, err = p.parseArgs()
		if err != nil {
			return nil, err
		}
	}
	return &ast.NewExpr{Class: cls, Args: args}, nil
}

// parseArgs 解析函数调用参数列表 (a, b, ...)。
func (p *Parser) parseArgs() ([]ast.Expr, error) {
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	var args []ast.Expr
	for !p.isOp(")") {
		if p.accept(lexer.OP, "...") {
			x, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			args = append(args, &ast.UnaryExpr{Op: "...", X: x})
		} else {
			x, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			args = append(args, x)
		}
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	if err := p.expect(lexer.OP, ")"); err != nil {
		return nil, err
	}
	return args, nil
}

// parsePostfix 解析后缀表达式：调用、下标、属性、自增等。
func (p *Parser) parsePostfix() (ast.Expr, error) {
	x, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t.Kind != lexer.OP {
			break
		}
		switch t.Val {
		case "(":
			args, err := p.parseArgs()
			if err != nil {
				return nil, err
			}
			x = &ast.CallExpr{Callee: x, Args: args}
		case "[":
			p.next()
			var idx ast.Expr
			if !p.isOp("]") {
				idx, err = p.parseExpr()
				if err != nil {
					return nil, err
				}
			}
			if err := p.expect(lexer.OP, "]"); err != nil {
				return nil, err
			}
			x = &ast.IndexExpr{X: x, Index: idx}
		case "{":
			// 旧式字符串下标 $s{0}
			p.next()
			idx, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expect(lexer.OP, "}"); err != nil {
				return nil, err
			}
			x = &ast.IndexExpr{X: x, Index: idx}
		case "->", "?->":
			nullsafe := t.Val == "?->"
			p.next()
			name := ""
			if p.peek().Kind == lexer.IDENT {
				name = p.next().Val
			} else {
				return nil, p.err("-> 后期望属性名或方法名")
			}
			me := &ast.MemberExpr{X: x, Name: name, Nullsafe: nullsafe}
			if p.isOp("(") {
				args, err := p.parseArgs()
				if err != nil {
					return nil, err
				}
				x = &ast.CallExpr{Callee: me, Args: args}
			} else {
				x = me
			}
		case "::":
			p.next()
			isVar := false
			name := ""
			if p.peek().Kind == lexer.VAR {
				isVar = true
				name = p.next().Val
			} else if p.peek().Kind == lexer.IDENT {
				name = p.next().Val
			} else {
				return nil, p.err(":: 后期望成员名")
			}
			cls := staticClassName(x)
			if cls == "" {
				return nil, p.err("不支持的静态访问形式")
			}
			se := &ast.StaticExpr{Class: cls, Name: name, IsConst: !isVar}
			if p.isOp("(") {
				args, err := p.parseArgs()
				if err != nil {
					return nil, err
				}
				se.IsMethod = true
				x = &ast.CallExpr{Callee: se, Args: args}
			} else {
				x = se
			}
		case "++", "--":
			p.next()
			x = &ast.IncDecExpr{Op: t.Val, X: x, Post: true}
		default:
			return x, nil
		}
	}
	return x, nil
}

// staticClassName 从静态访问的左侧表达式中提取类名。
func staticClassName(x ast.Expr) string {
	switch v := x.(type) {
	case *ast.ConstExpr:
		return v.Name
	}
	return ""
}

// parsePrimary 解析最基础的表达式单元。
func (p *Parser) parsePrimary() (ast.Expr, error) {
	t := p.peek()
	line := t.Line
	switch t.Kind {
	case lexer.INT:
		p.next()
		n, err := parseIntLiteral(t.Val)
		if err != nil {
			return nil, p.errAt(t, "整数超出范围: "+t.Val)
		}
		return &ast.IntLit{Val: n}, nil
	case lexer.FLOAT:
		p.next()
		f, err := strconv.ParseFloat(t.Val, 64)
		if err != nil {
			return nil, p.errAt(t, "浮点数格式错误: "+t.Val)
		}
		return &ast.FloatLit{Val: f}, nil
	case lexer.STRING:
		p.next()
		return &ast.StringLit{Val: t.Val}, nil
	case lexer.INTERP:
		p.next()
		return p.parseInterp(t.Val, line)
	case lexer.HTML:
		p.next()
		return &ast.StringLit{Val: t.Val}, nil
	case lexer.VAR:
		p.next()
		return &ast.VarExpr{Name: t.Val}, nil
	case lexer.OP:
		switch t.Val {
		case "(":
			p.next()
			x, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expect(lexer.OP, ")"); err != nil {
				return nil, err
			}
			return x, nil
		case "[":
			return p.parseArrayLit("[", "]")
		case "$":
			// 变量变量 $$x 或 ${expr}
			p.next()
			if p.isOp("{") {
				p.next()
				x, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				if err := p.expect(lexer.OP, "}"); err != nil {
					return nil, err
				}
				return &ast.UnaryExpr{Op: "$", X: x}, nil
			}
			x, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			return &ast.UnaryExpr{Op: "$", X: x}, nil
		}
	case lexer.IDENT:
		low := strings.ToLower(t.Val)
		switch low {
		case "true":
			p.next()
			return &ast.ConstExpr{Name: "true"}, nil
		case "false":
			p.next()
			return &ast.ConstExpr{Name: "false"}, nil
		case "null":
			p.next()
			return &ast.ConstExpr{Name: "null"}, nil
		case "array":
			p.next()
			return p.parseArrayLit("(", ")")
		case "list":
			p.next()
			return p.parseList()
		case "isset":
			p.next()
			if err := p.expect(lexer.OP, "("); err != nil {
				return nil, err
			}
			var vars []ast.Expr
			for !p.isOp(")") {
				x, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				vars = append(vars, x)
				if !p.accept(lexer.OP, ",") {
					break
				}
			}
			if err := p.expect(lexer.OP, ")"); err != nil {
				return nil, err
			}
			return &ast.IssetExpr{Vars: vars}, nil
		case "empty":
			p.next()
			if err := p.expect(lexer.OP, "("); err != nil {
				return nil, err
			}
			x, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expect(lexer.OP, ")"); err != nil {
				return nil, err
			}
			return &ast.EmptyExpr{X: x}, nil
		case "eval":
			p.next()
			if err := p.expect(lexer.OP, "("); err != nil {
				return nil, err
			}
			x, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expect(lexer.OP, ")"); err != nil {
				return nil, err
			}
			return &ast.EvalExpr{X: x}, nil
		case "exit", "die":
			p.next()
			var x ast.Expr
			if p.isOp("(") {
				p.next()
				if !p.isOp(")") {
					var err error
					x, err = p.parseExpr()
					if err != nil {
						return nil, err
					}
				}
				if err := p.expect(lexer.OP, ")"); err != nil {
					return nil, err
				}
			}
			return &ast.CallExpr{Callee: &ast.VarExpr{Name: "__exit"}, Args: []ast.Expr{x}}, nil
		case "include", "include_once", "require", "require_once":
			p.next()
			x, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			return &ast.IncludeExpr{Kind: low, X: x}, nil
		case "function":
			return p.parseClosure(false)
		case "fn":
			return p.parseClosure(true)
		case "static":
			if p.peekAt(1).Kind == lexer.IDENT && strings.EqualFold(p.peekAt(1).Val, "function") {
				p.next()
				return p.parseClosure(false)
			}
			if p.peekAt(1).Kind == lexer.IDENT && strings.EqualFold(p.peekAt(1).Val, "fn") {
				p.next()
				return p.parseClosure(true)
			}
			p.next()
			return &ast.ConstExpr{Name: "static"}, nil
		case "match":
			if p.peekAt(1).Val == "(" {
				return p.parseMatch()
			}
		case "yield":
			return nil, p.err("暂不支持 yield 生成器")
		}
		// 类名或常量：可能带命名空间反斜杠
		name := p.next().Val
		for p.isOp("\\") {
			p.next()
			if p.peek().Kind == lexer.IDENT {
				name += "\\" + p.next().Val
			}
		}
		return &ast.ConstExpr{Name: name}, nil
	}
	return nil, p.errAt(t, fmt.Sprintf("无法解析的表达式 %q", t.Raw))
}

// parseIntLiteral 解析整数字面量，支持十进制、0x、0b、0o 以及旧式 0 开头八进制。
func parseIntLiteral(s string) (int64, error) {
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return strconv.ParseInt(s[2:], 16, 64)
	}
	if strings.HasPrefix(s, "0b") || strings.HasPrefix(s, "0B") {
		return strconv.ParseInt(s[2:], 2, 64)
	}
	if strings.HasPrefix(s, "0o") || strings.HasPrefix(s, "0O") {
		return strconv.ParseInt(s[2:], 8, 64)
	}
	if len(s) > 1 && s[0] == '0' && s[1] >= '0' && s[1] <= '7' {
		n, err := strconv.ParseInt(s[1:], 8, 64)
		if err == nil {
			return n, nil
		}
	}
	return strconv.ParseInt(s, 10, 64)
}

// parseArrayLit 解析数组字面量 [ ... ] 或 array( ... )。
func (p *Parser) parseArrayLit(open, close string) (ast.Expr, error) {
	p.next()
	lit := &ast.ArrayLit{}
	for !p.isOp(close) {
		if p.atEOF() {
			return nil, p.err("数组字面量没有闭合")
		}
		item := ast.ArrayItem{}
		if p.accept(lexer.OP, "...") {
			v, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			item.Spread = true
			item.Value = v
			lit.Items = append(lit.Items, item)
			if !p.accept(lexer.OP, ",") {
				break
			}
			continue
		}
		byRef := false
		if p.isOp("&") {
			p.next()
			byRef = true
		}
		first, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if p.accept(lexer.OP, "=>") {
			item.Key = first
			if p.isOp("&") {
				p.next()
				item.ByRef = true
			}
			v, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			item.Value = v
		} else {
			item.Value = first
			item.ByRef = byRef
		}
		lit.Items = append(lit.Items, item)
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	if err := p.expect(lexer.OP, close); err != nil {
		return nil, err
	}
	return lit, nil
}

// parseList 解析 list($a, $b) 解构。
func (p *Parser) parseList() (ast.Expr, error) {
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	le := &ast.ListExpr{}
	for !p.isOp(")") {
		if p.isOp(",") {
			p.next()
			le.Items = append(le.Items, nil)
			continue
		}
		x, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		le.Items = append(le.Items, x)
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	if err := p.expect(lexer.OP, ")"); err != nil {
		return nil, err
	}
	return le, nil
}

// parseMatch 解析 match (...) { ... } 表达式。
func (p *Parser) parseMatch() (ast.Expr, error) {
	p.next() // match
	if err := p.expect(lexer.OP, "("); err != nil {
		return nil, err
	}
	subj, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, ")"); err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, "{"); err != nil {
		return nil, err
	}
	me := &ast.MatchExpr{Subject: subj}
	for !p.isOp("}") && !p.atEOF() {
		arm := ast.MatchArm{}
		if p.isIdent("default") {
			p.next()
		} else {
			for {
				c, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				arm.Conds = append(arm.Conds, c)
				if !p.accept(lexer.OP, ",") {
					break
				}
				if p.isOp("=>") {
					break
				}
			}
		}
		if err := p.expect(lexer.OP, "=>"); err != nil {
			return nil, err
		}
		body, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		arm.Body = body
		me.Arms = append(me.Arms, arm)
		if !p.accept(lexer.OP, ",") {
			break
		}
	}
	if err := p.expect(lexer.OP, "}"); err != nil {
		return nil, err
	}
	return me, nil
}

// parseClosure 解析匿名函数 function(...) use (...) { ... } 或箭头函数 fn(...) => expr。
// 匿名函数本身不需要异步标记；异步执行通过 Coroutine::run(...) 启动。
func (p *Parser) parseClosure(isArrow bool) (ast.Expr, error) {
	p.next()
	if isArrow {
		params, err := p.parseParams()
		if err != nil {
			return nil, err
		}
		if p.accept(lexer.OP, ":") {
			if err := p.skipTypeHint(); err != nil {
				return nil, err
			}
		}
		if err := p.expect(lexer.OP, "=>"); err != nil {
			return nil, err
		}
		body, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		return &ast.ClosureExpr{Func: &ast.FuncDecl{Params: params}, IsArrow: true, ArrowExpr: body}, nil
	}
	byRef := p.accept(lexer.OP, "&")
	params, err := p.parseParams()
	if err != nil {
		return nil, err
	}
	var uses []string
	var useRefs []bool
	if p.isIdent("use") {
		p.next()
		if err := p.expect(lexer.OP, "("); err != nil {
			return nil, err
		}
		for !p.isOp(")") {
			ref := p.accept(lexer.OP, "&")
			if p.peek().Kind != lexer.VAR {
				return nil, p.err("use 后期望变量名")
			}
			uses = append(uses, p.next().Val)
			useRefs = append(useRefs, ref)
			if !p.accept(lexer.OP, ",") {
				break
			}
		}
		if err := p.expect(lexer.OP, ")"); err != nil {
			return nil, err
		}
	}
	if p.accept(lexer.OP, ":") {
		if err := p.skipTypeHint(); err != nil {
			return nil, err
		}
	}
	if err := p.expect(lexer.OP, "{"); err != nil {
		return nil, err
	}
	body, err := p.parseStmts("}")
	if err != nil {
		return nil, err
	}
	if err := p.expect(lexer.OP, "}"); err != nil {
		return nil, err
	}
	return &ast.ClosureExpr{
		Func:     &ast.FuncDecl{Params: params, Body: body, ByRef: byRef},
		Uses:     uses,
		UseByRef: useRefs,
	}, nil
}

// parseInterp 把双引号字符串 / heredoc 的原始内容解析为 InterpString。
func (p *Parser) parseInterp(content string, line int) (ast.Expr, error) {
	var parts []ast.Expr
	var lit strings.Builder
	flushLit := func() {
		if lit.Len() > 0 {
			parts = append(parts, &ast.StringLit{Val: lit.String()})
			lit.Reset()
		}
	}
	i := 0
	for i < len(content) {
		c := content[i]
		if c == '\\' && i+1 < len(content) {
			s, n := lexer.DecodeEscape(content, i+1)
			lit.WriteString(s)
			i += 1 + n
			continue
		}
		if c == '{' && i+1 < len(content) && content[i+1] == '$' {
			end := findMatchingBrace(content, i)
			if end < 0 {
				lit.WriteByte(c)
				i++
				continue
			}
			inner := content[i+1 : end]
			flushLit()
			expr, err := parseSubExpr(inner, line)
			if err != nil {
				return nil, err
			}
			parts = append(parts, expr)
			i = end + 1
			continue
		}
		if c == '$' && i+1 < len(content) && (isIdentStartByte(content[i+1]) || content[i+1] == '{') {
			if content[i+1] == '{' {
				end := strings.IndexByte(content[i+2:], '}')
				if end >= 0 {
					name := content[i+2 : i+2+end]
					flushLit()
					parts = append(parts, &ast.VarExpr{Name: name})
					i = i + 2 + end + 1
					continue
				}
			}
			j := i + 1
			for j < len(content) && isIdentPartByte(content[j]) {
				j++
			}
			name := content[i+1 : j]
			var expr ast.Expr = &ast.VarExpr{Name: name}
			i = j
			for i < len(content) {
				if strings.HasPrefix(content[i:], "->") && i+2 < len(content) && isIdentStartByte(content[i+2]) {
					k := i + 2
					for k < len(content) && isIdentPartByte(content[k]) {
						k++
					}
					expr = &ast.MemberExpr{X: expr, Name: content[i+2 : k]}
					i = k
					continue
				}
				if content[i] == '[' {
					end := strings.IndexByte(content[i:], ']')
					if end > 0 {
						idxStr := content[i+1 : i+end]
						var idx ast.Expr
						if len(idxStr) > 0 && idxStr[0] == '$' {
							idx = &ast.VarExpr{Name: idxStr[1:]}
						} else if len(idxStr) >= 2 && (idxStr[0] == '\'' || idxStr[0] == '"') {
							idx = &ast.StringLit{Val: idxStr[1 : len(idxStr)-1]}
						} else if n, err := strconv.ParseInt(idxStr, 10, 64); err == nil {
							idx = &ast.IntLit{Val: n}
						} else {
							idx = &ast.StringLit{Val: idxStr}
						}
						expr = &ast.IndexExpr{X: expr, Index: idx}
						i = i + end + 1
						continue
					}
				}
				break
			}
			flushLit()
			parts = append(parts, expr)
			continue
		}
		lit.WriteByte(c)
		i++
	}
	flushLit()
	if len(parts) == 0 {
		return &ast.StringLit{Val: ""}, nil
	}
	if len(parts) == 1 {
		if s, ok := parts[0].(*ast.StringLit); ok {
			return s, nil
		}
	}
	return &ast.InterpString{Parts: parts}, nil
}

// findMatchingBrace 从位置 start 的 '{' 开始查找配对的 '}'，返回其下标，找不到返回 -1。
func findMatchingBrace(s string, start int) int {
	depth := 0
	inStr := byte(0)
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if c == '\\' {
				i++
				continue
			}
			if c == inStr {
				inStr = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			inStr = c
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// parseSubExpr 把插值中的内嵌表达式字符串解析为表达式 AST。
func parseSubExpr(src string, line int) (ast.Expr, error) {
	sub, err := Parse(src)
	if err != nil {
		return nil, fmt.Errorf("第 %d 行：字符串插值中的表达式无法解析: %v", line, err)
	}
	if len(sub.Stmts) != 1 {
		return nil, fmt.Errorf("第 %d 行：字符串插值中的表达式无法解析", line)
	}
	es, ok := sub.Stmts[0].(*ast.ExprStmt)
	if !ok {
		return nil, fmt.Errorf("第 %d 行：字符串插值中的表达式无法解析", line)
	}
	return es.X, nil
}

// isIdentStartByte 判断字节是否可作为标识符首字符。
func isIdentStartByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

// isIdentPartByte 判断字节是否可作为标识符后续字符。
func isIdentPartByte(c byte) bool {
	return isIdentStartByte(c) || (c >= '0' && c <= '9')
}
