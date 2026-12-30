package vm

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"

	_ "github.com/go-sql-driver/mysql"
	_ "modernc.org/sqlite"

	"phpc/value"
)

// 本文件实现内置类 PDO / PDOStatement：
//   - 底层使用 Go 的 database/sql，支持 mysql:// 和 sqlite://
//   - 支持 PDO::query / exec / prepare / beginTransaction / commit / rollBack /
//     lastInsertId / quote / setAttribute / getAttribute
//   - PDOStatement 支持 execute($params) / fetch($mode) / fetchAll($mode) /
//     fetchColumn($n) / rowCount() / closeCursor() / bindValue()
//   - 预处理语句支持位置参数 ? 与命名参数 :name（命名参数会翻译成 ?）
//   - 错误默认抛 PDOException（与 PHP 的 ERRMODE_EXCEPTION 一致）

// pdoState 是 PDO 对象的内部状态。
type pdoState struct {
	mu        sync.Mutex
	db        *sql.DB
	tx        *sql.Tx // 当前事务（beginTransaction 后非 nil）
	driver    string  // "mysql" | "sqlite"
	dsn       string
	username  string
	password  string
	errMode   int64 // 0=ERRMODE_SILENT 1=WARNING 2=EXCEPTION
	fetchMode int64 // 默认 FETCH_BOTH
	inTx      bool
	lastInsert int64      // 最近一次 INSERT 生成的自增 ID（来自 sql.Result.LastInsertId）
	openRows  []*sql.Rows // 仍打开的结果集（下一次查询前关闭，防单连接 sqlite 死锁）
}

// closeStaleRows 关闭之前未读完的结果集。sqlite 限制单连接（SetMaxOpenConns(1)），
// 若上一次 fetch 只读了一行就放着，rows 仍占用唯一连接，此时再 Query 会永久阻塞。
// 因此在发起新的查询/执行前，先把旧的 rows 关掉（与 PHP PDO 的 use-after-close 行为近似：
// 之前的 PDOStatement 被 fetch 到一半后再执行新查询会得到空结果/错误，这里直接让其失效）。
func (s *pdoState) closeStaleRows() {
	for _, r := range s.openRows {
		_ = r.Close()
	}
	s.openRows = nil
}

// addOpenRows 记录一个尚未读完的结果集。
func (s *pdoState) addOpenRows(r *sql.Rows) {
	if r == nil {
		return
	}
	s.openRows = append(s.openRows, r)
}

// removeOpenRows 移除已关闭的结果集。
func (s *pdoState) removeOpenRows(r *sql.Rows) {
	for i, x := range s.openRows {
		if x == r {
			s.openRows = append(s.openRows[:i], s.openRows[i+1:]...)
			return
		}
	}
}

// pdoStmtState 是 PDOStatement 对象的内部状态。
type pdoStmtState struct {
	pdo        *pdoState
	query      string // 已翻译为 ? 占位的 SQL（命名参数已转换）
	args       []any  // 位置参数（bindValue 按下标 1..n 绑定）
	named      []string // 命名参数按 SQL 中出现顺序的名字列表
	namedValues map[string]any // 命名参数的值
	rows       *sql.Rows
	cols       []string
	rowCount   int64
	fetched    bool
	closed     bool
	// 缓冲模式（SQLite 用）：结果集一次性读完并关闭 rows，避免长时间占用唯一连接
	buffered bool
	bufRows  [][]any
	bufPos   int
}

// bufferResult 把 sqlite 查询结果全部读入内存并关闭 rows。
func (ss *pdoStmtState) bufferResult() error {
	if ss.rows == nil {
		return nil
	}
	cols, err := ss.rows.Columns()
	if err != nil {
		return err
	}
	ss.cols = cols
	rows := make([][]any, 0)
	for ss.rows.Next() {
		vals, err := scanRow(ss.rows)
		if err != nil {
			_ = ss.rows.Close()
			ss.rows = nil
			return err
		}
		rows = append(rows, vals)
	}
	_ = ss.rows.Close()
	ss.rows = nil
	ss.bufRows = rows
	ss.bufPos = 0
	ss.buffered = true
	return nil
}

// nextRow 读取下一行（缓冲模式或流式模式）。返回 nil 表示读完。
func (ss *pdoStmtState) nextRow() ([]any, bool, error) {
	if ss.buffered {
		if ss.bufPos >= len(ss.bufRows) {
			return nil, false, nil
		}
		row := ss.bufRows[ss.bufPos]
		ss.bufPos++
		return row, true, nil
	}
	if ss.rows == nil {
		return nil, false, nil
	}
	if !ss.rows.Next() {
		return nil, false, nil
	}
	vals, err := scanRow(ss.rows)
	if err != nil {
		return nil, false, err
	}
	return vals, true, nil
}

// setNamed 设置命名参数的值。
func (ss *pdoStmtState) setNamed(name string, val any) {
	if ss.namedValues == nil {
		ss.namedValues = make(map[string]any)
	}
	ss.namedValues[strings.TrimPrefix(name, ":")] = val
}

// setPos 设置位置参数（0 起始下标）的值。
func (ss *pdoStmtState) setPos(idx int, val any) {
	if idx < 0 {
		return
	}
	for len(ss.args) <= idx {
		ss.args = append(ss.args, nil)
	}
	ss.args[idx] = val
}

// PDO 相关常量（与 PHP 的数值保持一致）。
var pdoConsts = map[string]any{
	"PDO::FETCH_ASSOC":   int64(2),
	"PDO::FETCH_NUM":     int64(3),
	"PDO::FETCH_BOTH":    int64(4),
	"PDO::FETCH_OBJ":     int64(5),
	"PDO::FETCH_COLUMN":  int64(7),
	"PDO::FETCH_CLASS":   int64(8),
	"PDO::FETCH_KEY_PAIR": int64(12),
	"PDO::ATTR_ERRMODE":  int64(3),
	"PDO::ERRMODE_SILENT":  int64(0),
	"PDO::ERRMODE_WARNING": int64(1),
	"PDO::ERRMODE_EXCEPTION": int64(2),
	"PDO::ATTR_DEFAULT_FETCH_MODE": int64(19),
	"PDO::ATTR_EMULATE_PREPARES":   int64(20),
	"PDO::ATTR_STRINGIFY_FETCHES":  int64(17),
	"PDO::ATTR_TIMEOUT":            int64(2),
	"PDO::ATTR_PERSISTENT":         int64(12),
	"PDO::PARAM_STR":   int64(2),
	"PDO::PARAM_INT":   int64(1),
	"PDO::PARAM_BOOL":  int64(5),
	"PDO::PARAM_NULL":  int64(0),
	"PDO::PARAM_LOB":   int64(3),
}

// mysqlDSN 把 PHP 风格的 mysql DSN 转成 go-sql-driver 的 DSN。
// 输入：mysql:host=127.0.0.1;port=3306;dbname=test;charset=utf8mb4;unix_socket=/tmp/mysql.sock
// 输出：user:pass@tcp(127.0.0.1:3306)/test?charset=utf8mb4
func mysqlDSN(phpDSN, user, pass string) (string, error) {
	body := strings.TrimPrefix(phpDSN, "mysql:")
	host, port, dbname, charset, socket := "127.0.0.1", "3306", "", "", ""
	for _, part := range strings.Split(body, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		switch key {
		case "host":
			host = val
		case "port":
			port = val
		case "dbname":
			dbname = val
		case "charset":
			charset = val
		case "unix_socket":
			socket = val
		}
	}
	params := []string{"parseTime=false"}
	if charset != "" {
		params = append(params, "charset="+charset)
	}
	network := "tcp(" + host + ":" + port + ")"
	if socket != "" {
		network = "unix(" + socket + ")"
	}
	return fmt.Sprintf("%s:%s@%s/%s?%s", user, pass, network, dbname, strings.Join(params, "&")), nil
}

// sqliteDSN 规范化 PHP 风格的 sqlite DSN：sqlite:test.db / sqlite::memory: / sqlite:/abs/path.db
func sqliteDSN(phpDSN string) string {
	rest := strings.TrimPrefix(phpDSN, "sqlite:")
	if rest == "" || rest == ":memory:" || strings.EqualFold(rest, ":memory:") {
		return ":memory:"
	}
	return rest
}

// translateNamedParams 把 :name 命名占位符翻译为 ? 位置占位符，同时返回按位置排列的参数名。
// 注意：跳过字符串字面量与注释中的冒号。
func translateNamedParams(q string) (string, []string) {
	var sb strings.Builder
	var names []string
	inSingle, inDouble := false, false
	for i := 0; i < len(q); i++ {
		c := q[i]
		if inSingle {
			sb.WriteByte(c)
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			sb.WriteByte(c)
			if c == '"' {
				inDouble = false
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
			sb.WriteByte(c)
		case '"':
			inDouble = true
			sb.WriteByte(c)
		case ':':
			// 识别 :name（字母/数字/下划线）
			j := i + 1
			for j < len(q) && (isIdentPart(q[j])) {
				j++
			}
			if j > i+1 && !(j < len(q) && q[j] == ':') {
				names = append(names, q[i+1:j])
				sb.WriteByte('?')
				i = j - 1
				continue
			}
			sb.WriteByte(c)
		default:
			sb.WriteByte(c)
		}
	}
	return sb.String(), names
}

// closeQuietly 关闭 PDO 的数据库连接（忽略错误）。用于 close() 与 GC finalizer。
func (s *pdoState) closeQuietly() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeStaleRows()
	if s.tx != nil {
		_ = s.tx.Rollback()
		s.tx = nil
	}
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
	}
}

// pdoArg 把 PHP 内部值归一化为 database/sql 能接受的 Go 基础类型：
//   - Cell 解包
//   - *concatenationResult（延迟字符串拼接）物化为 string
//   - int / float64 / bool / nil / string 原样
//   - 其他类型转成字符串
func pdoArg(v any) any {
	v = deref(v)
	switch x := v.(type) {
	case *concatenationResult:
		return x.String()
	case nil, string, int64, float64, bool, []byte:
		return x
	case int:
		return int64(x)
	case int32:
		return int64(x)
	case uint64:
		return int64(x)
	case float32:
		return float64(x)
	}
	return ToString(v)
}

	// pdoArgKeep 与 pdoArg 相同，但保留 *value.Array（供 PDO::query / execute 的命名参数数组使用）。
func pdoArgKeep(v any) any {
	v = deref(v)
	if arr, ok := v.(*value.Array); ok {
		return arr
	}
	return pdoArg(v)
}

// pdoConvertValue 把驱动返回的列值转成 PHP 值。
//   - []byte → string（MySQL 驱动默认返回 []byte）
//   - int64 / float64 / nil / bool 原样
func pdoConvertValue(v any) any {
	switch x := v.(type) {
	case []byte:
		return string(x)
	case int64:
		return x
	case float64:
		return x
	case bool:
		return x
	case nil:
		return nil
	case string:
		return x
	case int32:
		return int64(x)
	case uint64:
		return int64(x)
	}
	return fmt.Sprintf("%v", v)
}

// pdoRowToArray 按 fetch mode 组装一行。
//   - FETCH_ASSOC(2): 只关联键
//   - FETCH_NUM(3): 只数字下标
//   - FETCH_BOTH(4, 默认): 两者都有
//   - FETCH_OBJ(5): stdClass 对象
func (vm *VM) pdoRowToArray(cols []string, vals []any, mode int64) any {
	switch mode {
	case 5: // FETCH_OBJ
		obj := &Object{Class: &Class{Name: "stdClass", Methods: map[string]*Method{}}, Props: make(map[string]*Cell), vm: vm}
		for i, c := range cols {
			obj.Props[c] = &Cell{Val: vals[i]}
		}
		return obj
	case 2: // FETCH_ASSOC
		arr := value.NewArray()
		for i, c := range cols {
			arr.Set(c, vals[i])
		}
		return arr
	case 3: // FETCH_NUM
		arr := value.NewArray()
		for i := range cols {
			arr.Append(vals[i])
		}
		return arr
	default: // FETCH_BOTH
		arr := value.NewArray()
		for i, c := range cols {
			arr.Set(c, vals[i])
			arr.Set(int64(i), vals[i])
		}
		return arr
	}
}

// rowToPHPValues 扫描一行到 []any。
func scanRow(rows *sql.Rows) ([]any, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	raw := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range raw {
		ptrs[i] = &raw[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	for i := range raw {
		raw[i] = pdoConvertValue(raw[i])
	}
	return raw, nil
}

// pdoErr 根据 error mode 返回错误（默认抛 PDOException）。
func (s *pdoState) err(vm *VM, msg string) error {
	if s.errMode != 0 {
		return vm.throwNew("PDOException", msg)
	}
	return nil
}

// registerPDOClasses 注册内置类 PDO 与 PDOStatement。
func (vm *VM) registerPDOClasses() {
	// ---------- PDO ----------
	pdo := &Class{Name: "PDO", Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, Builtin: true}
	for k, v := range pdoConsts {
		if strings.HasPrefix(k, "PDO::") {
			pdo.Consts[strings.TrimPrefix(k, "PDO::")] = v
		}
	}

	// __construct(string $dsn, ?string $username = null, ?string $password = null, array $options = [])
	pdo.Methods["__construct"] = &Method{Name: "__construct", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if len(args) == 0 {
			return nil, vm.throwNew("ArgumentCountError", "PDO::__construct() expects at least 1 argument")
		}
		dsn := argStr(args, 0)
		user := argStr(args, 1)
		pass := argStr(args, 2)
		low := strings.ToLower(dsn)
		st := &pdoState{dsn: dsn, username: user, password: pass, errMode: 2, fetchMode: 4}
		var goDSN string
		switch {
		case strings.HasPrefix(low, "mysql:"):
			st.driver = "mysql"
			goDSN, _ = mysqlDSN(dsn, user, pass)
		case strings.HasPrefix(low, "sqlite:"):
			st.driver = "sqlite"
			goDSN = sqliteDSN(dsn)
		default:
			return nil, vm.throwNew("PDOException", "PDO: unsupported DSN driver \""+dsn+"\" (supported: mysql:, sqlite:)")
		}
		// 处理 options
		if len(args) > 3 {
			if opts, ok := deref(args[3]).(*value.Array); ok {
				for _, k := range opts.Keys() {
					v, _ := opts.Get(k)
					ki := int(ToInt(deref(k)))
					vi := ToInt(deref(v))
					switch ki {
					case 3: // ATTR_ERRMODE
						st.errMode = vi
					case 19: // ATTR_DEFAULT_FETCH_MODE
						st.fetchMode = vi
					}
				}
			}
		}
		db, err := sql.Open(st.driver, goDSN)
		if err != nil {
			return nil, vm.throwNew("PDOException", "PDO: "+err.Error())
		}
		// 关键：SQLite 限制为单个连接。sqlite 的 :memory: 库是“每个连接一个独立数据库”，
		// 且事务内 exec/query 必须走同一个连接，否则会 SQLITE_BUSY 或看不到内存表。
		// MySQL 允许连接池（事务使用专用连接 st.tx）。
		if st.driver == "sqlite" {
			db.SetMaxOpenConns(1)
		}
		// 验证连接（mysql 用 ping；sqlite 打开即可）
		if st.driver == "mysql" {
			if err := db.Ping(); err != nil {
				_ = db.Close()
				return nil, vm.throwNew("PDOException", "PDO: "+err.Error())
			}
		}
		st.db = db
		this.Native = st
		// 垃圾回收时兜底关闭连接，避免长时间运行的 HTTP 服务中 PDO 对象被丢弃后连接泄漏
		runtime.SetFinalizer(st, func(s *pdoState) { s.closeQuietly() })
		return nil, nil
	}}

	// query(string $sql, ...$params): PDOStatement|false
	pdo.Methods["query"] = &Method{Name: "query", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*pdoState)
		if !ok || st.db == nil {
			return nil, vm.throwNew("PDOException", "PDO: not connected")
		}
		q := argStr(args, 0)
		// 参数（位置或命名）
		var nameless []any
		for i := 1; i < len(args); i++ {
			nameless = append(nameless, pdoArgKeep(args[i]))
		}
		if len(nameless) > 0 {
			return vm.pdoExecuteQuery(st, q, nameless, st.fetchMode)
		}
		return vm.pdoExecuteQuery(st, q, nil, st.fetchMode)
	}}

	// exec(string $sql): int|false
	pdo.Methods["exec"] = &Method{Name: "exec", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*pdoState)
		if !ok || st.db == nil {
			return nil, vm.throwNew("PDOException", "PDO: not connected")
		}
		q := argStr(args, 0)
		st.mu.Lock()
		saved := vm.saveFrame()
		st.closeStaleRows() // 单连接：先释放未读完的结果集
		var res sql.Result
		var err error
		if st.tx != nil {
			// 事务进行中：必须走同一个事务连接（否则 sql.DB 可能拿到别的连接，SQLite 会 SQLITE_BUSY）
			res, err = st.tx.Exec(q)
		} else {
			res, err = st.db.Exec(q)
		}
		vm.restoreFrame(saved)
		st.mu.Unlock()
		if err != nil {
			return nil, vm.throwNew("PDOException", "PDO::exec(): "+err.Error())
		}
		n, _ := res.RowsAffected()
		if id, err2 := res.LastInsertId(); err2 == nil && id > 0 {
			st.lastInsert = id
		}
		return n, nil
	}}

	// prepare(string $sql, array $options = []): PDOStatement
	pdo.Methods["prepare"] = &Method{Name: "prepare", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*pdoState)
		if !ok || st.db == nil {
			return nil, vm.throwNew("PDOException", "PDO: not connected")
		}
		q := argStr(args, 0)
		translated, names := translateNamedParams(q)
		stmtObj := vm.newObjectRaw(vm.findClass("PDOStatement"))
		ss := &pdoStmtState{pdo: st, query: translated}
		ss.named = names
		// 初始参数槽（位置参数按 ? 计数）
		ss.args = make([]any, strings.Count(translated, "?"))
		stmtObj.Native = ss
		return stmtObj, nil
	}}

	// beginTransaction(): bool
	pdo.Methods["begintransaction"] = &Method{Name: "beginTransaction", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*pdoState)
		if !ok || st.db == nil {
			return false, nil
		}
		tx, err := st.db.Begin()
		if err != nil {
			return nil, vm.throwNew("PDOException", "PDO::beginTransaction(): "+err.Error())
		}
		st.tx = tx
		st.inTx = true
		return true, nil
	}}
	// commit(): bool
	pdo.Methods["commit"] = &Method{Name: "commit", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*pdoState)
		if !ok || st.tx == nil {
			return nil, vm.throwNew("PDOException", "PDO::commit(): no active transaction")
		}
		err := st.tx.Commit()
		st.tx = nil
		st.inTx = false
		if err != nil {
			return nil, vm.throwNew("PDOException", "PDO::commit(): "+err.Error())
		}
		return true, nil
	}}
	// rollBack(): bool
	pdo.Methods["rollback"] = &Method{Name: "rollBack", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*pdoState)
		if !ok || st.tx == nil {
			return nil, vm.throwNew("PDOException", "PDO::rollBack(): no active transaction")
		}
		err := st.tx.Rollback()
		st.tx = nil
		st.inTx = false
		if err != nil {
			return nil, vm.throwNew("PDOException", "PDO::rollBack(): "+err.Error())
		}
		return true, nil
	}}
	// lastInsertId(?string $name = null): string
	pdo.Methods["lastinsertid"] = &Method{Name: "lastInsertId", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*pdoState)
		if !ok || st.db == nil {
			return "0", nil
		}
		// 直接使用 Exec 结果记录的 LastInsertId；若从未执行过 Insert 再回退到查询函数。
		if st.lastInsert > 0 {
			return strconv.FormatInt(st.lastInsert, 10), nil
		}
		var id int64
		var err error
		if st.driver == "mysql" {
			err = st.db.QueryRow("SELECT LAST_INSERT_ID()").Scan(&id)
		} else {
			err = st.db.QueryRow("SELECT last_insert_rowid()").Scan(&id)
		}
		if err != nil {
			return "0", nil
		}
		return strconv.FormatInt(id, 10), nil
	}}
	// close(): void —— 关闭数据库连接（可选；PHP 中连接通常在脚本结束时自动关闭）
	pdo.Methods["close"] = &Method{Name: "close", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*pdoState)
		if !ok || st.db == nil {
			return nil, nil
		}
		st.closeQuietly()
		// 已主动关闭：清掉 finalizer 防止重复关闭
		runtime.SetFinalizer(st, nil)
		return nil, nil
	}}

	// quote(string $string, int $type = PDO::PARAM_STR): string
	pdo.Methods["quote"] = &Method{Name: "quote", Native: func(vm *VM, this *Object, args []any) (any, error) {
		s := argStr(args, 0)
		st, _ := this.Native.(*pdoState)
		if st != nil && st.driver == "sqlite" {
			// SQLite 标准转义：单引号写成两个单引号（不识别反斜杠转义）
			return "'" + strings.ReplaceAll(s, "'", "''") + "'", nil
		}
		// MySQL 单引号转义：反斜杠 + 单引号
		escaped := strings.ReplaceAll(s, "\\", "\\\\")
		escaped = strings.ReplaceAll(escaped, "'", "\\'")
		return "'" + escaped + "'", nil
	}}
	// setAttribute(int $attr, mixed $value): bool
	pdo.Methods["setattribute"] = &Method{Name: "setAttribute", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*pdoState)
		if !ok {
			return false, nil
		}
		attr := ToInt(deref(argAt(args, 0)))
		v := ToInt(deref(argAt(args, 1)))
		switch attr {
		case 3: // ATTR_ERRMODE
			st.errMode = v
		case 19: // ATTR_DEFAULT_FETCH_MODE
			st.fetchMode = v
		}
		return true, nil
	}}
	// getAttribute(int $attr): mixed
	pdo.Methods["getattribute"] = &Method{Name: "getAttribute", Native: func(vm *VM, this *Object, args []any) (any, error) {
		st, ok := this.Native.(*pdoState)
		if !ok {
			return nil, nil
		}
		attr := ToInt(deref(argAt(args, 0)))
		switch attr {
		case 3:
			return st.errMode, nil
		case 19:
			return st.fetchMode, nil
		}
		return nil, nil
	}}

	vm.classes["pdo"] = pdo
	vm.classOrder = append(vm.classOrder, pdo)

	// ---------- PDOStatement ----------
	stmt := &Class{Name: "PDOStatement", Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, Builtin: true}
	for k, v := range pdoConsts {
		if strings.HasPrefix(k, "PDO::") {
			stmt.Consts[strings.TrimPrefix(k, "PDO::")] = v
		}
	}

	// bindValue(int|string $param, mixed $value, int $type = PDO::PARAM_STR): bool
	stmt.Methods["bindvalue"] = &Method{Name: "bindValue", Native: func(vm *VM, this *Object, args []any) (any, error) {
		ss, ok := this.Native.(*pdoStmtState)
		if !ok {
			return false, nil
		}
		param := deref(argAt(args, 0))
		val := pdoArg(argAt(args, 1))
		if s, isStr := param.(string); isStr {
			// 命名参数 :name
			ss.setNamed(s, val)
			return true, nil
		}
		idx := int(ToInt(param)) - 1
		if idx >= 0 {
			ss.setPos(idx, val)
		}
		return true, nil
	}}
	// bindParam(int|string $param, mixed &$var, int $type = PDO::PARAM_STR): bool
	// 注意：原生方法拿不到 PHP 变量的引用单元，按当前值绑定（与 bindValue 等价）。
	stmt.Methods["bindparam"] = stmt.Methods["bindvalue"]

	// execute(array $params = []): bool
	stmt.Methods["execute"] = &Method{Name: "execute", Native: func(vm *VM, this *Object, args []any) (any, error) {
		ss, ok := this.Native.(*pdoStmtState)
		if !ok || ss.pdo == nil || ss.pdo.db == nil {
			return false, nil
		}
		// 参数组装：
		//   - 命名参数（SQL 含 :name）：从 namedValues 按出现顺序取值
		//   - 位置参数：优先用 execute($params) 数组，否则用 bindValue 绑定的 args
		var params []any
		if len(ss.named) > 0 {
			if ss.namedValues == nil {
				ss.namedValues = map[string]any{}
			}
			// execute 传入的命名数组也合并进来（键可带或不带冒号前缀）
			if len(args) > 0 {
				if arr, ok := deref(args[0]).(*value.Array); ok {
					for _, n := range ss.named {
						if v, ok := arr.Get(n); ok {
							ss.namedValues[n] = pdoArg(v)
						} else if v, ok := arr.Get(":" + n); ok {
							ss.namedValues[n] = pdoArg(v)
						}
					}
				}
			}
			params = make([]any, len(ss.named))
			for i, n := range ss.named {
				params[i] = pdoArg(ss.namedValues[n])
			}
		} else if len(args) > 0 {
			if arr, ok := deref(args[0]).(*value.Array); ok {
				params = make([]any, 0, arr.Len())
				for _, k := range arr.Keys() {
					v, _ := arr.Get(k)
					params = append(params, pdoArg(v))
				}
			}
		} else {
			params = make([]any, 0, len(ss.args))
			for _, v := range ss.args {
				params = append(params, pdoArg(v))
			}
		}
		// 重新执行前关闭上一次未读完的结果集（避免 SQLite 持锁 / 连接泄露）
		if ss.rows != nil {
			ss.pdo.mu.Lock()
			ss.pdo.removeOpenRows(ss.rows)
			ss.pdo.mu.Unlock()
			_ = ss.rows.Close()
			ss.rows = nil
		}
		var rows *sql.Rows
		var err error
		var result sql.Result
		st := ss.pdo
		st.mu.Lock()
		saved := vm.saveFrame()
		trimmed := strings.TrimSpace(strings.ToUpper(ss.query))
		isSelect := strings.HasPrefix(trimmed, "SELECT") || strings.HasPrefix(trimmed, "SHOW") ||
			strings.HasPrefix(trimmed, "PRAGMA") || strings.HasPrefix(trimmed, "EXPLAIN") ||
			strings.HasPrefix(trimmed, "WITH") || strings.HasPrefix(trimmed, "DESCRIBE")
		if isSelect {
			if st.tx != nil {
				rows, err = st.tx.Query(ss.query, params...)
			} else {
				st.closeStaleRows()
				rows, err = st.db.Query(ss.query, params...)
			}
		} else {
			if st.tx != nil {
				result, err = st.tx.Exec(ss.query, params...)
			} else {
				st.closeStaleRows()
				result, err = st.db.Exec(ss.query, params...)
			}
		}
		if rows != nil {
			st.addOpenRows(rows)
		}
		vm.restoreFrame(saved)
		st.mu.Unlock()
		if err != nil {
			return nil, vm.throwNew("PDOException", "PDOStatement::execute(): "+err.Error())
		}
		ss.rows = nil
		ss.cols = nil
		ss.rowCount = 0
		ss.fetched = false
		ss.closed = false
		ss.buffered = false
		ss.bufRows = nil
		ss.bufPos = 0
		if rows != nil {
			ss.rows = rows
			// 统一缓冲结果集：立即读完并关闭 rows，避免未读完的结果集占用连接
			// （sqlite 单连接会直接死锁；mysql 也会让后续 beginTransaction 拿不到连接）
			st.mu.Lock()
			st.removeOpenRows(rows)
			st.mu.Unlock()
			if err := ss.bufferResult(); err != nil {
				return nil, vm.throwNew("PDOException", "PDOStatement::execute(): "+err.Error())
			}
		} else if result != nil {
			n, _ := result.RowsAffected()
			ss.rowCount = n
			if id, err2 := result.LastInsertId(); err2 == nil && id > 0 {
				st.lastInsert = id
			}
		}
		return true, nil
	}}

	// fetch(int $mode = PDO::FETCH_BOTH): mixed|false
	stmt.Methods["fetch"] = &Method{Name: "fetch", Native: func(vm *VM, this *Object, args []any) (any, error) {
		ss, ok := this.Native.(*pdoStmtState)
		if !ok || (ss.rows == nil && !ss.buffered) {
			return false, nil
		}
		mode := ss.pdo.fetchMode
		if len(args) > 0 {
			mode = ToInt(deref(args[0]))
		}
		vals, ok2, err := ss.nextRow()
		if err != nil {
			return nil, vm.throwNew("PDOException", "PDOStatement::fetch(): "+err.Error())
		}
		if !ok2 {
			return false, nil
		}
		return vm.pdoRowToArray(ss.cols, vals, mode), nil
	}}

	// fetchAll(int $mode = PDO::FETCH_BOTH): array
	stmt.Methods["fetchall"] = &Method{Name: "fetchAll", Native: func(vm *VM, this *Object, args []any) (any, error) {
		res := value.NewArray()
		ss, ok := this.Native.(*pdoStmtState)
		if !ok || (ss.rows == nil && !ss.buffered) {
			return res, nil
		}
		mode := ss.pdo.fetchMode
		if len(args) > 0 {
			mode = ToInt(deref(args[0]))
		}
		for {
			vals, ok2, err := ss.nextRow()
			if err != nil {
				return nil, vm.throwNew("PDOException", "PDOStatement::fetchAll(): "+err.Error())
			}
			if !ok2 {
				break
			}
			row := vm.pdoRowToArray(ss.cols, vals, mode)
			res.Append(row)
		}
		ss.buffered = false
		ss.bufRows = nil
		ss.bufPos = 0
		if ss.rows != nil {
			ss.pdo.mu.Lock()
			ss.pdo.removeOpenRows(ss.rows)
			ss.pdo.mu.Unlock()
			_ = ss.rows.Close()
			ss.rows = nil
		}
		return res, nil
	}}

	// fetchColumn(int $column = 0): mixed|false
	stmt.Methods["fetchcolumn"] = &Method{Name: "fetchColumn", Native: func(vm *VM, this *Object, args []any) (any, error) {
		ss, ok := this.Native.(*pdoStmtState)
		if !ok || (ss.rows == nil && !ss.buffered) {
			return false, nil
		}
		col := int(ToInt(deref(argAt(args, 0))))
		vals, ok2, err := ss.nextRow()
		if err != nil {
			return nil, vm.throwNew("PDOException", "PDOStatement::fetchColumn(): "+err.Error())
		}
		if !ok2 {
			return false, nil
		}
		if col < 0 || col >= len(vals) {
			return false, nil
		}
		return vals[col], nil
	}}

	// rowCount(): int
	stmt.Methods["rowcount"] = &Method{Name: "rowCount", Native: func(vm *VM, this *Object, args []any) (any, error) {
		ss, ok := this.Native.(*pdoStmtState)
		if !ok {
			return int64(0), nil
		}
		return ss.rowCount, nil
	}}
	// columnCount(): int
	stmt.Methods["columncount"] = &Method{Name: "columnCount", Native: func(vm *VM, this *Object, args []any) (any, error) {
		ss, ok := this.Native.(*pdoStmtState)
		if !ok {
			return int64(0), nil
		}
		return int64(len(ss.cols)), nil
	}}
	// closeCursor(): bool
	stmt.Methods["closecursor"] = &Method{Name: "closeCursor", Native: func(vm *VM, this *Object, args []any) (any, error) {
		ss, ok := this.Native.(*pdoStmtState)
		if !ok {
			return true, nil
		}
		if ss.rows != nil {
			ss.pdo.mu.Lock()
			ss.pdo.removeOpenRows(ss.rows)
			ss.pdo.mu.Unlock()
			ss.rows.Close()
			ss.rows = nil
		}
		ss.buffered = false
		ss.bufRows = nil
		ss.bufPos = 0
		return true, nil
	}}
	// debugDumpParams(): void（占位）
	stmt.Methods["fetchallkeypair"] = &Method{Name: "fetchAllKeyPair", Native: func(vm *VM, this *Object, args []any) (any, error) {
		res := value.NewArray()
		ss, ok := this.Native.(*pdoStmtState)
		if !ok || ss.rows == nil {
			return res, nil
		}
		st := ss.pdo
		st.mu.Lock()
		saved := vm.saveFrame()
		for ss.rows.Next() {
			vals, err := scanRow(ss.rows)
			if err != nil {
				break
			}
			if len(vals) >= 2 {
				res.Set(NormalizeArrayKey(vals[0]), vals[1])
			}
		}
		vm.restoreFrame(saved)
		st.mu.Unlock()
		return res, nil
	}}
	// execute() 的别名：通过 PDOStatement 执行（query 时内部用到的辅助）
	stmt.Methods["__construct"] = &Method{Name: "__construct", Native: func(vm *VM, this *Object, args []any) (any, error) {
		// PDOStatement 由 PDO::prepare 内部创建，不直接实例化
		return nil, nil
	}}

	vm.classes["pdostatement"] = stmt
	vm.classOrder = append(vm.classOrder, stmt)
}

// pdoExecuteQuery 直接执行查询（PDO::query），返回填充好的 PDOStatement 对象。
func (vm *VM) pdoExecuteQuery(st *pdoState, q string, params []any, fetchMode int64) (any, error) {
	// 支持命名参数：如果有 :name 且传入了关联数组/多个参数，需要翻译
	var translated string
	var names []string
	if hasNamedParams(q) && len(params) == 1 {
		if arr, ok := params[0].(*value.Array); ok {
			translated, names = translateNamedParams(q)
			pos := make([]any, len(names))
			for i, n := range names {
				if v, ok := arr.Get(n); ok {
					pos[i] = pdoArg(v)
				} else if v, ok := arr.Get(":" + n); ok {
					pos[i] = pdoArg(v)
				}
			}
			params = pos
			q = translated
		}
	}
	// 位置参数也统一归一化
	for i := range params {
		params[i] = pdoArg(params[i])
	}
	st.mu.Lock()
	saved := vm.saveFrame()
	var rows *sql.Rows
	var err error
	if st.tx != nil {
		rows, err = st.tx.Query(q, params...)
	} else {
		st.closeStaleRows()
		rows, err = st.db.Query(q, params...)
	}
	vm.restoreFrame(saved)
	st.mu.Unlock()
	if err != nil {
		return nil, vm.throwNew("PDOException", "PDO::query(): "+err.Error())
	}
	if rows != nil {
		st.mu.Lock()
		st.addOpenRows(rows)
		st.mu.Unlock()
	}
	cols, _ := rows.Columns()
	stmtObj := vm.newObjectRaw(vm.findClass("PDOStatement"))
	ss := &pdoStmtState{pdo: st, query: q, rows: rows, cols: cols}
	// 统一缓冲结果集并关闭 rows（同 execute）
	st.mu.Lock()
	st.removeOpenRows(rows)
	st.mu.Unlock()
	if err := ss.bufferResult(); err != nil {
		return nil, vm.throwNew("PDOException", "PDO::query(): "+err.Error())
	}
	stmtObj.Native = ss
	return stmtObj, nil
}

// hasNamedParams 判断 SQL 中是否含有 :name 占位符。
func hasNamedParams(q string) bool {
	inSingle, inDouble := false, false
	for i := 0; i < len(q); i++ {
		c := q[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '"' {
				inDouble = false
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case ':':
			j := i + 1
			for j < len(q) && isIdentPart(q[j]) {
				j++
			}
			if j > i+1 {
				return true
			}
		}
	}
	return false
}

// isIdentPart 判断字节是否可作为标识符字符（复用 lexer 规则）。
func isIdentPart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c >= 0x80
}

var _ = hex.EncodeToString
