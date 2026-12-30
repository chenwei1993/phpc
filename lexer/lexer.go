// Package lexer 实现 PHP 源码的词法分析（Lexer / Scanner）。
// 它把源码字符串切分成一个个 Token，供语法分析器（Parser）使用。
package lexer

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Token 表示一个词法单元。
type Token struct {
	Kind string // 词法单元类型，见下面的常量
	Val  string // 词法单元的值（已做必要解码）
	Raw  string // 源码中的原始文本（用于报错展示）
	Line int    // 所在行号（从 1 开始）
}

// 词法单元类型常量。
const (
	EOF    = "EOF"    // 文件结束
	IDENT  = "IDENT"  // 标识符或关键字（关键字在语法分析阶段按小写文本识别）
	VAR    = "VAR"    // 变量名，Val 不含前导的 $
	INT    = "INT"    // 整数字面量
	FLOAT  = "FLOAT"  // 浮点数字面量
	STRING = "STRING" // 无需插值的字符串字面量（单引号、nowdoc、无反斜杠转义的双引号）
	INTERP = "INTERP" // 含插值或转义的双引号字符串 / heredoc，Val 为引号内的原始文本
	HTML   = "HTML"   // PHP 标签之外的 HTML 文本
	OP     = "OP"     // 运算符与标点符号
)

// isIdentStart 判断字节是否可作为标识符首字符（PHP 规则：字母、下划线、>=0x80 的字节）。
func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

// isIdentPart 判断字节是否可作为标识符后续字符（额外允许数字）。
func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

// isDigit 判断是否为十进制数字。
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// isHexDigit 判断是否为十六进制数字。
func isHexDigit(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// isSpace 判断是否为空白字符。
func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\v' || c == '\f'
}

// multiOps 按长度从长到短排列的多字符运算符。
// 词法分析时按此顺序做最长匹配。
var multiOps = []string{
	"===", "!==", "<=>", "??=", "**=", "<<=", ">>=", "...",
	"->", "?->", "=>", "::", "==", "!=", "<>", "<=", ">=", "&&", "||", "??",
	"++", "--", "+=", "-=", "*=", "/=", ".=", "%=", "&=", "|=", "^=", "**", "<<", ">>",
}

// Lexer 词法分析器。
type Lexer struct {
	src        string
	pos        int
	line       int
	tokens     []Token
	atPHPStart bool // 是否刚刚进入 PHP 模式（用于处理只有一个 <?php 标签的文件）
}

// New 创建一个词法分析器。
func New(src string) *Lexer {
	return &Lexer{src: src, line: 1}
}

// Tokenize 执行词法分析，返回全部 Token（以 EOF 结尾）。
func Tokenize(src string) ([]Token, error) {
	l := New(src)
	if err := l.run(); err != nil {
		return nil, err
	}
	return l.tokens, nil
}

// emit 追加一个词法单元。
func (l *Lexer) emit(kind, val, raw string, line int) {
	l.tokens = append(l.tokens, Token{Kind: kind, Val: val, Raw: raw, Line: line})
}

// run 是词法分析主循环。
func (l *Lexer) run() error {
	// 如果整个源码中没有任何 <? 标签，则按“纯 PHP 代码”处理（方便写脚本与测试）。
	// 注意：<?php 标签是 <? 后跟 php，因此用 <? 即可判断。
	hasTag := strings.Contains(l.src, "<?")
	inPHP := !hasTag
	if inPHP {
		l.pos = 0
	} else {
		// 进入 HTML 模式：扫描第一个 <?php / <?= / <? 之前的 HTML 文本
		// scanHTML 在遇到 PHP 开始标签时会把 pos 推进到标签之后（并可能产生 <?= 对应的 echo）
		if err := l.scanHTML(); err != nil {
			return err
		}
		// 如果文件只有 <?php 标签而没有实际 PHP 代码，pos 会到达末尾
		inPHP = l.pos < len(l.src) || l.atPHPStart
	}
	// 主循环：在 PHP 模式与 HTML 模式之间切换
	for {
		if !inPHP {
			// HTML 模式：scanHTML 会把 pos 推进到下一个 PHP 标签之后或文件末尾
			if l.pos >= len(l.src) && !l.atPHPStart {
				break
			}
			l.atPHPStart = false
			if err := l.scanHTML(); err != nil {
				return err
			}
			inPHP = l.pos < len(l.src) || l.atPHPStart
			if !inPHP {
				break
			}
		}
		// PHP 模式：读取下一个词法单元
		if err := l.skipSpaceAndComments(); err != nil {
			return err
		}
		if l.pos >= len(l.src) {
			break
		}
		// 遇到 ?> 结束 PHP 模式
		if l.peek() == '?' && l.peekAt(1) == '>' {
			line := l.line
			l.pos += 2
			// PHP 规定 ?> 会吞掉紧随其后的一个换行符
			if l.pos < len(l.src) && l.src[l.pos] == '\r' {
				l.pos++
			}
			if l.pos < len(l.src) && l.src[l.pos] == '\n' {
				l.pos++
				l.line++
			}
			// ?> 等价于一个语句结束分号
			l.emit(OP, ";", "?>", line)
			inPHP = false
			continue
		}
		tok, err := l.next()
		if err != nil {
			return err
		}
		l.tokens = append(l.tokens, tok)
	}
	l.emit(EOF, "", "", l.line)
	return nil
}

// peek 返回当前字节，越界返回 0。
func (l *Lexer) peek() byte {
	if l.pos < len(l.src) {
		return l.src[l.pos]
	}
	return 0
}

// peekAt 返回相对当前位置偏移 n 的字节，越界返回 0。
func (l *Lexer) peekAt(n int) byte {
	if l.pos+n < len(l.src) {
		return l.src[l.pos+n]
	}
	return 0
}

// hasPrefix 判断当前位置是否以 s 开头。
func (l *Lexer) hasPrefix(s string) bool {
	return strings.HasPrefix(l.src[l.pos:], s)
}

// scanHTML 在 HTML 模式下扫描原始文本，直到遇到 PHP 开始标签或文件结束。
// 遇到 <?= 时会产生一个 "echo" 标识符，等价于 <?php echo。
func (l *Lexer) scanHTML() error {
	start := l.pos
	startLine := l.line
	for l.pos < len(l.src) {
		if l.peek() == '<' && l.peekAt(1) == '?' {
			// 找到开始标签之前，先输出 HTML 文本
			if l.pos > start {
				l.emit(HTML, l.src[start:l.pos], l.src[start:l.pos], startLine)
			}
			tagLine := l.line
			// 判断标签类型
			rest := l.src[l.pos:]
			switch {
			case strings.HasPrefix(rest, "<?="):
				l.pos += 3
				// <?= 等价于 <?php echo，这里直接产生一个 echo 标识符
				l.emit(IDENT, "echo", "<?=", tagLine)
				l.atPHPStart = true
				return nil
			case len(rest) >= 5 && strings.EqualFold(rest[:5], "<?php"):
				// 要求 <?php 后面是空白或文件结尾
				if len(rest) == 5 || isSpace(rest[5]) {
					l.pos += 5
					// PHP 规定 <?php 后面紧跟的一个换行不产生输出
					if l.pos < len(l.src) && l.src[l.pos] == '\r' {
						l.pos++
					}
					if l.pos < len(l.src) && l.src[l.pos] == '\n' {
						l.pos++
						l.line++
					}
					l.atPHPStart = true
					return nil
				}
			case strings.HasPrefix(rest, "<?"):
				l.pos += 2
				l.atPHPStart = true
				return nil
			}
			// 不是合法的 PHP 标签（例如 <?xml），当作普通 HTML 文本继续扫描
			l.pos += 2
			continue
		}
		if l.peek() == '\n' {
			l.line++
		}
		l.pos++
	}
	// 文件末尾剩余的全部 HTML
	if l.pos > start {
		l.emit(HTML, l.src[start:l.pos], l.src[start:l.pos], startLine)
	}
	return nil
}

// skipSpaceAndComments 跳过空白与注释（//、#、/* */）。
func (l *Lexer) skipSpaceAndComments() error {
	for l.pos < len(l.src) {
		c := l.peek()
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\v' || c == '\f':
			l.pos++
		case c == '\n':
			l.pos++
			l.line++
		case c == '/' && l.peekAt(1) == '/':
			// 单行注释，直到换行或 ?> 结束
			l.pos += 2
			for l.pos < len(l.src) && l.peek() != '\n' {
				if l.peek() == '?' && l.peekAt(1) == '>' {
					break
				}
				l.pos++
			}
		case c == '#':
			// # 注释（包括 PHP 8 的属性 #[...] 暂不支持的写法，这里按注释处理）
			l.pos++
			for l.pos < len(l.src) && l.peek() != '\n' {
				if l.peek() == '?' && l.peekAt(1) == '>' {
					break
				}
				l.pos++
			}
		case c == '/' && l.peekAt(1) == '*':
			// 块注释，注意不能跨越 ?>，这里按普通块注释处理
			startLine := l.line
			l.pos += 2
			for {
				if l.pos >= len(l.src) {
					return fmt.Errorf("第 %d 行：块注释没有闭合", startLine)
				}
				if l.peek() == '*' && l.peekAt(1) == '/' {
					l.pos += 2
					break
				}
				if l.peek() == '\n' {
					l.line++
				}
				l.pos++
			}
		default:
			return nil
		}
	}
	return nil
}

// next 读取当前位置的下一个词法单元。
func (l *Lexer) next() (Token, error) {
	line := l.line
	c := l.peek()
	start := l.pos

	// 变量：$name
	if c == '$' {
		if isIdentStart(l.peekAt(1)) {
			l.pos++
			for l.pos < len(l.src) && isIdentPart(l.peek()) {
				l.pos++
			}
			name := l.src[start+1 : l.pos]
			return Token{Kind: VAR, Val: name, Raw: l.src[start:l.pos], Line: line}, nil
		}
		// 单独的 $：用于变量变量 $$x 或 ${...}
		l.pos++
		return Token{Kind: OP, Val: "$", Raw: "$", Line: line}, nil
	}

	// 标识符 / 关键字
	if isIdentStart(c) {
		l.pos++
		for l.pos < len(l.src) && isIdentPart(l.peek()) {
			l.pos++
		}
		raw := l.src[start:l.pos]
		return Token{Kind: IDENT, Val: raw, Raw: raw, Line: line}, nil
	}

	// 数字
	if isDigit(c) || (c == '.' && isDigit(l.peekAt(1))) {
		return l.lexNumber(line)
	}

	// 单引号字符串
	if c == '\'' {
		return l.lexSingleQuoted(line)
	}

	// 双引号字符串
	if c == '"' {
		return l.lexDoubleQuoted(line)
	}

	// heredoc / nowdoc：<<<
	if c == '<' && l.hasPrefix("<<<") {
		return l.lexHeredoc(line)
	}

	// 多字符运算符（最长匹配）
	for _, op := range multiOps {
		if l.hasPrefix(op) {
			l.pos += len(op)
			return Token{Kind: OP, Val: op, Raw: op, Line: line}, nil
		}
	}

	// 单字符运算符与标点
	if strings.IndexByte("+-*/%.=<>!&|^~?:;,@()[]{}", c) >= 0 {
		l.pos++
		s := string(c)
		return Token{Kind: OP, Val: s, Raw: s, Line: line}, nil
	}

	return Token{}, fmt.Errorf("第 %d 行：无法识别的字符 %q", line, string(c))
}

// lexNumber 读取整数或浮点数（支持 0x、0b、0o、下划线分隔符、科学计数法）。
func (l *Lexer) lexNumber(line int) (Token, error) {
	start := l.pos
	// 十六进制 / 二进制 / 八进制
	if l.peek() == '0' {
		n := l.peekAt(1)
		if n == 'x' || n == 'X' {
			l.pos += 2
			for l.pos < len(l.src) && (isHexDigit(l.peek()) || l.peek() == '_') {
				l.pos++
			}
			raw := l.src[start:l.pos]
			return Token{Kind: INT, Val: strings.ReplaceAll(raw, "_", ""), Raw: raw, Line: line}, nil
		}
		if n == 'b' || n == 'B' {
			l.pos += 2
			for l.pos < len(l.src) && (l.peek() == '0' || l.peek() == '1' || l.peek() == '_') {
				l.pos++
			}
			raw := l.src[start:l.pos]
			return Token{Kind: INT, Val: strings.ReplaceAll(raw, "_", ""), Raw: raw, Line: line}, nil
		}
		if n == 'o' || n == 'O' {
			l.pos += 2
			for l.pos < len(l.src) && ((l.peek() >= '0' && l.peek() <= '7') || l.peek() == '_') {
				l.pos++
			}
			raw := l.src[start:l.pos]
			return Token{Kind: INT, Val: strings.ReplaceAll(raw, "_", ""), Raw: raw, Line: line}, nil
		}
	}
	isFloat := false
	// 整数部分
	for l.pos < len(l.src) && (isDigit(l.peek()) || l.peek() == '_') {
		l.pos++
	}
	// 小数点：注意 "1." 和 ".5" 都算浮点，但 "1..2" 不是
	if l.peek() == '.' && l.peekAt(1) != '.' && !isIdentStart(l.peekAt(1)) {
		isFloat = true
		l.pos++
		for l.pos < len(l.src) && (isDigit(l.peek()) || l.peek() == '_') {
			l.pos++
		}
	}
	// 科学计数法
	if l.peek() == 'e' || l.peek() == 'E' {
		save := l.pos
		l.pos++
		if l.peek() == '+' || l.peek() == '-' {
			l.pos++
		}
		if isDigit(l.peek()) {
			isFloat = true
			for l.pos < len(l.src) && (isDigit(l.peek()) || l.peek() == '_') {
				l.pos++
			}
		} else {
			// 不是指数，回退
			l.pos = save
		}
	}
	raw := l.src[start:l.pos]
	clean := strings.ReplaceAll(raw, "_", "")
	kind := INT
	if isFloat {
		kind = FLOAT
	}
	return Token{Kind: kind, Val: clean, Raw: raw, Line: line}, nil
}

// lexSingleQuoted 读取单引号字符串。单引号内只有 \\ 和 \' 两种转义。
func (l *Lexer) lexSingleQuoted(line int) (Token, error) {
	start := l.pos
	l.pos++ // 跳过开头的 '
	var sb strings.Builder
	for {
		if l.pos >= len(l.src) {
			return Token{}, fmt.Errorf("第 %d 行：单引号字符串没有闭合", line)
		}
		c := l.peek()
		if c == '\\' {
			n := l.peekAt(1)
			if n == '\\' || n == '\'' {
				sb.WriteByte(n)
				l.pos += 2
				continue
			}
			sb.WriteByte('\\')
			l.pos++
			continue
		}
		if c == '\'' {
			l.pos++
			break
		}
		if c == '\n' {
			l.line++
		}
		sb.WriteByte(c)
		l.pos++
	}
	return Token{Kind: STRING, Val: sb.String(), Raw: l.src[start:l.pos], Line: line}, nil
}

// lexDoubleQuoted 读取双引号字符串。
// 若内容不含转义序列也不含 $ 插值，则直接解码为 STRING；
// 否则保留原始内容为 INTERP，交给语法分析阶段进一步拆分为插值表达式。
func (l *Lexer) lexDoubleQuoted(line int) (Token, error) {
	start := l.pos
	l.pos++ // 跳过开头的 "
	contentStart := l.pos
	hasSpecial := false
	for {
		if l.pos >= len(l.src) {
			return Token{}, fmt.Errorf("第 %d 行：双引号字符串没有闭合", line)
		}
		c := l.peek()
		if c == '\\' {
			hasSpecial = true
			// 跳过转义字符（\n 之类），换行计数不涉及
			l.pos += 2
			if l.pos > len(l.src) {
				l.pos = len(l.src)
			}
			continue
		}
		if c == '$' && (isIdentStart(l.peekAt(1)) || l.peekAt(1) == '{') {
			hasSpecial = true
			l.pos++
			continue
		}
		if c == '{' && l.peekAt(1) == '$' {
			// 复杂插值 {$expr}：需要跳过配对的大括号，期间可能有嵌套字符串
			hasSpecial = true
			l.pos += 2
			depth := 1
			for l.pos < len(l.src) && depth > 0 {
				ch := l.peek()
				switch ch {
				case '{':
					depth++
					l.pos++
				case '}':
					depth--
					l.pos++
				case '\'', '"':
					// 跳过嵌套的字符串字面量
					q := ch
					l.pos++
					for l.pos < len(l.src) {
						if l.peek() == '\\' {
							l.pos += 2
							continue
						}
						if l.peek() == q {
							l.pos++
							break
						}
						if l.peek() == '\n' {
							l.line++
						}
						l.pos++
					}
				case '\n':
					l.line++
					l.pos++
				default:
					l.pos++
				}
			}
			continue
		}
		if c == '"' {
			content := l.src[contentStart:l.pos]
			l.pos++ // 跳过结尾的 "
			raw := l.src[start:l.pos]
			if !hasSpecial {
				return Token{Kind: STRING, Val: content, Raw: raw, Line: line}, nil
			}
			return Token{Kind: INTERP, Val: content, Raw: raw, Line: line}, nil
		}
		if c == '\n' {
			l.line++
		}
		l.pos++
	}
}

// lexHeredoc 读取 heredoc（<<<EOT）与 nowdoc（<<<'EOT'）。
// heredoc 内容按 INTERP 处理（支持变量插值与转义），nowdoc 按 STRING 处理（完全字面量）。
func (l *Lexer) lexHeredoc(line int) (Token, error) {
	start := l.pos
	l.pos += 3 // 跳过 <<<
	for l.pos < len(l.src) && (l.peek() == ' ' || l.peek() == '\t') {
		l.pos++
	}
	nowdoc := false
	if l.peek() == '\'' {
		nowdoc = true
		l.pos++
	}
	labelStart := l.pos
	for l.pos < len(l.src) && isIdentPart(l.peek()) {
		l.pos++
	}
	label := l.src[labelStart:l.pos]
	if label == "" {
		return Token{}, fmt.Errorf("第 %d 行：heredoc 缺少结束标记名", line)
	}
	if nowdoc {
		if l.peek() != '\'' {
			return Token{}, fmt.Errorf("第 %d 行：nowdoc 标记没有闭合", line)
		}
		l.pos++
	} else if l.peek() == '"' {
		l.pos++
	}
	// 跳过标记后的空白，要求后面是换行
	for l.pos < len(l.src) && (l.peek() == ' ' || l.peek() == '\t' || l.peek() == '\r') {
		l.pos++
	}
	if l.peek() != '\n' {
		return Token{}, fmt.Errorf("第 %d 行：heredoc 开始标记后必须是换行", line)
	}
	l.pos++
	l.line++
	// 逐行扫描，直到遇到“仅由可选缩进 + label + 可选分号/空白”组成的结束行
	var sb strings.Builder
	for {
		if l.pos >= len(l.src) {
			return Token{}, fmt.Errorf("第 %d 行：heredoc 没有找到结束标记 %s", line, label)
		}
		lineStart := l.pos
		// 读取一整行
		lineEnd := lineStart
		for lineEnd < len(l.src) && l.src[lineEnd] != '\n' {
			lineEnd++
		}
		content := strings.TrimSuffix(l.src[lineStart:lineEnd], "\r")
		trimmed := strings.TrimLeft(content, " \t")
		indent := content[:len(content)-len(trimmed)]
		// 判断是否为结束行
		if strings.HasPrefix(trimmed, label) {
			rest := trimmed[len(label):]
			if rest == "" || rest == ";" || strings.TrimSpace(rest) == "" || (len(rest) > 0 && rest[0] == ';') {
				// 结束行：把结束标记之前的内容输出，结束标记本身留在输入中由后续词法单元处理
				if nowdoc {
					return Token{Kind: STRING, Val: sb.String(), Raw: l.src[start:l.pos], Line: line}, nil
				}
				return Token{Kind: INTERP, Val: sb.String(), Raw: l.src[start:l.pos], Line: line}, nil
			}
		}
		// 普通内容行：PHP 7.3+ 支持结束标记缩进，内容行会去掉相同宽度的缩进
		if indent != "" {
			// 稍后在知道结束标记缩进后再处理；这里先简单去掉行首空白中不超过结束标记缩进的部分
			content = strings.TrimPrefix(content, indent)
		}
		sb.WriteString(content)
		sb.WriteByte('\n')
		l.pos = lineEnd
		if l.pos < len(l.src) && l.src[l.pos] == '\n' {
			l.pos++
			l.line++
		}
	}
}

// DecodeEscape 解码双引号字符串中的转义序列（供语法分析阶段处理 INTERP 内容时使用）。
// 输入是反斜杠后紧跟的字符 c 及其后续字节；返回解码后的字符串以及消耗的字节数。
func DecodeEscape(s string, i int) (string, int) {
	// s[i] 是反斜杠后的第一个字符
	if i >= len(s) {
		return "\\", 0
	}
	c := s[i]
	switch c {
	case 'n':
		return "\n", 1
	case 't':
		return "\t", 1
	case 'r':
		return "\r", 1
	case 'v':
		return "\v", 1
	case 'e':
		return "\x1b", 1
	case 'f':
		return "\f", 1
	case '\\':
		return "\\", 1
	case '$':
		return "$", 1
	case '"':
		return "\"", 1
	case 'x':
		// \xHH：1~2 位十六进制
		j := i + 1
		hex := ""
		for j < len(s) && len(hex) < 2 && isHexDigit(s[j]) {
			hex += string(s[j])
			j++
		}
		if hex == "" {
			return "\\x", 1
		}
		var v int
		fmt.Sscanf(hex, "%x", &v)
		return string([]byte{byte(v)}), j - i
	case 'u':
		// \u{XXXX}：Unicode 码点
		if i+1 < len(s) && s[i+1] == '{' {
			end := strings.IndexByte(s[i+2:], '}')
			if end >= 0 {
				hex := s[i+2 : i+2+end]
				var v rune
				if _, err := fmt.Sscanf(hex, "%x", &v); err == nil {
					buf := make([]byte, 4)
					n := utf8.EncodeRune(buf, v)
					return string(buf[:n]), i + 2 + end + 1 - i
				}
			}
		}
		return "\\u", 1
	default:
		// 八进制 \0-\377（1~3 位）
		if c >= '0' && c <= '7' {
			j := i
			oct := ""
			for j < len(s) && len(oct) < 3 && s[j] >= '0' && s[j] <= '7' {
				oct += string(s[j])
				j++
			}
			var v int
			fmt.Sscanf(oct, "%o", &v)
			return string([]byte{byte(v & 0xFF)}), j - i
		}
		// 其余情况保持反斜杠原样
		return "\\" + string(c), 1
	}
}
