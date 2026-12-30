package aot_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"phpc/aot"
)

// buildAndRun 用 aot 生成 Go 源码，编译并运行，返回 stdout。
func buildAndRun(t *testing.T, src string) string {
	t.Helper()
	goSrc, err := aot.Generate(src, aot.Options{PackageName: "main"})
	if err != nil {
		t.Fatalf("AOT 生成失败: %v", err)
	}
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "main.go"), []byte(goSrc), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module phpc_aot_test\n\ngo 1.21\n"), 0644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(tmp, "prog.exe")
	cmd := exec.Command("go", "build", "-o", exe, ".")
	cmd.Dir = tmp
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build 失败: %v\n%s\n--- 生成的代码 ---\n%s", err, out, goSrc)
	}
	out, err := exec.Command(exe).CombinedOutput()
	if err != nil {
		t.Fatalf("运行失败: %v\n%s", err, out)
	}
	return string(out)
}

func TestAOTLoop(t *testing.T) {
	out := buildAndRun(t, `<?php
$sum = 0;
for ($i = 0; $i < 100; $i++) {
    $sum += $i;
}
echo $sum, "\n";
`)
	if out != "4950\n" {
		t.Errorf("输出不匹配: 得到 %q", out)
	}
}

func TestAOTFunctions(t *testing.T) {
	out := buildAndRun(t, `<?php
function fib($n) {
    if ($n < 2) return $n;
    return fib($n - 1) + fib($n - 2);
}
function greet($name, $prefix = "Hello") {
    return $prefix . ", " . $name . "!";
}
echo fib(10), "|", greet("World"), "|", greet("X", "Hi"), "\n";
`)
	if out != "55|Hello, World!|Hi, X!\n" {
		t.Errorf("输出不匹配: 得到 %q", out)
	}
}

func TestAOTTypes(t *testing.T) {
	out := buildAndRun(t, `<?php
$a = 10;
$b = 3;
echo $a + $b, "|", $a - $b, "|", $a * $b, "|", $a / $b, "|", $a % $b, "\n";
$f = 1.5 + 2;
echo $f, "\n";
$s = "abc";
echo $s . "def", "|", strlen($s), "\n";
$b1 = $a > $b;
$b2 = !$b1;
echo $b1 ? "T" : "F", $b2 ? "T" : "F", "\n";
echo (int)"42abc", "|", (float)"3.5", "|", (int)3.9, "\n";
$n = 5;
echo "n=$n\n";
`)
	want := "13|7|30|3.3333333333333|1\n3.5\nabcdef|3\nTF\n42|3.5|3\nn=5\n"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

func TestAOTControlFlow(t *testing.T) {
	out := buildAndRun(t, `<?php
$s = "";
for ($i = 0; $i < 5; $i++) {
    if ($i == 2) continue;
    if ($i == 4) break;
    $s .= $i;
}
echo $s, "|";
$i = 0;
while ($i < 3) { $s .= "w"; $i++; }
echo $s, "|";
$k = 0;
do { $k++; } while ($k < 3);
echo $k, "|";
$n = 0;
for ($i = 0; $i < 3; $i++) {
    for ($j = 0; $j < 3; $j++) {
        $n++;
    }
}
echo $n;
`)
	want := "013|013www|3|9"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

func TestAOTRejectsDynamic(t *testing.T) {
	cases := []string{
		`<?php $a = [1, 2]; foreach ($a as $v) { echo $v; }`,
		`<?php class A { public $x = 1; } $a = new A(); echo $a->x;`,
		`<?php $x = 1; $x = "hello"; echo $x;`,
		`<?php function f(&$x) { $x++; } $v = 1; f($v); echo $v;`,
	}
	for i, src := range cases {
		if _, err := aot.Generate(src, aot.Options{PackageName: "main"}); err == nil {
			t.Errorf("用例 %d 应该报错（不支持的特性），但没有报错", i)
		} else if !strings.Contains(err.Error(), "AOT") {
			t.Errorf("用例 %d 的错误信息不清晰: %v", i, err)
		}
	}
}
