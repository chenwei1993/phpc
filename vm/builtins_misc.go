package vm

import (
	"bufio"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"phpc/bytecode"
	"phpc/value"
)

// ---------- 正则函数 ----------

// compilePHPRegex 把 PHP 的 PCRE 风格模式 /pattern/flags 转换为 Go regexp。
func compilePHPRegex(pattern string) (*regexp.Regexp, bool, error) {
	if pattern == "" {
		return nil, false, nil
	}
	delim := pattern[0]
	// 找到最后一个同分隔符（考虑转义）
	end := -1
	for i := len(pattern) - 1; i > 0; i-- {
		if pattern[i] == delim && pattern[i-1] != '\\' {
			end = i
			break
		}
	}
	if end <= 0 {
		return nil, false, fmt.Errorf("无效的正则模式: %s", pattern)
	}
	body := pattern[1:end]
	flags := pattern[end+1:]
	var goFlags []string
	global := false
	for _, f := range flags {
		switch f {
		case 'i':
			goFlags = append(goFlags, "i")
		case 'm':
			goFlags = append(goFlags, "m")
		case 's':
			goFlags = append(goFlags, "s")
		case 'u':
			// Go 正则默认 UTF-8
		case 'x':
			// 忽略空白（简化处理，不做）
		case 'g':
			global = true
		}
	}
	// 转换 PCRE 语法到 Go RE2：处理常见的 \d \w \s 等（Go 原生支持）
	expr := body
	if len(goFlags) > 0 {
		expr = "(?" + strings.Join(goFlags, "") + ")" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, false, err
	}
	return re, global, nil
}

func registerRegexFuncs() {
	builtinFuncs["preg_match"] = func(vm *VM, args []any) (any, error) {
		re, _, err := compilePHPRegex(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		subject := argStr(args, 1)
		loc := re.FindStringSubmatchIndex(subject)
		if len(args) > 2 {
			if cell, ok := args[2].(*Cell); ok {
				if loc == nil {
					cell.Val = value.NewArray()
				} else {
					cell.Val = buildMatchArray(re, subject, loc)
				}
			}
		}
		if loc == nil {
			return int64(0), nil
		}
		return int64(1), nil
	}
	builtinFuncs["preg_match_all"] = func(vm *VM, args []any) (any, error) {
		re, _, err := compilePHPRegex(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		subject := argStr(args, 1)
		all := re.FindAllStringSubmatchIndex(subject, -1)
		if len(args) > 2 {
			if cell, ok := args[2].(*Cell); ok {
				// PHP 语义：$matches[0] 是所有完整匹配的数组，$matches[1] 是第 1 组捕获的数组，依此类推
				res := value.NewArray()
				if len(all) > 0 {
					groups := len(all[0]) / 2
					for g := 0; g < groups; g++ {
						arr := value.NewArray()
						for _, loc := range all {
							if loc[2*g] >= 0 {
								arr.Append(subject[loc[2*g]:loc[2*g+1]])
							} else {
								arr.Append(nil)
							}
						}
						res.Append(arr)
					}
				}
				cell.Val = res
			}
		}
		return int64(len(all)), nil
	}
	builtinFuncs["preg_replace"] = func(vm *VM, args []any) (any, error) {
		pattern := argStr(args, 0)
		replacement := argStr(args, 1)
		subject := argStr(args, 2)
		re, _, err := compilePHPRegex(pattern)
		if err != nil {
			return subject, nil
		}
		// 转换 PHP 的 $1 / \1 反向引用为 Go 的 ${1}
		replacement = convertBackrefs(replacement)
		return re.ReplaceAllString(subject, replacement), nil
	}
	builtinFuncs["preg_replace_callback"] = func(vm *VM, args []any) (any, error) {
		re, _, err := compilePHPRegex(argStr(args, 0))
		if err != nil {
			return argStr(args, 2), nil
		}
		subject := argStr(args, 2)
		cb := arg(args, 1)
		all := re.FindAllStringSubmatchIndex(subject, -1)
		var sb strings.Builder
		last := 0
		for _, loc := range all {
			sb.WriteString(subject[last:loc[0]])
			m := buildMatchArray(re, subject, loc)
			r, err := vm.callValue(cb, []any{m})
			if err != nil {
				return nil, err
			}
			sb.WriteString(ToString(r))
			last = loc[1]
		}
		sb.WriteString(subject[last:])
		return sb.String(), nil
	}
	builtinFuncs["preg_split"] = func(vm *VM, args []any) (any, error) {
		re, _, err := compilePHPRegex(argStr(args, 0))
		if err != nil {
			return value.NewArray(), nil
		}
		subject := argStr(args, 1)
		limit := -1
		if len(args) > 2 {
			limit = int(argInt(args, 2))
		}
		flags := int64(0)
		if len(args) > 3 {
			flags = argInt(args, 3)
		}
		var parts []string
		if limit > 0 {
			parts = re.Split(subject, limit)
		} else {
			parts = re.Split(subject, -1)
		}
		res := value.NewArray()
		for _, p := range parts {
			if flags&1 != 0 && p == "" {
				continue
			}
			res.Append(p)
		}
		return res, nil
	}
	builtinFuncs["preg_grep"] = func(vm *VM, args []any) (any, error) {
		re, _, err := compilePHPRegex(argStr(args, 0))
		if err != nil {
			return value.NewArray(), nil
		}
		arr := argArr(args, 1)
		res := value.NewArray()
		if arr == nil {
			return res, nil
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			if re.MatchString(ToString(v)) {
				res.Set(k, v)
			}
		}
		return res, nil
	}
	builtinFuncs["preg_quote"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		delim := ""
		if len(args) > 1 {
			delim = argStr(args, 1)
		}
		var sb strings.Builder
		for _, r := range s {
			switch r {
			case '.', '\\', '+', '*', '?', '[', '^', ']', '$', '(', ')', '{', '}', '=', '!', '<', '>', '|', ':', '-', '#':
				sb.WriteRune('\\')
			default:
				if delim != "" && strings.ContainsRune(delim, r) {
					sb.WriteRune('\\')
				}
			}
			sb.WriteRune(r)
		}
		return sb.String(), nil
	}
}

// buildMatchArray 把正则匹配结果构造成 PHP 风格的数组。
func buildMatchArray(re *regexp.Regexp, subject string, loc []int) *value.Array {
	arr := value.NewArray()
	names := re.SubexpNames()
	for i := 0; i < len(loc)/2; i++ {
		var s any = nil
		if loc[2*i] >= 0 {
			s = subject[loc[2*i]:loc[2*i+1]]
		}
		arr.Append(s)
		if i < len(names) && names[i] != "" {
			arr.Set(names[i], s)
		}
	}
	return arr
}

// convertBackrefs 把 PHP 替换串中的 $1、\1 转成 Go 的 ${1}。
func convertBackrefs(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c == '$' || c == '\\') && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9' {
			j := i + 1
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			sb.WriteString("${" + s[i+1:j] + "}")
			i = j - 1
			continue
		}
		if c == '\\' && i+1 < len(s) && s[i+1] == '$' {
			sb.WriteString("$$")
			i++
			continue
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

// ---------- 杂项函数 ----------

func registerMiscFuncs() {
	builtinFuncs["define"] = func(vm *VM, args []any) (any, error) {
		name := argStr(args, 0)
		vm.consts[name] = cloneVal(arg(args, 1))
		return true, nil
	}
	builtinFuncs["defined"] = func(vm *VM, args []any) (any, error) {
		name := argStr(args, 0)
		if _, ok := vm.consts[name]; ok {
			return true, nil
		}
		_, ok := value.BuiltinConst(name)
		return ok, nil
	}
	builtinFuncs["constant"] = func(vm *VM, args []any) (any, error) {
		name := argStr(args, 0)
		if v, ok := vm.consts[name]; ok {
			return cloneVal(v), nil
		}
		if v, ok := value.BuiltinConst(name); ok {
			return cloneVal(v), nil
		}
		return nil, vm.throwNew("Error", "Undefined constant \""+name+"\"")
	}
	builtinFuncs["call_user_func"] = func(vm *VM, args []any) (any, error) {
		if len(args) == 0 {
			return nil, vm.throwNew("TypeError", "call_user_func() expects at least 1 argument")
		}
		return vm.callValue(arg(args, 0), args[1:])
	}
	builtinFuncs["call_user_func_array"] = func(vm *VM, args []any) (any, error) {
		if len(args) < 2 {
			return nil, vm.throwNew("TypeError", "call_user_func_array() expects at least 2 arguments")
		}
		var callArgs []any
		if arr, ok := arg(args, 1).(*value.Array); ok {
			for _, k := range arr.Keys() {
				v, _ := arr.Get(k)
				callArgs = append(callArgs, v)
			}
		}
		return vm.callValue(arg(args, 0), callArgs)
	}
	builtinFuncs["func_get_args"] = func(vm *VM, args []any) (any, error) {
		// 由 exec 特殊处理
		return value.NewArray(), nil
	}
	builtinFuncs["func_num_args"] = func(vm *VM, args []any) (any, error) { return int64(0), nil }
	builtinFuncs["exit"] = func(vm *VM, args []any) (any, error) {
		code := 0
		if len(args) > 0 && args[0] != nil {
			if s, ok := arg(args, 0).(string); ok {
				vm.write(s)
			} else {
				code = int(ToInt(arg(args, 0)))
			}
		}
		return nil, &exitSignal{code: code}
	}
	builtinFuncs["die"] = builtinFuncs["exit"]
	builtinFuncs["register_shutdown_function"] = func(vm *VM, args []any) (any, error) { return nil, nil }
	builtinFuncs["set_include_path"] = func(vm *VM, args []any) (any, error) { return "", nil }
	builtinFuncs["get_include_path"] = func(vm *VM, args []any) (any, error) { return ".", nil }
	builtinFuncs["dirname"] = builtinFuncs["dirname"]
	builtinFuncs["usleep"] = builtinFuncs["usleep"]
	builtinFuncs["microtime"] = builtinFuncs["microtime"]
	builtinFuncs["uniqid"] = builtinFuncs["uniqid"]
	builtinFuncs["version_compare"] = func(vm *VM, args []any) (any, error) {
		a, b := argStr(args, 0), argStr(args, 1)
		return int64(compareVersions(a, b)), nil
	}
	builtinFuncs["escapeshellarg"] = func(vm *VM, args []any) (any, error) {
		return "'" + strings.ReplaceAll(argStr(args, 0), "'", "'\\''") + "'", nil
	}
	builtinFuncs["escapeshellcmd"] = func(vm *VM, args []any) (any, error) {
		return argStr(args, 0), nil
	}
	builtinFuncs["preg_last_error"] = func(vm *VM, args []any) (any, error) { return int64(0), nil }
	builtinFuncs["preg_last_error_msg"] = func(vm *VM, args []any) (any, error) { return "No error", nil }
	builtinFuncs["pack"] = func(vm *VM, args []any) (any, error) {
		return packValues(argStr(args, 0), args[1:]), nil
	}
	builtinFuncs["unpack"] = func(vm *VM, args []any) (any, error) {
		return unpackValues(argStr(args, 0), argStr(args, 1))
	}
	builtinFuncs["strlen"] = builtinFuncs["strlen"]
	builtinFuncs["assert"] = func(vm *VM, args []any) (any, error) { return true, nil }
	builtinFuncs["getmypid"] = func(vm *VM, args []any) (any, error) { return int64(os.Getpid()), nil }
	builtinFuncs["putenv"] = builtinFuncs["putenv"]
	builtinFuncs["php_ini_loaded_file"] = func(vm *VM, args []any) (any, error) { return false, nil }
	builtinFuncs["extension_loaded"] = func(vm *VM, args []any) (any, error) { return true, nil }
	builtinFuncs["get_loaded_extensions"] = func(vm *VM, args []any) (any, error) { return value.NewArray(), nil }
	builtinFuncs["mb_internal_encoding"] = func(vm *VM, args []any) (any, error) { return "UTF-8", nil }
	builtinFuncs["mb_detect_encoding"] = func(vm *VM, args []any) (any, error) { return "UTF-8", nil }
	builtinFuncs["setlocale"] = func(vm *VM, args []any) (any, error) { return "C", nil }
	builtinFuncs["localeconv"] = func(vm *VM, args []any) (any, error) { return value.NewArray(), nil }
	builtinFuncs["is_uploaded_file"] = func(vm *VM, args []any) (any, error) { return false, nil }
	builtinFuncs["move_uploaded_file"] = func(vm *VM, args []any) (any, error) { return false, nil }
	builtinFuncs["session_start"] = func(vm *VM, args []any) (any, error) { return true, nil }
	builtinFuncs["session_id"] = func(vm *VM, args []any) (any, error) { return "", nil }
	builtinFuncs["session_destroy"] = func(vm *VM, args []any) (any, error) { return true, nil }
	builtinFuncs["header"] = func(vm *VM, args []any) (any, error) { return nil, nil }
	builtinFuncs["setcookie"] = func(vm *VM, args []any) (any, error) { return true, nil }
	builtinFuncs["http_response_code"] = func(vm *VM, args []any) (any, error) { return int64(200), nil }
	builtinFuncs["filter_var"] = func(vm *VM, args []any) (any, error) {
		v := arg(args, 0)
		typ := int64(257) // FILTER_VALIDATE_INT
		if len(args) > 1 {
			typ = argInt(args, 1)
		}
		s := ToString(v)
		switch typ {
		case 257: // int
			if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
				return n, nil
			}
			return false, nil
		case 258: // bool
			switch strings.ToLower(s) {
			case "1", "true", "on", "yes":
				return true, nil
			case "0", "false", "off", "no", "":
				return false, nil
			}
			return false, nil
		case 259: // float
			if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
				return f, nil
			}
			return false, nil
		case 273: // url
			if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.Contains(s, ".") {
				return s, nil
			}
			return false, nil
		case 274: // ip
			if re := regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){3}$`); re.MatchString(s) {
				return s, nil
			}
			return false, nil
		}
		return s, nil
	}
	builtinFuncs["filter_var_array"] = func(vm *VM, args []any) (any, error) { return arg(args, 0), nil }
	builtinFuncs["http_build_query"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		if arr == nil {
			return "", nil
		}
		var parts []string
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			parts = append(parts, urlEncode(ToString(k), true)+"="+urlEncode(ToString(v), true))
		}
		return strings.Join(parts, "&"), nil
	}
	builtinFuncs["parse_str"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if len(args) > 1 {
			if cell, ok := args[1].(*Cell); ok {
				arr := value.NewArray()
				for _, pair := range strings.Split(s, "&") {
					if pair == "" {
						continue
					}
					kv := strings.SplitN(pair, "=", 2)
					k, _ := urlDecode(kv[0], true)
					v := ""
					if len(kv) > 1 {
						v, _ = urlDecode(kv[1], true)
					}
					arr.Set(k, v)
				}
				cell.Val = arr
			}
		}
		return nil, nil
	}
	builtinFuncs["parse_url"] = func(vm *VM, args []any) (any, error) {
		return parseURL(argStr(args, 0), len(args) > 1), nil
	}
	builtinFuncs["uniqid"] = builtinFuncs["uniqid"]
	builtinFuncs["md5_file"] = func(vm *VM, args []any) (any, error) {
		b, err := os.ReadFile(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		sum := md5.Sum(b)
		if len(args) > 1 && argBool(args, 1) {
			return string(sum[:]), nil
		}
		return hex.EncodeToString(sum[:]), nil
	}
	builtinFuncs["sha1_file"] = func(vm *VM, args []any) (any, error) {
		b, err := os.ReadFile(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		sum := sha1.Sum(b)
		return hex.EncodeToString(sum[:]), nil
	}
	builtinFuncs["hash"] = func(vm *VM, args []any) (any, error) {
		algo := strings.ToLower(argStr(args, 0))
		data := []byte(argStr(args, 1))
		var sum []byte
		switch algo {
		case "md5":
			s := md5.Sum(data)
			sum = s[:]
		case "sha1":
			s := sha1.Sum(data)
			sum = s[:]
		case "sha256":
			s := sha256.Sum256(data)
			sum = s[:]
		default:
			return false, nil
		}
		if len(args) > 2 && argBool(args, 2) {
			return string(sum), nil
		}
		return hex.EncodeToString(sum), nil
	}
	builtinFuncs["hash_hmac"] = func(vm *VM, args []any) (any, error) {
		// 简化：返回普通哈希
		return builtinFuncs["hash"](vm, args)
	}
	builtinFuncs["password_hash"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		sum := sha256.Sum256([]byte("phpc:" + s))
		return "$phpc$" + hex.EncodeToString(sum[:]), nil
	}
	builtinFuncs["password_verify"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		hash := argStr(args, 1)
		sum := sha256.Sum256([]byte("phpc:" + s))
		return "$phpc$"+hex.EncodeToString(sum[:]) == hash, nil
	}
	builtinFuncs["random_bytes"] = func(vm *VM, args []any) (any, error) {
		n := int(argInt(args, 0))
		if n < 1 {
			return nil, vm.throwNew("ValueError", "random_bytes(): Argument #1 ($length) must be greater than 0")
		}
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(vm.rand.Intn(256))
		}
		return string(b), nil
	}
	builtinFuncs["rand"] = builtinFuncs["rand"]
	builtinFuncs["lcg_value"] = builtinFuncs["lcg_value"]
	builtinFuncs["gettimeofday"] = func(vm *VM, args []any) (any, error) {
		res := value.NewArray()
		res.Set("sec", timeNow().Unix())
		res.Set("usec", int64(timeNow().Nanosecond()/1000))
		return res, nil
	}
	builtinFuncs["phpinfo"] = func(vm *VM, args []any) (any, error) { return true, nil }
	builtinFuncs["phpcredits"] = builtinFuncs["phpinfo"]
	builtinFuncs["php_sapi_name"] = builtinFuncs["php_sapi_name"]
	builtinFuncs["get_included_files"] = func(vm *VM, args []any) (any, error) {
		res := value.NewArray()
		for k := range vm.included {
			res.Append(k)
		}
		return res, nil
	}
	builtinFuncs["get_required_files"] = builtinFuncs["get_included_files"]
	builtinFuncs["get_defined_constants"] = func(vm *VM, args []any) (any, error) {
		res := value.NewArray()
		for k, v := range value.BuiltinConsts() {
			res.Set(k, v)
		}
		for k, v := range vm.consts {
			res.Set(k, cloneVal(v))
		}
		return res, nil
	}
	builtinFuncs["get_defined_functions"] = func(vm *VM, args []any) (any, error) {
		res := value.NewArray()
		internal := value.NewArray()
		for k := range builtinFuncs {
			internal.Append(k)
		}
		user := value.NewArray()
		for k := range vm.funcs {
			user.Append(k)
		}
		res.Set("internal", internal)
		res.Set("user", user)
		return res, nil
	}
	builtinFuncs["get_declared_classes"] = func(vm *VM, args []any) (any, error) {
		res := value.NewArray()
		for _, c := range vm.classOrder {
			res.Append(c.Name)
		}
		return res, nil
	}
	builtinFuncs["spl_autoload_register"] = func(vm *VM, args []any) (any, error) { return true, nil }
	builtinFuncs["class_alias"] = func(vm *VM, args []any) (any, error) {
		orig := argStr(args, 0)
		alias := argStr(args, 1)
		if c := vm.findClass(orig); c != nil {
			vm.classes[strings.ToLower(alias)] = c
			return true, nil
		}
		return false, nil
	}
	builtinFuncs["get_called_class"] = func(vm *VM, args []any) (any, error) { return "", nil }
	builtinFuncs["get_class_methods"] = builtinFuncs["get_class_methods"]
	builtinFuncs["iterator_to_array"] = func(vm *VM, args []any) (any, error) {
		if arr, ok := arg(args, 0).(*value.Array); ok {
			return arr, nil
		}
		return value.NewArray(), nil
	}
	builtinFuncs["iterator_count"] = func(vm *VM, args []any) (any, error) {
		if arr, ok := arg(args, 0).(*value.Array); ok {
			return int64(arr.Len()), nil
		}
		return int64(0), nil
	}
	builtinFuncs["range"] = builtinFuncs["range"]
	builtinFuncs["array_is_list"] = builtinFuncs["array_is_list"]
}

// compareVersions 比较版本号字符串。
func compareVersions(a, b string) int {
	pa := strings.Split(strings.ReplaceAll(strings.ReplaceAll(a, "-", "."), "_", "."), ".")
	pb := strings.Split(strings.ReplaceAll(strings.ReplaceAll(b, "-", "."), "_", "."), ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y string
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		nx, ex := strconv.Atoi(x)
		ny, ey := strconv.Atoi(y)
		if ex == nil && ey == nil {
			if nx != ny {
				if nx < ny {
					return -1
				}
				return 1
			}
			continue
		}
		if c := strings.Compare(x, y); c != 0 {
			return c
		}
	}
	return 0
}

// packValues 实现 pack() 的常用格式。
func packValues(format string, args []any) string {
	var sb strings.Builder
	ai := 0
	for i := 0; i < len(format); i++ {
		f := format[i]
		if f >= '0' && f <= '9' {
			continue
		}
		next := func() any {
			if ai < len(args) {
				v := arg(args, ai)
				ai++
				return v
			}
			return nil
		}
		switch f {
		case 'C':
			sb.WriteByte(byte(ToInt(next())))
		case 'c':
			sb.WriteByte(byte(int8(ToInt(next()))))
		case 'n':
			v := uint16(ToInt(next()))
			sb.WriteByte(byte(v >> 8))
			sb.WriteByte(byte(v))
		case 'v':
			v := uint16(ToInt(next()))
			sb.WriteByte(byte(v))
			sb.WriteByte(byte(v >> 8))
		case 'N':
			v := uint32(ToInt(next()))
			sb.WriteByte(byte(v >> 24))
			sb.WriteByte(byte(v >> 16))
			sb.WriteByte(byte(v >> 8))
			sb.WriteByte(byte(v))
		case 'V':
			v := uint32(ToInt(next()))
			sb.WriteByte(byte(v))
			sb.WriteByte(byte(v >> 8))
			sb.WriteByte(byte(v >> 16))
			sb.WriteByte(byte(v >> 24))
		case 'a':
			sb.WriteString(ToString(next()))
		case 'A':
			s := ToString(next())
			sb.WriteString(s)
		}
	}
	return sb.String()
}

// unpackValues 实现 unpack() 的常用格式。
func unpackValues(format, data string) (any, error) {
	res := value.NewArray()
	i := 0
	for i < len(format) && i < len(data) {
		f := format[i]
		switch f {
		case 'C':
			res.Set(int64(1), int64(data[0]))
		case 'N':
			if len(data) >= 4 {
				v := int64(data[0])<<24 | int64(data[1])<<16 | int64(data[2])<<8 | int64(data[3])
				res.Set(int64(1), v)
			}
		case 'V':
			if len(data) >= 4 {
				v := int64(data[3])<<24 | int64(data[2])<<16 | int64(data[1])<<8 | int64(data[0])
				res.Set(int64(1), v)
			}
		case 'a':
			res.Set(int64(1), data)
		}
		break
	}
	return res, nil
}

// parseURL 实现 parse_url。
func parseURL(s string, wantComponent bool) any {
	res := value.NewArray()
	// scheme
	rest := s
	if idx := strings.Index(rest, "://"); idx > 0 {
		res.Set("scheme", rest[:idx])
		rest = rest[idx+3:]
	}
	// fragment
	if idx := strings.IndexByte(rest, '#'); idx >= 0 {
		res.Set("fragment", rest[idx+1:])
		rest = rest[:idx]
	}
	// query
	if idx := strings.IndexByte(rest, '?'); idx >= 0 {
		res.Set("query", rest[idx+1:])
		rest = rest[:idx]
	}
	// path
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		res.Set("path", rest[idx:])
		rest = rest[:idx]
	}
	// user:pass@host:port
	if idx := strings.LastIndexByte(rest, '@'); idx >= 0 {
		userinfo := rest[:idx]
		rest = rest[idx+1:]
		if c := strings.IndexByte(userinfo, ':'); c >= 0 {
			res.Set("user", userinfo[:c])
			res.Set("pass", userinfo[c+1:])
		} else {
			res.Set("user", userinfo)
		}
	}
	if idx := strings.LastIndexByte(rest, ':'); idx >= 0 {
		res.Set("host", rest[:idx])
		if p, err := strconv.Atoi(rest[idx+1:]); err == nil {
			res.Set("port", int64(p))
		}
	} else if rest != "" {
		res.Set("host", rest)
	}
	if wantComponent {
		return res
	}
	return res
}

// ---------- 对象相关函数 ----------

func registerObjectFuncs() {
	builtinFuncs["get_class"] = builtinFuncs["get_class"]
	builtinFuncs["get_object_vars"] = builtinFuncs["get_object_vars"]
	builtinFuncs["method_exists"] = builtinFuncs["method_exists"]
	builtinFuncs["property_exists"] = builtinFuncs["property_exists"]
	builtinFuncs["class_exists"] = builtinFuncs["class_exists"]
	builtinFuncs["is_a"] = builtinFuncs["is_a"]
	builtinFuncs["is_subclass_of"] = builtinFuncs["is_subclass_of"]
	builtinFuncs["spl_object_id"] = func(vm *VM, args []any) (any, error) { return int64(1), nil }
	builtinFuncs["spl_object_hash"] = func(vm *VM, args []any) (any, error) { return "00000000000000000000000000000000", nil }
	builtinFuncs["get_class_methods"] = builtinFuncs["get_class_methods"]
	builtinFuncs["get_parent_class"] = builtinFuncs["get_parent_class"]
	builtinFuncs["class_parents"] = builtinFuncs["class_parents"]
	builtinFuncs["class_implements"] = func(vm *VM, args []any) (any, error) { return value.NewArray(), nil }
	builtinFuncs["class_uses"] = func(vm *VM, args []any) (any, error) { return value.NewArray(), nil }
	builtinFuncs["get_class_vars"] = func(vm *VM, args []any) (any, error) { return value.NewArray(), nil }
}

// ---------- 哈希函数 ----------

func registerHashFuncs() {
	// 哈希相关的多数函数在 registerMiscFuncs 中定义，这里保留扩展点
}

// ---------- 内置类注册 ----------

// registerBuiltinClasses 注册内置异常类以及常用 SPL 类。
func (vm *VM) registerBuiltinClasses() {
	// Throwable 接口
	throwable := &Class{Name: "Throwable", Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, IsInterface: true, Builtin: true}
	vm.classes["throwable"] = throwable

	makeExceptionClass := func(name, parent string) *Class {
		c := &Class{Name: name, Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, Builtin: true}
		if parent != "" {
			if p, ok := vm.classes[strings.ToLower(parent)]; ok {
				c.Parent = p
			}
		} else {
			c.Interfaces = []*Class{throwable}
		}
		// 构造方法
		c.Methods["__construct"] = &Method{Name: "__construct", Native: func(vm *VM, this *Object, args []any) (any, error) {
			if this != nil {
				msg := ""
				if len(args) > 0 {
					msg = ToString(arg(args, 0))
				}
				code := int64(0)
				if len(args) > 1 {
					code = ToInt(arg(args, 1))
				}
				this.Props["message"] = &Cell{Val: msg}
				this.Props["code"] = &Cell{Val: code}
				if len(args) > 2 && args[2] != nil {
					this.Props["previous"] = &Cell{Val: arg(args, 2)}
				}
			}
			return nil, nil
		}}
		c.Methods["getmessage"] = &Method{Name: "getMessage", Native: func(vm *VM, this *Object, args []any) (any, error) {
			if c, ok := this.Props["message"]; ok {
				return ToString(c.Val), nil
			}
			return "", nil
		}}
		c.Methods["getcode"] = &Method{Name: "getCode", Native: func(vm *VM, this *Object, args []any) (any, error) {
			if c, ok := this.Props["code"]; ok {
				return c.Val, nil
			}
			return int64(0), nil
		}}
		c.Methods["getfile"] = &Method{Name: "getFile", Native: func(vm *VM, this *Object, args []any) (any, error) {
			if c, ok := this.Props["file"]; ok {
				return c.Val, nil
			}
			return "", nil
		}}
		c.Methods["getline"] = &Method{Name: "getLine", Native: func(vm *VM, this *Object, args []any) (any, error) {
			if c, ok := this.Props["line"]; ok {
				return c.Val, nil
			}
			return int64(0), nil
		}}
		c.Methods["getprevious"] = &Method{Name: "getPrevious", Native: func(vm *VM, this *Object, args []any) (any, error) {
			if c, ok := this.Props["previous"]; ok {
				return c.Val, nil
			}
			return nil, nil
		}}
		c.Methods["gettrace"] = &Method{Name: "getTrace", Native: func(vm *VM, this *Object, args []any) (any, error) {
			return value.NewArray(), nil
		}}
		c.Methods["gettraceasstring"] = &Method{Name: "getTraceAsString", Native: func(vm *VM, this *Object, args []any) (any, error) {
			return "#0 {main}", nil
		}}
		c.Methods["__tostring"] = &Method{Name: "__toString", Native: func(vm *VM, this *Object, args []any) (any, error) {
			msg := ""
			if m, ok := this.Props["message"]; ok {
				msg = ToString(m.Val)
			}
			return this.Class.Name + ": " + msg, nil
		}}
		vm.classes[strings.ToLower(name)] = c
		vm.classOrder = append(vm.classOrder, c)
		return c
	}
	makeExceptionClass("Exception", "")
	makeExceptionClass("Error", "")
	makeExceptionClass("RuntimeException", "Exception")
	makeExceptionClass("LogicException", "Exception")
	makeExceptionClass("InvalidArgumentException", "LogicException")
	makeExceptionClass("LengthException", "LogicException")
	makeExceptionClass("OutOfRangeException", "LogicException")
	makeExceptionClass("OutOfBoundsException", "RuntimeException")
	makeExceptionClass("OverflowException", "RuntimeException")
	makeExceptionClass("UnderflowException", "RuntimeException")
	makeExceptionClass("RangeException", "RuntimeException")
	makeExceptionClass("UnexpectedValueException", "RuntimeException")
	makeExceptionClass("DomainException", "LogicException")
	makeExceptionClass("BadFunctionCallException", "LogicException")
	makeExceptionClass("BadMethodCallException", "BadFunctionCallException")
	makeExceptionClass("TypeError", "Error")
	makeExceptionClass("ValueError", "Error")
	makeExceptionClass("ArithmeticError", "Error")
	makeExceptionClass("DivisionByZeroError", "ArithmeticError")
	makeExceptionClass("ArgumentCountError", "TypeError")
	makeExceptionClass("ErrorException", "Exception")
	makeExceptionClass("JsonException", "Exception")
	makeExceptionClass("UnhandledMatchError", "Error")
	makeExceptionClass("ParseError", "Error")
	makeExceptionClass("PDOException", "Exception")
	makeExceptionClass("RequestsException", "Exception")

	// stdClass
	std := &Class{Name: "stdClass", Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, Builtin: true}
	vm.classes["stdclass"] = std
	vm.classOrder = append(vm.classOrder, std)

	// ArrayObject（简化）
	ao := &Class{Name: "ArrayObject", Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, Builtin: true}
	ao.Methods["__construct"] = &Method{Name: "__construct", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if len(args) > 0 {
			if a, ok := arg(args, 0).(*value.Array); ok {
				this.Props["storage"] = &Cell{Val: a}
				return nil, nil
			}
		}
		this.Props["storage"] = &Cell{Val: value.NewArray()}
		return nil, nil
	}}
	ao.Methods["append"] = &Method{Name: "append", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if c, ok := this.Props["storage"]; ok {
			if a, ok := c.Val.(*value.Array); ok {
				if len(args) > 0 {
					a.Append(cloneArg(args[0]))
				}
			}
		}
		return nil, nil
	}}
	ao.Methods["count"] = &Method{Name: "count", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if c, ok := this.Props["storage"]; ok {
			if a, ok := c.Val.(*value.Array); ok {
				return int64(a.Len()), nil
			}
		}
		return int64(0), nil
	}}
	ao.Methods["getarraycopy"] = &Method{Name: "getArrayCopy", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if c, ok := this.Props["storage"]; ok {
			if a, ok := c.Val.(*value.Array); ok {
				return a.Clone(), nil
			}
		}
		return value.NewArray(), nil
	}}
	vm.classes["arrayobject"] = ao
	vm.classOrder = append(vm.classOrder, ao)
}

// 确保相关导入被使用
var _ = bufio.NewReader
var _ = sort.Ints
var _ = bytecode.OpNop
var _ = fmt.Sprintf
