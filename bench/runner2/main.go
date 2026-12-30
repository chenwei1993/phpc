// Command bench 用固定次数的循环放大工作量，减少进程启动开销带来的偏差，
// 并同时对比 phpc 与原生 PHP 的耗时。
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

func main() {
	phpc, _ := filepath.Abs("phpc.exe")
	dir := "bench"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	runs := 5
	files, _ := filepath.Glob(filepath.Join(dir, "*.php"))
	sort.Strings(files)
	fmt.Printf("%-14s %10s %10s %9s  %s\n", "benchmark", "phpc(ms)", "php(ms)", "phpc/php", "result")
	fmt.Println(strings.Repeat("-", 56))
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".php")
		pr, err := measure(phpc, []string{"run", f}, runs)
		if err != nil {
			fmt.Printf("%-14s ERROR: %v\n", name, err)
			continue
		}
		hr, err := measure("php", []string{f}, runs)
		if err != nil {
			fmt.Printf("%-14s ERROR php: %v\n", name, err)
			continue
		}
		ratio := float64(pr.median) / float64(hr.median)
		status := "ok"
		if pr.out != hr.out {
			status = fmt.Sprintf("DIFF phpc=%q php=%q", pr.out, hr.out)
		}
		fmt.Printf("%-14s %10.1f %10.1f %8.1fx  %s\n", name,
			float64(pr.median)/1e6, float64(hr.median)/1e6, ratio, status)
	}
}
