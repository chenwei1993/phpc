package vm

import (
	"bufio"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"phpc/value"
)

// BuiltinFunc 是内置函数的签名。
type BuiltinFunc func(vm *VM, args []any) (any, error)

// builtinFuncs 是内置函数注册表（键为小写函数名）。
var builtinFuncs map[string]BuiltinFunc

func init() {
	builtinFuncs = map[string]BuiltinFunc{}
	registerStringFuncs()
	registerArrayFuncs()
	registerMathFuncs()
	registerTypeFuncs()
	registerOutputFuncs()
	registerJSONFuncs()
	registerFileFuncs()
	registerTimeFuncs()
	registerMiscFuncs()
	registerRegexFuncs()
	registerObjectFuncs()
	registerHashFuncs()
}

// arg 安全获取第 i 个参数（已解引用）。
func arg(args []any, i int) any {
	if i < len(args) {
		return deref(args[i])
	}
	return nil
}

// argStr 获取字符串参数。
func argStr(args []any, i int) string { return ToString(arg(args, i)) }

// argInt 获取整数参数。
func argInt(args []any, i int) int64 { return ToInt(arg(args, i)) }

// argFloat 获取浮点参数。
func argFloat(args []any, i int) float64 { return ToFloat(arg(args, i)) }

// argBool 获取布尔参数。
func argBool(args []any, i int) bool { return ToBool(arg(args, i)) }

// argArr 获取数组参数。
func argArr(args []any, i int) *value.Array {
	if a, ok := arg(args, i).(*value.Array); ok {
		return a
	}
	return nil
}

// ---------- 字符串函数 ----------

func registerStringFuncs() {
	builtinFuncs["strlen"] = func(vm *VM, args []any) (any, error) {
		return int64(len(argStr(args, 0))), nil
	}
	builtinFuncs["mb_strlen"] = func(vm *VM, args []any) (any, error) {
		return int64(utf8.RuneCountInString(argStr(args, 0))), nil
	}
	builtinFuncs["substr"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		start := int(argInt(args, 1))
		length := len(args)
		n := len(s)
		if start < 0 {
			start = n + start
			if start < 0 {
				start = 0
			}
		}
		if start > n {
			return "", nil
		}
		end := n
		if length > 2 && args[2] != nil {
			l := int(argInt(args, 2))
			if l < 0 {
				end = n + l
			} else {
				end = start + l
			}
		}
		if end > n {
			end = n
		}
		if end < start {
			return "", nil
		}
		return s[start:end], nil
	}
	builtinFuncs["mb_substr"] = func(vm *VM, args []any) (any, error) {
		r := []rune(argStr(args, 0))
		n := len(r)
		start := int(argInt(args, 1))
		if start < 0 {
			start = n + start
			if start < 0 {
				start = 0
			}
		}
		if start > n {
			return "", nil
		}
		end := n
		if len(args) > 2 && args[2] != nil {
			l := int(argInt(args, 2))
			if l < 0 {
				end = n + l
			} else {
				end = start + l
			}
		}
		if end > n {
			end = n
		}
		if end < start {
			return "", nil
		}
		return string(r[start:end]), nil
	}
	builtinFuncs["strpos"] = func(vm *VM, args []any) (any, error) {
		s, sub := argStr(args, 0), argStr(args, 1)
		offset := 0
		if len(args) > 2 {
			offset = int(argInt(args, 2))
		}
		if offset < 0 {
			offset = len(s) + offset
		}
		if offset < 0 || offset > len(s) {
			return false, nil
		}
		idx := strings.Index(s[offset:], sub)
		if idx < 0 {
			return false, nil
		}
		return int64(idx + offset), nil
	}
	builtinFuncs["mb_strpos"] = func(vm *VM, args []any) (any, error) {
		s, sub := argStr(args, 0), argStr(args, 1)
		offset := 0
		if len(args) > 2 {
			offset = int(argInt(args, 2))
		}
		rs := []rune(s)
		if offset < 0 {
			offset = len(rs) + offset
		}
		if offset < 0 || offset > len(rs) {
			return false, nil
		}
		idx := strings.Index(string(rs[offset:]), sub)
		if idx < 0 {
			return false, nil
		}
		return int64(utf8.RuneCountInString(string(rs[offset:])[:idx]) + offset), nil
	}
	builtinFuncs["strrpos"] = func(vm *VM, args []any) (any, error) {
		s, sub := argStr(args, 0), argStr(args, 1)
		idx := strings.LastIndex(s, sub)
		if idx < 0 {
			return false, nil
		}
		return int64(idx), nil
	}
	builtinFuncs["stripos"] = func(vm *VM, args []any) (any, error) {
		s, sub := strings.ToLower(argStr(args, 0)), strings.ToLower(argStr(args, 1))
		idx := strings.Index(s, sub)
		if idx < 0 {
			return false, nil
		}
		return int64(idx), nil
	}
	builtinFuncs["strstr"] = func(vm *VM, args []any) (any, error) {
		s, sub := argStr(args, 0), argStr(args, 1)
		idx := strings.Index(s, sub)
		if idx < 0 {
			return false, nil
		}
		if len(args) > 2 && argBool(args, 2) {
			return s[:idx], nil
		}
		return s[idx:], nil
	}
	builtinFuncs["stristr"] = func(vm *VM, args []any) (any, error) {
		s, sub := argStr(args, 0), argStr(args, 1)
		idx := strings.Index(strings.ToLower(s), strings.ToLower(sub))
		if idx < 0 {
			return false, nil
		}
		if len(args) > 2 && argBool(args, 2) {
			return s[:idx], nil
		}
		return s[idx:], nil
	}
	builtinFuncs["str_contains"] = func(vm *VM, args []any) (any, error) {
		if argStr(args, 1) == "" {
			return true, nil
		}
		return strings.Contains(argStr(args, 0), argStr(args, 1)), nil
	}
	builtinFuncs["str_starts_with"] = func(vm *VM, args []any) (any, error) {
		return strings.HasPrefix(argStr(args, 0), argStr(args, 1)), nil
	}
	builtinFuncs["str_ends_with"] = func(vm *VM, args []any) (any, error) {
		return strings.HasSuffix(argStr(args, 0), argStr(args, 1)), nil
	}
	builtinFuncs["strtolower"] = func(vm *VM, args []any) (any, error) {
		return strings.ToLower(argStr(args, 0)), nil
	}
	builtinFuncs["strtoupper"] = func(vm *VM, args []any) (any, error) {
		return strings.ToUpper(argStr(args, 0)), nil
	}
	builtinFuncs["mb_strtolower"] = func(vm *VM, args []any) (any, error) {
		return strings.ToLower(argStr(args, 0)), nil
	}
	builtinFuncs["mb_strtoupper"] = func(vm *VM, args []any) (any, error) {
		return strings.ToUpper(argStr(args, 0)), nil
	}
	builtinFuncs["ucfirst"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if s == "" {
			return s, nil
		}
		r := []rune(s)
		r[0] = unicode.ToUpper(r[0])
		return string(r), nil
	}
	builtinFuncs["lcfirst"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if s == "" {
			return s, nil
		}
		r := []rune(s)
		r[0] = unicode.ToLower(r[0])
		return string(r), nil
	}
	builtinFuncs["ucwords"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		words := strings.Fields(s)
		for i, w := range words {
			r := []rune(w)
			r[0] = unicode.ToUpper(r[0])
			words[i] = string(r)
		}
		return strings.Join(words, " "), nil
	}
	builtinFuncs["trim"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		cut := " \t\n\r\x00\x0B"
		if len(args) > 1 {
			cut = argStr(args, 1)
		}
		return strings.Trim(s, cut), nil
	}
	builtinFuncs["ltrim"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		cut := " \t\n\r\x00\x0B"
		if len(args) > 1 {
			cut = argStr(args, 1)
		}
		return strings.TrimLeft(s, cut), nil
	}
	builtinFuncs["rtrim"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		cut := " \t\n\r\x00\x0B"
		if len(args) > 1 {
			cut = argStr(args, 1)
		}
		return strings.TrimRight(s, cut), nil
	}
	builtinFuncs["chop"] = builtinFuncs["rtrim"]
	builtinFuncs["str_repeat"] = func(vm *VM, args []any) (any, error) {
		n := int(argInt(args, 1))
		if n < 0 {
			return "", nil
		}
		return strings.Repeat(argStr(args, 0), n), nil
	}
	builtinFuncs["str_pad"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		length := int(argInt(args, 1))
		pad := " "
		if len(args) > 2 {
			pad = argStr(args, 2)
		}
		typ := 1
		if len(args) > 3 {
			typ = int(argInt(args, 3))
		}
		if pad == "" || len(s) >= length {
			return s, nil
		}
		total := length - len(s)
		repeat := func(n int) string {
			if n <= 0 {
				return ""
			}
			return strings.Repeat(pad, n/len(pad)+1)[:n]
		}
		switch typ {
		case 0: // STR_PAD_LEFT
			return repeat(total) + s, nil
		case 2: // STR_PAD_BOTH
			left := total / 2
			right := total - left
			return repeat(left) + s + repeat(right), nil
		default: // STR_PAD_RIGHT
			return s + repeat(total), nil
		}
	}
	builtinFuncs["str_replace"] = func(vm *VM, args []any) (any, error) {
		search := arg(args, 0)
		replaceRaw := arg(args, 1)
		replace := argStr(args, 1)
		subject := arg(args, 2)
		if arr, ok := search.(*value.Array); ok {
			repArr, _ := replaceRaw.(*value.Array)
			subjStr := ToString(subject)
			if sa, ok := subject.(*value.Array); ok {
				subjStr = ""
				_ = sa
			}
			pairs := [][2]string{}
			for i, k := range arr.Keys() {
				v, _ := arr.Get(k)
				r := replace
				if repArr != nil {
					rv, _ := repArr.Get(int64(i))
					r = ToString(rv)
				}
				pairs = append(pairs, [2]string{ToString(v), ToString(r)})
			}
			for _, p := range pairs {
				subjStr = strings.ReplaceAll(subjStr, p[0], p[1])
			}
			if _, isArr := subject.(*value.Array); isArr {
				// 对数组每个元素替换
				res := value.NewArray()
				for _, k := range subject.(*value.Array).Keys() {
					v, _ := subject.(*value.Array).Get(k)
					sv := ToString(v)
					for _, p := range pairs {
						sv = strings.ReplaceAll(sv, p[0], p[1])
					}
					res.Set(k, sv)
				}
				return res, nil
			}
			return subjStr, nil
		}
		return strings.ReplaceAll(ToString(subject), ToString(search), replace), nil
	}
	builtinFuncs["str_ireplace"] = func(vm *VM, args []any) (any, error) {
		search := argStr(args, 0)
		replace := argStr(args, 1)
		subject := argStr(args, 2)
		// 大小写不敏感替换
		re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(search))
		if err != nil {
			return subject, nil
		}
		return re.ReplaceAllString(subject, replace), nil
	}
	builtinFuncs["substr_replace"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		rep := argStr(args, 1)
		start := int(argInt(args, 2))
		if start < 0 {
			start = len(s) + start
		}
		if start < 0 {
			start = 0
		}
		if start > len(s) {
			start = len(s)
		}
		end := len(s)
		if len(args) > 3 && args[3] != nil {
			l := int(argInt(args, 3))
			if l < 0 {
				end = len(s) + l
			} else {
				end = start + l
			}
		}
		if end < start {
			end = start
		}
		if end > len(s) {
			end = len(s)
		}
		return s[:start] + rep + s[end:], nil
	}
	builtinFuncs["str_split"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		n := 1
		if len(args) > 1 {
			n = int(argInt(args, 1))
		}
		if n < 1 {
			n = 1
		}
		res := value.NewArray()
		for i := 0; i < len(s); i += n {
			end := i + n
			if end > len(s) {
				end = len(s)
			}
			res.Append(s[i:end])
		}
		if len(s) == 0 {
			res.Append("")
		}
		return res, nil
	}
	builtinFuncs["explode"] = func(vm *VM, args []any) (any, error) {
		sep := argStr(args, 0)
		s := argStr(args, 1)
		limit := len(args)
		res := value.NewArray()
		if sep == "" {
			return nil, vm.throwNew("ValueError", "explode(): Argument #1 ($separator) cannot be empty")
		}
		var parts []string
		if limit > 2 {
			lim := int(argInt(args, 2))
			if lim > 0 {
				parts = strings.SplitN(s, sep, lim)
			} else if lim < 0 {
				parts = strings.Split(s, sep)
				keep := len(parts) + lim
				if keep < 0 {
					keep = 0
				}
				parts = parts[:keep]
			} else {
				parts = []string{s}
			}
		} else {
			parts = strings.Split(s, sep)
		}
		for _, p := range parts {
			res.Append(p)
		}
		return res, nil
	}
	builtinFuncs["implode"] = func(vm *VM, args []any) (any, error) {
		if len(args) == 1 {
			if a, ok := arg(args, 0).(*value.Array); ok {
				parts := make([]string, 0, a.Len())
				for _, k := range a.Keys() {
					v, _ := a.Get(k)
					parts = append(parts, ToString(v))
				}
				return strings.Join(parts, ""), nil
			}
			return argStr(args, 0), nil
		}
		sep := argStr(args, 0)
		arr := argArr(args, 1)
		if arr == nil {
			return sep, nil
		}
		parts := make([]string, 0, arr.Len())
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			parts = append(parts, ToString(v))
		}
		return strings.Join(parts, sep), nil
	}
	builtinFuncs["join"] = builtinFuncs["implode"]
	builtinFuncs["strtr"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if len(args) == 2 {
			if a, ok := arg(args, 1).(*value.Array); ok {
				pairs := []string{}
				for _, k := range a.Keys() {
					v, _ := a.Get(k)
					pairs = append(pairs, ToString(k), ToString(v))
				}
				return strings.NewReplacer(pairs...).Replace(s), nil
			}
		}
		from, to := argStr(args, 1), argStr(args, 2)
		fr, tr := []rune(from), []rune(to)
		m := map[rune]rune{}
		for i, r := range fr {
			if i < len(tr) {
				m[r] = tr[i]
			}
		}
		var sb strings.Builder
		for _, r := range s {
			if nr, ok := m[r]; ok {
				sb.WriteRune(nr)
			} else {
				sb.WriteRune(r)
			}
		}
		return sb.String(), nil
	}
	builtinFuncs["strrev"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		b := []byte(s)
		for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
			b[i], b[j] = b[j], b[i]
		}
		return string(b), nil
	}
	builtinFuncs["sprintf"] = func(vm *VM, args []any) (any, error) {
		return phpSprintf(argStr(args, 0), args[1:]), nil
	}
	builtinFuncs["printf"] = func(vm *VM, args []any) (any, error) {
		s := phpSprintf(argStr(args, 0), args[1:])
		vm.write(s)
		return int64(len(s)), nil
	}
	builtinFuncs["vsprintf"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 1)
		var rest []any
		if arr != nil {
			rest = arr.Vals()
		}
		return phpSprintf(argStr(args, 0), rest), nil
	}
	builtinFuncs["sscanf"] = func(vm *VM, args []any) (any, error) {
		// 简化实现：支持 %d %f %s %c
		format := argStr(args, 1)
		str := argStr(args, 0)
		var res []any
		re := regexp.MustCompile(`%[0-9$]*[dfsc]`)
		matches := re.FindAllString(format, -1)
		parts := strings.Fields(str)
		for i, m := range matches {
			if i >= len(parts) {
				break
			}
			switch m[len(m)-1] {
			case 'd':
				res = append(res, ToInt(parts[i]))
			case 'f':
				res = append(res, ToFloat(parts[i]))
			case 's':
				res = append(res, parts[i])
			case 'c':
				res = append(res, parts[i])
			}
		}
		if len(args) > 2 {
			return int64(len(res)), nil
		}
		arr := value.NewArray()
		for _, v := range res {
			arr.Append(v)
		}
		return arr, nil
	}
	builtinFuncs["number_format"] = func(vm *VM, args []any) (any, error) {
		num := argFloat(args, 0)
		dec := 0
		if len(args) > 1 && args[1] != nil {
			dec = int(argInt(args, 1))
		}
		decPoint := "."
		if len(args) > 2 {
			decPoint = argStr(args, 2)
		}
		thousands := ","
		if len(args) > 3 {
			thousands = argStr(args, 3)
		}
		neg := num < 0
		if neg {
			num = -num
		}
		s := strconv.FormatFloat(num, 'f', dec, 64)
		intPart := s
		fracPart := ""
		if idx := strings.IndexByte(s, '.'); idx >= 0 {
			intPart = s[:idx]
			fracPart = s[idx+1:]
		}
		// 千分位分组
		var sb strings.Builder
		for i, ch := range intPart {
			if i > 0 && (len(intPart)-i)%3 == 0 {
				sb.WriteString(thousands)
			}
			sb.WriteRune(ch)
		}
		out := sb.String()
		if dec > 0 {
			out += decPoint + fracPart
		}
		if neg && (out != "0" && strings.Trim(out, "0.") != "") {
			out = "-" + out
		}
		return out, nil
	}
	builtinFuncs["htmlspecialchars"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		flags := 3 // ENT_QUOTES | ENT_HTML401
		if len(args) > 1 {
			flags = int(argInt(args, 1))
		}
		_ = flags
		r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&#039;")
		return r.Replace(s), nil
	}
	builtinFuncs["htmlentities"] = builtinFuncs["htmlspecialchars"]
	builtinFuncs["html_entity_decode"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		r := strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", "\"", "&#039;", "'", "&apos;", "'", "&nbsp;", "\u00a0")
		return r.Replace(s), nil
	}
	builtinFuncs["htmlspecialchars_decode"] = builtinFuncs["html_entity_decode"]
	builtinFuncs["strip_tags"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		re := regexp.MustCompile(`<[^>]*>`)
		return re.ReplaceAllString(s, ""), nil
	}
	builtinFuncs["nl2br"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		s = strings.ReplaceAll(s, "\r\n", "\n")
		s = strings.ReplaceAll(s, "\n", "<br />\n")
		return s, nil
	}
	builtinFuncs["addslashes"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		r := strings.NewReplacer("\\", "\\\\", "'", "\\'", "\"", "\\\"", "\x00", "\\0")
		return r.Replace(s), nil
	}
	builtinFuncs["stripslashes"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		var sb strings.Builder
		for i := 0; i < len(s); i++ {
			if s[i] == '\\' && i+1 < len(s) {
				i++
				if s[i] == '0' {
					sb.WriteByte(0)
				} else {
					sb.WriteByte(s[i])
				}
				continue
			}
			sb.WriteByte(s[i])
		}
		return sb.String(), nil
	}
	builtinFuncs["urlencode"] = func(vm *VM, args []any) (any, error) {
		return urlEncode(argStr(args, 0), true), nil
	}
	builtinFuncs["rawurlencode"] = func(vm *VM, args []any) (any, error) {
		return urlEncode(argStr(args, 0), false), nil
	}
	builtinFuncs["urldecode"] = func(vm *VM, args []any) (any, error) {
		return urlDecode(argStr(args, 0), true)
	}
	builtinFuncs["rawurldecode"] = func(vm *VM, args []any) (any, error) {
		return urlDecode(argStr(args, 0), false)
	}
	builtinFuncs["base64_encode"] = func(vm *VM, args []any) (any, error) {
		return base64.StdEncoding.EncodeToString([]byte(argStr(args, 0))), nil
	}
	builtinFuncs["base64_decode"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		strict := false
		if len(args) > 1 {
			strict = argBool(args, 1)
		}
		var b []byte
		var err error
		if strict {
			b, err = base64.StdEncoding.DecodeString(s)
			if err != nil {
				return false, nil
			}
		} else {
			b, err = base64.StdEncoding.DecodeString(strings.Map(func(r rune) rune {
				if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
					return -1
				}
				return r
			}, s))
			if err != nil {
				return false, nil
			}
		}
		return string(b), nil
	}
	builtinFuncs["bin2hex"] = func(vm *VM, args []any) (any, error) {
		return hex.EncodeToString([]byte(argStr(args, 0))), nil
	}
	builtinFuncs["hex2bin"] = func(vm *VM, args []any) (any, error) {
		b, err := hex.DecodeString(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		return string(b), nil
	}
	builtinFuncs["ord"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if s == "" {
			return int64(0), nil
		}
		return int64(s[0]), nil
	}
	builtinFuncs["chr"] = func(vm *VM, args []any) (any, error) {
		n := argInt(args, 0) % 256
		if n < 0 {
			n += 256
		}
		return string([]byte{byte(n)}), nil
	}
	builtinFuncs["md5"] = func(vm *VM, args []any) (any, error) {
		sum := md5.Sum([]byte(argStr(args, 0)))
		if len(args) > 1 && argBool(args, 1) {
			return string(sum[:]), nil
		}
		return hex.EncodeToString(sum[:]), nil
	}
	builtinFuncs["sha1"] = func(vm *VM, args []any) (any, error) {
		sum := sha1.Sum([]byte(argStr(args, 0)))
		if len(args) > 1 && argBool(args, 1) {
			return string(sum[:]), nil
		}
		return hex.EncodeToString(sum[:]), nil
	}
	builtinFuncs["sha256"] = func(vm *VM, args []any) (any, error) {
		sum := sha256.Sum256([]byte(argStr(args, 0)))
		if len(args) > 1 && argBool(args, 1) {
			return string(sum[:]), nil
		}
		return hex.EncodeToString(sum[:]), nil
	}
	builtinFuncs["crc32"] = func(vm *VM, args []any) (any, error) {
		return int64(crc32Checksum([]byte(argStr(args, 0)))), nil
	}
	builtinFuncs["str_word_count"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		re := regexp.MustCompile(`[A-Za-z']+`)
		words := re.FindAllString(s, -1)
		return int64(len(words)), nil
	}
	builtinFuncs["wordwrap"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		width := 75
		if len(args) > 1 {
			width = int(argInt(args, 1))
		}
		breakStr := "\n"
		if len(args) > 2 {
			breakStr = argStr(args, 2)
		}
		cut := false
		if len(args) > 3 {
			cut = argBool(args, 3)
		}
		words := strings.Fields(s)
		var lines []string
		cur := ""
		for _, w := range words {
			if cur == "" {
				cur = w
				continue
			}
			if len(cur)+1+len(w) <= width {
				cur += " " + w
			} else {
				lines = append(lines, cur)
				cur = w
			}
		}
		if cur != "" {
			lines = append(lines, cur)
		}
		_ = cut
		return strings.Join(lines, breakStr), nil
	}
	builtinFuncs["nl_langinfo"] = func(vm *VM, args []any) (any, error) { return "", nil }
	builtinFuncs["quoted_printable_encode"] = func(vm *VM, args []any) (any, error) { return argStr(args, 0), nil }
	builtinFuncs["str_rot13"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		var sb strings.Builder
		for _, r := range s {
			switch {
			case r >= 'a' && r <= 'z':
				sb.WriteRune('a' + (r-'a'+13)%26)
			case r >= 'A' && r <= 'Z':
				sb.WriteRune('A' + (r-'A'+13)%26)
			default:
				sb.WriteRune(r)
			}
		}
		return sb.String(), nil
	}
	builtinFuncs["strcmp"] = func(vm *VM, args []any) (any, error) {
		return int64(strings.Compare(argStr(args, 0), argStr(args, 1))), nil
	}
	builtinFuncs["strcasecmp"] = func(vm *VM, args []any) (any, error) {
		return int64(strings.Compare(strings.ToLower(argStr(args, 0)), strings.ToLower(argStr(args, 1)))), nil
	}
	builtinFuncs["strncmp"] = func(vm *VM, args []any) (any, error) {
		a, b := argStr(args, 0), argStr(args, 1)
		n := int(argInt(args, 2))
		if len(a) > n {
			a = a[:n]
		}
		if len(b) > n {
			b = b[:n]
		}
		return int64(strings.Compare(a, b)), nil
	}
	builtinFuncs["strncasecmp"] = func(vm *VM, args []any) (any, error) {
		a, b := strings.ToLower(argStr(args, 0)), strings.ToLower(argStr(args, 1))
		n := int(argInt(args, 2))
		if len(a) > n {
			a = a[:n]
		}
		if len(b) > n {
			b = b[:n]
		}
		return int64(strings.Compare(a, b)), nil
	}
	builtinFuncs["strnatcmp"] = func(vm *VM, args []any) (any, error) {
		return int64(naturalCompare(argStr(args, 0), argStr(args, 1))), nil
	}
	builtinFuncs["levenshtein"] = func(vm *VM, args []any) (any, error) {
		return int64(levenshtein([]rune(argStr(args, 0)), []rune(argStr(args, 1)))), nil
	}
	builtinFuncs["similar_text"] = func(vm *VM, args []any) (any, error) {
		return int64(similarText([]rune(argStr(args, 0)), []rune(argStr(args, 1)))), nil
	}
	builtinFuncs["chunk_split"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		chunkLen := 76
		if len(args) > 1 {
			chunkLen = int(argInt(args, 1))
		}
		end := "\r\n"
		if len(args) > 2 {
			end = argStr(args, 2)
		}
		if chunkLen < 1 {
			chunkLen = 1
		}
		var sb strings.Builder
		for i := 0; i < len(s); i += chunkLen {
			j := i + chunkLen
			if j > len(s) {
				j = len(s)
			}
			sb.WriteString(s[i:j])
			sb.WriteString(end)
		}
		return sb.String(), nil
	}
	builtinFuncs["str_ireplace"] = builtinFuncs["str_ireplace"]
	builtinFuncs["str_shuffle"] = func(vm *VM, args []any) (any, error) {
		r := []rune(argStr(args, 0))
		vm.rand.Shuffle(len(r), func(i, j int) { r[i], r[j] = r[j], r[i] })
		return string(r), nil
	}
	builtinFuncs["lcg_value"] = func(vm *VM, args []any) (any, error) {
		return vm.rand.Float64(), nil
	}
	builtinFuncs["count_chars"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		arr := value.NewArray()
		for i := 0; i < 256; i++ {
			arr.Set(int64(i), int64(0))
		}
		for i := 0; i < len(s); i++ {
			v, _ := arr.Get(int64(s[i]))
			arr.Set(int64(s[i]), ToInt(v)+1)
		}
		return arr, nil
	}
	builtinFuncs["strpbrk"] = func(vm *VM, args []any) (any, error) {
		s, chars := argStr(args, 0), argStr(args, 1)
		idx := strings.IndexAny(s, chars)
		if idx < 0 {
			return false, nil
		}
		return s[idx:], nil
	}
	builtinFuncs["strspn"] = func(vm *VM, args []any) (any, error) {
		s, chars := argStr(args, 0), argStr(args, 1)
		n := 0
		for n < len(s) && strings.IndexByte(chars, s[n]) >= 0 {
			n++
		}
		return int64(n), nil
	}
	builtinFuncs["strcspn"] = func(vm *VM, args []any) (any, error) {
		s, chars := argStr(args, 0), argStr(args, 1)
		n := 0
		for n < len(s) && strings.IndexByte(chars, s[n]) < 0 {
			n++
		}
		return int64(n), nil
	}
	builtinFuncs["strrev"] = builtinFuncs["strrev"]
	builtinFuncs["substr_count"] = func(vm *VM, args []any) (any, error) {
		return int64(strings.Count(argStr(args, 0), argStr(args, 1))), nil
	}
	builtinFuncs["substr_compare"] = func(vm *VM, args []any) (any, error) {
		a, b := argStr(args, 0), argStr(args, 1)
		off := int(argInt(args, 2))
		length := len(b)
		if len(args) > 3 && args[3] != nil {
			length = int(argInt(args, 3))
		}
		if off > len(a) {
			return int64(len(a) - off), nil
		}
		end := off + length
		if end > len(a) {
			end = len(a)
		}
		return int64(strings.Compare(a[off:end], b)), nil
	}
	builtinFuncs["ucwords"] = builtinFuncs["ucwords"]
	builtinFuncs["convert_uuencode"] = func(vm *VM, args []any) (any, error) { return argStr(args, 0), nil }
	builtinFuncs["convert_uudecode"] = func(vm *VM, args []any) (any, error) { return argStr(args, 0), nil }
	builtinFuncs["convert_cyr_string"] = func(vm *VM, args []any) (any, error) { return argStr(args, 0), nil }
	builtinFuncs["soundex"] = func(vm *VM, args []any) (any, error) { return soundex(argStr(args, 0)), nil }
	builtinFuncs["metaphone"] = func(vm *VM, args []any) (any, error) { return strings.ToUpper(argStr(args, 0)), nil }
	builtinFuncs["str_getcsv"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		sep := ","
		if len(args) > 1 {
			sep = argStr(args, 1)
		}
		parts := strings.Split(s, sep)
		arr := value.NewArray()
		for _, p := range parts {
			p = strings.Trim(p, "\"'")
			arr.Append(p)
		}
		return arr, nil
	}
	// ---------- ctype 字符类型函数 ----------
	builtinFuncs["ctype_digit"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if s == "" {
			return false, nil
		}
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return false, nil
			}
		}
		return true, nil
	}
	builtinFuncs["ctype_alpha"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if s == "" {
			return false, nil
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
				return false, nil
			}
		}
		return true, nil
	}
	builtinFuncs["ctype_alnum"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if s == "" {
			return false, nil
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
				return false, nil
			}
		}
		return true, nil
	}
	builtinFuncs["ctype_space"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if s == "" {
			return false, nil
		}
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case ' ', '\t', '\n', '\r', '\v', '\f':
			default:
				return false, nil
			}
		}
		return true, nil
	}
	builtinFuncs["ctype_upper"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if s == "" {
			return false, nil
		}
		for i := 0; i < len(s); i++ {
			if s[i] < 'A' || s[i] > 'Z' {
				return false, nil
			}
		}
		return true, nil
	}
	builtinFuncs["ctype_lower"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if s == "" {
			return false, nil
		}
		for i := 0; i < len(s); i++ {
			if s[i] < 'a' || s[i] > 'z' {
				return false, nil
			}
		}
		return true, nil
	}
	builtinFuncs["ctype_punct"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if s == "" {
			return false, nil
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == ' ' {
				return false, nil
			}
		}
		return true, nil
	}
	builtinFuncs["ctype_xdigit"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if s == "" {
			return false, nil
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false, nil
			}
		}
		return true, nil
	}
	builtinFuncs["str_word_count"] = builtinFuncs["str_word_count"]
	builtinFuncs["mb_strwidth"] = func(vm *VM, args []any) (any, error) {
		return int64(len(argStr(args, 0))), nil
	}
	builtinFuncs["strrev"] = builtinFuncs["strrev"]
	builtinFuncs["str_word_count"] = builtinFuncs["str_word_count"]
	builtinFuncs["strftime"] = func(vm *VM, args []any) (any, error) {
		return time.Now().Format("Mon Jan _2 15:04:05 2006"), nil
	}
	builtinFuncs["gmstrftime"] = builtinFuncs["strftime"]
	builtinFuncs["str_getcsv"] = builtinFuncs["str_getcsv"]
	builtinFuncs["mb_substr_count"] = builtinFuncs["substr_count"]
	builtinFuncs["mb_str_split"] = func(vm *VM, args []any) (any, error) {
		r := []rune(argStr(args, 0))
		n := 1
		if len(args) > 1 {
			n = int(argInt(args, 1))
		}
		arr := value.NewArray()
		for i := 0; i < len(r); i += n {
			j := i + n
			if j > len(r) {
				j = len(r)
			}
			arr.Append(string(r[i:j]))
		}
		return arr, nil
	}
	builtinFuncs["mb_strtolower"] = builtinFuncs["mb_strtolower"]
	builtinFuncs["mb_strtoupper"] = builtinFuncs["mb_strtoupper"]
	builtinFuncs["mb_strrev"] = builtinFuncs["strrev"]
	builtinFuncs["mb_convert_case"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		mode := 0
		if len(args) > 1 {
			mode = int(argInt(args, 1))
		}
		switch mode {
		case 1:
			return strings.ToUpper(s), nil
		case 2:
			return strings.ToLower(s), nil
		case 0:
			return strings.ToUpper(s[:1]) + s[1:], nil
		}
		return s, nil
	}
	builtinFuncs["preg_quote"] = func(vm *VM, args []any) (any, error) {
		return regexp.QuoteMeta(argStr(args, 0)), nil
	}
	builtinFuncs["wordwrap"] = builtinFuncs["wordwrap"]
	builtinFuncs["strtr"] = builtinFuncs["strtr"]
	builtinFuncs["hebrev"] = func(vm *VM, args []any) (any, error) { return argStr(args, 0), nil }
	builtinFuncs["convert_cyr_string"] = builtinFuncs["convert_cyr_string"]
	builtinFuncs["get_html_translation_table"] = func(vm *VM, args []any) (any, error) { return value.NewArray(), nil }
	builtinFuncs["str_split"] = builtinFuncs["str_split"]
	builtinFuncs["trim"] = builtinFuncs["trim"]
	builtinFuncs["strnatcasecmp"] = func(vm *VM, args []any) (any, error) {
		return int64(naturalCompare(strings.ToLower(argStr(args, 0)), strings.ToLower(argStr(args, 1)))), nil
	}
	builtinFuncs["str_word_count"] = builtinFuncs["str_word_count"]
	builtinFuncs["wordwrap"] = builtinFuncs["wordwrap"]
}

// phpSprintf 实现 PHP 的 sprintf（支持 %s %d %f %x %X %o %b %c %% %e %E %g %G 及宽度精度）。
func phpSprintf(format string, args []any) string {
	var sb strings.Builder
	ai := 0
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			sb.WriteByte(format[i])
			continue
		}
		i++
		if i >= len(format) {
			sb.WriteByte('%')
			break
		}
		if format[i] == '%' {
			sb.WriteByte('%')
			continue
		}
		// 解析格式说明符：位置参数、标志、宽度、精度
		start := i
		// 位置参数 %1$s
		pos := -1
		j := i
		for j < len(format) && format[j] >= '0' && format[j] <= '9' {
			j++
		}
		if j < len(format) && format[j] == '$' && j > i {
			pos, _ = strconv.Atoi(format[i:j])
			i = j + 1
		}
		// 标志
		flags := ""
		for i < len(format) && strings.ContainsRune("-+ 0'#", rune(format[i])) {
			flags += string(format[i])
			i++
		}
		// 宽度
		wStart := i
		for i < len(format) && format[i] >= '0' && format[i] <= '9' {
			i++
		}
		width, _ := strconv.Atoi(format[wStart:i])
		// 精度
		prec := -1
		if i < len(format) && format[i] == '.' {
			i++
			pStart := i
			for i < len(format) && format[i] >= '0' && format[i] <= '9' {
				i++
			}
			prec, _ = strconv.Atoi(format[pStart:i])
		}
		if i >= len(format) {
			sb.WriteString(format[start-1:])
			break
		}
		spec := format[i]
		var val any
		if pos > 0 {
			val = arg(args, pos-1)
		} else {
			val = arg(args, ai)
			ai++
		}
		var out string
		switch spec {
		case 's':
			out = ToString(val)
			if prec >= 0 && len(out) > prec {
				out = out[:prec]
			}
		case 'd', 'i':
			out = strconv.FormatInt(ToInt(val), 10)
		case 'u':
			out = strconv.FormatUint(uint64(ToInt(val)), 10)
		case 'f', 'F':
			p := 6
			if prec >= 0 {
				p = prec
			}
			out = strconv.FormatFloat(ToFloat(val), 'f', p, 64)
		case 'e', 'E':
			p := 6
			if prec >= 0 {
				p = prec
			}
			out = strconv.FormatFloat(ToFloat(val), byte(spec), p, 64)
		case 'g', 'G':
			p := 6
			if prec >= 0 {
				p = prec
			}
			out = strconv.FormatFloat(ToFloat(val), byte(spec), p, 64)
		case 'x':
			out = strconv.FormatInt(ToInt(val), 16)
		case 'X':
			out = strings.ToUpper(strconv.FormatInt(ToInt(val), 16))
		case 'o':
			out = strconv.FormatInt(ToInt(val), 8)
		case 'b':
			out = strconv.FormatInt(ToInt(val), 2)
		case 'c':
			out = string([]byte{byte(ToInt(val))})
		default:
			out = ToString(val)
		}
		// 填充宽度
		if width > len(out) {
			pad := byte(' ')
			if strings.Contains(flags, "0") && !strings.Contains(flags, "-") {
				pad = '0'
			}
			fill := strings.Repeat(string(pad), width-len(out))
			if strings.Contains(flags, "-") {
				out = out + fill
			} else if pad == '0' && (strings.HasPrefix(out, "-") || strings.HasPrefix(out, "+")) {
				out = out[:1] + fill + out[1:]
			} else {
				out = fill + out
			}
		}
		sb.WriteString(out)
	}
	return sb.String()
}

// urlEncode 实现 urlencode（空格转 +）与 rawurlencode（空格转 %20）。
func urlEncode(s string, plusSpace bool) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			sb.WriteByte(c)
		} else if c == ' ' && plusSpace {
			sb.WriteByte('+')
		} else {
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	return sb.String()
}

// urlDecode 实现 urldecode / rawurldecode。
func urlDecode(s string, plusSpace bool) (string, error) {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '+' && plusSpace {
			sb.WriteByte(' ')
		} else if c == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				sb.WriteByte(byte(v))
				i += 2
				continue
			}
			sb.WriteByte(c)
		} else {
			sb.WriteByte(c)
		}
	}
	return sb.String(), nil
}

// naturalCompare 实现自然排序比较。
func naturalCompare(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	i, j := 0, 0
	for i < len(ra) && j < len(rb) {
		if unicode.IsDigit(ra[i]) && unicode.IsDigit(rb[j]) {
			ni, nj := 0, 0
			for i < len(ra) && unicode.IsDigit(ra[i]) {
				ni = ni*10 + int(ra[i]-'0')
				i++
			}
			for j < len(rb) && unicode.IsDigit(rb[j]) {
				nj = nj*10 + int(rb[j]-'0')
				j++
			}
			if ni != nj {
				if ni < nj {
					return -1
				}
				return 1
			}
			continue
		}
		if ra[i] != rb[j] {
			if ra[i] < rb[j] {
				return -1
			}
			return 1
		}
		i++
		j++
	}
	if len(ra)-i < len(rb)-j {
		return -1
	}
	if len(ra)-i > len(rb)-j {
		return 1
	}
	return 0
}

// levenshtein 计算编辑距离。
func levenshtein(a, b []rune) int {
	n, m := len(a), len(b)
	prev := make([]int, m+1)
	cur := make([]int, m+1)
	for j := 0; j <= m; j++ {
		prev[j] = j
	}
	for i := 1; i <= n; i++ {
		cur[0] = i
		for j := 1; j <= m; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[m]
}

func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}

// similarText 返回最长公共子串长度（简化版）。
func similarText(a, b []rune) int {
	best := 0
	for i := 0; i < len(a); i++ {
		for j := 0; j < len(b); j++ {
			k := 0
			for i+k < len(a) && j+k < len(b) && a[i+k] == b[j+k] {
				k++
			}
			if k > best {
				best = k
			}
		}
	}
	return best
}

// crc32Checksum 计算 CRC32。
func crc32Checksum(data []byte) uint32 {
	var crc uint32 = 0xFFFFFFFF
	for _, b := range data {
		crc ^= uint32(b)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0xEDB88320
			} else {
				crc >>= 1
			}
		}
	}
	return ^crc
}

// soundex 生成 Soundex 编码。
func soundex(s string) string {
	s = strings.ToUpper(s)
	if s == "" {
		return ""
	}
	code := func(c byte) byte {
		switch c {
		case 'B', 'F', 'P', 'V':
			return '1'
		case 'C', 'G', 'J', 'K', 'Q', 'S', 'X', 'Z':
			return '2'
		case 'D', 'T':
			return '3'
		case 'L':
			return '4'
		case 'M', 'N':
			return '5'
		case 'R':
			return '6'
		}
		return 0
	}
	out := []byte{s[0]}
	prev := code(s[0])
	for i := 1; i < len(s) && len(out) < 4; i++ {
		c := code(s[i])
		if c != 0 && c != prev {
			out = append(out, c)
		}
		prev = c
	}
	for len(out) < 4 {
		out = append(out, '0')
	}
	return string(out)
}

// 确保 math/rand 等导入被使用
var _ = rand.Int
var _ = bufio.NewReader
var _ = io.EOF
var _ = os.Stdout
var _ = filepath.Base
var _ = json.Marshal
var _ = fmt.Sprintf
var _ = math.Pi
var _ = sort.Ints
var _ = time.Now
var _ = md5.Sum
