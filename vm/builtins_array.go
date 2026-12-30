package vm

import (
	"sort"
	"strings"

	"phpc/value"
)

// ---------- 数组函数 ----------

func registerArrayFuncs() {
	builtinFuncs["count"] = func(vm *VM, args []any) (any, error) {
		return int64(vm.countValue(arg(args, 0), len(args) > 1 && argInt(args, 1) == 1)), nil
	}
	builtinFuncs["sizeof"] = builtinFuncs["count"]
	builtinFuncs["array_push"] = func(vm *VM, args []any) (any, error) {
		// 注意：PHP 中 array_push 是引用传递；我们的参数若是 Cell 则直接修改
		if len(args) == 0 {
			return int64(0), nil
		}
		var arr *value.Array
		if c, ok := args[0].(*Cell); ok {
			if a, ok := c.Val.(*value.Array); ok {
				arr = a
			} else if c.Val == nil {
				arr = value.NewArray()
				c.Val = arr
			}
		} else if a, ok := args[0].(*value.Array); ok {
			arr = a
		}
		if arr == nil {
			return nil, vm.throwNew("TypeError", "array_push(): Argument #1 ($array) must be of type array")
		}
		for _, v := range args[1:] {
			arr.Append(cloneArg(v))
		}
		return int64(arr.Len()), nil
	}
	builtinFuncs["array_pop"] = func(vm *VM, args []any) (any, error) {
		cell, ok := args[0].(*Cell)
		if !ok {
			return nil, nil
		}
		arr, ok := cell.Val.(*value.Array)
		if !ok || arr.Len() == 0 {
			return nil, nil
		}
		keys := arr.Keys()
		last := keys[len(keys)-1]
		v, _ := arr.Get(last)
		arr.Delete(last)
		return v, nil
	}
	builtinFuncs["array_shift"] = func(vm *VM, args []any) (any, error) {
		cell, ok := args[0].(*Cell)
		if !ok {
			return nil, nil
		}
		arr, ok := cell.Val.(*value.Array)
		if !ok || arr.Len() == 0 {
			return nil, nil
		}
		keys := arr.Keys()
		first := keys[0]
		v, _ := arr.Get(first)
		arr.Delete(first)
		// 重新索引数字键
		newArr := value.NewArray()
		for _, k := range arr.Keys() {
			val, _ := arr.Get(k)
			if _, isInt := k.(int64); isInt {
				newArr.Append(val)
			} else {
				newArr.Set(k, val)
			}
		}
		cell.Val = newArr
		return v, nil
	}
	builtinFuncs["array_unshift"] = func(vm *VM, args []any) (any, error) {
		cell, ok := args[0].(*Cell)
		if !ok {
			return int64(0), nil
		}
		arr, ok := cell.Val.(*value.Array)
		if !ok {
			arr = value.NewArray()
		}
		newArr := value.NewArray()
		for _, v := range args[1:] {
			newArr.Append(cloneArg(v))
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			if _, isInt := k.(int64); isInt {
				newArr.Append(v)
			} else {
				newArr.Set(k, v)
			}
		}
		cell.Val = newArr
		return int64(newArr.Len()), nil
	}
	builtinFuncs["array_keys"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		res := value.NewArray()
		if arr == nil {
			return res, nil
		}
		if len(args) > 1 {
			// 按值过滤
			needle := arg(args, 1)
			strict := len(args) > 2 && argBool(args, 2)
			for _, k := range arr.Keys() {
				v, _ := arr.Get(k)
				match := vm.strictEqual(v, needle)
				if !strict {
					match = vm.looseEqual(v, needle)
				}
				if match {
					res.Append(k)
				}
			}
			return res, nil
		}
		for _, k := range arr.Keys() {
			res.Append(k)
		}
		return res, nil
	}
	builtinFuncs["array_values"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		res := value.NewArray()
		if arr == nil {
			return res, nil
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			res.Append(cloneVal(v))
		}
		return res, nil
	}
	builtinFuncs["array_merge"] = func(vm *VM, args []any) (any, error) {
		res := value.NewArray()
		for _, a := range args {
			arr, ok := deref(a).(*value.Array)
			if !ok {
				continue
			}
			for _, k := range arr.Keys() {
				v, _ := arr.Get(k)
				if _, isInt := k.(int64); isInt {
					res.Append(cloneVal(v))
				} else {
					res.Set(k, cloneVal(v))
				}
			}
		}
		return res, nil
	}
	builtinFuncs["array_merge_recursive"] = builtinFuncs["array_merge"]
	builtinFuncs["array_combine"] = func(vm *VM, args []any) (any, error) {
		keys := argArr(args, 0)
		vals := argArr(args, 1)
		if keys == nil || vals == nil || keys.Len() != vals.Len() {
			return nil, vm.throwNew("ValueError", "array_combine(): Argument #1 ($keys) and argument #2 ($values) must have the same number of elements")
		}
		res := value.NewArray()
		kk := keys.Vals()
		vv := vals.Vals()
		for i := range kk {
			res.Set(NormalizeArrayKey(kk[i]), cloneVal(vv[i]))
		}
		return res, nil
	}
	builtinFuncs["array_flip"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		res := value.NewArray()
		if arr == nil {
			return res, nil
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			if _, isInt := v.(int64); isInt || isStringVal(v) {
				res.Set(NormalizeArrayKey(v), k)
			}
		}
		return res, nil
	}
	builtinFuncs["array_reverse"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		res := value.NewArray()
		if arr == nil {
			return res, nil
		}
		preserve := len(args) > 1 && argBool(args, 1)
		keys := arr.Keys()
		for i := len(keys) - 1; i >= 0; i-- {
			v, _ := arr.Get(keys[i])
			if preserve {
				res.Set(keys[i], cloneVal(v))
			} else {
				res.Append(cloneVal(v))
			}
		}
		return res, nil
	}
	builtinFuncs["array_search"] = func(vm *VM, args []any) (any, error) {
		needle := arg(args, 0)
		arr := argArr(args, 1)
		strict := len(args) > 2 && argBool(args, 2)
		if arr == nil {
			return false, nil
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			if (strict && vm.strictEqual(v, needle)) || (!strict && vm.looseEqual(v, needle)) {
				return k, nil
			}
		}
		return false, nil
	}
	builtinFuncs["in_array"] = func(vm *VM, args []any) (any, error) {
		res, err := builtinFuncs["array_search"](vm, []any{arg(args, 0), arg(args, 1), arg(args, 2)})
		if err != nil {
			return nil, err
		}
		return res != false, nil
	}
	builtinFuncs["array_key_exists"] = func(vm *VM, args []any) (any, error) {
		key := arg(args, 0)
		if arr, ok := arg(args, 1).(*value.Array); ok {
			return arr.Has(NormalizeArrayKey(key)), nil
		}
		return false, nil
	}
	builtinFuncs["key_exists"] = builtinFuncs["array_key_exists"]
	builtinFuncs["array_slice"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		if arr == nil {
			return value.NewArray(), nil
		}
		keys := arr.Keys()
		n := len(keys)
		offset := int(argInt(args, 1))
		if offset < 0 {
			offset = n + offset
			if offset < 0 {
				offset = 0
			}
		}
		if offset > n {
			offset = n
		}
		length := n - offset
		if len(args) > 2 && args[2] != nil {
			length = int(argInt(args, 2))
			if length < 0 {
				length = n - offset + length
			}
		}
		if length < 0 {
			length = 0
		}
		end := offset + length
		if end > n {
			end = n
		}
		preserve := len(args) > 3 && argBool(args, 3)
		res := value.NewArray()
		for _, k := range keys[offset:end] {
			v, _ := arr.Get(k)
			if preserve {
				res.Set(k, cloneVal(v))
			} else {
				if _, isInt := k.(int64); isInt {
					res.Append(cloneVal(v))
				} else {
					res.Set(k, cloneVal(v))
				}
			}
		}
		return res, nil
	}
	builtinFuncs["array_splice"] = func(vm *VM, args []any) (any, error) {
		// 简化实现：修改原数组并返回被移除的元素
		cell, ok := args[0].(*Cell)
		if !ok {
			return value.NewArray(), nil
		}
		arr, ok := cell.Val.(*value.Array)
		if !ok {
			return value.NewArray(), nil
		}
		vals := arr.Vals()
		keys := arr.Keys()
		n := len(vals)
		offset := int(argInt(args, 1))
		if offset < 0 {
			offset = n + offset
			if offset < 0 {
				offset = 0
			}
		}
		if offset > n {
			offset = n
		}
		length := n - offset
		if len(args) > 2 && args[2] != nil {
			length = int(argInt(args, 2))
			if length < 0 {
				length = n - offset + length
			}
		}
		if length < 0 {
			length = 0
		}
		end := offset + length
		if end > n {
			end = n
		}
		removed := value.NewArray()
		for i := offset; i < end; i++ {
			removed.Append(cloneVal(vals[i]))
		}
		newArr := value.NewArray()
		for i := 0; i < offset; i++ {
			newArr.Set(keys[i], cloneVal(vals[i]))
		}
		if len(args) > 3 {
			if rep, ok := arg(args, 3).(*value.Array); ok {
				for _, k := range rep.Keys() {
					v, _ := rep.Get(k)
					newArr.Append(cloneVal(v))
				}
			} else {
				newArr.Append(cloneVal(arg(args, 3)))
			}
		}
		for i := end; i < n; i++ {
			newArr.Append(cloneVal(vals[i]))
		}
		cell.Val = newArr
		return removed, nil
	}
	builtinFuncs["array_fill"] = func(vm *VM, args []any) (any, error) {
		start := int(argInt(args, 0))
		count := int(argInt(args, 1))
		val := arg(args, 2)
		res := value.NewArray()
		for i := 0; i < count; i++ {
			res.Set(int64(start+i), cloneVal(val))
		}
		return res, nil
	}
	builtinFuncs["array_fill_keys"] = func(vm *VM, args []any) (any, error) {
		keys := argArr(args, 0)
		val := arg(args, 1)
		res := value.NewArray()
		if keys == nil {
			return res, nil
		}
		for _, k := range keys.Vals() {
			res.Set(NormalizeArrayKey(k), cloneVal(val))
		}
		return res, nil
	}
	builtinFuncs["array_pad"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		size := int(argInt(args, 1))
		val := arg(args, 2)
		res := value.NewArray()
		if arr != nil {
			for _, k := range arr.Keys() {
				v, _ := arr.Get(k)
				res.Append(cloneVal(v))
			}
		}
		n := res.Len()
		if size > n {
			pad := size - n
			if argInt(args, 1) < 0 {
				// 左侧填充
				out := value.NewArray()
				for i := 0; i < pad; i++ {
					out.Append(cloneVal(val))
				}
				for _, k := range res.Keys() {
					v, _ := res.Get(k)
					out.Append(cloneVal(v))
				}
				return out, nil
			}
			for i := 0; i < pad; i++ {
				res.Append(cloneVal(val))
			}
		}
		return res, nil
	}
	builtinFuncs["array_chunk"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		size := int(argInt(args, 1))
		if size < 1 {
			return nil, vm.throwNew("ValueError", "array_chunk(): Argument #2 ($length) must be greater than 0")
		}
		preserve := len(args) > 2 && argBool(args, 2)
		res := value.NewArray()
		if arr == nil {
			return res, nil
		}
		chunk := value.NewArray()
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			if preserve {
				chunk.Set(k, cloneVal(v))
			} else {
				chunk.Append(cloneVal(v))
			}
			if chunk.Len() >= size {
				res.Append(chunk)
				chunk = value.NewArray()
			}
		}
		if chunk.Len() > 0 {
			res.Append(chunk)
		}
		return res, nil
	}
	builtinFuncs["array_unique"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		res := value.NewArray()
		if arr == nil {
			return res, nil
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			dup := false
			for _, k2 := range res.Keys() {
				v2, _ := res.Get(k2)
				if vm.looseEqual(v, v2) {
					dup = true
					break
				}
			}
			if !dup {
				res.Set(k, cloneVal(v))
			}
		}
		return res, nil
	}
	builtinFuncs["array_count_values"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		res := value.NewArray()
		if arr == nil {
			return res, nil
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			nv, _ := res.Get(NormalizeArrayKey(v))
			res.Set(NormalizeArrayKey(v), ToInt(nv)+1)
		}
		return res, nil
	}
	builtinFuncs["array_sum"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		var sum any = int64(0)
		if arr == nil {
			return sum, nil
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			if _, isArr := v.(*value.Array); isArr {
				continue
			}
			var err error
			sum, err = vm.binaryArith("+", sum, v)
			if err != nil {
				return nil, err
			}
		}
		return sum, nil
	}
	builtinFuncs["array_product"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		var prod any = int64(1)
		if arr == nil {
			return prod, nil
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			var err error
			prod, err = vm.binaryArith("*", prod, v)
			if err != nil {
				return nil, err
			}
		}
		return prod, nil
	}
	builtinFuncs["array_column"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		colKey := arg(args, 1)
		var idxKey any
		if len(args) > 2 {
			idxKey = arg(args, 2)
		}
		res := value.NewArray()
		if arr == nil {
			return res, nil
		}
		for _, k := range arr.Keys() {
			row, _ := arr.Get(k)
			rowObj, isObj := row.(*Object)
			rowArr, isArr := row.(*value.Array)
			if colKey == nil {
				if isObj {
					res.Append(cloneVal(row))
				} else {
					res.Append(cloneVal(row))
				}
				continue
			}
			var val any
			var ok bool
			if isObj {
				if c, exists := rowObj.Props[ToString(colKey)]; exists {
					val, ok = cloneVal(c.Val), true
				}
			} else if isArr {
				val, ok = rowArr.Get(NormalizeArrayKey(colKey))
				val = cloneVal(val)
			}
			if !ok {
				continue
			}
			if idxKey != nil {
				var ik any
				var iok bool
				if isObj {
					if c, exists := rowObj.Props[ToString(idxKey)]; exists {
						ik, iok = c.Val, true
					}
				} else if isArr {
					ik, iok = rowArr.Get(NormalizeArrayKey(idxKey))
				}
				if iok {
					res.Set(NormalizeArrayKey(ik), val)
					continue
				}
			}
			res.Append(val)
		}
		return res, nil
	}
	builtinFuncs["array_map"] = func(vm *VM, args []any) (any, error) {
		cb := arg(args, 0)
		if len(args) == 2 {
			arr := argArr(args, 1)
			res := value.NewArray()
			if arr == nil {
				return res, nil
			}
			for _, k := range arr.Keys() {
				v, _ := arr.Get(k)
				if cb == nil {
					res.Set(k, cloneVal(v))
					continue
				}
				r, err := vm.callValue(cb, []any{v})
				if err != nil {
					return nil, err
				}
				if _, isInt := k.(int64); isInt {
					res.Append(r)
				} else {
					res.Set(k, r)
				}
			}
			return res, nil
		}
		// 多数组版本
		arrays := make([]*value.Array, len(args)-1)
		maxLen := 0
		for i := 1; i < len(args); i++ {
			a := argArr(args, i)
			arrays[i-1] = a
			if a != nil && a.Len() > maxLen {
				maxLen = a.Len()
			}
		}
		res := value.NewArray()
		for i := 0; i < maxLen; i++ {
			callArgs := make([]any, len(arrays))
			for j, a := range arrays {
				if a == nil {
					callArgs[j] = nil
					continue
				}
				ks := a.Keys()
				if i < len(ks) {
					v, _ := a.Get(ks[i])
					callArgs[j] = v
				}
			}
			var r any
			var err error
			if cb == nil {
				r = callArgs
			} else {
				r, err = vm.callValue(cb, callArgs)
				if err != nil {
					return nil, err
				}
			}
			res.Append(r)
		}
		return res, nil
	}
	builtinFuncs["array_filter"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		var cb any
		if len(args) > 1 {
			cb = arg(args, 1)
		}
		mode := int64(0)
		if len(args) > 2 {
			mode = argInt(args, 2)
		}
		res := value.NewArray()
		if arr == nil {
			return res, nil
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			var keep bool
			if cb == nil {
				keep = ToBool(v)
			} else {
				var callArgs []any
				switch mode {
				case 1: // ARRAY_FILTER_USE_BOTH
					callArgs = []any{v, k}
				case 2: // ARRAY_FILTER_USE_KEY
					callArgs = []any{k}
				default:
					callArgs = []any{v}
				}
				r, err := vm.callValue(cb, callArgs)
				if err != nil {
					return nil, err
				}
				keep = ToBool(r)
			}
			if keep {
				res.Set(k, cloneVal(v))
			}
		}
		return res, nil
	}
	builtinFuncs["array_reduce"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		cb := arg(args, 1)
		var carry any
		if len(args) > 2 {
			carry = cloneVal(arg(args, 2))
		}
		if arr == nil {
			return carry, nil
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			r, err := vm.callValue(cb, []any{carry, v})
			if err != nil {
				return nil, err
			}
			carry = r
		}
		return carry, nil
	}
	builtinFuncs["array_walk"] = func(vm *VM, args []any) (any, error) {
		cell, ok := args[0].(*Cell)
		if !ok {
			if a, ok := args[0].(*value.Array); ok {
				cell = &Cell{Val: a}
			} else {
				return true, nil
			}
		}
		arr, ok := cell.Val.(*value.Array)
		if !ok {
			return true, nil
		}
		cb := arg(args, 1)
		var extra any
		if len(args) > 2 {
			extra = arg(args, 2)
		}
		for _, k := range arr.Keys() {
			v, _ := arr.Get(k)
			callArgs := []any{v, k}
			if len(args) > 2 {
				callArgs = append(callArgs, extra)
			}
			// 引用传递值以便修改
			valCell := &Cell{Val: v}
			callArgs[0] = valCell
			if _, err := vm.callValue(cb, callArgs); err != nil {
				return nil, err
			}
			arr.Set(k, valCell.Val)
		}
		return true, nil
	}
	builtinFuncs["array_walk_recursive"] = builtinFuncs["array_walk"]
	builtinFuncs["array_key_first"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		if arr == nil || arr.Len() == 0 {
			return nil, nil
		}
		return arr.Keys()[0], nil
	}
	builtinFuncs["array_key_last"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		if arr == nil || arr.Len() == 0 {
			return nil, nil
		}
		keys := arr.Keys()
		return keys[len(keys)-1], nil
	}
	builtinFuncs["array_is_list"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		if arr == nil {
			return true, nil
		}
		for i, k := range arr.Keys() {
			if ik, ok := k.(int64); !ok || ik != int64(i) {
				return false, nil
			}
		}
		return true, nil
	}
	builtinFuncs["array_diff"] = func(vm *VM, args []any) (any, error) {
		first := argArr(args, 0)
		res := value.NewArray()
		if first == nil {
			return res, nil
		}
		others := make([]*value.Array, 0, len(args)-1)
		for i := 1; i < len(args); i++ {
			if a := argArr(args, i); a != nil {
				others = append(others, a)
			}
		}
		for _, k := range first.Keys() {
			v, _ := first.Get(k)
			found := false
			for _, o := range others {
				for _, ok2 := range o.Keys() {
					ov, _ := o.Get(ok2)
					if ToString(ov) == ToString(v) {
						found = true
						break
					}
				}
				if found {
					break
				}
			}
			if !found {
				res.Set(k, cloneVal(v))
			}
		}
		return res, nil
	}
	builtinFuncs["array_diff_key"] = func(vm *VM, args []any) (any, error) {
		first := argArr(args, 0)
		res := value.NewArray()
		if first == nil {
			return res, nil
		}
		others := make([]*value.Array, 0, len(args)-1)
		for i := 1; i < len(args); i++ {
			if a := argArr(args, i); a != nil {
				others = append(others, a)
			}
		}
		for _, k := range first.Keys() {
			found := false
			for _, o := range others {
				if o.Has(k) {
					found = true
					break
				}
			}
			if !found {
				v, _ := first.Get(k)
				res.Set(k, cloneVal(v))
			}
		}
		return res, nil
	}
	builtinFuncs["array_diff_assoc"] = func(vm *VM, args []any) (any, error) {
		first := argArr(args, 0)
		res := value.NewArray()
		if first == nil {
			return res, nil
		}
		others := make([]*value.Array, 0, len(args)-1)
		for i := 1; i < len(args); i++ {
			if a := argArr(args, i); a != nil {
				others = append(others, a)
			}
		}
		for _, k := range first.Keys() {
			v, _ := first.Get(k)
			found := false
			for _, o := range others {
				if ov, ok := o.Get(k); ok && ToString(ov) == ToString(v) {
					found = true
					break
				}
			}
			if !found {
				res.Set(k, cloneVal(v))
			}
		}
		return res, nil
	}
	builtinFuncs["array_diff_key"] = builtinFuncs["array_diff_key"]
	builtinFuncs["array_intersect"] = func(vm *VM, args []any) (any, error) {
		first := argArr(args, 0)
		res := value.NewArray()
		if first == nil {
			return res, nil
		}
		others := make([]*value.Array, 0, len(args)-1)
		for i := 1; i < len(args); i++ {
			if a := argArr(args, i); a != nil {
				others = append(others, a)
			}
		}
		for _, k := range first.Keys() {
			v, _ := first.Get(k)
			foundAll := true
			for _, o := range others {
				found := false
				for _, ok2 := range o.Keys() {
					ov, _ := o.Get(ok2)
					if ToString(ov) == ToString(v) {
						found = true
						break
					}
				}
				if !found {
					foundAll = false
					break
				}
			}
			if foundAll {
				res.Set(k, cloneVal(v))
			}
		}
		return res, nil
	}
	builtinFuncs["array_intersect_key"] = func(vm *VM, args []any) (any, error) {
		first := argArr(args, 0)
		res := value.NewArray()
		if first == nil {
			return res, nil
		}
		others := make([]*value.Array, 0, len(args)-1)
		for i := 1; i < len(args); i++ {
			if a := argArr(args, i); a != nil {
				others = append(others, a)
			}
		}
		for _, k := range first.Keys() {
			foundAll := true
			for _, o := range others {
				if !o.Has(k) {
					foundAll = false
					break
				}
			}
			if foundAll {
				v, _ := first.Get(k)
				res.Set(k, cloneVal(v))
			}
		}
		return res, nil
	}
	builtinFuncs["array_fill"] = builtinFuncs["array_fill"]
	// ---------- 排序函数（直接修改传入的数组 Cell） ----------
	sortFunc := func(name string, cmp func(vm *VM, a, b any) int, preserveKeys bool) {
		builtinFuncs[name] = func(vm *VM, args []any) (any, error) {
			cell, ok := args[0].(*Cell)
			if !ok {
				return true, nil
			}
			arr, ok := cell.Val.(*value.Array)
			if !ok {
				return true, nil
			}
			keys := arr.Keys()
			vals := arr.Vals()
			idx := make([]int, len(vals))
			for i := range idx {
				idx[i] = i
			}
			sort.SliceStable(idx, func(i, j int) bool {
				return cmp(vm, vals[idx[i]], vals[idx[j]]) < 0
			})
			newArr := value.NewArray()
			for _, i := range idx {
				if preserveKeys {
					newArr.Set(keys[i], vals[i])
				} else {
					newArr.Append(vals[i])
				}
			}
			cell.Val = newArr
			return true, nil
		}
	}
	sortFunc("sort", func(vm *VM, a, b any) int { return vm.compare(a, b) }, false)
	sortFunc("rsort", func(vm *VM, a, b any) int { return -vm.compare(a, b) }, false)
	sortFunc("asort", func(vm *VM, a, b any) int { return vm.compare(a, b) }, true)
	sortFunc("arsort", func(vm *VM, a, b any) int { return -vm.compare(a, b) }, true)
	sortFunc("ksort", func(vm *VM, a, b any) int { return vm.compare(a, b) }, true)
	sortFunc("krsort", func(vm *VM, a, b any) int { return -vm.compare(a, b) }, true)
	sortFunc("usort", func(vm *VM, a, b any) int {
		return 0
	}, false)
	// usort/uasort/uksort 需要回调，单独实现
	userSort := func(name string, byKey bool, preserveKeys bool) {
		builtinFuncs[name] = func(vm *VM, args []any) (any, error) {
			cell, ok := args[0].(*Cell)
			if !ok {
				return true, nil
			}
			arr, ok := cell.Val.(*value.Array)
			if !ok {
				return true, nil
			}
			cb := arg(args, 1)
			keys := arr.Keys()
			vals := arr.Vals()
			idx := make([]int, len(vals))
			for i := range idx {
				idx[i] = i
			}
			var sortErr error
			sort.SliceStable(idx, func(i, j int) bool {
				if sortErr != nil {
					return false
				}
				var a, b any
				if byKey {
					a, b = keys[idx[i]], keys[idx[j]]
				} else {
					a, b = vals[idx[i]], vals[idx[j]]
				}
				r, err := vm.callValue(cb, []any{a, b})
				if err != nil {
					sortErr = err
					return false
				}
				return ToInt(r) < 0
			})
			if sortErr != nil {
				return nil, sortErr
			}
			newArr := value.NewArray()
			for _, i := range idx {
				if preserveKeys {
					newArr.Set(keys[i], vals[i])
				} else {
					newArr.Append(vals[i])
				}
			}
			cell.Val = newArr
			return true, nil
		}
	}
	userSort("usort", false, false)
	userSort("uasort", false, true)
	userSort("uksort", true, true)
	builtinFuncs["natsort"] = func(vm *VM, args []any) (any, error) {
		cell, ok := args[0].(*Cell)
		if !ok {
			return true, nil
		}
		arr, ok := cell.Val.(*value.Array)
		if !ok {
			return true, nil
		}
		keys := arr.Keys()
		vals := arr.Vals()
		idx := make([]int, len(vals))
		for i := range idx {
			idx[i] = i
		}
		sort.SliceStable(idx, func(i, j int) bool {
			return naturalCompare(ToString(vals[idx[i]]), ToString(vals[idx[j]])) < 0
		})
		newArr := value.NewArray()
		for _, i := range idx {
			newArr.Set(keys[i], vals[i])
		}
		cell.Val = newArr
		return true, nil
	}
	builtinFuncs["natcasesort"] = builtinFuncs["natsort"]
	builtinFuncs["shuffle"] = func(vm *VM, args []any) (any, error) {
		cell, ok := args[0].(*Cell)
		if !ok {
			return true, nil
		}
		arr, ok := cell.Val.(*value.Array)
		if !ok {
			return true, nil
		}
		vals := arr.Vals()
		vm.rand.Shuffle(len(vals), func(i, j int) { vals[i], vals[j] = vals[j], vals[i] })
		newArr := value.NewArray()
		for _, v := range vals {
			newArr.Append(v)
		}
		cell.Val = newArr
		return true, nil
	}
	builtinFuncs["array_rand"] = func(vm *VM, args []any) (any, error) {
		arr := argArr(args, 0)
		if arr == nil || arr.Len() == 0 {
			return nil, nil
		}
		keys := arr.Keys()
		num := 1
		if len(args) > 1 {
			num = int(argInt(args, 1))
		}
		if num == 1 {
			return keys[vm.rand.Intn(len(keys))], nil
		}
		idx := vm.rand.Perm(len(keys))[:num]
		res := value.NewArray()
		for _, i := range idx {
			res.Append(keys[i])
		}
		return res, nil
	}
	builtinFuncs["range"] = func(vm *VM, args []any) (any, error) {
		res := value.NewArray()
		start, end := arg(args, 0), arg(args, 1)
		step := int64(1)
		if len(args) > 2 {
			step = argInt(args, 2)
		}
		if step == 0 {
			return nil, vm.throwNew("ValueError", "range(): Argument #3 ($step) cannot be 0")
		}
		// 字符范围
		if ss, ok := start.(string); ok {
			if es, ok2 := end.(string); ok2 && len(ss) > 0 && len(es) > 0 {
				a, b := ss[0], es[0]
				if a <= b {
					for c := int(a); c <= int(b); c += int(step) {
						res.Append(string([]byte{byte(c)}))
					}
				} else {
					for c := int(a); c >= int(b); c -= int(step) {
						res.Append(string([]byte{byte(c)}))
					}
				}
				return res, nil
			}
		}
		si, ei := argInt(args, 0), argInt(args, 1)
		if si <= ei {
			for v := si; v <= ei; v += step {
				res.Append(v)
			}
		} else {
			if step > 0 {
				step = -step
			}
			for v := si; v >= ei; v += step {
				res.Append(v)
			}
		}
		return res, nil
	}
	builtinFuncs["compact"] = func(vm *VM, args []any) (any, error) {
		// compact 需要访问调用帧变量，这里通过特殊机制实现（见 exec 中处理）
		return value.NewArray(), nil
	}
	builtinFuncs["array_pad"] = builtinFuncs["array_pad"]
	builtinFuncs["array_multisort"] = func(vm *VM, args []any) (any, error) { return true, nil }
	builtinFuncs["array_chunk"] = builtinFuncs["array_chunk"]
	builtinFuncs["array_filter"] = builtinFuncs["array_filter"]
	builtinFuncs["array_map"] = builtinFuncs["array_map"]
	builtinFuncs["array_walk"] = builtinFuncs["array_walk"]
	builtinFuncs["array_flip"] = builtinFuncs["array_flip"]
	builtinFuncs["array_reverse"] = builtinFuncs["array_reverse"]
	builtinFuncs["array_sum"] = builtinFuncs["array_sum"]
	builtinFuncs["array_unique"] = builtinFuncs["array_unique"]
	builtinFuncs["array_keys"] = builtinFuncs["array_keys"]
	builtinFuncs["array_values"] = builtinFuncs["array_values"]
}

// countValue 计算 count($arr)（支持递归计数）。
func (vm *VM) countValue(v any, recursive bool) int {
	arr, ok := v.(*value.Array)
	if !ok {
		if o, ok := v.(*Object); ok {
			// Countable
			if m := o.Class.lookupMethod("count"); m != nil {
				r, err := vm.invokeMethod(o, m, nil)
				if err == nil {
					return int(ToInt(r))
				}
			}
		}
		return 0
	}
	if !recursive {
		return arr.Len()
	}
	total := arr.Len()
	for _, k := range arr.Keys() {
		v, _ := arr.Get(k)
		if sub, ok := v.(*value.Array); ok {
			total += vm.countValue(sub, true)
		}
	}
	return total
}

// isStringVal 判断是否为字符串。
func isStringVal(v any) bool {
	_, ok := v.(string)
	return ok
}

// 确保 strings 导入被使用
var _ = strings.ToLower
