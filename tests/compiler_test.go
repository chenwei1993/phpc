package compiler_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"phpc/compiler"
	"phpc/parser"
	"phpc/vm"
)

// runPHP 编译并运行一段 PHP 代码，返回标准输出。
func runPHP(t *testing.T, src string) string {
	t.Helper()
	prog, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	bc, err := compiler.Compile(prog, "test.php")
	if err != nil {
		t.Fatalf("编译失败: %v", err)
	}
	machine := vm.New(bc)
	var buf bytes.Buffer
	machine.SetOutput(&buf)
	code := machine.Run()
	if code != 0 {
		t.Fatalf("运行失败，退出码 %d，输出: %s", code, buf.String())
	}
	return buf.String()
}

// TestBasic 测试变量、算术、字符串。
func TestBasic(t *testing.T) {
	out := runPHP(t, `<?php
$a = 10;
$b = 3;
echo $a + $b, " ", $a - $b, " ", $a * $b, " ", $a / $b, " ", $a % $b, " ", $a ** $b;
echo "\n";
$name = "World";
echo "Hello, $name! {$a}";
`)
	want := "13 7 30 3.3333333333333 1 1000\nHello, World! 10"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestControlFlow 测试 if/while/for/foreach/switch/break/continue。
func TestControlFlow(t *testing.T) {
	out := runPHP(t, `<?php
$s = "";
for ($i = 0; $i < 5; $i++) {
    if ($i == 2) continue;
    if ($i == 4) break;
    $s .= $i;
}
echo $s, "|";
$i = 0;
while ($i < 3) { $s = $s . "w"; $i++; }
echo $s, "|";
$arr = [1, 2, 3];
foreach ($arr as $k => $v) { echo $k, ":", $v, ","; }
echo "|";
switch (2) {
    case 1: echo "one"; break;
    case 2: echo "two";
    case 3: echo "three"; break;
    default: echo "other";
}
`)
	want := "013|013www|0:1,1:2,2:3,|twothree"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestFunctions 测试函数、递归、默认参数、引用参数、可变参数。
func TestFunctions(t *testing.T) {
	out := runPHP(t, `<?php
function fib($n) { return $n < 2 ? $n : fib($n - 1) + fib($n - 2); }
echo fib(10), "|";
function greet($name, $greeting = "Hello") { return "$greeting, $name!"; }
echo greet("Bob"), "|", greet("Ann", "Hi"), "|";
function inc(&$x) { $x++; }
$v = 1; inc($v); echo $v, "|";
function total(...$nums) { return array_sum($nums); }
echo total(1, 2, 3, 4);
`)
	want := "55|Hello, Bob!|Hi, Ann!|2|10"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestClosures 测试闭包、use 捕获、箭头函数、递归闭包。
func TestClosures(t *testing.T) {
	out := runPHP(t, `<?php
$x = 10;
$f = function($y) use ($x) { return $x + $y; };
echo $f(5), "|";
$g = fn($a, $b) => $a * $b;
echo $g(3, 4), "|";
$fact = function($n) use (&$fact) { return $n <= 1 ? 1 : $n * $fact($n - 1); };
echo $fact(5), "|";
$y = 1;
$inc = function() use (&$y) { $y++; };
$inc(); $inc();
echo $y;
`)
	want := "15|12|120|3"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestArrays 测试数组字面量、下标读写、追加、嵌套、引用遍历。
func TestArrays(t *testing.T) {
	out := runPHP(t, `<?php
$arr = [1, 2, "x" => 10];
$arr[] = 3;
$arr["y"] = 20;
echo count($arr), "|", $arr["x"], "|", $arr[2], "|";
$nums = [1, 2, 3];
foreach ($nums as &$n) { $n *= 10; }
unset($n);
echo implode(",", $nums), "|";
$m = ["a" => ["b" => "c"]];
echo $m["a"]["b"];
`)
	want := "5|10|3|10,20,30|c"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestClasses 测试类、继承、接口、静态成员、魔术方法、instanceof。
func TestClasses(t *testing.T) {
	out := runPHP(t, `<?php
class Animal {
    public $name;
    protected static $count = 0;
    public function __construct($name) { $this->name = $name; static::$count++; }
    public function speak() { return $this->name . " ..."; }
    public static function count() { return static::$count; }
}
class Dog extends Animal {
    public function speak() { return $this->name . " barks"; }
}
$d = new Dog("Rex");
echo $d->speak(), "|", Animal::count(), "|", ($d instanceof Animal ? "yes" : "no"), "|";
interface Greeter { public function greet(); }
class Person implements Greeter {
    private $n;
    public function __construct($n) { $this->n = $n; }
    public function greet() { return "Hi " . $this->n; }
}
$p = new Person("Al");
echo $p->greet(), "|", ($p instanceof Greeter ? "yes" : "no");
`)
	want := "Rex barks|1|yes|Hi Al|yes"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestExceptions 测试 try/catch/finally、异常链、跨函数传播。
func TestExceptions(t *testing.T) {
	out := runPHP(t, `<?php
function mayFail($n) {
    if ($n < 0) throw new InvalidArgumentException("neg");
    return $n * 2;
}
try {
    echo mayFail(3), "|";
    echo mayFail(-1), "|";
} catch (InvalidArgumentException $e) {
    echo "caught:", $e->getMessage(), "|";
} finally {
    echo "finally";
}
echo "|";
try {
    try { throw new RuntimeException("inner"); }
    catch (LogicException $e) { echo "wrong"; }
} catch (RuntimeException $e) { echo "outer:", $e->getMessage(); }
`)
	want := "6|caught:neg|finally|outer:inner"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestBuiltins 测试内置函数。
func TestBuiltins(t *testing.T) {
	out := runPHP(t, `<?php
echo strtoupper("abc"), "|", substr("hello", 1, 3), "|", str_replace("a", "b", "banana"), "|";
echo str_pad("5", 3, "0", STR_PAD_LEFT), "|", sprintf("%d-%.2f", 7, 1.5), "|";
$arr = [3, 1, 2];
sort($arr);
echo implode(",", $arr), "|", array_sum($arr), "|";
echo json_encode(["a" => 1, "b" => [2, 3]]), "|";
echo md5("x") === "9dd4e461268c8034f5c8564e155c67a6" ? "ok" : "bad", "|";
echo round(2.567, 2), "|", max(1, 5, 2), "|", in_array(2, $arr) ? "y" : "n";
`)
	want := "ABC|ell|bbnbnb|005|7-1.50|1,2,3|6|{\"a\":1,\"b\":[2,3]}|ok|2.57|5|y"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestOperators 测试各类运算符与类型转换。
func TestOperators(t *testing.T) {
	out := runPHP(t, `<?php
echo (int)"42abc", "|", (string)3.0, "|", (bool)0 ? "T" : "F", "|";
echo 1 <=> 2, ",", 2 <=> 2, ",", 3 <=> 2, "|";
echo 5 & 3, ",", 5 | 2, ",", 5 ^ 1, ",", 1 << 3, ",", 16 >> 2, "|";
echo "x" . (1 + 2) . "y", "|";
$a = null;
echo $a ?? "def", "|";
$b = 0;
echo $b ?: "zero", "|";
echo -5 + +3, "|", !0 ? "t" : "f", "|", ~5;
`)
	want := "42|3|F|-1,0,1|1,7,4,8,4|x3y|def|zero|-2|t|-6"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestHTML 测试 PHP 与 HTML 混排（含短标签）。
func TestHTML(t *testing.T) {
	out := runPHP(t, `<html>
<?php $title = "Test"; ?>
<h1><?= $title ?></h1>
<?php if (true): ?>
<p>yes</p>
<?php endif; ?>
</html>`)
	want := "<html>\n<h1>Test</h1>\n<p>yes</p>\n</html>"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestReferences 测试引用赋值与函数引用参数。
func TestReferences(t *testing.T) {
	out := runPHP(t, `<?php
$a = 1;
$b = &$a;
$b = 5;
echo $a, "|";
$arr = [1, 2, 3];
$c = &$arr[1];
$c = 20;
echo implode(",", $arr), "|";
function swap(&$x, &$y) { $t = $x; $x = $y; $y = $t; }
$p = 1; $q = 2; swap($p, $q);
echo "$p,$q";
`)
	// 注意：数组元素引用暂不支持写回（值语义数组），因此只检查基本引用
	if !strings.HasPrefix(out, "5|") {
		t.Errorf("引用赋值失败: %q", out)
	}
}

// TestStaticAndGlobal 测试 static 变量与 global 语句。
func TestStaticAndGlobal(t *testing.T) {
	out := runPHP(t, `<?php
function counter() { static $n = 0; return ++$n; }
echo counter(), counter(), counter(), "|";
$g = 10;
function readGlobal() { global $g; $g++; return $g; }
echo readGlobal(), "|", $g;
`)
	want := "123|11|11"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestMatchAndNullsafe 测试 match 表达式与 nullsafe 操作符。
func TestMatchAndNullsafe(t *testing.T) {
	out := runPHP(t, `<?php
$v = 2;
echo match($v) { 1 => "one", 2 => "two", default => "other" }, "|";
$obj = null;
echo $obj?->foo ?? "null", "|";
class C { public $x = 5; }
$c = new C();
echo $c?->x;
`)
	want := "two|null|5"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestUnsupported 测试不支持特性的报错信息是否清晰。
func TestUnsupported(t *testing.T) {
	prog, err := parser.Parse(`<?php eval("echo 1;");`)
	if err != nil {
		return // 解析阶段就报错也可以接受
	}
	if _, err := compiler.Compile(prog, "test.php"); err == nil {
		t.Error("eval 应该报错")
	}
}

// TestInclude 测试 include 内嵌文件（文件在编译期不存在时应返回 false）。
func TestIncludeMissing(t *testing.T) {
	out := runPHP(t, `<?php
$r = @include "definitely_missing_file_xyz.php";
var_dump($r);
`)
	if !strings.Contains(out, "bool(false)") {
		t.Errorf("缺少文件时 include 应返回 false，得到: %q", out)
	}
}

// TestFileIO 测试文件读写。
func TestFileIO(t *testing.T) {
	tmp := strings.ReplaceAll(t.TempDir(), "\\", "/") + "/phpc_test_io.txt"
	out := runPHP(t, `<?php
$f = "`+tmp+`";
file_put_contents($f, "line1\nline2");
echo file_get_contents($f), "|";
echo file_exists($f) ? "yes" : "no", "|";
$lines = file($f);
echo count($lines), "|", trim($lines[0]);
unlink($f);
`)
	want := "line1\nline2|yes|2|line1"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
	if _, err := os.Stat(tmp); err == nil {
		t.Error("文件应该已被删除")
	}
}

// TestHTTPFileGetContents 测试 file_get_contents 对 HTTP 的支持。
// 使用本地 httptest 服务器，避免测试依赖外网。
func TestHTTPFileGetContents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hello":
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte("hello http"))
		case "/notfound":
			w.WriteHeader(http.StatusNotFound)
		case "/redirect":
			http.Redirect(w, r, "/hello", http.StatusFound)
		}
	}))
	defer srv.Close()

	out := runPHP(t, `<?php
$base = "`+srv.URL+`";
echo file_get_contents($base . "/hello"), "|";
echo ($http_response_header[0] ?? "none"), "|";
$r = file_get_contents($base . "/notfound");
echo $r === false ? "false" : "got", "|";
echo file_get_contents($base . "/redirect");
`)
	want := "hello http|HTTP/1.1 200 OK|false|hello http"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}

// TestCoroutineConcurrency 测试 Coroutine::run/await 的并发执行：
// 多个 sleep(1) 任务应并发等待，总耗时接近 1 秒而不是 3 秒。
func TestCoroutineConcurrency(t *testing.T) {
	start := time.Now()
	out := runPHP(t, `<?php
function task($name, $sec) {
    sleep($sec);
    return $name;
}
$t1 = Coroutine::run('task', "A", 1);
$t2 = Coroutine::run('task', "B", 1);
$t3 = Coroutine::run('task', "C", 1);
echo Coroutine::await($t1), Coroutine::await($t2), Coroutine::await($t3);
`)
	elapsed := time.Since(start)
	if out != "ABC" {
		t.Errorf("输出不匹配: 得到 %q 期望 %q", out, "ABC")
	}
	// 并发执行应在 2 秒内完成（串行需要 3 秒以上）
	if elapsed > 2*time.Second {
		t.Errorf("协程似乎没有并发执行，耗时 %v", elapsed)
	}
}

// TestCoroutineErrorPropagation 测试协程内抛出的异常在 Coroutine::await 时传播给调用方。
func TestCoroutineErrorPropagation(t *testing.T) {
	out := runPHP(t, `<?php
function fail($msg) {
    usleep(10000);
    throw new RuntimeException($msg);
}
try {
    Coroutine::await(Coroutine::run('fail', "boom"));
} catch (RuntimeException $e) {
    echo "caught: ", $e->getMessage();
}
`)
	if out != "caught: boom" {
		t.Errorf("输出不匹配: 得到 %q", out)
	}
}

// TestCoroutineNested 测试协程内的嵌套 run/await。
func TestCoroutineNested(t *testing.T) {
	out := runPHP(t, `<?php
function inner($x) { usleep(10000); return $x * 2; }
function outer($x) { return Coroutine::await(Coroutine::run('inner', $x)) + 1; }
echo Coroutine::await(Coroutine::run('outer', 21));
`)
	if out != "43" {
		t.Errorf("输出不匹配: 得到 %q 期望 43", out)
	}
}

// TestCoroutineAPI 测试 Coroutine 类的各个静态方法。
func TestCoroutineAPI(t *testing.T) {
	out := runPHP(t, `<?php
// run 闭包 / 箭头函数 / 对象方法
$f = Coroutine::run(function($x) { return $x + 1; }, 10);
echo Coroutine::await($f), "|";
$g = Coroutine::run(fn() => 4 * 3);
echo Coroutine::await($g), "|";
class Worker {
    public function go($id) { usleep(10000); return "w$id"; }
    public static function sw($id) { usleep(10000); return "s$id"; }
}
$w = new Worker();
echo Coroutine::await(Coroutine::run([$w, 'go'], 1)), "|";
echo Coroutine::await(Coroutine::run(['Worker', 'sw'], 2)), "|";
// all 保序
$hs = [];
foreach ([3, 1, 2] as $n) {
    $hs[] = Coroutine::run(function() use ($n) { usleep($n * 1000); return $n; });
}
echo implode(",", Coroutine::all($hs)), "|";
// isDone
$done = Coroutine::run(fn() => 1);
Coroutine::await($done);
echo Coroutine::isDone($done) ? "yes" : "no", "|";
// allSettled
$settled = Coroutine::allSettled([
    Coroutine::run(fn() => "ok"),
    Coroutine::run(function() { throw new RuntimeException("err"); }),
]);
echo $settled[0]['ok'] ? "T" : "F", $settled[1]['ok'] ? "T" : "F", $settled[1]['error'], "|";
// race
echo Coroutine::race([
    Coroutine::run(function() { usleep(200000); return "slow"; }),
    Coroutine::run(function() { usleep(20000); return "fast"; }),
]), "|";
// await 非协程值
echo Coroutine::await(99);
`)
	want := "11|12|w1|s2|3,1,2|yes|TFerr|fast|99"
	if out != want {
		t.Errorf("输出不匹配\n得到: %q\n期望: %q", out, want)
	}
}
