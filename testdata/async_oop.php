<?php
// 合法 PHP 写法：Coroutine::run 包装闭包 / 箭头函数，Coroutine::all 批量等待
// 1) 闭包 + Coroutine::run
$t0 = microtime(true);
$tasks = [];
for ($i = 1; $i <= 3; $i++) {
    $tasks[] = Coroutine::run(function() use ($i) {
        sleep(1);
        return $i * 10;
    });
}
print_r(Coroutine::all($tasks));
echo "3 tasks in ", round(microtime(true) - $t0, 2), "s\n";

// 2) 箭头函数
$t0 = microtime(true);
$a = Coroutine::run(fn() => (usleep(500000) || true) ? "x" : "y");
$b = Coroutine::run(fn() => (usleep(500000) || true) ? "x" : "y");
$c = Coroutine::run(fn() => (usleep(500000) || true) ? "x" : "y");
echo implode(",", Coroutine::all([$a, $b, $c])), "\n";

// 3) 带参数调用：Coroutine::run(callable, ...args)
$f = Coroutine::run(function($x, $y) {
    sleep(1);
    return $x + $y;
}, 30, 12);
echo "run with args: ", Coroutine::await($f), "\n";

// 4) 对象方法 + 函数名
class Worker {
    public $prefix;
    public function __construct($prefix) { $this->prefix = $prefix; }
    public function run($id) {
        sleep(1);
        return $this->prefix . "-" . $id;
    }
}
$w = new Worker("worker");
$t0 = microtime(true);
$r1 = Coroutine::run([$w, 'run'], 1);
$r2 = Coroutine::run([$w, 'run'], 2);
echo Coroutine::await($r1), " ", Coroutine::await($r2), " in ", round(microtime(true) - $t0, 2), "s\n";

// 5) 静态方法：[类名, 方法名]
class Svc {
    public static function work($x) {
        sleep(1);
        return "static-" . $x;
    }
}
$t0 = microtime(true);
$s1 = Coroutine::run(['Svc', 'work'], 1);
$s2 = Coroutine::run(['Svc', 'work'], 2);
echo Coroutine::await($s1), " ", Coroutine::await($s2), " in ", round(microtime(true) - $t0, 2), "s\n";

// 6) allSettled 与 race
$settled = Coroutine::allSettled([
    Coroutine::run(fn() => 1),
    Coroutine::run(function() { throw new RuntimeException("oops"); }),
]);
echo "settled ok=", $settled[0]['ok'] ? "true" : "false",
    " err=", $settled[1]['error'], "\n";
echo "race=", Coroutine::race([
    Coroutine::run(function() { usleep(200000); return "slow"; }),
    Coroutine::run(function() { usleep(50000); return "fast"; }),
]), "\n";
