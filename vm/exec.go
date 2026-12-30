package vm

import (
	"fmt"
	"strings"
	"time"

	"phpc/bytecode"
	"phpc/value"
)

// runFrame 执行一个调用帧中的字节码，直到遇到 OpReturn 或异常。
func (vm *VM) runFrame(f *Frame) (any, error) {
	code := f.fn.Code
	pc := 0
	// 记录当前帧，供内置函数访问调用方变量（如 $http_response_header）
	prevFrame := vm.curFrame
	vm.curFrame = f
	defer func() { vm.curFrame = prevFrame }()
	// 内层调用返回的错误：若是 PHP 异常，先尝试在本帧的处理器中处理
	// （通过把异常值重新走 raise 流程实现）
	// 注意：这部分逻辑在 OpCall/OpCallMethod/OpCallStatic/OpCallDynamic/OpNew 中统一处理。
	// push 压栈
	push := func(v any) { f.stack = append(f.stack, v) }
	pop := func() any {
		n := len(f.stack)
		if n == 0 {
			return nil
		}
		v := f.stack[n-1]
		f.stack = f.stack[:n-1]
		return v
	}
	// catchErr 尝试把内层调用抛出的 PHP 异常交给当前帧的异常处理器。
	// 返回值：handled 表示已被处理器接管（调用方应跳过后续的 push），err 表示无法处理需继续向外传播。
	catchErr := func(e error) (bool, error) {
		if e == nil {
			return false, nil
		}
		pe, ok := e.(*phpException)
		if !ok {
			return false, e
		}
		if err := vm.raise(pe.obj, f, &pc); err != nil {
			return false, err
		}
		return true, nil
	}
	// 顶层循环：执行一条指令
	icount := 0
	for pc < len(code) {
		// 每执行 4096 条指令检查一次执行超时（handler 防死循环；热路径上几乎零开销）
		if icount++; icount >= 4096 {
			icount = 0
			if vm.hasDeadline && time.Now().After(vm.deadline) {
				if err := vm.checkDeadline(); err != nil {
					if handled, herr := catchErr(err); handled {
						continue
					} else if herr != nil {
						return nil, herr
					}
				}
			}
		}
		in := code[pc]
		pc++
		var err error
		switch in.Op {
		// ---------- 常量与栈 ----------
		case bytecode.OpNop:
		case bytecode.OpConst:
			push(cloneVal(f.fn.Consts[in.A]))
		case bytecode.OpNil:
			push(nil)
		case bytecode.OpTrue:
			push(true)
		case bytecode.OpFalse:
			push(false)
		case bytecode.OpPop:
			pop()
		case bytecode.OpDup:
			v := f.stack[len(f.stack)-1]
			push(v)
		case bytecode.OpDup2:
			n := len(f.stack)
			a, b := f.stack[n-2], f.stack[n-1]
			push(a)
			push(b)
		case bytecode.OpSwap:
			n := len(f.stack)
			f.stack[n-1], f.stack[n-2] = f.stack[n-2], f.stack[n-1]

		// ---------- 变量 ----------
		case bytecode.OpLoad:
			cell := f.slots[in.A]
			if cell.Val == nil && !cellInitialized(cell) {
				// 未定义变量：PHP 8 是 Warning，这里静默按 null 处理以保持兼容
				push(nil)
			} else if cr, ok := cell.Val.(*concatenationResult); ok {
				// 延迟拼接结果：读取时物化成普通字符串（只做一次），避免每次 .= 都复制整个字符串
				s := cr.String()
				cell.Val = s
				push(s)
			} else {
				push(cloneVal(cell.Val))
			}
		case bytecode.OpLoadQuiet:
			cell := f.slots[in.A]
			if cell.Val == nil {
				push(Undefined{})
			} else if cr, ok := cell.Val.(*concatenationResult); ok {
				s := cr.String()
				cell.Val = s
				push(s)
			} else {
				push(cloneVal(cell.Val))
			}
		case bytecode.OpLoadGlobals:
			push(vm.globalsSnapshot())
		case bytecode.OpStore:
			// 赋值表达式的值为被赋的值：写入槽位后把值留在栈上
			v := pop()
			val := cloneVal(v)
			f.slots[in.A].Val = val
			push(val)
		case bytecode.OpStorePop:
			// 语句级赋值：弹出值写入槽位，不保留结果
			v := pop()
			f.slots[in.A].Val = cloneVal(v)
		case bytecode.OpRefLoad:
			// 压入变量单元引用
			push(f.slots[in.A])
		case bytecode.OpBindRef:
			// 弹出引用单元，让目标槽位共享该单元
			ref, ok := pop().(*Cell)
			if !ok {
				ref = &Cell{Val: ref}
			}
			f.slots[in.A] = ref
			// 绑定引用时，需要让绑定后的变量立即持有该单元的值。
			// 注意：若引用单元来自迭代器（foreach 按引用），它在下次迭代时会被替换为新的单元，
			// 因此槽位必须在每次迭代时重新绑定。
			_ = ref
		case bytecode.OpBindGlobal:
			// 把槽位绑定到全局变量单元
			name := f.fn.Consts[in.B].(string)
			cell := vm.globalCell(name)
			// 保留 $GLOBALS 同步：直接共享单元
			f.slots[in.A] = cell
		case bytecode.OpBindStatic:
			// 把槽位绑定到函数静态变量单元
			name := f.fn.Consts[in.B].(string)
			key := fmt.Sprintf("%d:%s", f.funcIdx, name)
			cell, ok := vm.staticStore[key]
			if !ok {
				var initVal any
				if int(in.C) < len(f.fn.Consts) {
					initVal = cloneVal(f.fn.Consts[in.C])
				}
				cell = &Cell{Val: initVal}
				vm.staticStore[key] = cell
			}
			f.slots[in.A] = cell
		case bytecode.OpUnset:
			f.slots[in.A] = &Cell{}
		case bytecode.OpLoadVarName:
			name := ToString(deref(pop()))
			vm.ensureNameSlots(f)
			if slot, ok := f.nameSlots[name]; ok {
				cell := f.slots[slot]
				if cell.Val == nil {
					push(nil)
				} else {
					push(cloneVal(cell.Val))
				}
			} else if cell, ok := vm.globals[name]; ok && f.fn.IsMain {
				push(cloneVal(cell.Val))
			} else {
				push(nil)
			}
		case bytecode.OpStoreVarName:
			// 栈：[name, value]
			val := pop()
			name := ToString(deref(pop()))
			vm.ensureNameSlots(f)
			if slot, ok := f.nameSlots[name]; ok {
				f.slots[slot].Val = cloneVal(val)
			} else {
				// 动态创建变量：尝试写入全局（仅主程序）
				if f.fn.IsMain {
					vm.globalCell(name).Val = cloneVal(val)
				}
			}
		case bytecode.OpIsset:
			cell := f.slots[in.A]
			push(cell.Val != nil)
		case bytecode.OpIssetVarName:
			name := ToString(deref(pop()))
			vm.ensureNameSlots(f)
			if slot, ok := f.nameSlots[name]; ok {
				push(f.slots[slot].Val != nil)
			} else {
				push(false)
			}

		// ---------- 常量查找 ----------
		case bytecode.OpConstName:
			name := f.fn.Consts[in.A].(string)
			if v, ok := vm.consts[name]; ok {
				push(cloneVal(v))
			} else if v, ok := value.BuiltinConst(name); ok {
				push(cloneVal(v))
			} else {
				return nil, vm.throwNew("Error", "Undefined constant \""+name+"\"")
			}
		case bytecode.OpDefineConst:
			name := f.fn.Consts[in.A].(string)
			v := pop()
			vm.consts[name] = cloneVal(v)

		// ---------- 算术与位运算 ----------
		case bytecode.OpAdd:
			b, a := pop(), pop()
			// 快速路径：int64 + int64 直接相加，避免函数调用与类型 switch 开销
			if ai, aok := deref(a).(int64); aok {
				if bi, bok := deref(b).(int64); bok {
					push(ai + bi)
					break
				}
			}
			v, e := vm.binaryArith("+", deref(a), deref(b))
			if e != nil {
				return nil, e
			}
			push(v)
		case bytecode.OpSub:
			b, a := pop(), pop()
			if ai, aok := deref(a).(int64); aok {
				if bi, bok := deref(b).(int64); bok {
					push(ai - bi)
					break
				}
			}
			v, e := vm.binaryArith("-", deref(a), deref(b))
			if e != nil {
				return nil, e
			}
			push(v)
		case bytecode.OpMul:
			b, a := pop(), pop()
			if ai, aok := deref(a).(int64); aok {
				if bi, bok := deref(b).(int64); bok {
					push(ai * bi)
					break
				}
			}
			v, e := vm.binaryArith("*", deref(a), deref(b))
			if e != nil {
				return nil, e
			}
			push(v)
		case bytecode.OpDiv:
			b, a := pop(), pop()
			v, e := vm.binaryArith("/", deref(a), deref(b))
			if e != nil {
				return nil, e
			}
			push(v)
		case bytecode.OpMod:
			b, a := pop(), pop()
			if ai, aok := deref(a).(int64); aok {
				if bi, bok := deref(b).(int64); bok {
					if bi == 0 {
						return nil, vm.throwNew("DivisionByZeroError", "Modulo by zero")
					}
					push(ai % bi)
					break
				}
			}
			v, e := vm.binaryArith("%", deref(a), deref(b))
			if e != nil {
				return nil, e
			}
			push(v)
		case bytecode.OpPow:
			b, a := pop(), pop()
			v, e := vm.binaryArith("**", deref(a), deref(b))
			if e != nil {
				return nil, e
			}
			push(v)
		case bytecode.OpConcat:
			b, a := pop(), pop()
			push(concatStrings(ToString(deref(a)), ToString(deref(b))))
		case bytecode.OpConcatAppend:
			// 字符串追加 .= ：就地追加到变量的可变字符串缓冲区
			v := pop()
			cell := f.slots[in.A]
			appendToStringCell(cell, ToString(deref(v)))
			if cr, ok := cell.Val.(*concatenationResult); ok {
				// 保持延迟（不物化），表达式结果直接给空串占位（很少使用 .= 的返回值）
				_ = cr
				push("")
			} else {
				push(cloneVal(cell.Val))
			}
		case bytecode.OpNeg:
			a := deref(pop())
			switch x := a.(type) {
			case int64:
				push(-x)
			case float64:
				push(-x)
			case nil:
				push(int64(0))
			case bool:
				if x {
					push(int64(-1))
				} else {
					push(int64(0))
				}
			case string:
				if n, ok := parseNumericString(x); ok {
					if f, isFloat := n.(float64); isFloat {
						push(-f)
					} else {
						push(-n.(int64))
					}
				} else {
					push(int64(0))
				}
			default:
				push(int64(0))
			}
		case bytecode.OpPlus:
			a := deref(pop())
			push(ToNumber(a))
		case bytecode.OpNot:
			push(!ToBool(deref(pop())))
		case bytecode.OpBitNot:
			a := deref(pop())
			switch x := a.(type) {
			case int64:
				push(^x)
			case float64:
				push(^int64(x))
			case string:
				// 字符串按位取反：逐字节取反
				bs := []byte(x)
				for i := range bs {
					bs[i] = ^bs[i]
				}
				push(string(bs))
			default:
				push(^ToInt(a))
			}
		case bytecode.OpBitAnd:
			b, a := deref(pop()), deref(pop())
			// 逻辑与结果作为 bool 处理（用于 isset 链）
			if isBoolLike(a) || isBoolLike(b) {
				push(ToBool(a) && ToBool(b))
			} else {
				push(ToInt(a) & ToInt(b))
			}
		case bytecode.OpBitOr:
			b, a := deref(pop()), deref(pop())
			push(ToInt(a) | ToInt(b))
		case bytecode.OpBitXor:
			b, a := deref(pop()), deref(pop())
			push(ToInt(a) ^ ToInt(b))
		case bytecode.OpLogXor:
			b, a := deref(pop()), deref(pop())
			push(ToBool(a) != ToBool(b))
		case bytecode.OpShl:
			b, a := deref(pop()), deref(pop())
			push(ToInt(a) << uint(ToInt(b)))
		case bytecode.OpShr:
			b, a := deref(pop()), deref(pop())
			push(ToInt(a) >> uint(ToInt(b)))

		// ---------- 比较 ----------
		case bytecode.OpEq:
			b, a := deref(pop()), deref(pop())
			push(vm.looseEqual(a, b))
		case bytecode.OpNeq:
			b, a := deref(pop()), deref(pop())
			push(!vm.looseEqual(a, b))
		case bytecode.OpIdentical:
			b, a := deref(pop()), deref(pop())
			push(vm.strictEqual(a, b))
		case bytecode.OpNotIdentical:
			b, a := deref(pop()), deref(pop())
			push(!vm.strictEqual(a, b))
		case bytecode.OpLt:
			b, a := deref(pop()), deref(pop())
			if ai, aok := a.(int64); aok {
				if bi, bok := b.(int64); bok {
					push(ai < bi)
					break
				}
			}
			push(vm.compare(a, b) < 0)
		case bytecode.OpLe:
			b, a := deref(pop()), deref(pop())
			if ai, aok := a.(int64); aok {
				if bi, bok := b.(int64); bok {
					push(ai <= bi)
					break
				}
			}
			push(vm.compare(a, b) <= 0)
		case bytecode.OpGt:
			b, a := deref(pop()), deref(pop())
			if ai, aok := a.(int64); aok {
				if bi, bok := b.(int64); bok {
					push(ai > bi)
					break
				}
			}
			push(vm.compare(a, b) > 0)
		case bytecode.OpGe:
			b, a := deref(pop()), deref(pop())
			if ai, aok := a.(int64); aok {
				if bi, bok := b.(int64); bok {
					push(ai >= bi)
					break
				}
			}
			push(vm.compare(a, b) >= 0)
		case bytecode.OpSpaceship:
			b, a := deref(pop()), deref(pop())
			push(int64(vm.compare(a, b)))

		// ---------- 类型转换 ----------
		case bytecode.OpCast:
			a := deref(pop())
			switch in.A {
			case bytecode.CastInt:
				push(ToInt(a))
			case bytecode.CastFloat:
				push(ToFloat(a))
			case bytecode.CastString:
				push(ToString(a))
			case bytecode.CastBool:
				push(ToBool(a))
			case bytecode.CastArray:
				push(ToArray(a))
			case bytecode.CastUnset:
				push(nil)
			}

		// ---------- 数组 ----------
		case bytecode.OpArrayNew:
			push(value.NewArray())
		case bytecode.OpArraySet:
			if in.A == 1 {
				// 自动下标追加：[arr, val]
				v := pop()
				arr, ok := pop().(*value.Array)
				if !ok {
					arr = value.NewArray()
				}
				arr.Append(cloneVal(v))
				push(arr)
			} else {
				// 按键设置：[arr, key, val]
				v := pop()
				k := pop()
				arr, ok := pop().(*value.Array)
				if !ok {
					arr = value.NewArray()
				}
				arr.Set(NormalizeArrayKey(k), cloneVal(v))
				push(arr)
			}
		case bytecode.OpArraySpread:
			iterable := deref(pop())
			arr, ok := pop().(*value.Array)
			if !ok {
				arr = value.NewArray()
			}
			if src, ok := iterable.(*value.Array); ok {
				for _, k := range src.Keys() {
					v, _ := src.Get(k)
					if ik, isInt := k.(int64); isInt {
						arr.Append(cloneVal(v))
						_ = ik
					} else {
						arr.Set(k, cloneVal(v))
					}
				}
			}
			push(arr)
		case bytecode.OpIndexGet, bytecode.OpIndexGetQuiet, bytecode.OpIndexGetForWrite:
			key := deref(pop())
			container := deref(pop())
			quiet := in.Op != bytecode.OpIndexGet
			val, e := vm.indexGet(container, key, quiet)
			if e != nil {
				return nil, e
			}
			push(val)
		case bytecode.OpIndexSet:
			val := pop()
			if in.A == 1 {
				// 追加：[container, val]
				container := pop()
				res, e := vm.indexAppend(container, val)
				if e != nil {
					return nil, e
				}
				push(res)
			} else {
				key := pop()
				container := pop()
				res, e := vm.indexSet(container, key, val)
				if e != nil {
					return nil, e
				}
				push(res)
			}
		case bytecode.OpIndexSetVar:
			// 直接修改变量槽位中的数组/字符串：栈 [key, val] -> [val]
			// 这是对单个变量的原地修改：变量持有该数组的唯一引用（值语义下数组不应与
			// 其他变量共享，除非通过引用），因此可以就地修改，无需整数组深拷贝。
			val := pop()
			var key any
			if in.B != 1 {
				key = pop()
			}
			cell := f.slots[in.A]
			container := cell.Val
			if container == nil {
				container = value.NewArray()
			}
			var res any
			var e error
			if arr, ok := container.(*value.Array); ok {
				// 就地修改（in-place）：数组是变量槽位私有的，无需克隆
				if in.B == 1 {
					arr.Append(cloneVal(val))
				} else {
					arr.Set(NormalizeArrayKey(deref(key)), cloneVal(val))
				}
				res = arr
			} else if in.B == 1 {
				res, e = vm.indexAppend(container, val)
			} else {
				res, e = vm.indexSet(container, key, val)
			}
			if e != nil {
				return nil, e
			}
			cell.Val = res
			push(cloneVal(val))
		case bytecode.OpUnsetIndex:
			key := pop()
			container := deref(pop())
			if arr, ok := container.(*value.Array); ok {
				arr.Delete(NormalizeArrayKey(key))
			} else if s, ok := container.(string); ok {
				_ = s
			}
		case bytecode.OpCount:
			a := deref(pop())
			if arr, ok := a.(*value.Array); ok {
				push(int64(arr.Len()))
			} else {
				push(int64(0))
			}

		// ---------- 属性 ----------
		case bytecode.OpPropGet, bytecode.OpPropGetQuiet, bytecode.OpPropGetForWrite:
			objVal := deref(pop())
			name := f.fn.Consts[in.A].(string)
			quiet := in.Op != bytecode.OpPropGet
			val, e := vm.propGet(objVal, name, quiet)
			if e != nil {
				return nil, e
			}
			push(val)
		case bytecode.OpPropSet:
			val := pop()
			objVal := deref(pop())
			name := f.fn.Consts[in.A].(string)
			res, e := vm.propSet(objVal, name, val)
			if e != nil {
				return nil, e
			}
			push(res)
		case bytecode.OpPropUnset:
			objVal := deref(pop())
			name := f.fn.Consts[in.A].(string)
			if obj, ok := objVal.(*Object); ok {
				delete(obj.Props, name)
			}
		case bytecode.OpStaticGet:
			clsName := f.fn.Consts[in.A].(string)
			propName := f.fn.Consts[in.B].(string)
			cls, e := vm.resolveClass(clsName, f)
			if e != nil {
				return nil, e
			}
			if cell, ok := cls.StaticProps[propName]; ok {
				push(cloneVal(cell.Val))
			} else {
				push(nil)
			}
		case bytecode.OpStaticSet:
			val := pop()
			clsName := f.fn.Consts[in.A].(string)
			propName := f.fn.Consts[in.B].(string)
			cls, e := vm.resolveClass(clsName, f)
			if e != nil {
				return nil, e
			}
			cell, ok := cls.StaticProps[propName]
			if !ok {
				cell = &Cell{}
				cls.StaticProps[propName] = cell
			}
			cell.Val = cloneVal(val)
			push(cloneVal(val))
		case bytecode.OpStaticPropUnset:
			clsName := f.fn.Consts[in.A].(string)
			propName := f.fn.Consts[in.B].(string)
			cls, e := vm.resolveClass(clsName, f)
			if e != nil {
				return nil, e
			}
			if cell, ok := cls.StaticProps[propName]; ok {
				cell.Val = nil
			}
		case bytecode.OpClassConst:
			clsName := f.fn.Consts[in.A].(string)
			constName := f.fn.Consts[in.B].(string)
			cls, e := vm.resolveClass(clsName, f)
			if e != nil {
				return nil, e
			}
			v, ok := cls.lookupConst(constName)
			if !ok {
				return nil, vm.throwNew("Error", "Undefined constant "+cls.Name+"::"+constName)
			}
			push(cloneVal(v))
		case bytecode.OpClassExists:
			clsName := f.fn.Consts[in.A].(string)
			push(vm.findClass(clsName) != nil)
		case bytecode.OpMethodExists:
			clsName := f.fn.Consts[in.A].(string)
			mName := f.fn.Consts[in.B].(string)
			cls := vm.findClass(clsName)
			push(cls != nil && cls.lookupMethod(mName) != nil)
		case bytecode.OpGetClass:
			v := deref(pop())
			if obj, ok := v.(*Object); ok {
				push(obj.Class.Name)
			} else {
				push("")
			}

		// ---------- 流程控制 ----------
		case bytecode.OpJmp:
			pc = int(in.A)
		case bytecode.OpJmpIfFalse:
			if !ToBool(deref(pop())) {
				pc = int(in.A)
			}
		case bytecode.OpJmpIfTrue:
			if ToBool(deref(pop())) {
				pc = int(in.A)
			}
		case bytecode.OpJmpIfFalseKeep:
			if !ToBool(deref(f.stack[len(f.stack)-1])) {
				pc = int(in.A)
			}
		case bytecode.OpJmpIfTrueKeep:
			if ToBool(deref(f.stack[len(f.stack)-1])) {
				pc = int(in.A)
			}
		case bytecode.OpJmpIfNotUndefinedKeep:
			if _, isU := f.stack[len(f.stack)-1].(Undefined); !isU {
				pc = int(in.A)
			}
		case bytecode.OpJmpIfNullKeep:
			v := deref(f.stack[len(f.stack)-1])
			if v == nil {
				pc = int(in.A)
			}
		case bytecode.OpJmpIfIssetKeep:
			v := f.stack[len(f.stack)-1]
			if _, isU := v.(Undefined); !isU && deref(v) != nil {
				pc = int(in.A)
			}

		// ---------- 函数调用 ----------
		case bytecode.OpCall:
			name := f.fn.Consts[in.A].(string)
			args := popArgs(&f.stack, int(in.B))
			// 特殊内部函数
			if strings.HasPrefix(name, "__") {
				v, e := vm.callInternal(name, f, args, in)
				if e != nil {
					return nil, e
				}
				push(v)
				break
			}
			res, e := vm.callByName(name, args)
			if e != nil {
				if handled, err := catchErr(e); handled {
					break
				} else if err != nil {
					return nil, err
				}
			}
			push(res)
		case bytecode.OpCallMethod:
			args := popArgs(&f.stack, int(in.B))
			objVal := deref(pop())
			name := f.fn.Consts[in.A].(string)
			nullsafe := in.C == 1
			if objVal == nil {
				if nullsafe {
					push(nil)
					break
				}
				if handled, err := catchErr(vm.throwNew("Error", "Call to a member function "+name+"() on null")); handled {
					break
				} else if err != nil {
					return nil, err
				}
			}
			obj, ok := objVal.(*Object)
			if !ok {
				if handled, err := catchErr(vm.throwNew("Error", "Call to a member function "+name+"() on "+typeName(objVal))); handled {
					break
				} else if err != nil {
					return nil, err
				}
			}
			res, e := vm.callMethod(obj, name, args)
			if e != nil {
				if handled, err := catchErr(e); handled {
					break
				} else if err != nil {
					return nil, err
				}
			}
			push(res)
		case bytecode.OpCallStatic:
			args := popArgs(&f.stack, int(in.C))
			clsName := f.fn.Consts[in.A].(string)
			mName := f.fn.Consts[in.B].(string)
			cls, e := vm.resolveClass(clsName, f)
			if e != nil {
				if handled, err := catchErr(e); handled {
					break
				} else if err != nil {
					return nil, err
				}
			}
			res, e := vm.callStaticClass(cls, mName, args)
			if e != nil {
				if handled, err := catchErr(e); handled {
					break
				} else if err != nil {
					return nil, err
				}
			}
			push(res)
		case bytecode.OpCallDynamic:
			args := popArgs(&f.stack, int(in.A))
			callee := pop()
			res, e := vm.callValue(callee, args)
			if e != nil {
				if handled, err := catchErr(e); handled {
					break
				} else if err != nil {
					return nil, err
				}
			}
			push(res)
		case bytecode.OpNew:
			args := popArgs(&f.stack, int(in.B))
			clsName := f.fn.Consts[in.A].(string)
			cls, e := vm.resolveClass(clsName, f)
			if e != nil {
				if handled, err := catchErr(e); handled {
					break
				} else if err != nil {
					return nil, err
				}
			}
			obj, e := vm.newObject(cls, args)
			if e != nil {
				if handled, err := catchErr(e); handled {
					break
				} else if err != nil {
					return nil, err
				}
			}
			push(obj)
		case bytecode.OpClone:
			v := deref(pop())
			if obj, ok := v.(*Object); ok {
				clone := &Object{Class: obj.Class, Props: make(map[string]*Cell, len(obj.Props)), vm: obj.vm}
				for k, c := range obj.Props {
					clone.Props[k] = &Cell{Val: cloneVal(c.Val)}
				}
				push(clone)
			} else {
				push(v)
			}
		case bytecode.OpInstanceof:
			v := deref(pop())
			clsName := f.fn.Consts[in.A].(string)
			if obj, ok := v.(*Object); ok {
				push(vm.isInstanceOf(obj, clsName))
			} else {
				push(false)
			}
		case bytecode.OpReturn:
			v := pop()
			// 如果有 finally 处理器未结束，需要处理（简化：直接返回）
			return deref(v), nil
		case bytecode.OpMakeClosure:
			ci := vm.prog.Closures[in.A]
			fn := vm.prog.Functions[ci.FuncIdx]
			cl := &Closure{Fn: fn, FuncIdx: ci.FuncIdx, This: f.this, Class: f.class, StaticVars: make(map[string]*Cell)}
			for _, cap := range ci.Captures {
				if cap.ByRef {
					// 按引用捕获：共享外层变量的 Cell
					cl.Captures = append(cl.Captures, f.slots[cap.Slot])
				} else {
					// 按值捕获：复制一份值（数组深拷贝）
					cl.Captures = append(cl.Captures, &Cell{Val: cloneVal(f.slots[cap.Slot].Val)})
				}
			}
			push(cl)
		case bytecode.OpEcho:
			vm.write(ToString(deref(pop())))
		case bytecode.OpPrint:
			s := ToString(deref(pop()))
			vm.write(s)
			push(int64(1))
		case bytecode.OpInclude:
			path := ToString(deref(pop()))
			kind := f.fn.Consts[in.A].(string)
			v, e := vm.includeFile(path, kind, f)
			if e != nil {
				return nil, e
			}
			push(v)

		// ---------- 异常 ----------
		case bytecode.OpPushHandler:
			h := &handler{catchPC: int(in.A), finallyPC: int(in.B), stackDepth: len(f.stack)}
			f.handlers = append(f.handlers, h)
		case bytecode.OpPopHandler:
			if len(f.handlers) > 0 {
				f.handlers = f.handlers[:len(f.handlers)-1]
			}
		case bytecode.OpEnterFinally:
			if len(f.handlers) > 0 {
				f.handlers[len(f.handlers)-1].state = 2
			}
		case bytecode.OpThrow:
			v := pop()
			if err := vm.raise(v, f, &pc); err != nil {
				return nil, err
			}
		case bytecode.OpRethrow:
			v := pop()
			if err := vm.raise(v, f, &pc); err != nil {
				return nil, err
			}
		case bytecode.OpCatchHandled:
			if len(f.handlers) > 0 {
				h := f.handlers[len(f.handlers)-1]
				h.hasPending = false
				h.pendingExc = nil
			}
		case bytecode.OpPushExc:
			// 压入当前异常（由 handler 的 pendingExc 保存）
			if len(f.handlers) > 0 {
				h := f.handlers[len(f.handlers)-1]
				push(h.pendingExc)
			} else {
				push(nil)
			}
		case bytecode.OpEndFinally:
			// finally 结束：弹出处理器；若有待处理异常则向外抛出
			if len(f.handlers) > 0 {
				h := f.handlers[len(f.handlers)-1]
				if h.state == 2 {
					f.handlers = f.handlers[:len(f.handlers)-1]
					if h.hasPending {
						if err := vm.raise(h.pendingExc, f, &pc); err != nil {
							return nil, err
						}
					}
				}
			}

		// ---------- 迭代器 ----------
		case bytecode.OpIterInit:
			iterable := pop()
			// 若迭代的是变量单元（按引用遍历时由编译器传入引用单元），直接修改该变量单元中的数组
			var srcCell *Cell
			if cell, ok := iterable.(*Cell); ok {
				srcCell = cell
				iterable = cell.Val
			}
			iterable = deref(iterable)
			it := &Iter{byRef: in.A == 1, sourceCell: srcCell}
			// 按引用遍历需要修改原数组，因此操作原始数组对象；按值遍历使用副本以免被后续修改影响
			switch t := iterable.(type) {
			case *value.Array:
				it.arr = t
				it.keys = t.Keys()
			case *Object:
				if m := t.Class.lookupMethod("getIterator"); m != nil {
					res, e := vm.invokeMethod(t, m, nil)
					if e != nil {
						return nil, e
					}
					if arr, ok := res.(*value.Array); ok {
						it.arr = arr
						it.keys = arr.Keys()
					}
				}
			}
			if it.arr == nil {
				it.arr = value.NewArray()
			}
			push(it)
		case bytecode.OpIterValid:
			it := f.stack[len(f.stack)-1].(*Iter)
			push(it.idx < len(it.keys))
		case bytecode.OpIterKey:
			it := f.stack[len(f.stack)-1].(*Iter)
			if it.idx < len(it.keys) {
				push(it.keys[it.idx])
			} else {
				push(nil)
			}
		case bytecode.OpIterVal:
			it := f.stack[len(f.stack)-1].(*Iter)
			if it.idx < len(it.keys) {
				k := it.keys[it.idx]
				v, _ := it.arr.Get(k)
				if it.byRef {
					// 按引用遍历：把数组元素取出放入变量单元，并在 IterNext 时写回。
					// 注意：OpIterVal 不弹出迭代器，栈顶是迭代器本身；元素值压在其上方。
					cell := &Cell{Val: cloneVal(v)}
					it.curCell = cell
					it.curKey = k
					it.hasCur = true
					push(cell)
				} else {
					push(cloneVal(v))
				}
			} else {
				push(nil)
			}
		case bytecode.OpIterNext:
			it := f.stack[len(f.stack)-1].(*Iter)
			if it.byRef && it.hasCur && it.curCell != nil {
				it.arr.Set(it.curKey, it.curCell.Val)
				if it.sourceCell != nil {
					it.sourceCell.Val = it.arr
				}
			}
			it.idx++
			it.hasCur = false
		case bytecode.OpIterClose:
			it := f.stack[len(f.stack)-1].(*Iter)
			if it.byRef && it.hasCur && it.curCell != nil {
				it.arr.Set(it.curKey, it.curCell.Val)
				if it.sourceCell != nil {
					it.sourceCell.Val = it.arr
				}
			}
			pop()

		// ---------- 其他 ----------
		case bytecode.OpIssetValue:
			v := f.stack[len(f.stack)-1]
			if _, isU := v.(Undefined); isU || deref(v) == nil {
				f.stack[len(f.stack)-1] = false
			} else {
				f.stack[len(f.stack)-1] = true
			}
		case bytecode.OpEmptyValue:
			v := f.stack[len(f.stack)-1]
			if _, isU := v.(Undefined); isU {
				f.stack[len(f.stack)-1] = true
			} else {
				f.stack[len(f.stack)-1] = !ToBool(deref(v))
			}
		case bytecode.OpInc:
			// 变量自增/自减
			cell := f.slots[in.A]
			old := cell.Val
			var newVal any
			switch x := old.(type) {
			case int64:
				newVal = x + int64(in.C)
			case float64:
				newVal = x + float64(in.C)
			case nil:
				newVal = int64(in.C)
				if in.C < 0 {
					newVal = int64(0) // PHP 中 null-- 仍为 null
				}
			case string:
				if n, ok := parseNumericString(x); ok {
					if fl, isF := n.(float64); isF {
						newVal = fl + float64(in.C)
					} else {
						newVal = n.(int64) + int64(in.C)
					}
				} else if in.C > 0 {
					// 字符串自增：PHP 规则 a -> b, z -> aa
					newVal = incrementString(x)
				} else {
					newVal = x
				}
			default:
				newVal = old
			}
			cell.Val = newVal
			if in.B == 1 {
				// 后置：返回旧值
				if old == nil {
					push(nil)
				} else {
					push(old)
				}
			} else {
				push(cloneVal(newVal))
			}
		case bytecode.OpIncValue:
			v := deref(pop())
			var newVal any
			switch x := v.(type) {
			case int64:
				newVal = x + int64(in.C)
			case float64:
				newVal = x + float64(in.C)
			case nil:
				newVal = int64(in.C)
				if in.C < 0 {
					newVal = nil
				}
			case string:
				if n, ok := parseNumericString(x); ok {
					if fl, isF := n.(float64); isF {
						newVal = fl + float64(in.C)
					} else {
						newVal = n.(int64) + int64(in.C)
					}
				} else if in.C > 0 {
					newVal = incrementString(x)
				} else {
					newVal = x
				}
			default:
				newVal = v
			}
			push(newVal)
		case bytecode.OpTypeOf:
			push(typeName(deref(pop())))
		case bytecode.OpToString:
			push(ToString(deref(pop())))
		default:
			return nil, fmt.Errorf("未知操作码 %d（pc=%d）", in.Op, pc-1)
		}
		_ = err
	}
	return nil, nil
}

// cellInitialized 判断变量单元是否被赋过值。
// 由于我们无法区分“从未赋值”与“赋值为 null”，这里用一个约定：
// 单元初始 Val 为 nil 且从未被写入。为了简化，直接按 nil 判断。
func cellInitialized(c *Cell) bool { return c.Val != nil }

// popArgs 从栈上弹出 n 个参数，返回按原顺序排列的参数切片。
// 栈布局：[arg0, arg1, ..., argN-1]（arg0 先压入）。
func popArgs(stack *[]any, n int) []any {
	s := *stack
	args := make([]any, n)
	copy(args, s[len(s)-n:])
	*stack = s[:len(s)-n]
	return args
}

// raise 抛出异常：在当前帧中查找异常处理器，若无则返回错误向调用方传播。
//
// 处理器状态机：
//
//	state 0：try 体执行中
//	  - 有 catch 且 catchPC >= 0：恢复栈深度，压入异常值，跳到 catchPC，state=1
//	  - 否则有 finallyPC >= 0：恢复栈深度，保存异常，跳到 finallyPC，state=2
//	  - 否则：弹出处理器，继续向外
//	state 1：catch 体执行中（catch 内再次抛出）
//	  - 有 finallyPC >= 0：恢复栈深度，保存异常，跳到 finallyPC，state=2
//	  - 否则：弹出处理器，继续向外
//	state 2：finally 执行中（finally 内再次抛出）
//	  - 弹出处理器，继续向外（新异常覆盖旧异常）
func (vm *VM) raise(v any, f *Frame, pc *int) error {
	var excObj *Object
	if x, ok := v.(*Object); ok {
		excObj = x
	} else {
		excObj = vm.makeException("Error", "Can only throw objects", 0)
	}
	err := &phpException{obj: excObj}
	for len(f.handlers) > 0 {
		h := f.handlers[len(f.handlers)-1]
		if len(f.stack) > h.stackDepth {
			f.stack = f.stack[:h.stackDepth]
		}
		switch h.state {
		case 0:
			if h.catchPC >= 0 {
				h.state = 1
				h.pendingExc = excObj
				h.hasPending = true
				f.stack = append(f.stack, excObj)
				*pc = h.catchPC
				return nil
			}
			if h.finallyPC >= 0 {
				h.state = 2
				h.pendingExc = excObj
				h.hasPending = true
				*pc = h.finallyPC
				return nil
			}
		case 1:
			if h.finallyPC >= 0 {
				h.state = 2
				h.pendingExc = excObj
				h.hasPending = true
				*pc = h.finallyPC
				return nil
			}
		}
		// 该处理器无法处理（或处于 finally 中）：弹出后继续向外传播
		f.handlers = f.handlers[:len(f.handlers)-1]
	}
	return err
}

// callInternal 执行编译器生成的内部辅助函数调用。
func (vm *VM) callInternal(name string, f *Frame, args []any, in bytecode.Instr) (any, error) {
	switch name {
	case "__exit":
		code := 0
		if len(args) > 0 && args[0] != nil {
			if s, ok := args[0].(string); ok {
				vm.write(s)
			} else {
				code = int(ToInt(deref(args[0])))
			}
		}
		return nil, &exitSignal{code: code}
	case "__throw":
		cls := "Exception"
		msg := ""
		if len(args) > 0 {
			cls = ToString(deref(args[0]))
		}
		if len(args) > 1 {
			msg = ToString(deref(args[1]))
		}
		return nil, vm.throwNew(cls, msg)
	case "__catch_matches":
		// args: [exc, typeName, className]
		typeName := ""
		if len(args) > 1 {
			typeName = ToString(deref(args[1]))
		}
		className := ""
		if len(args) > 2 {
			className = ToString(deref(args[2]))
		}
		if typeName == "*" || typeName == "Throwable" {
			return true, nil
		}
		// 去掉命名空间前缀
		typeName = strings.TrimPrefix(typeName, "\\")
		if idx := strings.LastIndex(typeName, "\\"); idx >= 0 {
			typeName = typeName[idx+1:]
		}
		if strings.EqualFold(className, typeName) {
			return true, nil
		}
		// 检查继承关系
		if excObj, ok := args[0].(*Object); ok {
			if target := vm.findClass(typeName); target != nil && excObj.Class.isSubclassOf(target) {
				return true, nil
			}
		}
		return false, nil
	case "__spread_marker":
		// 展开参数标记：把数组元素逐个压回栈（简化：返回数组本身，调用时由 popArgs 处理）
		if len(args) > 0 {
			if arr, ok := args[0].(*value.Array); ok {
				return arr, nil
			}
		}
		return value.NewArray(), nil
	}
	return nil, vm.throwNew("Error", "Unknown internal function "+name)
}
