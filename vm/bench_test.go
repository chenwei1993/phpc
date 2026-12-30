package vm_test

import (
	"io"
	"os"
	"testing"
	"time"

	"phpc/compiler"
	"phpc/parser"
	"phpc/vm"
)

func runBench(b *testing.B, src string) {
	b.Helper()
	prog, err := parser.Parse(src)
	if err != nil {
		b.Fatal(err)
	}
	bc, err := compiler.Compile(prog, "bench.php")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		machine := vm.New(bc)
		machine.SetOutput(io.Discard)
		if code := machine.Run(); code != 0 {
			b.Fatalf("exit %d", code)
		}
	}
}

func BenchmarkLoop(b *testing.B) {
	runBench(b, `<?php
$sum = 0;
for ($i = 0; $i < 200000; $i++) {
    $sum += $i;
}
echo $sum;
`)
}

func BenchmarkFib(b *testing.B) {
	runBench(b, `<?php
function fib($n) {
    if ($n < 2) return $n;
    return fib($n - 1) + fib($n - 2);
}
echo fib(22);
`)
}

func BenchmarkArrayBuild(b *testing.B) {
	runBench(b, `<?php
$arr = [];
for ($i = 0; $i < 100000; $i++) {
    $arr[] = $i;
}
echo count($arr);
`)
}

func BenchmarkArrayForeach(b *testing.B) {
	runBench(b, `<?php
$arr = range(0, 100000);
$sum = 0;
foreach ($arr as $v) {
    $sum += $v;
}
echo $sum;
`)
}

func BenchmarkObject(b *testing.B) {
	runBench(b, `<?php
class Point {
    public $x; public $y;
    public function __construct($x, $y) { $this->x = $x; $this->y = $y; }
    public function dist2() { return $this->x * $this->x + $this->y * $this->y; }
}
$total = 0;
for ($i = 0; $i < 50000; $i++) {
    $p = new Point($i, $i + 1);
    $total += $p->dist2();
}
echo $total;
`)
}

func BenchmarkStringConcat(b *testing.B) {
	runBench(b, `<?php
$s = "";
for ($i = 0; $i < 50000; $i++) {
    $s .= "abcde";
}
echo strlen($s);
`)
}

var _ = os.Stdout
var _ = time.Now

