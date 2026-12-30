package vm

import (
	"fmt"
	"strings"

	"phpc/bytecode"
)

// opNames 是操作码的可读名称（用于反汇编输出）。
var opNames = map[bytecode.Op]string{
	bytecode.OpNop: "NOP",
	bytecode.OpConst: "CONST", bytecode.OpConstName: "CONST_NAME", bytecode.OpDefineConst: "DEFINE_CONST",
	bytecode.OpNil: "NIL", bytecode.OpTrue: "TRUE", bytecode.OpFalse: "FALSE",
	bytecode.OpPop: "POP", bytecode.OpDup: "DUP", bytecode.OpDup2: "DUP2", bytecode.OpSwap: "SWAP",
	bytecode.OpLoad: "LOAD", bytecode.OpLoadQuiet: "LOAD_QUIET", bytecode.OpLoadGlobals: "LOAD_GLOBALS",
	bytecode.OpStore: "STORE", bytecode.OpStorePop: "STORE_POP", bytecode.OpIncVar: "INC_VAR", bytecode.OpIndexSetVar: "INDEX_SET_VAR", bytecode.OpRefLoad: "REF_LOAD", bytecode.OpBindRef: "BIND_REF",
	bytecode.OpBindGlobal: "BIND_GLOBAL", bytecode.OpBindStatic: "BIND_STATIC", bytecode.OpUnset: "UNSET",
	bytecode.OpLoadVarName: "LOAD_VARNAME", bytecode.OpStoreVarName: "STORE_VARNAME",
	bytecode.OpIsset: "ISSET", bytecode.OpIssetVarName: "ISSET_VARNAME",
	bytecode.OpAdd: "ADD", bytecode.OpSub: "SUB", bytecode.OpMul: "MUL", bytecode.OpDiv: "DIV",
	bytecode.OpMod: "MOD", bytecode.OpPow: "POW", bytecode.OpConcat: "CONCAT",
	bytecode.OpNeg: "NEG", bytecode.OpPlus: "PLUS", bytecode.OpNot: "NOT", bytecode.OpBitNot: "BITNOT",
	bytecode.OpBitAnd: "BITAND", bytecode.OpBitOr: "BITOR", bytecode.OpBitXor: "BITXOR",
	bytecode.OpLogXor: "LOGXOR", bytecode.OpShl: "SHL", bytecode.OpShr: "SHR",
	bytecode.OpEq: "EQ", bytecode.OpNeq: "NEQ", bytecode.OpIdentical: "IDENTICAL", bytecode.OpNotIdentical: "NOT_IDENTICAL",
	bytecode.OpLt: "LT", bytecode.OpLe: "LE", bytecode.OpGt: "GT", bytecode.OpGe: "GE", bytecode.OpSpaceship: "SPACESHIP",
	bytecode.OpCast: "CAST", bytecode.OpArrayNew: "ARRAY_NEW", bytecode.OpArraySet: "ARRAY_SET",
	bytecode.OpArraySpread: "ARRAY_SPREAD", bytecode.OpIndexGet: "INDEX_GET", bytecode.OpIndexGetQuiet: "INDEX_GET_QUIET",
	bytecode.OpIndexGetForWrite: "INDEX_GET_FOR_WRITE", bytecode.OpIndexSet: "INDEX_SET", bytecode.OpUnsetIndex: "UNSET_INDEX",
	bytecode.OpCount: "COUNT",
	bytecode.OpPropGet: "PROP_GET", bytecode.OpPropGetQuiet: "PROP_GET_QUIET", bytecode.OpPropGetForWrite: "PROP_GET_FOR_WRITE",
	bytecode.OpPropSet: "PROP_SET", bytecode.OpPropUnset: "PROP_UNSET",
	bytecode.OpStaticGet: "STATIC_GET", bytecode.OpStaticSet: "STATIC_SET", bytecode.OpStaticPropUnset: "STATIC_UNSET",
	bytecode.OpClassConst: "CLASS_CONST", bytecode.OpClassExists: "CLASS_EXISTS", bytecode.OpMethodExists: "METHOD_EXISTS",
	bytecode.OpGetClass: "GET_CLASS",
	bytecode.OpJmp: "JMP", bytecode.OpJmpIfFalse: "JMP_FALSE", bytecode.OpJmpIfTrue: "JMP_TRUE",
	bytecode.OpJmpIfFalseKeep: "JMP_FALSE_KEEP", bytecode.OpJmpIfTrueKeep: "JMP_TRUE_KEEP",
	bytecode.OpJmpIfNotUndefinedKeep: "JMP_NOT_UNDEF_KEEP", bytecode.OpJmpIfNullKeep: "JMP_NULL_KEEP",
	bytecode.OpJmpIfIssetKeep: "JMP_ISSET_KEEP",
	bytecode.OpCall: "CALL", bytecode.OpCallMethod: "CALL_METHOD", bytecode.OpCallStatic: "CALL_STATIC",
	bytecode.OpCallDynamic: "CALL_DYNAMIC", bytecode.OpNew: "NEW", bytecode.OpClone: "CLONE",
	bytecode.OpInstanceof: "INSTANCEOF", bytecode.OpReturn: "RETURN", bytecode.OpMakeClosure: "MAKE_CLOSURE",
	bytecode.OpEcho: "ECHO", bytecode.OpPrint: "PRINT", bytecode.OpInclude: "INCLUDE",
	bytecode.OpPushHandler: "PUSH_HANDLER", bytecode.OpPopHandler: "POP_HANDLER",
	bytecode.OpEnterFinally: "ENTER_FINALLY", bytecode.OpCatchHandled: "CATCH_HANDLED",
	bytecode.OpThrow: "THROW", bytecode.OpRethrow: "RETHROW", bytecode.OpPushExc: "PUSH_EXC", bytecode.OpEndFinally: "END_FINALLY",
	bytecode.OpIterInit: "ITER_INIT", bytecode.OpIterValid: "ITER_VALID", bytecode.OpIterKey: "ITER_KEY",
	bytecode.OpIterVal: "ITER_VAL", bytecode.OpIterNext: "ITER_NEXT", bytecode.OpIterClose: "ITER_CLOSE",
	bytecode.OpIssetValue: "ISSET_VALUE", bytecode.OpEmptyValue: "EMPTY_VALUE",
	bytecode.OpInc: "INC", bytecode.OpIncValue: "INC_VALUE", bytecode.OpTypeOf: "TYPEOF", bytecode.OpToString: "TO_STRING",
}

// Disassemble 把字节码程序反汇编成可读文本。
func Disassemble(prog *bytecode.Program) string {
	var sb strings.Builder
	for i, fn := range prog.Functions {
		sb.WriteString(fmt.Sprintf("=== Function #%d %s (slots=%d, file=%s) ===\n", i, fn.Name, fn.NumSlots, fn.FileName))
		if len(fn.Params) > 0 {
			var ps []string
			for _, p := range fn.Params {
				s := "$" + p.Name
				if p.ByRef {
					s = "&" + s
				}
				if p.Variadic {
					s = "..." + s
				}
				ps = append(ps, s)
			}
			sb.WriteString("  params: " + strings.Join(ps, ", ") + "\n")
		}
		if len(fn.Consts) > 0 {
			sb.WriteString("  consts:\n")
			for ci, c := range fn.Consts {
				sb.WriteString(fmt.Sprintf("    [%d] %#v\n", ci, c))
			}
		}
		for pc, in := range fn.Code {
			name := opNames[in.Op]
			if name == "" {
				name = fmt.Sprintf("OP_%d", in.Op)
			}
			extra := ""
			if in.A != 0 || in.B != 0 || in.C != 0 {
				extra = fmt.Sprintf(" %d %d %d", in.A, in.B, in.C)
			}
			comment := ""
			// 常量引用注释
			if in.Op == bytecode.OpConst && int(in.A) < len(fn.Consts) {
				comment = fmt.Sprintf("  ; %#v", fn.Consts[in.A])
			}
			sb.WriteString(fmt.Sprintf("  %4d: %-18s%s%s\n", pc, name, extra, comment))
		}
		sb.WriteString("\n")
	}
	if len(prog.Classes) > 0 {
		sb.WriteString("=== Classes ===\n")
		for _, c := range prog.Classes {
			sb.WriteString(fmt.Sprintf("  class %s", c.Name))
			if c.Parent != "" {
				sb.WriteString(" extends " + c.Parent)
			}
			sb.WriteString("\n")
			for _, m := range c.Methods {
				sb.WriteString(fmt.Sprintf("    method %s -> func #%d\n", m.Name, m.FuncIdx))
			}
			for _, p := range c.Props {
				sb.WriteString(fmt.Sprintf("    prop $%s\n", p.Name))
			}
			for _, k := range c.Consts {
				sb.WriteString(fmt.Sprintf("    const %s = %#v\n", k.Name, k.Val))
			}
		}
	}
	return sb.String()
}
