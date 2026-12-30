package vm

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"phpc/value"
)

// ---------- 数学函数 ----------

func registerMathFuncs() {
	builtinFuncs["abs"] = func(vm *VM, args []any) (any, error) {
		switch x := arg(args, 0).(type) {
		case int64:
			if x < 0 {
				return -x, nil
			}
			return x, nil
		case float64:
			return math.Abs(x), nil
		}
		return arg(args, 0), nil
	}
	unaryFloat := func(name string, f func(float64) float64) {
		builtinFuncs[name] = func(vm *VM, args []any) (any, error) {
			return f(argFloat(args, 0)), nil
		}
	}
	unaryFloat("sqrt", math.Sqrt)
	unaryFloat("sin", math.Sin)
	unaryFloat("cos", math.Cos)
	unaryFloat("tan", math.Tan)
	unaryFloat("asin", math.Asin)
	unaryFloat("acos", math.Acos)
	unaryFloat("atan", math.Atan)
	unaryFloat("sinh", math.Sinh)
	unaryFloat("cosh", math.Cosh)
	unaryFloat("tanh", math.Tanh)
	unaryFloat("exp", math.Exp)
	unaryFloat("log10", math.Log10)
	unaryFloat("log2", math.Log2)
	unaryFloat("deg2rad", func(x float64) float64 { return x * math.Pi / 180 })
	unaryFloat("rad2deg", func(x float64) float64 { return x * 180 / math.Pi })
	builtinFuncs["log"] = func(vm *VM, args []any) (any, error) {
		if len(args) > 1 {
			return math.Log(argFloat(args, 0)) / math.Log(argFloat(args, 1)), nil
		}
		return math.Log(argFloat(args, 0)), nil
	}
	builtinFuncs["pow"] = func(vm *VM, args []any) (any, error) {
		return math.Pow(argFloat(args, 0), argFloat(args, 1)), nil
	}
	builtinFuncs["atan2"] = func(vm *VM, args []any) (any, error) {
		return math.Atan2(argFloat(args, 0), argFloat(args, 1)), nil
	}
	builtinFuncs["floor"] = func(vm *VM, args []any) (any, error) {
		return math.Floor(argFloat(args, 0)), nil
	}
	builtinFuncs["ceil"] = func(vm *VM, args []any) (any, error) {
		return math.Ceil(argFloat(args, 0)), nil
	}
	builtinFuncs["round"] = func(vm *VM, args []any) (any, error) {
		x := argFloat(args, 0)
		prec := 0
		if len(args) > 1 {
			prec = int(argInt(args, 1))
		}
		mode := 1
		if len(args) > 2 {
			mode = int(argInt(args, 2))
		}
		p := math.Pow(10, float64(prec))
		v := x * p
		var r float64
		switch mode {
		case 2: // HALF_DOWN
			r = math.Ceil(v - 0.5)
		case 3: // HALF_EVEN
			r = math.RoundToEven(v)
		case 4: // HALF_ODD
			fl := math.Floor(v)
			if v-fl == 0.5 {
				if int64(fl)%2 == 0 {
					r = fl + 1
				} else {
					r = fl
				}
			} else {
				r = math.Round(v)
			}
		default:
			r = math.Floor(v + 0.5)
		}
		res := r / p
		if prec <= 0 && res == math.Trunc(res) && math.Abs(res) < 1e15 {
			return res, nil
		}
		return res, nil
	}
	builtinFuncs["intdiv"] = func(vm *VM, args []any) (any, error) {
		b := argInt(args, 1)
		if b == 0 {
			return nil, vm.throwNew("DivisionByZeroError", "Division by zero")
		}
		return argInt(args, 0) / b, nil
	}
	builtinFuncs["fmod"] = func(vm *VM, args []any) (any, error) {
		return math.Mod(argFloat(args, 0), argFloat(args, 1)), nil
	}
	builtinFuncs["fdiv"] = func(vm *VM, args []any) (any, error) {
		return argFloat(args, 0) / argFloat(args, 1), nil
	}
	builtinFuncs["is_nan"] = func(vm *VM, args []any) (any, error) {
		return math.IsNaN(argFloat(args, 0)), nil
	}
	builtinFuncs["is_infinite"] = func(vm *VM, args []any) (any, error) {
		return math.IsInf(argFloat(args, 0), 0), nil
	}
	builtinFuncs["is_finite"] = func(vm *VM, args []any) (any, error) {
		return !math.IsInf(argFloat(args, 0), 0) && !math.IsNaN(argFloat(args, 0)), nil
	}
	builtinFuncs["hypot"] = func(vm *VM, args []any) (any, error) {
		return math.Hypot(argFloat(args, 0), argFloat(args, 1)), nil
	}
	builtinFuncs["rand"] = func(vm *VM, args []any) (any, error) {
		if len(args) == 0 {
			return int64(vm.rand.Int31()), nil
		}
		lo, hi := argInt(args, 0), argInt(args, 1)
		if lo > hi {
			lo, hi = hi, lo
		}
		return lo + vm.rand.Int63n(hi-lo+1), nil
	}
	builtinFuncs["mt_rand"] = builtinFuncs["rand"]
	builtinFuncs["mt_srand"] = func(vm *VM, args []any) (any, error) { return nil, nil }
	builtinFuncs["srand"] = builtinFuncs["mt_srand"]
	builtinFuncs["random_int"] = func(vm *VM, args []any) (any, error) {
		lo, hi := argInt(args, 0), argInt(args, 1)
		if lo > hi {
			return nil, vm.throwNew("ValueError", "random_int(): Argument #1 ($min) must be less than or equal to argument #2 ($max)")
		}
		return lo + vm.rand.Int63n(hi-lo+1), nil
	}
	builtinFuncs["mt_getrandmax"] = func(vm *VM, args []any) (any, error) { return int64(math.MaxInt32), nil }
	builtinFuncs["getrandmax"] = builtinFuncs["mt_getrandmax"]
	builtinFuncs["pi"] = func(vm *VM, args []any) (any, error) { return math.Pi, nil }
	builtinFuncs["bindec"] = func(vm *VM, args []any) (any, error) {
		n, _ := strconv.ParseInt(strings.TrimSpace(argStr(args, 0)), 2, 64)
		return n, nil
	}
	builtinFuncs["decbin"] = func(vm *VM, args []any) (any, error) {
		return strconv.FormatInt(argInt(args, 0), 2), nil
	}
	builtinFuncs["hexdec"] = func(vm *VM, args []any) (any, error) {
		s := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(argStr(args, 0)), "0x"), "0X")
		n, _ := strconv.ParseInt(s, 16, 64)
		return n, nil
	}
	builtinFuncs["dechex"] = func(vm *VM, args []any) (any, error) {
		return strconv.FormatInt(argInt(args, 0), 16), nil
	}
	builtinFuncs["octdec"] = func(vm *VM, args []any) (any, error) {
		n, _ := strconv.ParseInt(strings.TrimSpace(argStr(args, 0)), 8, 64)
		return n, nil
	}
	builtinFuncs["decoct"] = func(vm *VM, args []any) (any, error) {
		return strconv.FormatInt(argInt(args, 0), 8), nil
	}
	builtinFuncs["base_convert"] = func(vm *VM, args []any) (any, error) {
		n, err := strconv.ParseInt(argStr(args, 0), int(argInt(args, 1)), 64)
		if err != nil {
			return "0", nil
		}
		return strconv.FormatInt(n, int(argInt(args, 2))), nil
	}
	builtinFuncs["max"] = func(vm *VM, args []any) (any, error) {
		return vm.minMax(args, true)
	}
	builtinFuncs["min"] = func(vm *VM, args []any) (any, error) {
		return vm.minMax(args, false)
	}
	builtinFuncs["array_sum"] = builtinFuncs["array_sum"]
	builtinFuncs["array_product"] = builtinFuncs["array_product"]
}

// minMax 实现 max/min（支持数组或可变参数）。
func (vm *VM) minMax(args []any, isMax bool) (any, error) {
	var items []any
	if len(args) == 1 {
		if arr, ok := arg(args, 0).(*value.Array); ok {
			items = arr.Vals()
		} else {
			return arg(args, 0), nil
		}
	} else {
		for _, a := range args {
			items = append(items, deref(a))
		}
	}
	if len(items) == 0 {
		return nil, vm.throwNew("ValueError", "max(): Argument #1 ($value) must contain at least one element")
	}
	best := items[0]
	for _, v := range items[1:] {
		c := vm.compare(v, best)
		if (isMax && c > 0) || (!isMax && c < 0) {
			best = v
		}
	}
	return cloneVal(best), nil
}

// ---------- 类型函数 ----------

func registerTypeFuncs() {
	builtinFuncs["gettype"] = func(vm *VM, args []any) (any, error) {
		return typeName(arg(args, 0)), nil
	}
	builtinFuncs["get_debug_type"] = func(vm *VM, args []any) (any, error) {
		v := arg(args, 0)
		if o, ok := v.(*Object); ok {
			return o.Class.Name, nil
		}
		switch typeName(v) {
		case "double":
			return "float", nil
		case "integer":
			return "int", nil
		case "boolean":
			return "bool", nil
		}
		return typeName(v), nil
	}
	builtinFuncs["get_class"] = func(vm *VM, args []any) (any, error) {
		if o, ok := arg(args, 0).(*Object); ok {
			return o.Class.Name, nil
		}
		return false, nil
	}
	builtinFuncs["is_int"] = func(vm *VM, args []any) (any, error) { _, ok := arg(args, 0).(int64); return ok, nil }
	builtinFuncs["is_integer"] = builtinFuncs["is_int"]
	builtinFuncs["is_long"] = builtinFuncs["is_int"]
	builtinFuncs["is_float"] = func(vm *VM, args []any) (any, error) { _, ok := arg(args, 0).(float64); return ok, nil }
	builtinFuncs["is_double"] = builtinFuncs["is_float"]
	builtinFuncs["is_string"] = func(vm *VM, args []any) (any, error) { _, ok := arg(args, 0).(string); return ok, nil }
	builtinFuncs["is_bool"] = func(vm *VM, args []any) (any, error) { _, ok := arg(args, 0).(bool); return ok, nil }
	builtinFuncs["is_array"] = func(vm *VM, args []any) (any, error) { _, ok := arg(args, 0).(*value.Array); return ok, nil }
	builtinFuncs["is_object"] = func(vm *VM, args []any) (any, error) {
		switch arg(args, 0).(type) {
		case *Object, *Closure:
			return true, nil
		}
		return false, nil
	}
	builtinFuncs["is_null"] = func(vm *VM, args []any) (any, error) { return arg(args, 0) == nil, nil }
	builtinFuncs["is_numeric"] = func(vm *VM, args []any) (any, error) {
		switch arg(args, 0).(type) {
		case int64, float64:
			return true, nil
		case string:
			_, ok := parseNumericString(argStr(args, 0))
			return ok, nil
		}
		return false, nil
	}
	builtinFuncs["is_scalar"] = func(vm *VM, args []any) (any, error) {
		switch arg(args, 0).(type) {
		case int64, float64, string, bool:
			return true, nil
		}
		return false, nil
	}
	builtinFuncs["is_callable"] = func(vm *VM, args []any) (any, error) {
		switch v := arg(args, 0).(type) {
		case *Closure:
			return true, nil
		case string:
			if _, ok := vm.funcs[strings.ToLower(v)]; ok {
				return true, nil
			}
			if _, ok := builtinFuncs[strings.ToLower(v)]; ok {
				return true, nil
			}
			return false, nil
		case *value.Array:
			vals := v.Vals()
			if len(vals) == 2 {
				switch t := deref(vals[0]).(type) {
				case *Object:
					return t.Class.lookupMethod(ToString(deref(vals[1]))) != nil, nil
				case string:
					if c := vm.findClass(t); c != nil {
						return c.lookupMethod(ToString(deref(vals[1]))) != nil, nil
					}
				}
			}
		}
		return false, nil
	}
	builtinFuncs["is_iterable"] = func(vm *VM, args []any) (any, error) {
		_, ok := arg(args, 0).(*value.Array)
		return ok, nil
	}
	builtinFuncs["is_countable"] = builtinFuncs["is_iterable"]
	builtinFuncs["intval"] = func(vm *VM, args []any) (any, error) {
		base := 10
		if len(args) > 1 {
			base = int(argInt(args, 1))
		}
		if s, ok := arg(args, 0).(string); ok && base != 10 {
			n, _ := strconv.ParseInt(strings.TrimSpace(s), base, 64)
			return n, nil
		}
		return ToInt(arg(args, 0)), nil
	}
	builtinFuncs["floatval"] = func(vm *VM, args []any) (any, error) { return ToFloat(arg(args, 0)), nil }
	builtinFuncs["doubleval"] = builtinFuncs["floatval"]
	builtinFuncs["strval"] = func(vm *VM, args []any) (any, error) {
		if o, ok := arg(args, 0).(*Object); ok {
			if m := o.Class.lookupMethod("__toString"); m != nil {
				return vm.invokeMethod(o, m, nil)
			}
		}
		return ToString(arg(args, 0)), nil
	}
	builtinFuncs["boolval"] = func(vm *VM, args []any) (any, error) { return ToBool(arg(args, 0)), nil }
	builtinFuncs["settype"] = func(vm *VM, args []any) (any, error) {
		cell, ok := args[0].(*Cell)
		if !ok {
			return false, nil
		}
		typ := strings.ToLower(argStr(args, 1))
		switch typ {
		case "int", "integer":
			cell.Val = ToInt(cell.Val)
		case "float", "double":
			cell.Val = ToFloat(cell.Val)
		case "string":
			cell.Val = ToString(cell.Val)
		case "bool", "boolean":
			cell.Val = ToBool(cell.Val)
		case "array":
			cell.Val = ToArray(cell.Val)
		case "null":
			cell.Val = nil
		}
		return true, nil
	}
	builtinFuncs["get_class_methods"] = func(vm *VM, args []any) (any, error) {
		var cls *Class
		if o, ok := arg(args, 0).(*Object); ok {
			cls = o.Class
		} else if c := vm.findClass(argStr(args, 0)); c != nil {
			cls = c
		}
		res := value.NewArray()
		if cls == nil {
			return res, nil
		}
		for cur := cls; cur != nil; cur = cur.Parent {
			for name := range cur.Methods {
				res.Append(name)
			}
		}
		return res, nil
	}
	builtinFuncs["class_exists"] = func(vm *VM, args []any) (any, error) {
		return vm.findClass(argStr(args, 0)) != nil, nil
	}
	builtinFuncs["interface_exists"] = builtinFuncs["class_exists"]
	builtinFuncs["trait_exists"] = builtinFuncs["class_exists"]
	builtinFuncs["function_exists"] = func(vm *VM, args []any) (any, error) {
		name := strings.ToLower(strings.TrimPrefix(argStr(args, 0), "\\"))
		if _, ok := vm.funcs[name]; ok {
			return true, nil
		}
		_, ok := builtinFuncs[name]
		return ok, nil
	}
	builtinFuncs["method_exists"] = func(vm *VM, args []any) (any, error) {
		var cls *Class
		if o, ok := arg(args, 0).(*Object); ok {
			cls = o.Class
		} else if c := vm.findClass(argStr(args, 0)); c != nil {
			cls = c
		}
		if cls == nil {
			return false, nil
		}
		return cls.lookupMethod(argStr(args, 1)) != nil, nil
	}
	builtinFuncs["property_exists"] = func(vm *VM, args []any) (any, error) {
		name := argStr(args, 1)
		if o, ok := arg(args, 0).(*Object); ok {
			if _, exists := o.Props[name]; exists {
				return true, nil
			}
			for cur := o.Class; cur != nil; cur = cur.Parent {
				for _, p := range cur.Props {
					if p.Name == name {
						return true, nil
					}
				}
			}
			return false, nil
		}
		if c := vm.findClass(argStr(args, 0)); c != nil {
			for cur := c; cur != nil; cur = cur.Parent {
				for _, p := range cur.Props {
					if p.Name == name {
						return true, nil
					}
				}
			}
		}
		return false, nil
	}
	builtinFuncs["get_object_vars"] = func(vm *VM, args []any) (any, error) {
		res := value.NewArray()
		if o, ok := arg(args, 0).(*Object); ok {
			for k, c := range o.Props {
				res.Set(k, cloneVal(c.Val))
			}
		}
		return res, nil
	}
	builtinFuncs["get_parent_class"] = func(vm *VM, args []any) (any, error) {
		var cls *Class
		if o, ok := arg(args, 0).(*Object); ok {
			cls = o.Class
		} else if c := vm.findClass(argStr(args, 0)); c != nil {
			cls = c
		}
		if cls != nil && cls.Parent != nil {
			return cls.Parent.Name, nil
		}
		return false, nil
	}
	builtinFuncs["class_parents"] = func(vm *VM, args []any) (any, error) {
		res := value.NewArray()
		var cls *Class
		if o, ok := arg(args, 0).(*Object); ok {
			cls = o.Class
		} else if c := vm.findClass(argStr(args, 0)); c != nil {
			cls = c
		}
		if cls != nil {
			for p := cls.Parent; p != nil; p = p.Parent {
				res.Set(p.Name, p.Name)
			}
		}
		return res, nil
	}
	builtinFuncs["is_a"] = func(vm *VM, args []any) (any, error) {
		obj, ok := arg(args, 0).(*Object)
		if !ok {
			if s, ok := arg(args, 0).(string); ok {
				if c := vm.findClass(s); c != nil {
					target := vm.findClass(argStr(args, 1))
					if target != nil {
						return c.isSubclassOf(target), nil
					}
				}
			}
			return false, nil
		}
		return vm.isInstanceOf(obj, argStr(args, 1)), nil
	}
	builtinFuncs["is_subclass_of"] = builtinFuncs["is_a"]
	builtinFuncs["is_object"] = builtinFuncs["is_object"]
	builtinFuncs["serialize"] = func(vm *VM, args []any) (any, error) {
		v := arg(args, 0)
		b, err := json.Marshal(toJSONValue(v, 0))
		if err != nil {
			return nil, err
		}
		return "phpc:" + string(b), nil
	}
	builtinFuncs["unserialize"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		s = strings.TrimPrefix(s, "phpc:")
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			return false, nil
		}
		return fromJSONValue(v, false, vm), nil
	}
	builtinFuncs["set_error_handler"] = func(vm *VM, args []any) (any, error) { return nil, nil }
	builtinFuncs["error_reporting"] = func(vm *VM, args []any) (any, error) { return int64(32767), nil }
	builtinFuncs["ini_set"] = func(vm *VM, args []any) (any, error) { return "", nil }
	builtinFuncs["ini_get"] = func(vm *VM, args []any) (any, error) { return "", nil }
	builtinFuncs["trigger_error"] = func(vm *VM, args []any) (any, error) {
		return true, nil
	}
	builtinFuncs["user_error"] = builtinFuncs["trigger_error"]
	builtinFuncs["error_log"] = func(vm *VM, args []any) (any, error) {
		fmt.Fprintln(vm.errOut, argStr(args, 0))
		return true, nil
	}
	builtinFuncs["debug_backtrace"] = func(vm *VM, args []any) (any, error) { return value.NewArray(), nil }
	builtinFuncs["debug_print_backtrace"] = func(vm *VM, args []any) (any, error) { return nil, nil }
	builtinFuncs["gc_collect_cycles"] = func(vm *VM, args []any) (any, error) { return int64(0), nil }
	builtinFuncs["memory_get_usage"] = func(vm *VM, args []any) (any, error) { return int64(0), nil }
	builtinFuncs["memory_get_peak_usage"] = builtinFuncs["memory_get_usage"]
	builtinFuncs["phpversion"] = func(vm *VM, args []any) (any, error) { return "8.3.0-phpc", nil }
	builtinFuncs["php_sapi_name"] = func(vm *VM, args []any) (any, error) { return "cli", nil }
	builtinFuncs["php_uname"] = func(vm *VM, args []any) (any, error) { return "phpc on windows", nil }
	builtinFuncs["getenv"] = func(vm *VM, args []any) (any, error) {
		if len(args) == 0 {
			arr := value.NewArray()
			for _, e := range os.Environ() {
				if i := strings.IndexByte(e, '='); i > 0 {
					arr.Set(e[:i], e[i+1:])
				}
			}
			return arr, nil
		}
		v, ok := os.LookupEnv(argStr(args, 0))
		if !ok {
			return false, nil
		}
		return v, nil
	}
	builtinFuncs["putenv"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		if i := strings.IndexByte(s, '='); i > 0 {
			os.Setenv(s[:i], s[i+1:])
		}
		return true, nil
	}
	builtinFuncs["function_exists"] = builtinFuncs["function_exists"]
}

// ---------- 输出函数 ----------

func registerOutputFuncs() {
	builtinFuncs["var_dump"] = func(vm *VM, args []any) (any, error) {
		for _, a := range args {
			vm.write(dumpValue(a, 0))
		}
		return nil, nil
	}
	builtinFuncs["print_r"] = func(vm *VM, args []any) (any, error) {
		s := printR(arg(args, 0), 0)
		if len(args) > 1 && argBool(args, 1) {
			return s, nil
		}
		vm.write(s)
		return true, nil
	}
	builtinFuncs["var_export"] = func(vm *VM, args []any) (any, error) {
		s := varExport(arg(args, 0), 0)
		if len(args) > 1 && argBool(args, 1) {
			return s, nil
		}
		vm.write(s)
		return nil, nil
	}
	builtinFuncs["ob_start"] = func(vm *VM, args []any) (any, error) {
		vm.obStack = append(vm.obStack, &strings.Builder{})
		return true, nil
	}
	builtinFuncs["ob_get_clean"] = func(vm *VM, args []any) (any, error) {
		if len(vm.obStack) == 0 {
			return false, nil
		}
		top := vm.obStack[len(vm.obStack)-1]
		vm.obStack = vm.obStack[:len(vm.obStack)-1]
		return top.String(), nil
	}
	builtinFuncs["ob_get_contents"] = func(vm *VM, args []any) (any, error) {
		if len(vm.obStack) == 0 {
			return false, nil
		}
		return vm.obStack[len(vm.obStack)-1].String(), nil
	}
	builtinFuncs["ob_end_clean"] = func(vm *VM, args []any) (any, error) {
		if len(vm.obStack) == 0 {
			return false, nil
		}
		vm.obStack = vm.obStack[:len(vm.obStack)-1]
		return true, nil
	}
	builtinFuncs["ob_end_flush"] = func(vm *VM, args []any) (any, error) {
		if len(vm.obStack) == 0 {
			return false, nil
		}
		top := vm.obStack[len(vm.obStack)-1]
		vm.obStack = vm.obStack[:len(vm.obStack)-1]
		vm.write(top.String())
		return true, nil
	}
	builtinFuncs["ob_get_level"] = func(vm *VM, args []any) (any, error) { return int64(len(vm.obStack)), nil }
	builtinFuncs["flush"] = func(vm *VM, args []any) (any, error) { return nil, nil }
}

// write 向当前输出目标写入字符串（考虑输出缓冲）。
func (vm *VM) write(s string) {
	if len(vm.obStack) > 0 {
		vm.obStack[len(vm.obStack)-1].WriteString(s)
		return
	}
	fmt.Fprint(vm.out, s)
}

// dumpValue 生成 var_dump 输出。
func dumpValue(v any, indent int) string {
	v = deref(v)
	pad := strings.Repeat("  ", indent)
	switch x := v.(type) {
	case nil:
		return "NULL\n"
	case bool:
		if x {
			return "bool(true)\n"
		}
		return "bool(false)\n"
	case int64:
		return fmt.Sprintf("int(%d)\n", x)
	case float64:
		return fmt.Sprintf("float(%s)\n", strconv.FormatFloat(x, 'G', -1, 64))
	case string:
		return fmt.Sprintf("string(%d) %q\n", len(x), x)
	case *value.Array:
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("array(%d) {\n", x.Len()))
		for _, k := range x.Keys() {
			val, _ := x.Get(k)
			switch kk := k.(type) {
			case int64:
				sb.WriteString(fmt.Sprintf("%s  [%d]=>\n", pad, kk))
			case string:
				sb.WriteString(fmt.Sprintf("%s  [%q]=>\n", pad, kk))
			}
			sb.WriteString(pad + "  " + strings.ReplaceAll(dumpValue(val, indent+1), "\n", "\n"))
		}
		sb.WriteString(pad + "}\n")
		return sb.String()
	case *Object:
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("object(%s)#%d (%d) {\n", x.Class.Name, 1, len(x.Props)))
		for k, c := range x.Props {
			sb.WriteString(fmt.Sprintf("%s  [%q]=>\n", pad, k))
			sb.WriteString(pad + "  " + dumpValue(c.Val, indent+1))
		}
		sb.WriteString(pad + "}\n")
		return sb.String()
	case *Closure:
		return fmt.Sprintf("object(Closure)#%d (0) {\n}\n", 1)
	case Undefined:
		return "NULL\n"
	}
	return fmt.Sprintf("%v\n", v)
}

// printR 生成 print_r 输出。
func printR(v any, indent int) string {
	v = deref(v)
	switch x := v.(type) {
	case *value.Array:
		var sb strings.Builder
		sb.WriteString("Array\n" + strings.Repeat(" ", indent) + "(\n")
		for _, k := range x.Keys() {
			val, _ := x.Get(k)
			sb.WriteString(strings.Repeat(" ", indent+4) + "[" + ToString(k) + "] => ")
			if _, isArr := val.(*value.Array); isArr {
				sb.WriteString(printR(val, indent+4))
			} else if _, isObj := val.(*Object); isObj {
				sb.WriteString(printR(val, indent+4))
			} else {
				sb.WriteString(ToString(val))
			}
			sb.WriteString("\n")
		}
		sb.WriteString(strings.Repeat(" ", indent) + ")\n")
		return sb.String()
	case *Object:
		var sb strings.Builder
		sb.WriteString(x.Class.Name + " Object\n" + strings.Repeat(" ", indent) + "(\n")
		for k, c := range x.Props {
			sb.WriteString(strings.Repeat(" ", indent+4) + "[" + k + "] => ")
			if _, isArr := c.Val.(*value.Array); isArr {
				sb.WriteString(printR(c.Val, indent+4))
			} else if _, isObj := c.Val.(*Object); isObj {
				sb.WriteString(printR(c.Val, indent+4))
			} else {
				sb.WriteString(ToString(c.Val))
			}
			sb.WriteString("\n")
		}
		sb.WriteString(strings.Repeat(" ", indent) + ")\n")
		return sb.String()
	case bool:
		if x {
			return "1"
		}
		return ""
	}
	return ToString(v)
}

// varExport 生成 var_export 输出。
func varExport(v any, indent int) string {
	v = deref(v)
	switch x := v.(type) {
	case nil:
		return "NULL"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'G', -1, 64)
	case string:
		return "'" + strings.ReplaceAll(strings.ReplaceAll(x, "\\", "\\\\"), "'", "\\'") + "'"
	case *value.Array:
		var sb strings.Builder
		sb.WriteString("array (\n")
		pad := strings.Repeat(" ", indent+2)
		for _, k := range x.Keys() {
			val, _ := x.Get(k)
			sb.WriteString(pad)
			sb.WriteString(varExport(k, indent+2))
			sb.WriteString(" => ")
			sb.WriteString(varExport(val, indent+2))
			sb.WriteString(",\n")
		}
		sb.WriteString(strings.Repeat(" ", indent) + ")")
		return sb.String()
	case *Object:
		var sb strings.Builder
		sb.WriteString("\\" + x.Class.Name + "::__set_state(array(\n")
		for k, c := range x.Props {
			sb.WriteString(strings.Repeat(" ", indent+3) + "'" + k + "' => " + varExport(c.Val, indent+3) + ",\n")
		}
		sb.WriteString(strings.Repeat(" ", indent) + "))")
		return sb.String()
	}
	return ToString(v)
}

// ---------- JSON 函数 ----------

func registerJSONFuncs() {
	builtinFuncs["json_encode"] = func(vm *VM, args []any) (any, error) {
		v := arg(args, 0)
		flags := int64(0)
		if len(args) > 1 {
			flags = argInt(args, 1)
		}
		pretty := flags&128 != 0
		unescapedSlashes := flags&64 != 0
		unescapedUnicode := flags&256 != 0
		s, err := jsonEncode(v, pretty, unescapedUnicode)
		if err != nil {
			return false, nil
		}
		if !unescapedSlashes {
			s = strings.ReplaceAll(s, "/", "\\/")
		}
		return s, nil
	}
	builtinFuncs["json_decode"] = func(vm *VM, args []any) (any, error) {
		s := argStr(args, 0)
		assoc := false
		if len(args) > 1 {
			assoc = argBool(args, 1)
		}
		dec := json.NewDecoder(strings.NewReader(s))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, nil
		}
		return fromJSONValue(v, assoc, vm), nil
	}
	builtinFuncs["json_last_error"] = func(vm *VM, args []any) (any, error) { return int64(0), nil }
	builtinFuncs["json_last_error_msg"] = func(vm *VM, args []any) (any, error) { return "No error", nil }
}

// jsonEncode 把 PHP 值编码为 JSON 字符串。
func jsonEncode(v any, pretty bool, unescapedUnicode bool) (string, error) {
	v = deref(v)
	var sb strings.Builder
	var enc func(v any, indent int) error
	enc = func(v any, indent int) error {
		v = deref(v)
		pad := ""
		if pretty {
			pad = strings.Repeat("    ", indent)
		}
		switch x := v.(type) {
		case nil, Undefined:
			sb.WriteString("null")
		case bool:
			if x {
				sb.WriteString("true")
			} else {
				sb.WriteString("false")
			}
		case int64:
			sb.WriteString(strconv.FormatInt(x, 10))
		case float64:
			if math.IsNaN(x) || math.IsInf(x, 0) {
				sb.WriteString("0")
			} else {
				sb.WriteString(strconv.FormatFloat(x, 'G', -1, 64))
			}
		case string:
			b, _ := json.Marshal(x)
			s := string(b)
			if unescapedUnicode {
				s = unescapeUnicodeJSON(s)
			}
			sb.WriteString(s)
		case *value.Array:
			if x.Len() == 0 {
				sb.WriteString("[]")
				return nil
			}
			// 判断是否为列表
			isList := true
			for i, k := range x.Keys() {
				if ik, ok := k.(int64); !ok || ik != int64(i) {
					isList = false
					break
				}
			}
			if isList {
				sb.WriteString("[")
				for i, k := range x.Keys() {
					if i > 0 {
						sb.WriteString(",")
					}
					if pretty {
						sb.WriteString("\n" + pad + "    ")
					}
					val, _ := x.Get(k)
					if err := enc(val, indent+1); err != nil {
						return err
					}
				}
				if pretty {
					sb.WriteString("\n" + pad)
				}
				sb.WriteString("]")
			} else {
				sb.WriteString("{")
				for i, k := range x.Keys() {
					if i > 0 {
						sb.WriteString(",")
					}
					if pretty {
						sb.WriteString("\n" + pad + "    ")
					}
					kb, _ := json.Marshal(ToString(k))
					ks := string(kb)
					if unescapedUnicode {
						ks = unescapeUnicodeJSON(ks)
					}
					sb.WriteString(ks)
					if pretty {
						sb.WriteString(": ")
					} else {
						sb.WriteString(":")
					}
					val, _ := x.Get(k)
					if err := enc(val, indent+1); err != nil {
						return err
					}
				}
				if pretty {
					sb.WriteString("\n" + pad)
				}
				sb.WriteString("}")
			}
		case *Object:
			sb.WriteString("{")
			first := true
			for k, c := range x.Props {
				if !first {
					sb.WriteString(",")
				}
				first = false
				if pretty {
					sb.WriteString("\n" + pad + "    ")
				}
				kb, _ := json.Marshal(k)
				sb.WriteString(string(kb))
				if pretty {
					sb.WriteString(": ")
				} else {
					sb.WriteString(":")
				}
				if err := enc(c.Val, indent+1); err != nil {
					return err
				}
			}
			if pretty && !first {
				sb.WriteString("\n" + pad)
			}
			sb.WriteString("}")
		case *Closure:
			sb.WriteString("{}")
		default:
			sb.WriteString("null")
		}
		return nil
	}
	if err := enc(v, 0); err != nil {
		return "", err
	}
	return sb.String(), nil
}

// unescapeUnicodeJSON 把 \uXXXX 转成实际字符（用于 JSON_UNESCAPED_UNICODE）。
func unescapeUnicodeJSON(s string) string {
	re := regexp.MustCompile(`\\u([0-9a-fA-F]{4})`)
	return re.ReplaceAllStringFunc(s, func(m string) string {
		n, _ := strconv.ParseInt(m[2:], 16, 32)
		return string(rune(n))
	})
}

// toJSONValue 把 PHP 值转成可 json.Marshal 的 Go 值（用于 serialize）。
func toJSONValue(v any, depth int) any {
	v = deref(v)
	if depth > 64 {
		return nil
	}
	switch x := v.(type) {
	case *value.Array:
		m := make(map[string]any, x.Len())
		for _, k := range x.Keys() {
			val, _ := x.Get(k)
			m[ToString(k)] = toJSONValue(val, depth+1)
		}
		return m
	case *Object:
		m := make(map[string]any, len(x.Props))
		for k, c := range x.Props {
			m[k] = toJSONValue(c.Val, depth+1)
		}
		return m
	}
	return v
}

// fromJSONValue 把 encoding/json 解码结果转成 PHP 值。
func fromJSONValue(v any, assoc bool, vm *VM) any {
	switch x := v.(type) {
	case map[string]any:
		if assoc {
			arr := value.NewArray()
			for k, val := range x {
				arr.Set(k, fromJSONValue(val, assoc, vm))
			}
			return arr
		}
		obj := &Object{Class: &Class{Name: "stdClass", Methods: map[string]*Method{}}, Props: make(map[string]*Cell), vm: vm}
		for k, val := range x {
			obj.Props[k] = &Cell{Val: fromJSONValue(val, assoc, vm)}
		}
		return obj
	case []any:
		arr := value.NewArray()
		for _, val := range x {
			arr.Append(fromJSONValue(val, assoc, vm))
		}
		return arr
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		f, _ := x.Float64()
		return f
	}
	return v
}

// ---------- 文件函数 ----------

func registerFileFuncs() {
	builtinFuncs["file_get_contents"] = func(vm *VM, args []any) (any, error) {
		path := argStr(args, 0)
		// HTTP / HTTPS 支持：使用 Go 标准库 net/http 发起 GET 请求
		if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
			b, err := vm.httpGet(path)
			if err != nil {
				return false, nil
			}
			return b, nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return false, nil
		}
		if len(args) > 1 && argInt(args, 1) > 0 {
			off := int(argInt(args, 1))
			if off < len(b) {
				b = b[off:]
			}
			if len(args) > 2 && argInt(args, 2) > 0 {
				max := int(argInt(args, 2))
				if max < len(b) {
					b = b[:max]
				}
			}
		}
		return string(b), nil
	}
	builtinFuncs["file_put_contents"] = func(vm *VM, args []any) (any, error) {
		path := argStr(args, 0)
		data := argStr(args, 1)
		flags := int64(0)
		if len(args) > 2 {
			flags = argInt(args, 2)
		}
		if flags&8 != 0 {
			f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
			if err != nil {
				return false, nil
			}
			defer f.Close()
			n, err := f.WriteString(data)
			if err != nil {
				return false, nil
			}
			return int64(n), nil
		}
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			return false, nil
		}
		return int64(len(data)), nil
	}
	builtinFuncs["file_exists"] = func(vm *VM, args []any) (any, error) {
		_, err := os.Stat(argStr(args, 0))
		return err == nil, nil
	}
	builtinFuncs["is_file"] = func(vm *VM, args []any) (any, error) {
		st, err := os.Stat(argStr(args, 0))
		return err == nil && !st.IsDir(), nil
	}
	builtinFuncs["is_dir"] = func(vm *VM, args []any) (any, error) {
		st, err := os.Stat(argStr(args, 0))
		return err == nil && st.IsDir(), nil
	}
	builtinFuncs["is_readable"] = builtinFuncs["file_exists"]
	builtinFuncs["is_writable"] = builtinFuncs["file_exists"]
	builtinFuncs["is_writeable"] = builtinFuncs["file_exists"]
	builtinFuncs["unlink"] = func(vm *VM, args []any) (any, error) {
		if err := os.Remove(argStr(args, 0)); err != nil {
			return false, nil
		}
		return true, nil
	}
	builtinFuncs["rename"] = func(vm *VM, args []any) (any, error) {
		if err := os.Rename(argStr(args, 0), argStr(args, 1)); err != nil {
			return false, nil
		}
		return true, nil
	}
	builtinFuncs["copy"] = func(vm *VM, args []any) (any, error) {
		b, err := os.ReadFile(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		if err := os.WriteFile(argStr(args, 1), b, 0644); err != nil {
			return false, nil
		}
		return true, nil
	}
	builtinFuncs["mkdir"] = func(vm *VM, args []any) (any, error) {
		perm := os.FileMode(0755)
		if len(args) > 1 {
			perm = os.FileMode(argInt(args, 1))
		}
		recursive := len(args) > 2 && argBool(args, 2)
		var err error
		if recursive {
			err = os.MkdirAll(argStr(args, 0), perm)
		} else {
			err = os.Mkdir(argStr(args, 0), perm)
		}
		if err != nil {
			return false, nil
		}
		return true, nil
	}
	builtinFuncs["rmdir"] = func(vm *VM, args []any) (any, error) {
		if err := os.Remove(argStr(args, 0)); err != nil {
			return false, nil
		}
		return true, nil
	}
	builtinFuncs["scandir"] = func(vm *VM, args []any) (any, error) {
		entries, err := os.ReadDir(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		res := value.NewArray()
		res.Append(".")
		res.Append("..")
		for _, e := range entries {
			res.Append(e.Name())
		}
		if len(args) > 1 && argInt(args, 1) == 1 {
			vals := res.Vals()
			for i, j := 0, len(vals)-1; i < j; i, j = i+1, j-1 {
				vals[i], vals[j] = vals[j], vals[i]
			}
			rev := value.NewArray()
			for _, v := range vals {
				rev.Append(v)
			}
			return rev, nil
		}
		return res, nil
	}
	builtinFuncs["glob"] = func(vm *VM, args []any) (any, error) {
		matches, err := filepath.Glob(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		res := value.NewArray()
		for _, m := range matches {
			res.Append(m)
		}
		return res, nil
	}
	builtinFuncs["basename"] = func(vm *VM, args []any) (any, error) {
		base := filepath.Base(argStr(args, 0))
		if len(args) > 1 {
			base = strings.TrimSuffix(base, argStr(args, 1))
		}
		return base, nil
	}
	builtinFuncs["dirname"] = func(vm *VM, args []any) (any, error) {
		levels := 1
		if len(args) > 1 {
			levels = int(argInt(args, 1))
		}
		p := argStr(args, 0)
		for i := 0; i < levels; i++ {
			p = filepath.Dir(p)
		}
		return p, nil
	}
	builtinFuncs["pathinfo"] = func(vm *VM, args []any) (any, error) {
		p := argStr(args, 0)
		base := filepath.Base(p)
		ext := filepath.Ext(base)
		filename := strings.TrimSuffix(base, ext)
		dir := filepath.Dir(p)
		res := value.NewArray()
		res.Set("dirname", dir)
		res.Set("basename", base)
		res.Set("extension", strings.TrimPrefix(ext, "."))
		res.Set("filename", filename)
		if len(args) > 1 {
			switch argInt(args, 1) {
			case 1:
				return dir, nil
			case 2:
				return base, nil
			case 4:
				return strings.TrimPrefix(ext, "."), nil
			case 8:
				return filename, nil
			}
		}
		return res, nil
	}
	builtinFuncs["realpath"] = func(vm *VM, args []any) (any, error) {
		p, err := filepath.Abs(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		return p, nil
	}
	builtinFuncs["tempnam"] = func(vm *VM, args []any) (any, error) {
		f, err := os.CreateTemp(argStr(args, 0), argStr(args, 1))
		if err != nil {
			return false, nil
		}
		name := f.Name()
		f.Close()
		return name, nil
	}
	builtinFuncs["sys_get_temp_dir"] = func(vm *VM, args []any) (any, error) {
		return os.TempDir(), nil
	}
	builtinFuncs["getcwd"] = func(vm *VM, args []any) (any, error) {
		d, err := os.Getwd()
		if err != nil {
			return false, nil
		}
		return d, nil
	}
	builtinFuncs["chdir"] = func(vm *VM, args []any) (any, error) {
		if err := os.Chdir(argStr(args, 0)); err != nil {
			return false, nil
		}
		return true, nil
	}
	builtinFuncs["file"] = func(vm *VM, args []any) (any, error) {
		b, err := os.ReadFile(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		flags := int64(0)
		if len(args) > 1 {
			flags = argInt(args, 1)
		}
		lines := strings.Split(string(b), "\n")
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		res := value.NewArray()
		for _, l := range lines {
			if flags&2 != 0 {
				res.Append(l)
			} else {
				res.Append(l + "\n")
			}
		}
		return res, nil
	}
	builtinFuncs["readfile"] = func(vm *VM, args []any) (any, error) {
		b, err := os.ReadFile(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		vm.write(string(b))
		return int64(len(b)), nil
	}
	builtinFuncs["filesize"] = func(vm *VM, args []any) (any, error) {
		st, err := os.Stat(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		return st.Size(), nil
	}
	builtinFuncs["filemtime"] = func(vm *VM, args []any) (any, error) {
		st, err := os.Stat(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		return st.ModTime().Unix(), nil
	}
	builtinFuncs["fopen"] = func(vm *VM, args []any) (any, error) {
		path := argStr(args, 0)
		mode := argStr(args, 1)
		flags := 0
		switch {
		case strings.HasPrefix(mode, "r"):
			flags = os.O_RDONLY
		case strings.HasPrefix(mode, "w"):
			flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		case strings.HasPrefix(mode, "a"):
			flags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		case strings.HasPrefix(mode, "x"):
			flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
		case strings.HasPrefix(mode, "c"):
			flags = os.O_WRONLY | os.O_CREATE
		default:
			flags = os.O_RDONLY
		}
		if strings.Contains(mode, "+") {
			flags = (flags &^ os.O_RDONLY) | os.O_RDWR
		}
		f, err := os.OpenFile(path, flags, 0644)
		if err != nil {
			return false, nil
		}
		vm.nextFd++
		fd := vm.nextFd
		vm.files[fd] = f
		return int64(fd), nil
	}
	builtinFuncs["fclose"] = func(vm *VM, args []any) (any, error) {
		fd := int(argInt(args, 0))
		if f, ok := vm.files[fd]; ok {
			f.Close()
			delete(vm.files, fd)
			return true, nil
		}
		return false, nil
	}
	builtinFuncs["fwrite"] = func(vm *VM, args []any) (any, error) {
		fd := int(argInt(args, 0))
		f, ok := vm.files[fd]
		if !ok {
			return false, nil
		}
		n, err := f.WriteString(argStr(args, 1))
		if err != nil {
			return false, nil
		}
		return int64(n), nil
	}
	builtinFuncs["fputs"] = builtinFuncs["fwrite"]
	builtinFuncs["fread"] = func(vm *VM, args []any) (any, error) {
		fd := int(argInt(args, 0))
		f, ok := vm.files[fd]
		if !ok {
			return false, nil
		}
		n := int(argInt(args, 1))
		buf := make([]byte, n)
		nr, err := f.Read(buf)
		if err != nil && nr == 0 {
			return false, nil
		}
		return string(buf[:nr]), nil
	}
	builtinFuncs["fgets"] = func(vm *VM, args []any) (any, error) {
		fd := int(argInt(args, 0))
		f, ok := vm.files[fd]
		if !ok {
			return false, nil
		}
		var line []byte
		b := make([]byte, 1)
		for {
			n, err := f.Read(b)
			if n > 0 {
				line = append(line, b[0])
				if b[0] == '\n' {
					break
				}
			}
			if err != nil {
				break
			}
		}
		if len(line) == 0 {
			return false, nil
		}
		return string(line), nil
	}
	builtinFuncs["feof"] = func(vm *VM, args []any) (any, error) {
		fd := int(argInt(args, 0))
		f, ok := vm.files[fd]
		if !ok {
			return true, nil
		}
		// 检查是否到达末尾
		st, err := f.Stat()
		if err != nil {
			return true, nil
		}
		pos, _ := f.Seek(0, 1)
		return pos >= st.Size(), nil
	}
	builtinFuncs["fseek"] = func(vm *VM, args []any) (any, error) {
		fd := int(argInt(args, 0))
		f, ok := vm.files[fd]
		if !ok {
			return -1, nil
		}
		off := argInt(args, 1)
		whence := 0
		if len(args) > 2 {
			whence = int(argInt(args, 2))
		}
		if _, err := f.Seek(off, whence); err != nil {
			return -1, nil
		}
		return int64(0), nil
	}
	builtinFuncs["ftell"] = func(vm *VM, args []any) (any, error) {
		fd := int(argInt(args, 0))
		f, ok := vm.files[fd]
		if !ok {
			return false, nil
		}
		pos, err := f.Seek(0, 1)
		if err != nil {
			return false, nil
		}
		return pos, nil
	}
	builtinFuncs["rewind"] = func(vm *VM, args []any) (any, error) {
		fd := int(argInt(args, 0))
		if f, ok := vm.files[fd]; ok {
			f.Seek(0, 0)
			return true, nil
		}
		return false, nil
	}
	builtinFuncs["ftruncate"] = func(vm *VM, args []any) (any, error) {
		fd := int(argInt(args, 0))
		if f, ok := vm.files[fd]; ok {
			if err := f.Truncate(argInt(args, 1)); err != nil {
				return false, nil
			}
			return true, nil
		}
		return false, nil
	}
	builtinFuncs["flock"] = func(vm *VM, args []any) (any, error) { return true, nil }
	builtinFuncs["fgetcsv"] = func(vm *VM, args []any) (any, error) {
		line, err := builtinFuncs["fgets"](vm, args)
		if err != nil || line == false {
			return false, nil
		}
		parts := strings.Split(strings.TrimRight(ToString(line), "\r\n"), ",")
		res := value.NewArray()
		for _, p := range parts {
			res.Append(strings.Trim(p, "\"'"))
		}
		return res, nil
	}
	builtinFuncs["fputcsv"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 1)
		if arr == nil {
			return false, nil
		}
		sep := ","
		if len(args) > 2 {
			sep = argStr(args, 2)
		}
		parts := make([]string, 0, arr.Len())
		for _, v := range arr.Vals() {
			s := ToString(v)
			if strings.ContainsAny(s, sep+"\"\n") {
				s = "\"" + strings.ReplaceAll(s, "\"", "\"\"") + "\""
			}
			parts = append(parts, s)
		}
		return builtinFuncs["fwrite"](vm, []any{args[0], strings.Join(parts, sep) + "\n"})
	}
	builtinFuncs["stream_get_contents"] = func(vm *VM, args []any) (any, error) {
		fd := int(argInt(args, 0))
		f, ok := vm.files[fd]
		if !ok {
			return false, nil
		}
		b, err := os.ReadFile(f.Name())
		if err != nil {
			return false, nil
		}
		pos, _ := f.Seek(0, 1)
		if pos > 0 && int(pos) < len(b) {
			b = b[pos:]
		}
		return string(b), nil
	}
	builtinFuncs["touch"] = func(vm *VM, args []any) (any, error) {
		f, err := os.OpenFile(argStr(args, 0), os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			return false, nil
		}
		f.Close()
		return true, nil
	}
	builtinFuncs["disk_free_space"] = func(vm *VM, args []any) (any, error) { return int64(0), nil }
	builtinFuncs["disk_total_space"] = builtinFuncs["disk_free_space"]
	builtinFuncs["is_link"] = func(vm *VM, args []any) (any, error) { return false, nil }
	builtinFuncs["symlink"] = func(vm *VM, args []any) (any, error) { return false, nil }
	builtinFuncs["link"] = func(vm *VM, args []any) (any, error) { return false, nil }
	builtinFuncs["readlink"] = func(vm *VM, args []any) (any, error) { return false, nil }
	builtinFuncs["realpath_cache_get"] = func(vm *VM, args []any) (any, error) { return value.NewArray(), nil }
	builtinFuncs["clearstatcache"] = func(vm *VM, args []any) (any, error) { return nil, nil }
}

// ---------- 时间函数 ----------

func registerTimeFuncs() {
	builtinFuncs["time"] = func(vm *VM, args []any) (any, error) { return timeNow().Unix(), nil }
	builtinFuncs["microtime"] = func(vm *VM, args []any) (any, error) {
		now := timeNow()
		if len(args) > 0 && argBool(args, 0) {
			return float64(now.UnixNano()) / 1e9, nil
		}
		return fmt.Sprintf("%.8f %d", float64(now.Nanosecond())/1e9, now.Unix()), nil
	}
	builtinFuncs["hrtime"] = func(vm *VM, args []any) (any, error) {
		return int64(0), nil
	}
	builtinFuncs["date"] = func(vm *VM, args []any) (any, error) {
		format := argStr(args, 0)
		ts := timeNow().Unix()
		if len(args) > 1 {
			ts = argInt(args, 1)
		}
		t := time.Unix(ts, 0).In(vm.tz)
		return phpDate(format, t), nil
	}
	builtinFuncs["gmdate"] = func(vm *VM, args []any) (any, error) {
		format := argStr(args, 0)
		ts := timeNow().Unix()
		if len(args) > 1 {
			ts = argInt(args, 1)
		}
		t := time.Unix(ts, 0).UTC()
		return phpDate(format, t), nil
	}
	builtinFuncs["mktime"] = func(vm *VM, args []any) (any, error) {
		now := timeNow()
		hour, min, sec, mon, day, year := now.Hour(), now.Minute(), now.Second(), int(now.Month()), now.Day(), now.Year()
		if len(args) > 0 {
			hour = int(argInt(args, 0))
		}
		if len(args) > 1 {
			min = int(argInt(args, 1))
		}
		if len(args) > 2 {
			sec = int(argInt(args, 2))
		}
		if len(args) > 3 {
			mon = int(argInt(args, 3))
		}
		if len(args) > 4 {
			day = int(argInt(args, 4))
		}
		if len(args) > 5 {
			year = int(argInt(args, 5))
		}
		t := time.Date(year, time.Month(mon), day, hour, min, sec, 0, vm.tz)
		return t.Unix(), nil
	}
	builtinFuncs["gmmktime"] = builtinFuncs["mktime"]
	builtinFuncs["strtotime"] = func(vm *VM, args []any) (any, error) {
		s := strings.ToLower(strings.TrimSpace(argStr(args, 0)))
		now := timeNow()
		if len(args) > 1 {
			now = time.Unix(argInt(args, 1), 0)
		}
		switch s {
		case "now":
			return now.Unix(), nil
		case "today", "midnight":
			t := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, vm.tz)
			return t.Unix(), nil
		case "tomorrow":
			t := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, vm.tz)
			return t.Unix(), nil
		case "yesterday":
			t := time.Date(now.Year(), now.Month(), now.Day()-1, 0, 0, 0, 0, vm.tz)
			return t.Unix(), nil
		}
		// 支持 "+1 day"、"-2 hours"、"next monday" 等相对格式
		if ts, ok := parseRelativeTime(s, now, vm.tz); ok {
			return ts, nil
		}
		// 尝试常见日期格式
		layouts := []string{
			"2006-01-02 15:04:05", "2006-01-02", "2006/01/02", "2006/01/02 15:04:05",
			"02-01-2006", "2006-01-02T15:04:05", time.RFC3339, "15:04:05", "15:04",
		}
		for _, l := range layouts {
			if t, err := time.ParseInLocation(l, s, vm.tz); err == nil {
				return t.Unix(), nil
			}
		}
		return false, nil
	}
	builtinFuncs["strftime"] = func(vm *VM, args []any) (any, error) {
		ts := timeNow().Unix()
		if len(args) > 1 {
			ts = argInt(args, 1)
		}
		t := time.Unix(ts, 0).In(vm.tz)
		return t.Format("Mon Jan _2 15:04:05 2006"), nil
	}
	builtinFuncs["gmstrftime"] = builtinFuncs["strftime"]
	builtinFuncs["getdate"] = func(vm *VM, args []any) (any, error) {
		ts := timeNow().Unix()
		if len(args) > 0 {
			ts = argInt(args, 0)
		}
		t := time.Unix(ts, 0).In(vm.tz)
		res := value.NewArray()
		res.Set("seconds", int64(t.Second()))
		res.Set("minutes", int64(t.Minute()))
		res.Set("hours", int64(t.Hour()))
		res.Set("mday", int64(t.Day()))
		res.Set("wday", int64(t.Weekday()))
		res.Set("mon", int64(t.Month()))
		res.Set("year", int64(t.Year()))
		res.Set("yday", int64(t.YearDay()-1))
		res.Set("weekday", t.Weekday().String())
		res.Set("month", t.Month().String())
		res.Set("0", ts)
		return res, nil
	}
	builtinFuncs["checkdate"] = func(vm *VM, args []any) (any, error) {
		m, d, y := int(argInt(args, 0)), int(argInt(args, 1)), int(argInt(args, 2))
		if m < 1 || m > 12 || d < 1 || y < 1 || y > 32767 {
			return false, nil
		}
		t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
		return t.Month() == time.Month(m) && t.Day() == d, nil
	}
	builtinFuncs["date_default_timezone_set"] = func(vm *VM, args []any) (any, error) {
		loc, err := loadLocation(argStr(args, 0))
		if err != nil {
			return false, nil
		}
		vm.tz = loc
		return true, nil
	}
	builtinFuncs["date_default_timezone_get"] = func(vm *VM, args []any) (any, error) {
		return vm.tz.String(), nil
	}
	builtinFuncs["sleep"] = func(vm *VM, args []any) (any, error) {
		d := argInt(args, 0)
		if d > 0 {
			// 睡眠期间释放 VM 锁，让其他协程可以运行；结束后恢复当前帧并重新加锁
			saved := vm.saveFrame()
			timeSleep(d)
			vm.restoreFrame(saved)
		}
		return int64(0), nil
	}
	builtinFuncs["usleep"] = func(vm *VM, args []any) (any, error) {
		d := argInt(args, 0)
		if d > 0 {
			saved := vm.saveFrame()
			timeSleepMicro(d)
			vm.restoreFrame(saved)
		}
		return nil, nil
	}
	builtinFuncs["uniqid"] = func(vm *VM, args []any) (any, error) {
		prefix := ""
		if len(args) > 0 {
			prefix = argStr(args, 0)
		}
		return fmt.Sprintf("%s%x", prefix, timeNow().UnixNano()), nil
	}
}

// 为时间函数准备的间接引用（避免与导入冲突）。
var timeNow = func() time.Time { return time.Now() }
var timeSleep = func(d int64) { time.Sleep(time.Duration(d) * time.Second) }
var timeSleepMicro = func(d int64) { time.Sleep(time.Duration(d) * time.Microsecond) }

// phpDate 实现 PHP date() 的常用格式字符。
func phpDate(format string, t time.Time) string {
	var sb strings.Builder
	for i := 0; i < len(format); i++ {
		c := format[i]
		if c == '\\' && i+1 < len(format) {
			i++
			sb.WriteByte(format[i])
			continue
		}
		switch c {
		case 'Y':
			sb.WriteString(fmt.Sprintf("%04d", t.Year()))
		case 'y':
			sb.WriteString(fmt.Sprintf("%02d", t.Year()%100))
		case 'm':
			sb.WriteString(fmt.Sprintf("%02d", int(t.Month())))
		case 'n':
			sb.WriteString(fmt.Sprintf("%d", int(t.Month())))
		case 'F':
			sb.WriteString(t.Month().String())
		case 'M':
			sb.WriteString(t.Month().String()[:3])
		case 'd':
			sb.WriteString(fmt.Sprintf("%02d", t.Day()))
		case 'j':
			sb.WriteString(fmt.Sprintf("%d", t.Day()))
		case 'D':
			sb.WriteString(t.Weekday().String()[:3])
		case 'l':
			sb.WriteString(t.Weekday().String())
		case 'N':
			w := int(t.Weekday())
			if w == 0 {
				w = 7
			}
			sb.WriteString(fmt.Sprintf("%d", w))
		case 'w':
			sb.WriteString(fmt.Sprintf("%d", int(t.Weekday())))
		case 'H':
			sb.WriteString(fmt.Sprintf("%02d", t.Hour()))
		case 'G':
			sb.WriteString(fmt.Sprintf("%d", t.Hour()))
		case 'h':
			h := t.Hour() % 12
			if h == 0 {
				h = 12
			}
			sb.WriteString(fmt.Sprintf("%02d", h))
		case 'g':
			h := t.Hour() % 12
			if h == 0 {
				h = 12
			}
			sb.WriteString(fmt.Sprintf("%d", h))
		case 'i':
			sb.WriteString(fmt.Sprintf("%02d", t.Minute()))
		case 's':
			sb.WriteString(fmt.Sprintf("%02d", t.Second()))
		case 'a':
			if t.Hour() < 12 {
				sb.WriteString("am")
			} else {
				sb.WriteString("pm")
			}
		case 'A':
			if t.Hour() < 12 {
				sb.WriteString("AM")
			} else {
				sb.WriteString("PM")
			}
		case 'U':
			sb.WriteString(fmt.Sprintf("%d", t.Unix()))
		case 'c':
			sb.WriteString(t.Format(time.RFC3339))
		case 'r':
			sb.WriteString(t.Format(time.RFC1123Z))
		case 'L':
			if isLeapYear(t.Year()) {
				sb.WriteString("1")
			} else {
				sb.WriteString("0")
			}
		case 't':
			sb.WriteString(fmt.Sprintf("%d", daysInMonth(t.Year(), t.Month())))
		case 'W':
			_, w := t.ISOWeek()
			sb.WriteString(fmt.Sprintf("%02d", w))
		case 'z':
			sb.WriteString(fmt.Sprintf("%d", t.YearDay()-1))
		case 'o':
			y, _ := t.ISOWeek()
			sb.WriteString(fmt.Sprintf("%04d", y))
		case 'S':
			d := t.Day()
			switch {
			case d >= 11 && d <= 13:
				sb.WriteString("th")
			case d%10 == 1:
				sb.WriteString("st")
			case d%10 == 2:
				sb.WriteString("nd")
			case d%10 == 3:
				sb.WriteString("rd")
			default:
				sb.WriteString("th")
			}
		case 'T':
			sb.WriteString(t.Format("MST"))
		case 'P':
			sb.WriteString(t.Format("-07:00"))
		case 'O':
			sb.WriteString(t.Format("-0700"))
		case 'Z':
			_, off := t.Zone()
			sb.WriteString(fmt.Sprintf("%d", off))
		case 'e':
			sb.WriteString(t.Location().String())
		default:
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

func isLeapYear(y int) bool {
	return (y%4 == 0 && y%100 != 0) || y%400 == 0
}

func daysInMonth(y int, m time.Month) int {
	return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// loadLocation 加载时区（失败时回退到本地时区）。
func loadLocation(name string) (*time.Location, error) {
	if name == "" {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	return loc, nil
}

// parseRelativeTime 解析相对时间字符串（如 "+1 day"、"next monday"）。
func parseRelativeTime(s string, now time.Time, loc *time.Location) (int64, bool) {
	re := regexp.MustCompile(`^([+-]?\d+)\s*(second|minute|hour|day|week|month|year)s?$`)
	if m := re.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
		n, _ := strconv.Atoi(m[1])
		switch m[2] {
		case "second":
			return now.Add(time.Duration(n) * time.Second).Unix(), true
		case "minute":
			return now.Add(time.Duration(n) * time.Minute).Unix(), true
		case "hour":
			return now.Add(time.Duration(n) * time.Hour).Unix(), true
		case "day":
			return now.AddDate(0, 0, n).Unix(), true
		case "week":
			return now.AddDate(0, 0, 7*n).Unix(), true
		case "month":
			return now.AddDate(0, n, 0).Unix(), true
		case "year":
			return now.AddDate(n, 0, 0).Unix(), true
		}
	}
	// next/last weekday
	low := strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(low, "next ") || strings.HasPrefix(low, "last ") {
		delta := 1
		if strings.HasPrefix(low, "last ") {
			delta = -1
		}
		dayName := strings.TrimSpace(low[strings.IndexByte(low, ' ')+1:])
		wd, ok := parseWeekday(dayName)
		if ok {
			cur := int(now.Weekday())
			target := int(wd)
			diff := target - cur
			if delta > 0 && diff <= 0 {
				diff += 7
			}
			if delta < 0 && diff >= 0 {
				diff -= 7
			}
			t := time.Date(now.Year(), now.Month(), now.Day()+diff, now.Hour(), now.Minute(), now.Second(), 0, loc)
			return t.Unix(), true
		}
	}
	return 0, false
}

// parseWeekday 解析星期名称。
func parseWeekday(s string) (time.Weekday, bool) {
	switch strings.ToLower(s) {
	case "sunday", "sun":
		return time.Sunday, true
	case "monday", "mon":
		return time.Monday, true
	case "tuesday", "tue":
		return time.Tuesday, true
	case "wednesday", "wed":
		return time.Wednesday, true
	case "thursday", "thu":
		return time.Thursday, true
	case "friday", "fri":
		return time.Friday, true
	case "saturday", "sat":
		return time.Saturday, true
	}
	return 0, false
}

// 确保 utf8 导入被使用
var _ = utf8.RuneCountInString
