// Command phpc 是 PHP 子集编译器的命令行入口。
//
// 用法：
//
//	phpc run   <script.php> [args...]   直接解释执行（编译为字节码后运行）
//	phpc build <script.php> [-o out]    编译为独立可执行文件（内嵌字节码与运行时）
//	phpc compile <script.php> [-o bc]   只输出字节码文件（.phpc）
//	phpc disasm <script.php|file.phpc>  反汇编查看字节码
package main

import (
	"encoding/gob"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"phpc/aot"
	"phpc/bytecode"
	"phpc/compiler"
	"phpc/parser"
	"phpc/value"
	"phpc/vm"
)

func init() {
	// 注册 gob 需要序列化的具体类型（数组元素可能是数组本身）
	gob.Register(&value.Array{})
	gob.Register(value.Nil{})
	gob.Register(&value.Array{})
}

func main() {
	// 如果当前可执行文件末尾内嵌了字节码（由 phpc build 生成），直接运行该程序
	if bc, ok := loadEmbedded(); ok {
		machine := vm.New(bc)
		machine.SetArgs(os.Args[1:])
		os.Exit(machine.Run())
	}
	os.Exit(run(os.Args[1:]))
}

func usage() {
	fmt.Fprintln(os.Stderr, `phpc - PHP 子集编译器（Go 实现）

用法:
  phpc run     <script.php> [args...]    编译并直接运行
  phpc build   <script.php> [-o out]     编译为独立可执行文件（内嵌字节码）
  phpc serve   <script.php> [addr] [--workers N]  以内置 HTTP 服务器运行脚本
  phpc aot     <script.php> [-o out]     AOT 编译为原生 Go 可执行文件
  phpc aot-gen <script.php> [-o out.go]  仅生成 Go 源码（AOT 中间产物）
  phpc compile <script.php> [-o out]     输出字节码文件 (.phpc)
  phpc disasm  <file.php|file.phpc>      反汇编查看字节码
  phpc version                           显示版本`)
}

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return 1
	}
	cmd := args[0]
	switch cmd {
	case "debug":
		debugMain()
		return 0
	case "run":
		return cmdRun(args[1:])
	case "serve":
		return cmdServe(args[1:])
	case "build":
		return cmdBuild(args[1:])
	case "aot":
		return cmdAot(args[1:])
	case "aot-gen":
		return cmdAotGen(args[1:])
	case "compile":
		return cmdCompile(args[1:])
	case "disasm":
		return cmdDisasm(args[1:])
	case "version", "-v", "--version":
		fmt.Println("phpc 0.1.0 (PHP 8 subset compiler, Go)")
		return 0
	case "help", "-h", "--help":
		usage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "未知命令 %q\n", cmd)
		usage()
		return 1
	}
}

// compileFile 读取并编译源文件，返回字节码程序。
func compileFile(path string) (*bytecode.Program, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("无法读取文件 %s: %v", path, err)
	}
	prog, err := parser.Parse(string(src))
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	bc, err := compiler.Compile(prog, path)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return bc, nil
}

// cmdRun 编译并运行脚本。
func cmdRun(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: phpc run <script.php> [args...]")
		return 1
	}
	bc, err := compileFile(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	machine := vm.New(bc)
	machine.SetArgs(args[1:])
	return machine.Run()
}

// cmdAotGen 把 PHP 源码 AOT 编译为 Go 源码并保存。
func cmdAotGen(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: phpc aot-gen <script.php> [-o out.go]")
		return 1
	}
	src := args[0]
	out := ""
	for i := 1; i < len(args); i++ {
		if args[i] == "-o" && i+1 < len(args) {
			out = args[i+1]
			i++
		}
	}
	if out == "" {
		out = strings.TrimSuffix(src, filepath.Ext(src)) + ".aot.go"
	}
	data, err := os.ReadFile(src)
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法读取文件:", err)
		return 1
	}
	goSrc, err := aot.Generate(string(data), aot.Options{PackageName: "main"})
	if err != nil {
		fmt.Fprintln(os.Stderr, "AOT 生成失败:", err)
		return 1
	}
	if dir := filepath.Dir(out); dir != "" && dir != "." {
		os.MkdirAll(dir, 0755)
	}
	if err := os.WriteFile(out, []byte(goSrc), 0644); err != nil {
		fmt.Fprintln(os.Stderr, "写入失败:", err)
		return 1
	}
	fmt.Printf("已生成 Go 源码: %s\n", out)
	return 0
}

// cmdAot 把 PHP 脚本 AOT 编译为独立的原生 Go 可执行文件。
//
// 流程：phpc 前端 → AOT 生成 Go 源码 → 临时目录（含 go.mod）→ go build → 输出二进制。
func cmdAot(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: phpc aot <script.php> [-o out.exe]")
		return 1
	}
	src := args[0]
	out := ""
	for i := 1; i < len(args); i++ {
		if args[i] == "-o" && i+1 < len(args) {
			out = args[i+1]
			i++
		}
	}
	if out == "" {
		base := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
		if isWindows() {
			out = base + ".exe"
		} else {
			out = base
		}
	}
	data, err := os.ReadFile(src)
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法读取文件:", err)
		return 1
	}
	goSrc, err := aot.Generate(string(data), aot.Options{PackageName: "main"})
	if err != nil {
		fmt.Fprintln(os.Stderr, "AOT 编译失败:", err)
		return 1
	}
	// 临时目录中构建（带 go.mod，确保 go build 在模块模式下工作）
	tmp, err := os.MkdirTemp("", "phpc-aot-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "创建临时目录失败:", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	if err := os.WriteFile(filepath.Join(tmp, "main.go"), []byte(goSrc), 0644); err != nil {
		fmt.Fprintln(os.Stderr, "写入临时文件失败:", err)
		return 1
	}
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module phpc_aot_gen\n\ngo 1.21\n"), 0644); err != nil {
		fmt.Fprintln(os.Stderr, "写入 go.mod 失败:", err)
		return 1
	}
	absOut, err := filepath.Abs(out)
	if err != nil {
		absOut = out
	}
	if dir := filepath.Dir(absOut); dir != "" && dir != "." {
		os.MkdirAll(dir, 0755)
	}
	cmd := exec.Command("go", "build", "-o", absOut, ".")
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintln(os.Stderr, "go build 失败:", err)
		fmt.Fprintln(os.Stderr, string(output))
		return 1
	}
	fmt.Printf("已生成 AOT 原生可执行文件: %s\n", absOut)
	return 0
}

// cmdServe 以内置 HTTP 服务器运行脚本。
// 用法：phpc serve <script.php> [addr] [--workers N]
//
// 脚本可以两种写法：
//  1. 定义 handleRequest($req) 函数，返回同 HttpServer 回调约定（字符串或 ['status','headers','body']）；
//  2. 自己在顶层创建 HttpServer（new HttpServer($addr)->onRequest($handler)->start()），
//     此时 phpc serve 会自动采用脚本里登记的地址与 handler。
//
// --workers N（默认 1）启动 N 个独立的 VM 实例共享同一个监听器，实现多核并行与请求隔离；
// N=1 时走单 VM 模式（与之前行为一致）。
func cmdServe(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: phpc serve <script.php> [addr] [--workers N]")
		return 1
	}
	src := args[0]
	addr := "127.0.0.1:8080"
	workers := 1
	// 环境变量 PHPC_WORKERS 作为默认值（命令行 --workers 优先）
	if env := strings.TrimSpace(os.Getenv("PHPC_WORKERS")); env != "" {
		if n, err := atoi(env); err == nil && n >= 1 {
			workers = n
		}
	}
	addrSet := false
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--workers" || a == "-w":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "--workers 需要一个数字参数")
				return 1
			}
			n, err := atoi(args[i+1])
			if err != nil || n < 1 {
				fmt.Fprintln(os.Stderr, "--workers 必须是正整数")
				return 1
			}
			workers = n
			i++
		case strings.HasPrefix(a, "--workers="):
			n, err := atoi(strings.TrimPrefix(a, "--workers="))
			if err != nil || n < 1 {
				fmt.Fprintln(os.Stderr, "--workers 必须是正整数")
				return 1
			}
			workers = n
		case !strings.HasPrefix(a, "-") && !addrSet:
			addr = a
			addrSet = true
		default:
			fmt.Fprintf(os.Stderr, "未知参数 %q\n", a)
			return 1
		}
	}
	bc, err := compileFile(src)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if workers > 1 {
		// 多 VM 池模式：N 个 worker 共享一个监听器
		return vm.ServeHTTPWithWorkers(bc, addr, "handleRequest", workers, addrSet)
	}
	// 单 VM 模式（保持原行为）
	machine := vm.New(bc)
	return machine.ServeHTTP(addr, "handleRequest")
}

// atoi 解析正整数（用 strconv）。
func atoi(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
	return n, err
}

// cmdCompile 把脚本编译为字节码文件。
func cmdCompile(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: phpc compile <script.php> [-o out.phpc]")
		return 1
	}
	src := args[0]
	out := ""
	for i := 1; i < len(args); i++ {
		if args[i] == "-o" && i+1 < len(args) {
			out = args[i+1]
			i++
		}
	}
	if out == "" {
		out = strings.TrimSuffix(src, filepath.Ext(src)) + ".phpc"
	}
	bc, err := compileFile(src)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := SaveBytecode(bc, out); err != nil {
		fmt.Fprintln(os.Stderr, "保存字节码失败:", err)
		return 1
	}
	fmt.Printf("已生成字节码文件: %s\n", out)
	return 0
}

// SaveBytecode 把字节码程序序列化到文件。
func SaveBytecode(bc *bytecode.Program, path string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := gob.NewEncoder(f)
	return enc.Encode(bc)
}

// LoadBytecode 从文件反序列化字节码程序。
func LoadBytecode(path string) (*bytecode.Program, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var bc bytecode.Program
	dec := gob.NewDecoder(f)
	if err := dec.Decode(&bc); err != nil {
		return nil, err
	}
	return &bc, nil
}

// cmdDisasm 反汇编字节码。
func cmdDisasm(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: phpc disasm <file.php|file.phpc>")
		return 1
	}
	path := args[0]
	var bc *bytecode.Program
	var err error
	if strings.HasSuffix(path, ".phpc") {
		bc, err = LoadBytecode(path)
	} else {
		bc, err = compileFile(path)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Print(vm.Disassemble(bc))
	return 0
}

// cmdBuild 把脚本编译为独立可执行文件。
//
// 原理：把字节码 gob 序列化后，以 "PHPCBC01" 魔数 + 长度前缀追加到当前 phpc 可执行文件副本的末尾，
// 生成的目标文件是一个自解压式启动器：启动时检测自身末尾的字节码并执行。
func cmdBuild(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: phpc build <script.php> [-o out.exe]")
		return 1
	}
	src := args[0]
	out := ""
	for i := 1; i < len(args); i++ {
		if args[i] == "-o" && i+1 < len(args) {
			out = args[i+1]
			i++
		}
	}
	if out == "" {
		base := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
		if isWindows() {
			out = base + ".exe"
		} else {
			out = base
		}
	}
	bc, err := compileFile(src)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := BuildBinary(bc, out); err != nil {
		fmt.Fprintln(os.Stderr, "构建失败:", err)
		return 1
	}
	abs, _ := filepath.Abs(out)
	fmt.Printf("已生成可执行文件: %s\n", abs)
	return 0
}

func isWindows() bool {
	return os.PathSeparator == '\\'
}

// main 是主程序的编译与执行入口（保留给未来扩展：完整 AOT 模式）
func debugMain() {
	bc, err := compileFile(os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for i, fn := range bc.Functions {
		fmt.Printf("func %d: %s main=%v code=%d slots=%d\n", i, fn.Name, fn.IsMain, len(fn.Code), fn.NumSlots)
	}
	fmt.Println("entry:", bc.Entry)
	machine := vm.New(bc)
	code := machine.Run()
	fmt.Println("exit code:", code)
}
