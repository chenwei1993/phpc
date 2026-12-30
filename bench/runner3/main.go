// Command bench 对比三种执行方式的性能：
//   - phpc AOT（phpc aot 编译出的原生 Go 可执行文件）
//   - phpc VM（phpc run 解释执行字节码）
//   - php（官方 PHP CLI）
//
// 用法：go build -o bench_runner.exe ./bench/runner3
//       ./bench_runner.exe [benchDir] [runs]
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type result struct {
	median time.Duration
	out    string
}

func runOnce(cmd string, args ...string) (time.Duration, string, error) {
	start := time.Now()
	c := exec.Command(cmd, args...)
	out, err := c.CombinedOutput()
	return time.Since(start), strings.TrimSpace(string(out)), err
}

func measure(cmd string, args []string, runs int) (result, error) {
	var r result
	times := make([]time.Duration, 0, runs)
	for i := 0; i < runs; i++ {
		d, out, err := runOnce(cmd, args...)
		if err != nil {
			return r, fmt.Errorf("%s %v: %v\n%s", cmd, args, err, out)
		}
		times = append(times, d)
		r.out = out
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	r.median = times[len(times)/2]
	return r, nil
}

// needsAOT 判断 benchmark 是否可能被 AOT 支持（简单启发式：看源码里有没有数组/对象/闭包）。
func supportedByAOT(src string) bool {
	for _, bad := range []string{"[", "new ", "->", "class ", "function(", "image", "array_", "usort", "foreach"} {
		if strings.Contains(src, bad) {
			return false
		}
	}
	return true
}

func main() {
	root := "."
	if len(os.Args) > 1 {
		root = os.Args[1]
	}
	runs := 5
	if len(os.Args) > 2 {
		fmt.Sscanf(os.Args[2], "%d", &runs)
	}
	benchDir := filepath.Join(root, "bench")
	outDir := filepath.Join(root, "out", "aot_bench")
	os.MkdirAll(outDir, 0755)

	phpc, _ := filepath.Abs(filepath.Join(root, "phpc.exe"))
	files, _ := filepath.Glob(filepath.Join(benchDir, "*.php"))
	sort.Strings(files)

	fmt.Printf("环境：%s / 每项 %d 次取中位数\n\n", "Windows", runs)
	fmt.Printf("%-16s %12s %12s %12s %10s %10s  %s\n",
		"benchmark", "AOT(ms)", "VM(ms)", "PHP(ms)", "AOT/PHP", "VM/PHP", "输出")
	fmt.Println(strings.Repeat("-", 82))

	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".php")

		// 测 VM 与 PHP（全部 benchmark）
		vmRes, errVM := measure(phpc, []string{"run", f}, runs)
		phpRes, errPHP := measure("php", []string{f}, runs)
		if errVM != nil || errPHP != nil {
			fmt.Printf("%-16s 错误: VM=%v PHP=%v\n", name, errVM, errPHP)
			continue
		}

		// 尝试 AOT
		exe := filepath.Join(outDir, name+".exe")
		aotBuild := exec.Command(phpc, "aot", f, "-o", exe)
		buildOut, buildErr := aotBuild.CombinedOutput()
		aotCol := ""
		aotRatio := ""
		status := "ok"
		if buildErr != nil {
			aotCol = "n/a"
			aotRatio = "n/a"
			status = "AOT 不支持"
			_ = buildOut
		} else {
			absExe, _ := filepath.Abs(exe)
			// AOT 运行时输出校验
			aotRes, errAOT := measure(absExe, nil, runs)
			if errAOT != nil {
				aotCol = "error"
				aotRatio = "-"
				status = errAOT.Error()
			} else {
				aotCol = fmt.Sprintf("%.1f", float64(aotRes.median)/1e6)
				aotRatio = fmt.Sprintf("%.1fx", float64(aotRes.median)/float64(phpRes.median))
				if aotRes.out != phpRes.out || vmRes.out != phpRes.out {
					status = fmt.Sprintf("DIFF aot=%q php=%q", aotRes.out, phpRes.out)
				}
			}
		}
		fmt.Printf("%-16s %12s %12.1f %12.1f %10s %9.1fx  %s\n",
			name, aotCol, float64(vmRes.median)/1e6, float64(phpRes.median)/1e6,
			aotRatio, float64(vmRes.median)/float64(phpRes.median), status)
	}
}
