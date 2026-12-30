package vm

import (
	"os"
	"path/filepath"
	"strings"

	"phpc/bytecode"
	"phpc/compiler"
	"phpc/parser"
)

// includeFile 处理 include / require 语句。
// 由于本编译器是静态编译的，include 的路径必须是字面量字符串，
// 且被包含的文件需要在编译期一起编译进同一个字节码程序中。
//
// 运行时机制：编译期会把所有 include 的字面量文件编译成独立函数，
// 并以 "include:<绝对路径>" 为函数名注册。这里按路径查找并执行。
func (vm *VM) includeFile(path, kind string, f *Frame) (any, error) {
	once := strings.HasSuffix(kind, "_once")
	require := strings.HasPrefix(kind, "require")
	// 解析为绝对路径
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	abs = filepath.Clean(abs)
	if once && vm.included[abs] {
		return true, nil
	}
	// 查找编译期嵌入的 include 函数
	key := "include:" + abs
	if idx, ok := vm.funcs[key]; ok {
		vm.included[abs] = true
		return vm.callUser(vm.prog.Functions[idx], idx, nil, nil, nil)
	}
	// 尝试相对路径匹配（编译期可能用的是相对路径）
	for name, idx := range vm.funcs {
		if strings.HasPrefix(name, "include:") {
			p := strings.TrimPrefix(name, "include:")
			if filepath.Base(p) == filepath.Base(abs) {
				vm.included[abs] = true
				return vm.callUser(vm.prog.Functions[idx], idx, nil, nil, nil)
			}
		}
	}
	// 文件不存在或未在编译期嵌入：动态编译并执行（支持运行时动态 include）
	data, err := os.ReadFile(path)
	if err != nil {
		if require {
			return nil, vm.throwNew("Error", "Failed opening required '"+path+"'")
		}
		return false, nil
	}
	vm.included[abs] = true
	prog, err := parser.Parse(string(data))
	if err != nil {
		return nil, vm.throwNew("ParseError", err.Error())
	}
	bc, err := compiler.Compile(prog, abs)
	if err != nil {
		return nil, vm.throwNew("Error", err.Error())
	}
	// 把新编译的代码注册到当前 VM（简单方案：合并函数表，执行入口函数）
	base := int32(len(vm.prog.Functions))
	for _, fn := range bc.Functions {
		vm.prog.Functions = append(vm.prog.Functions, fn)
	}
	// 重新注册函数索引（只注册新的）
	for i, fn := range bc.Functions {
		if fn.Name != "" && !strings.HasPrefix(fn.Name, "{") && !strings.Contains(fn.Name, "::") {
			vm.funcs[strings.ToLower(fn.Name)] = base + int32(i)
		}
	}
	// 注册新类
	for _, c := range bc.Classes {
		if _, exists := vm.classes[strings.ToLower(c.Name)]; !exists {
			cls := &Class{
				Name:        c.Name,
				Methods:     make(map[string]*Method),
				StaticProps: make(map[string]*Cell),
				Consts:      make(map[string]any),
				IsAbstract:  c.IsAbstract,
				IsInterface: c.IsInterface,
				IsTrait:     c.IsTrait,
			}
			vm.classes[strings.ToLower(c.Name)] = cls
			for _, m := range c.Methods {
				cls.Methods[strings.ToLower(m.Name)] = &Method{
					Name:     m.Name,
					Fn:       vm.prog.Functions[base+m.FuncIdx],
					FuncIdx:  base + m.FuncIdx,
					Static:   m.Static,
					Abstract: m.Abstract,
				}
			}
			cls.Props = append(cls.Props, c.Props...)
			for _, k := range c.Consts {
				cls.Consts[k.Name] = k.Val
			}
			for _, p := range c.Props {
				if p.Static {
					cls.StaticProps[p.Name] = &Cell{Val: p.Default}
				}
			}
		}
	}
	// 合并闭包信息
	closureBase := len(vm.prog.Closures)
	vm.prog.Closures = append(vm.prog.Closures, bc.Closures...)
	_ = closureBase
	// 注意：新函数的闭包索引需要偏移，这里简化处理（动态 include 中的闭包可能索引不对）
	// 执行入口函数
	entryFn := vm.prog.Functions[base+bc.Entry]
	f2, err := vm.newFrame(entryFn, base+bc.Entry, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	// 被包含文件的顶层变量共享当前帧的变量作用域（PHP 语义）
	// 简化：主程序中的 include 共享全局变量
	if f != nil && f.fn.IsMain {
		for i, name := range entryFn.SlotNames {
			if name != "" {
				f2.slots[i] = vm.globalCell(name)
			}
		}
	}
	return vm.runFrame(f2)
}

// 确保 bytecode 导入被使用
var _ = bytecode.OpNop
