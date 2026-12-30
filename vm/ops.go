package vm

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"phpc/value"
)

// NormalizeArrayKey 按 PHP 规则规范化数组键（与 value.NormalizeKey 一致）。
func NormalizeArrayKey(k any) any {
	return value.NormalizeKey(k)
}

// typeName 返回 PHP 的 gettype 风格类型名。
func typeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case int64:
		return "integer"
	case float64:
		return "double"
	case string:
		return "string"
	case *value.Array:
		return "array"
	case *Object:
		return "object"
	case *Closure:
		return "object"
	case Undefined:
		return "null"
	}
	return "unknown"
}

// isBoolLike 判断是否应走逻辑与分支。
func isBoolLike(v any) bool {
	_, ok := v.(bool)
	return ok
}

// parseNumericString 尝试把字符串解析为数字（PHP 规则：允许前导空白与尾部空白）。
func parseNumericString(s string) (any, bool) {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil, false
	}
	// 整数
	if n, err := strconv.ParseInt(t, 10, 64); err == nil {
		return n, true
	}
	// 浮点（含科学计数法）
	if strings.ContainsAny(t, ".eE") {
		if f, err := strconv.ParseFloat(t, 64); err == nil {
			return f, true
		}
	}
	return nil, false
}

// ToBool 实现 PHP 的布尔转换规则。
func ToBool(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case Undefined:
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
	case *Object:
		return true
	case *Closure:
		return true
	}
	return true
}

// ToInt 实现 PHP 的整数转换规则。
func ToInt(v any) int64 {
	switch x := v.(type) {
	case nil, Undefined:
		return 0
	case bool:
		if x {
			return 1
		}
		return 0
	case int64:
		return x
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0
		}
		return int64(x)
	case string:
		if n, ok := parseNumericString(x); ok {
			switch t := n.(type) {
			case int64:
				return t
			case float64:
				return int64(t)
			}
		}
		// 字符串转整数：取前导数字部分
		return leadingInt(x)
	case *value.Array:
		if x.Len() > 0 {
			return 1
		}
		return 0
	case *Object:
		return 1
	case *Closure:
		return 1
	}
	return 0
}

// leadingInt 解析字符串开头的整数部分（PHP 字符串转整数的行为）。
func leadingInt(s string) int64 {
	s = strings.TrimLeft(s, " \t\n\r\v\f")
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
	n, _ := strconv.ParseInt(s[:i], 10, 64)
	return n
}

// ToFloat 实现 PHP 的浮点转换规则。
func ToFloat(v any) float64 {
	switch x := v.(type) {
	case nil, Undefined:
		return 0
	case bool:
		if x {
			return 1
		}
		return 0
	case int64:
		return float64(x)
	case float64:
		return x
	case string:
		if n, ok := parseNumericString(x); ok {
			switch t := n.(type) {
			case int64:
				return float64(t)
			case float64:
				return t
			}
		}
		return float64(leadingInt(x))
	case *value.Array:
		if x.Len() > 0 {
			return 1
		}
		return 0
	case *Object:
		return 1
	case *Closure:
		return 1
	}
	return 0
}

// ToNumber 把值转成 int64 或 float64（用于算术运算）。
func ToNumber(v any) any {
	switch x := v.(type) {
	case int64:
		return x
	case float64:
		return x
	case bool:
		if x {
			return int64(1)
		}
		return int64(0)
	case nil, Undefined:
		return int64(0)
	case string:
		if n, ok := parseNumericString(x); ok {
			return n
		}
		return int64(0)
	case *value.Array:
		if x.Len() > 0 {
			return int64(1)
		}
		return int64(0)
	}
	return int64(1)
}

// ToString 实现 PHP 的字符串转换规则。
func ToString(v any) string {
	switch x := v.(type) {
	case nil, Undefined:
		return ""
	case bool:
		if x {
			return "1"
		}
		return ""
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return formatFloat(x)
	case string:
		return x
	case *value.Array:
		return "Array"
	case *Object:
		// 若对象有 __toString 方法，由虚拟机调用（这里通过全局钩子）
		if toStringHook != nil {
			if s, ok := toStringHook(x); ok {
				return s
			}
		}
		return "Object"
	case *Closure:
		return "Closure"
	case *concatenationResult:
		return x.String()
	}
	return fmt.Sprintf("%v", v)
}

// concatenationResult 表示尚未“物化”的字符串拼接结果：
// parts 是按顺序拼接的片段。这样 `$s .= "x"` 可以 O(1) 追加片段，
// 只有在需要真正的字符串值（ToString / len / 比较 / 输出等）时才物化为 string，
// 从而避免 Go 字符串不可变导致的 O(n²) 复制的拷贝。
type concatenationResult struct {
	parts []string
}

// String 物化为普通字符串。
func (c *concatenationResult) String() string {
	return strings.Join(c.parts, "")
}

// concatStrings 拼接两个已转成字符串的值。
// 如果左边是延迟拼接结果，则原地追加片段（O(1)）；否则新建一个延迟结果。
func concatStrings(a, b string) any {
	return &concatenationResult{parts: []string{a, b}}
}

// appendToStringCell 把 s 追加到变量单元中的字符串（用于 .= 运算符）。
// 若当前值是延迟拼接结果，则原地追加片段；若当前是普通字符串，则转成延迟结果。
func appendToStringCell(cell *Cell, s string) {
	switch cur := cell.Val.(type) {
	case *concatenationResult:
		cur.parts = append(cur.parts, s)
	case nil:
		cell.Val = s
	case string:
		cell.Val = &concatenationResult{parts: []string{cur, s}}
	default:
		cell.Val = ToString(cur) + s
	}
}

// toStringHook 由 vm 包初始化时注入，用于 ToString 调用对象的 __toString 方法。
var toStringHook func(o *Object) (string, bool)

// formatFloat 按 PHP 的 float 转字符串规则格式化（precision=14，去尾零）。
func formatFloat(f float64) string {
	if math.IsNaN(f) {
		return "NAN"
	}
	if math.IsInf(f, 1) {
		return "INF"
	}
	if math.IsInf(f, -1) {
		return "-INF"
	}
	s := strconv.FormatFloat(f, 'G', 14, 64)
	// 确保 1.0 输出为 "1" 而不是 "1"（G 格式已处理）；科学计数法转小写 e
	s = strings.Replace(s, "E", "E", 1)
	return s
}

// ToArray 把值转成数组（PHP 的 (array) 转换规则）。
func ToArray(v any) *value.Array {
	switch x := v.(type) {
	case *value.Array:
		return x
	case nil, Undefined:
		return value.NewArray()
	case *Object:
		arr := value.NewArray()
		for k, c := range x.Props {
			arr.Set(k, cloneVal(c.Val))
		}
		return arr
	default:
		arr := value.NewArray()
		arr.Append(v)
		return arr
	}
}

// binaryArith 执行算术运算（+ - * / % **）。
func (vm *VM) binaryArith(op string, a, b any) (any, error) {
	// 特殊：+ 用于数组并集
	if op == "+" {
		if aa, ok := a.(*value.Array); ok {
			if bb, ok := b.(*value.Array); ok {
				res := aa.Clone()
				for _, k := range bb.Keys() {
					if !res.Has(k) {
						v, _ := bb.Get(k)
						res.Set(k, cloneVal(v))
					}
				}
				return res, nil
			}
		}
	}
	// 字符串参与算术时按数字解析
	na := ToNumber(a)
	nb := ToNumber(b)
	// 只要有一边是 float 就走浮点运算（除法除外）
	_, af := na.(float64)
	_, bf := nb.(float64)
	if op == "/" {
		fa := ToFloat(na)
		fb := ToFloat(nb)
		if fb == 0 {
			return nil, vm.throwNew("DivisionByZeroError", "Division by zero")
		}
		r := fa / fb
		// 能整除时返回 int（PHP 的 / 总是返回 float，除非两边都是整数且整除？不，PHP 的 / 总是 float）
		return r, nil
	}
	if op == "%" {
		ib := ToInt(nb)
		if ib == 0 {
			return nil, vm.throwNew("DivisionByZeroError", "Modulo by zero")
		}
		return ToInt(na) % ib, nil
	}
	if op == "**" {
		fa, fb := ToFloat(na), ToFloat(nb)
		r := math.Pow(fa, fb)
		// 整数次幂且结果在 int64 范围时返回整数
		if !af && !bf && ToFloat(nb) >= 0 {
			ir := int64(r)
			if float64(ir) == r && r >= math.MinInt64 && r <= math.MaxInt64 {
				return ir, nil
			}
		}
		return r, nil
	}
	if af || bf {
		fa, fb := ToFloat(na), ToFloat(nb)
		switch op {
		case "+":
			return fa + fb, nil
		case "-":
			return fa - fb, nil
		case "*":
			return fa * fb, nil
		}
	}
	ia, ib := na.(int64), nb.(int64)
	switch op {
	case "+":
		return ia + ib, nil
	case "-":
		return ia - ib, nil
	case "*":
		return ia * ib, nil
	}
	return nil, fmt.Errorf("不支持的算术运算 %s", op)
}

// strictEqual 实现 === 比较。
func (vm *VM) strictEqual(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case Undefined:
		return false
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case int64:
		y, ok := b.(int64)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	}
	// 数组与对象按引用比较（PHP 中 === 要求是同一实例）
	return a == b
}

// looseEqual 实现 == 比较。
func (vm *VM) looseEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		// null 与 false、0、""、[] 相等
		other := a
		if a == nil {
			other = b
		}
		switch other.(type) {
		case bool, int64, float64, string, *value.Array:
			return !ToBool(other)
		}
		return false
	}
	// 布尔与任何值比较：都转成布尔
	if _, ok := a.(bool); ok {
		return ToBool(a) == ToBool(b)
	}
	if _, ok := b.(bool); ok {
		return ToBool(a) == ToBool(b)
	}
	// 数字与数字
	if isNumeric(a) && isNumeric(b) {
		return ToFloat(a) == ToFloat(b)
	}
	// 数字与数字字符串
	if isNumeric(a) {
		if s, ok := b.(string); ok {
			if n, ok := parseNumericString(s); ok {
				return ToFloat(a) == ToFloat(n)
			}
			// PHP 8：非数字字符串与数字比较时把数字转字符串
			return ToString(a) == s
		}
	}
	if isNumeric(b) {
		if s, ok := a.(string); ok {
			if n, ok := parseNumericString(s); ok {
				return ToFloat(b) == ToFloat(n)
			}
			return s == ToString(b)
		}
	}
	// 字符串与字符串
	if sa, ok := a.(string); ok {
		if sb, ok := b.(string); ok {
			if na, oka := parseNumericString(sa); oka {
				if nb, okb := parseNumericString(sb); okb {
					return ToFloat(na) == ToFloat(nb)
				}
			}
			return sa == sb
		}
	}
	// 数组与数组：键值对相同
	if aa, ok := a.(*value.Array); ok {
		if bb, ok := b.(*value.Array); ok {
			if aa.Len() != bb.Len() {
				return false
			}
			for _, k := range aa.Keys() {
				bv, exists := bb.Get(k)
				if !exists {
					return false
				}
				av, _ := aa.Get(k)
				if !vm.looseEqual(av, bv) {
					return false
				}
			}
			return true
		}
	}
	// 对象
	if oa, ok := a.(*Object); ok {
		if ob, ok := b.(*Object); ok {
			if oa == ob {
				return true
			}
			if oa.Class != ob.Class {
				return false
			}
			if len(oa.Props) != len(ob.Props) {
				return false
			}
			for k, c := range oa.Props {
				oc, ok := ob.Props[k]
				if !ok || !vm.looseEqual(c.Val, oc.Val) {
					return false
				}
			}
			return true
		}
	}
	return false
}

// isNumeric 判断值是否是数字或数字字符串。
func isNumeric(v any) bool {
	switch x := v.(type) {
	case int64, float64:
		return true
	case string:
		_, ok := parseNumericString(x)
		return ok
	}
	return false
}

// compare 实现 PHP 的 <=> 比较，返回 -1/0/1。
func (vm *VM) compare(a, b any) int {
	// 数字比较
	if isNumeric(a) && isNumeric(b) {
		fa, fb := ToFloat(a), ToFloat(b)
		if fa < fb {
			return -1
		}
		if fa > fb {
			return 1
		}
		return 0
	}
	// 字符串比较（数字与数字字符串混合）
	if sa, ok := a.(string); ok {
		if sb, ok := b.(string); ok {
			if na, oka := parseNumericString(sa); oka {
				if nb, okb := parseNumericString(sb); okb {
					return cmpFloat(ToFloat(na), ToFloat(nb))
				}
			}
			return strings.Compare(sa, sb)
		}
	}
	if isNumeric(a) && isNumeric(b) {
		return cmpFloat(ToFloat(a), ToFloat(b))
	}
	// 数字与非数字字符串：PHP 8 转字符串比较
	if isNumeric(a) {
		if sb, ok := b.(string); ok {
			return strings.Compare(ToString(a), sb)
		}
	}
	if isNumeric(b) {
		if sa, ok := a.(string); ok {
			return strings.Compare(sa, ToString(b))
		}
	}
	// bool / null
	switch x := a.(type) {
	case nil:
		return -1
	case bool:
		return cmpInt(boolToInt(x), boolToInt(ToBool(b)))
	}
	if _, ok := b.(bool); ok {
		return cmpInt(boolToInt(ToBool(a)), boolToInt(ToBool(b)))
	}
	// 数组比较：元素个数，然后逐个比较
	if aa, ok := a.(*value.Array); ok {
		if bb, ok := b.(*value.Array); ok {
			if aa.Len() != bb.Len() {
				return cmpInt(int64(aa.Len()), int64(bb.Len()))
			}
			for _, k := range aa.Keys() {
				av, _ := aa.Get(k)
				bv, exists := bb.Get(k)
				if !exists {
					return 1
				}
				if c := vm.compare(av, bv); c != 0 {
					return c
				}
			}
			return 0
		}
	}
	// 对象比较属性
	if oa, ok := a.(*Object); ok {
		if ob, ok := b.(*Object); ok {
			if oa.Class != ob.Class {
				return -1
			}
			if len(oa.Props) != len(ob.Props) {
				return cmpInt(int64(len(oa.Props)), int64(len(ob.Props)))
			}
			for k, c := range oa.Props {
				oc, ok := ob.Props[k]
				if !ok {
					return 1
				}
				if r := vm.compare(c.Val, oc.Val); r != 0 {
					return r
				}
			}
			return 0
		}
	}
	return strings.Compare(ToString(a), ToString(b))
}

func cmpFloat(a, b float64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func cmpInt(a, b int64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func boolToInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// indexGet 读取下标 $container[key]。
func (vm *VM) indexGet(container, key any, quiet bool) (any, error) {
	switch c := container.(type) {
	case *value.Array:
		v, ok := c.Get(NormalizeArrayKey(deref(key)))
		if !ok {
			if quiet {
				return Undefined{}, nil
			}
			return nil, nil // PHP 8 未定义下标是 Warning，值返回 null
		}
		return cloneVal(v), nil
	case string:
		// 字符串下标：返回单字符字符串
		idx := int(ToInt(deref(key)))
		if idx < 0 {
			idx = len(c) + idx
		}
		if idx < 0 || idx >= len(c) {
			if quiet {
				return Undefined{}, nil
			}
			return "", nil
		}
		return string(c[idx]), nil
	case nil:
		if quiet {
			return Undefined{}, nil
		}
		return nil, nil
	case *Object:
		// ArrayAccess
		if m := c.Class.lookupMethod("offsetGet"); m != nil {
			return vm.invokeMethod(c, m, []any{key})
		}
		return nil, vm.throwNew("Error", "Cannot use object of type "+c.Class.Name+" as array")
	case Undefined:
		return Undefined{}, nil
	}
	if quiet {
		return Undefined{}, nil
	}
	return nil, nil
}

// indexSet 设置下标 $container[key] = val，返回设置后的容器（值语义：数组写时复制）。
func (vm *VM) indexSet(container, key, val any) (any, error) {
	switch c := container.(type) {
	case *value.Array:
		arr := c.Clone()
		arr.Set(NormalizeArrayKey(deref(key)), cloneVal(val))
		return arr, nil
	case string:
		// 字符串下标赋值：修改对应字节
		s := c
		idx := int(ToInt(deref(key)))
		if idx < 0 {
			idx = len(s) + idx
		}
		bs := []byte(s)
		for len(bs) <= idx {
			bs = append(bs, ' ')
		}
		v := ToString(deref(val))
		if idx >= 0 {
			if len(v) > 0 {
				bs[idx] = v[0]
			} else {
				bs[idx] = 0
			}
		}
		return string(bs), nil
	case nil, Undefined:
		arr := value.NewArray()
		arr.Set(NormalizeArrayKey(deref(key)), cloneVal(val))
		return arr, nil
	case *Object:
		if m := c.Class.lookupMethod("offsetSet"); m != nil {
			_, err := vm.invokeMethod(c, m, []any{key, val})
			return c, err
		}
		return nil, vm.throwNew("Error", "Cannot use object of type "+c.Class.Name+" as array")
	}
	return nil, vm.throwNew("Error", "Cannot use a scalar value as an array")
}

// indexAppend 追加 $container[] = val。
func (vm *VM) indexAppend(container, val any) (any, error) {
	switch c := container.(type) {
	case *value.Array:
		arr := c.Clone()
		arr.Append(cloneVal(val))
		return arr, nil
	case nil, Undefined:
		arr := value.NewArray()
		arr.Append(cloneVal(val))
		return arr, nil
	case *Object:
		if m := c.Class.lookupMethod("offsetSet"); m != nil {
			_, err := vm.invokeMethod(c, m, []any{nil, val})
			return c, err
		}
		return nil, vm.throwNew("Error", "Cannot use object of type "+c.Class.Name+" as array")
	}
	return nil, vm.throwNew("Error", "Cannot use a scalar value as an array")
}

// propGet 读取属性 $obj->name（含魔术方法 __get）。
func (vm *VM) propGet(objVal any, name string, quiet bool) (any, error) {
	switch o := objVal.(type) {
	case *Object:
		if c, ok := o.Props[name]; ok {
			return cloneVal(c.Val), nil
		}
		if m := o.Class.lookupMethod("__get"); m != nil {
			return vm.invokeMethod(o, m, []any{name})
		}
		if quiet {
			return Undefined{}, nil
		}
		return nil, nil
	case nil:
		if quiet {
			return Undefined{}, nil
		}
		return nil, nil
	}
	if quiet {
		return Undefined{}, nil
	}
	return nil, vm.throwNew("Error", "Attempt to read property \""+name+"\" on "+typeName(objVal))
}

// propSet 设置属性 $obj->name = val（含魔术方法 __set）。
func (vm *VM) propSet(objVal any, name string, val any) (any, error) {
	o, ok := objVal.(*Object)
	if !ok {
		return nil, vm.throwNew("Error", "Attempt to assign property \""+name+"\" on "+typeName(objVal))
	}
	if m := o.Class.lookupMethod("__set"); m != nil {
		if _, exists := o.Props[name]; !exists {
			_, err := vm.invokeMethod(o, m, []any{name, val})
			return cloneVal(val), err
		}
	}
	// 注意：魔术方法通过 $this->data[$k] = $v 写入私有属性时，属性是引用语义，
	// 因此 OpPropGet 返回的是属性单元中的值（数组写时复制），写入需要回写。
	// 为支持 $this->data[$k] = $v 这类对属性数组的修改，propSet 需要与 propGet 一致地
	// 直接操作属性单元。这里的 propGet 返回 Cell 内部值的克隆，导致 $this->data 的
	// 下标赋值不会写回。解决：编译器的属性下标赋值走 compileIndexAssignGeneric，
	// 它把根对象求值到临时槽，之后通过 PropSet 写回属性 —— 需要 propGet 返回属性单元本身。
	// 简化方案：让 propGet 对数组属性返回 Cell 内部的数组引用（不克隆），由写时复制语义保证安全。
	if c, ok := o.Props[name]; ok {
		c.Val = cloneVal(val)
	} else {
		o.Props[name] = &Cell{Val: cloneVal(val)}
	}
	return cloneVal(val), nil
}

// incrementString 实现 PHP 的字符串自增（a -> b, z -> aa, az -> ba）。
func incrementString(s string) string {
	if s == "" {
		return "1"
	}
	bs := []byte(s)
	i := len(bs) - 1
	for i >= 0 {
		c := bs[i]
		if c >= 'a' && c < 'z' {
			bs[i] = c + 1
			return string(bs)
		}
		if c == 'z' {
			bs[i] = 'a'
			i--
			continue
		}
		if c >= 'A' && c < 'Z' {
			bs[i] = c + 1
			return string(bs)
		}
		if c == 'Z' {
			bs[i] = 'A'
			i--
			continue
		}
		if c >= '0' && c < '9' {
			bs[i] = c + 1
			return string(bs)
		}
		if c == '9' {
			bs[i] = '0'
			i--
			continue
		}
		return string(bs)
	}
	// 所有字符都进位：在前面加 'a' 或 '1'
	if bs[0] == 'a' || bs[0] == 'A' {
		return string(bs[0]-32+0) + string(bs) // 大写 A -> a... 简化
	}
	return "1" + string(bs)
}

// sortedKeys 返回按键排序的键列表（供 ksort 等使用）。
func sortedKeys(arr *value.Array, cmp func(a, b any) bool) []any {
	keys := arr.Keys()
	sort.SliceStable(keys, func(i, j int) bool { return cmp(keys[i], keys[j]) })
	return keys
}
