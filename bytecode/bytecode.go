// Package bytecode 定义 PHP 子集编译器的字节码格式。
// 字节码可以被 gob 序列化，嵌入到最终的可执行文件中（由虚拟机加载执行）。
package bytecode

import (
	"encoding/gob"

	"phpc/value"
)

func init() {
	// gob 序列化接口值时需要注册具体类型
	gob.Register(&value.Array{})
	gob.Register(value.Nil{})
}

// Op 是操作码类型（单字节）。
type Op uint8

// 操作码定义。
const (
	OpNop Op = iota

	// ---------- 常量与栈操作 ----------
	OpConstName    // A=常量名下标，运行时查找常量（支持 define 定义的常量）
	OpDefineConst  // A=常量名下标，弹出值并定义常量
	OpConst  // A=常量池下标，压入常量
	OpNil    // 压入 null
	OpTrue   // 压入 true
	OpFalse  // 压入 false
	OpPop    // 弹出栈顶
	OpDup    // 复制栈顶
	OpDup2   // 复制栈顶两个元素：[a, b] -> [a, b, a, b]
	OpSwap   // 交换栈顶两个元素

	// ---------- 变量 ----------
	OpLoad         // A=槽位号，压入变量值（未定义时发出警告并压入 null）
	OpLoadQuiet    // A=槽位号，压入变量值（未定义时压入 Undefined 哨兵，不警告）
	OpLoadGlobals  // 压入 $GLOBALS 全局变量视图
	OpStore        // A=槽位号，弹出值并赋值（数组写时复制）；赋值表达式结果留在栈上
	OpStorePop     // A=槽位号，弹出值并赋值，不保留结果（语句级赋值）
	OpIncVar       // A=槽位号 B=0 前置 / 1 后置；C=+1 或 -1；用于变量自增（写回槽位，保留结果）
	OpRefLoad      // A=槽位号，压入对该变量单元的引用（用于 &$x）
	OpBindRef      // A=槽位号，弹出引用并让该槽位指向同一个变量单元
	OpBindGlobal   // A=槽位号 B=常量下标(变量名)，绑定到全局变量
	OpBindStatic   // A=槽位号 B=常量下标(变量名) C=函数编号，绑定到静态变量
	OpUnset        // A=槽位号，销毁变量（置 null）
	OpLoadVarName  // 弹出变量名字符串，按名字读取当前帧变量（用于 $$x）
	OpStoreVarName // 弹出变量名与值，按名字写入当前帧变量（用于 $$x = v）
	OpIsset        // A=槽位号，压入 isset($var) 的结果
	OpIssetVarName // 弹出变量名，压入 isset($$name) 的结果

	// ---------- 算术与位运算 ----------
	OpAdd
	OpSub
	OpMul
	OpDiv
	OpMod
	OpPow
	OpConcat
	OpNeg     // 取负
	OpPlus    // 一元正号
	OpNot     // 逻辑非
	OpBitNot  // 按位取反
	OpBitAnd
	OpBitOr
	OpBitXor
	OpLogXor // 逻辑异或
	OpShl
	OpShr

	// ---------- 比较 ----------
	OpEq
	OpNeq
	OpIdentical
	OpNotIdentical
	OpLt
	OpLe
	OpGt
	OpGe
	OpSpaceship

	// ---------- 类型转换 ----------
	OpCast // A=类型编号（见 CastType 常量）
	OpConcatAppend // A=槽位号；弹出栈顶字符串并追加到槽位中的字符串（.= 原地追加，避免 O(n²)）

	// ---------- 数组 ----------
	OpArrayNew   // 压入一个新的空数组
	OpArraySet   // A=0 按键设置 / A=1 自动下标追加；栈：[arr, key, val] -> [arr]
	OpArraySpread // 栈：[arr, iterable] -> [arr]
	OpIndexGet   // 栈：[container, key] -> [val]
	OpIndexGetQuiet // 同上，但不存在时不报错直接返回 null（用于 isset/empty 路径）
	OpIndexGetForWrite // 栈：[container, key] -> [val]，若不存在则创建空数组
	OpIndexSet   // A=0 按键设置 / A=1 追加；栈：[container, key, val] -> [container]
	OpIndexSetVar // A=槽位号 B=0 按键设置 / 1 追加；栈：[key, val] -> [val]，结果写回变量槽位
	OpUnsetIndex // 栈：[container, key] -> []
	OpCount      // 栈：[val] -> [int] 用于 count 或字符串长度场景（内部使用）

	// ---------- 属性 ----------
	OpPropGet      // A=常量下标(属性名)，栈：[obj] -> [val]
	OpPropGetQuiet // 同上，不报错
	OpPropGetForWrite // 栈：[obj] -> [val]，不存在时创建
	OpPropSet      // A=常量下标(属性名)，栈：[obj, val] -> [val]
	OpPropUnset    // A=常量下标(属性名)，栈：[obj] -> []
	OpStaticGet    // A=类名常量下标 B=属性名常量下标，压入静态属性值
	OpStaticSet    // A=类名常量下标 B=属性名常量下标，栈：[val] -> [val]
	OpStaticPropUnset // A=类名 B=属性名
	OpClassConst   // A=类名常量下标 B=常量名常量下标，压入类常量
	OpClassExists  // A=类名常量下标，压入类名是否存在
	OpMethodExists // A=类名常量下标 B=方法名常量下标
	OpGetClass     // 栈：[obj] -> [类名字符串]

	// ---------- 流程控制 ----------
	OpJmp        // A=目标指令下标
	OpJmpIfFalse // A=目标；弹出栈顶，为假则跳转
	OpJmpIfTrue  // A=目标；弹出栈顶，为真则跳转
	OpJmpIfFalseKeep // A=目标；栈顶为假则跳转（不弹栈）
	OpJmpIfTrueKeep  // A=目标；栈顶为真则跳转（不弹栈）
	OpJmpIfNotUndefinedKeep // A=目标；栈顶不是“未定义”哨兵则跳转（不弹栈）
	OpJmpIfNullKeep         // A=目标；栈顶为 null 则跳转（不弹栈）
	OpJmpIfIssetKeep        // A=目标；栈顶不是哨兵且不为 null 则跳转（不弹栈）

	// ---------- 函数调用 ----------
	OpCall         // A=函数名常量下标 B=参数个数
	OpCallMethod   // A=方法名常量下标 B=参数个数；栈：[obj, args...]
	OpCallStatic   // A=类名常量下标 B=方法名常量下标 C=参数个数
	OpCallDynamic  // A=参数个数；栈：[callee, args...]
	OpNew          // A=类名常量下标 B=参数个数
	OpClone        // 栈：[obj] -> [新对象]
	OpInstanceof   // A=类名常量下标；栈：[obj] -> [bool]
	OpReturn       // 弹出返回值并返回
	OpMakeClosure  // A=闭包信息下标
	OpEcho         // 弹出栈顶并输出
	OpPrint        // 弹出栈顶并输出，压入 1
	OpInclude      // A=kind 常量下标；栈：[path] -> [返回值]

	// ---------- 异常 ----------
	OpPushHandler // A=catch 指令下标（无 catch 时为 -1）B=finally 指令下标（无 finally 时为 -1）C=栈深度
	OpPopHandler  // 弹出最近的异常处理器（无 finally 的 try 正常结束时使用）
	OpEnterFinally // 标记最近处理器进入 finally 阶段
	OpThrow       // 弹出栈顶作为异常抛出
	OpRethrow     // 弹出栈顶作为异常重新抛出（用于 finally 之后）
	OpPushExc     // 压入当前异常值（catch 块使用）
	OpCatchHandled // catch 块正常处理完毕：清除待处理异常
	OpEndFinally  // finally 块结束：弹出处理器，若存在待处理异常则继续向外抛出

	// ---------- foreach 迭代器 ----------
	OpIterInit // A=0 按值 / A=1 按引用；栈：[iterable] -> [iter]
	OpIterValid // 栈：[iter] -> [iter, bool]
	OpIterKey   // 栈：[iter] -> [iter, key]
	OpIterVal   // 栈：[iter] -> [iter, val]（按引用时 val 为变量单元引用）
	OpIterNext  // 栈：[iter] -> [iter]
	OpIterClose // 弹出栈顶迭代器（按引用时写回当前元素）

	// ---------- 其他 ----------
	OpIssetValue // 栈：[val] -> [bool]（val 为特殊标记时判断是否存在）
	OpEmptyValue // 栈：[val] -> [bool]
	OpInc        // A=槽位号 B=0 前置 / 1 后置；C=+1 或 -1；用于局部变量自增
	OpIncValue   // C=+1 或 -1；弹出栈顶值，自增/自减后压回（用于下标、属性）
	OpIncIndex   // 已废弃，保留占位
	OpTypeOf     // 栈：[val] -> [类型名字符串]
	OpToString   // 栈：[val] -> [字符串]（用于插值输出）
)

// CastType 类型转换编号。
const (
	CastInt    = 0
	CastFloat  = 1
	CastString = 2
	CastBool   = 3
	CastArray  = 4
	CastUnset  = 5
)

// Instr 是一条字节码指令。
type Instr struct {
	Op   Op
	A    int32
	B    int32
	C    int32
	Line int32 // 源码行号（用于运行时错误提示）
}

// Param 描述函数参数。
type Param struct {
	Name       string
	ByRef      bool
	Variadic   bool
	HasDefault bool
	Default    int32 // 默认值在常量池中的下标
}

// Capture 描述闭包捕获的一个外层变量。
type Capture struct {
	Name  string // 闭包内使用的变量名
	ByRef bool   // 是否按引用捕获
	Slot  int32  // 外层帧中的槽位号
	Inner int32  // 闭包自身帧中的槽位号
}

// Function 表示一个编译后的函数（主程序也视为一个函数，编号 0）。
type Function struct {
	Name      string
	Params    []Param
	Code      []Instr
	Consts    []any
	NumSlots  int
	IsClosure bool
	IsMain    bool
	Class     string // 所属类名（方法/类内闭包使用）
	Captures  []Capture
	SlotNames []string // 槽位号 -> 变量名（用于 $$var、global、调试）
	Line      int32
	FileName  string
}

// ClosureInfo 描述一个闭包创建点：要调用的函数编号与捕获列表。
type ClosureInfo struct {
	FuncIdx  int32
	Captures []Capture
	Arrow    bool // 是否箭头函数（自动按值捕获全部外层变量）
	NumOuter int32 // 箭头函数捕获的外层槽位总数
}

// Method 描述类方法。
type Method struct {
	Name       string
	FuncIdx    int32
	Static     bool
	Abstract   bool
	Public     bool
	Private    bool
	Protected  bool
	IsFinal    bool
}

// PropDef 描述类属性。
type PropDef struct {
	Name       string
	HasDefault bool
	Default    any
	Static     bool
}

// ConstDef 描述类常量。
type ConstDef struct {
	Name string
	Val  any
}

// Class 描述一个类、接口或 trait。
type Class struct {
	Name       string
	Parent     string
	Interfaces []string
	Traits     []string
	IsAbstract bool
	IsInterface bool
	IsTrait    bool
	Methods    []Method
	Props      []PropDef
	Consts     []ConstDef
	FileName   string
}

// Program 是完整的编译产物。
type Program struct {
	Functions   []*Function   // 下标 0 是主程序
	Classes     []*Class
	Closures    []ClosureInfo
	MainFile    string
	SourceHash  string
	Entry       int32 // 入口函数下标（通常为 0）
}
