// Package value 定义 PHP 运行时的核心值类型：有序关联数组。
package value

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"strconv"
)

// Array 实现 PHP 的数组：有序映射，键只能是 int64 或 string。
// 插入顺序会被保留，这与 PHP 数组的行为一致。
//
// 实现要点：
//   - keys/vals 两个平行切片按插入顺序保存元素（append 时为 O(1)，无需哈希）；
//   - 字符串键的查找通过 lazy map（strIdx：字符串键 -> 下标）加速，只有数组包含
//     字符串键且被按键访问过才建立该索引；
//   - 整数键的查找：小规模或稀疏时线性扫描，元素多且稠密时使用 intIdx 数组。
type Array struct {
	keys    []any       // 按插入顺序保存的键（int64 或 string）
	vals    []any       // 与 keys 平行的值（vals[i] 对应 keys[i]）
	strIdx  map[string]int // 字符串键 -> 下标（惰性建立）
	intIdx  map[int64]int  // 整数键 -> 下标（惰性建立，仅当元素较多时）
	nextIdx int64       // 下一个自动追加元素使用的整数下标
}

// NewArray 创建一个空数组。
func NewArray() *Array {
	return &Array{}
}

// Nil 是 gob 序列化时 nil 值的占位哨兵（gob 不能直接编码 nil 接口值）。
type Nil struct{}

// AutoKey 是数组字面量中“自动分配下标”元素的键占位哨兵。
type AutoKey struct{}

// NormalizeKey 按 PHP 规则把任意值转换成数组键：
// 整数保持不变；浮点数截断为整数；布尔值转为 0/1；null 转为 ""；
// 形如规范十进制整数的字符串转为 int64；其余转为字符串。
func NormalizeKey(k any) any {
	switch v := k.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case bool:
		if v {
			return int64(1)
		}
		return int64(0)
	case nil:
		return ""
	case string:
		if isCanonicalInt(v) {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				return n
			}
		}
		return v
	default:
		return fmt.Sprintf("%v", v)
	}
}

// isCanonicalInt 判断字符串是否是“规范”的十进制整数：
// 允许前导负号，不允许前导零（"0" 除外），不允许正号。
func isCanonicalInt(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[0] == '-' {
		i = 1
		if len(s) == 1 {
			return false
		}
	}
	if s[i] == '0' && len(s) > i+1 {
		return false
	}
	for ; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// find 按键查找下标，找不到返回 -1。key 必须已规范化（int64 或 string）。
func (a *Array) find(k any) int {
	switch kv := k.(type) {
	case int64:
		// 常见情况：连续整数键（列表）可直接用下标快速判断
		if kv >= 0 && int(kv) < len(a.keys) {
			if ik, ok := a.keys[kv].(int64); ok && ik == kv {
				return int(kv)
			}
		}
		if a.intIdx != nil {
			if i, ok := a.intIdx[kv]; ok {
				return i
			}
			return -1
		}
		// 无索引：小数组线性扫描；大数组惰性建立整数键索引，避免 O(n²)
		if len(a.keys) > 32 {
			a.buildIntIdx()
			if i, ok := a.intIdx[kv]; ok {
				return i
			}
			return -1
		}
		for i, kk := range a.keys {
			if ik, ok := kk.(int64); ok && ik == kv {
				return i
			}
		}
		return -1
	case string:
		if a.strIdx != nil {
			if i, ok := a.strIdx[kv]; ok {
				return i
			}
			return -1
		}
		// 惰性建立字符串键索引（数组含字符串键时通常会被反复查找）
		a.buildStrIdx()
		if i, ok := a.strIdx[kv]; ok {
			return i
		}
		return -1
	}
	return -1
}

// buildIntIdx 建立整数键到下标 的索引（惰性）。
func (a *Array) buildIntIdx() {
	if a.intIdx == nil {
		a.intIdx = make(map[int64]int, len(a.keys))
	}
	for i, k := range a.keys {
		if kv, ok := k.(int64); ok {
			a.intIdx[kv] = i
		}
	}
}

// buildStrIdx 建立字符串键到下标+整键到下标 的索引（惰性）。
func (a *Array) buildStrIdx() {
	if a.strIdx == nil {
		a.strIdx = make(map[string]int)
	}
	if len(a.keys) > 16 && a.intIdx == nil {
		a.intIdx = make(map[int64]int, len(a.keys))
	}
	for i, k := range a.keys {
		switch kv := k.(type) {
		case string:
			a.strIdx[kv] = i
		case int64:
			if a.intIdx != nil {
				a.intIdx[kv] = i
			}
		}
	}
}

// ensureIdx 确保索引存在（追加/删除/修改键时调用，避免索引失效）。
// 注意：新建索引时按当前 keys 重建；已有索引时直接更新。
//
// 为简化正确性：每次 Append/Set 新键后调用 markDirty 清除索引，下次查找时重建。
// 由于 PHP 数组的追加模式（$arr[]）最常见，这里选择在追加时尽量不触碰索引：
// 若索引已存在则同步更新，否则保持不存在（下次查找会重建）。
func (a *Array) syncIdxAppend(idx int, k any) {
	switch kv := k.(type) {
	case string:
		if a.strIdx != nil {
			a.strIdx[kv] = idx
		}
	case int64:
		if a.intIdx != nil {
			a.intIdx[kv] = idx
		}
	}
}

// Set 设置指定键的值，键不存在时追加到末尾。
func (a *Array) Set(key, val any) {
	k := NormalizeKey(key)
	i := a.find(k)
	if i < 0 {
		i = len(a.keys)
		a.keys = append(a.keys, k)
		a.vals = append(a.vals, val)
		a.syncIdxAppend(i, k)
	} else {
		a.vals[i] = val
	}
	if ik, ok := k.(int64); ok && ik >= a.nextIdx {
		a.nextIdx = ik + 1
	}
}

// Append 以自动下标（当前最大整数键 + 1）追加元素，返回实际使用的键。
func (a *Array) Append(val any) int64 {
	k := a.nextIdx
	i := len(a.keys)
	a.keys = append(a.keys, k)
	a.vals = append(a.vals, val)
	a.syncIdxAppend(i, k)
	a.nextIdx++
	return k
}

// Get 按键取值，返回值和是否存在。
func (a *Array) Get(key any) (any, bool) {
	i := a.find(NormalizeKey(key))
	if i < 0 {
		return nil, false
	}
	return a.vals[i], true
}

// Has 判断键是否存在。
func (a *Array) Has(key any) bool {
	return a.find(NormalizeKey(key)) >= 0
}

// Delete 删除指定键（保持其余元素的顺序）。
func (a *Array) Delete(key any) {
	k := NormalizeKey(key)
	i := a.find(k)
	if i < 0 {
		return
	}
	a.keys = append(a.keys[:i], a.keys[i+1:]...)
	a.vals = append(a.vals[:i], a.vals[i+1:]...)
	// 删除后下标变化：清除索引，下次查找时重建（删除操作较少见）
	a.strIdx = nil
	a.intIdx = nil
}

// Len 返回数组元素个数。
func (a *Array) Len() int { return len(a.keys) }

// Keys 返回按插入顺序排列的键的副本。
func (a *Array) Keys() []any {
	out := make([]any, len(a.keys))
	copy(out, a.keys)
	return out
}

// Vals 返回按插入顺序排列的值的副本。
func (a *Array) Vals() []any {
	out := make([]any, len(a.vals))
	copy(out, a.vals)
	return out
}

// ValueAt 返回第 i 个元素（按插入顺序）的键和值，用于迭代器快速访问。
func (a *Array) At(i int) (any, any) {
	return a.keys[i], a.vals[i]
}

// Clone 深拷贝数组：嵌套数组也会被复制，对象仍共享引用（与 PHP 一致）。
func (a *Array) Clone() *Array {
	b := &Array{
		keys:    make([]any, len(a.keys)),
		vals:    make([]any, len(a.vals)),
		nextIdx: a.nextIdx,
	}
	copy(b.keys, a.keys)
	for i, v := range a.vals {
		if sub, ok := v.(*Array); ok {
			b.vals[i] = sub.Clone()
		} else {
			b.vals[i] = v
		}
	}
	return b
}

// GobEncode 实现 gob.GobEncoder，用于把数组序列化进字节码文件。
func (a *Array) GobEncode() ([]byte, error) {
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	if err := enc.Encode(a.keys); err != nil {
		return nil, err
	}
	vals := make([]any, len(a.vals))
	copy(vals, a.vals)
	// nil 值替换为哨兵，避免 gob 编码 nil 接口值失败
	for i, v := range vals {
		if v == nil {
			vals[i] = Nil{}
		}
	}
	if err := enc.Encode(vals); err != nil {
		return nil, err
	}
	if err := enc.Encode(a.nextIdx); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// GobDecode 实现 gob.GobDecoder，从字节码文件中还原数组。
func (a *Array) GobDecode(data []byte) error {
	dec := gob.NewDecoder(bytes.NewReader(data))
	var keys []any
	var vals []any
	var nextIdx int64
	if err := dec.Decode(&keys); err != nil {
		return err
	}
	if err := dec.Decode(&vals); err != nil {
		return err
	}
	if err := dec.Decode(&nextIdx); err != nil {
		return err
	}
	a.keys = keys
	a.vals = make([]any, len(vals))
	for i, v := range vals {
		if _, isNil := v.(Nil); isNil {
			a.vals[i] = nil
		} else {
			a.vals[i] = v
		}
	}
	a.nextIdx = nextIdx
	a.strIdx = nil
	a.intIdx = nil
	return nil
}
