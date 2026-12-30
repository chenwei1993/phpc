<?php
// 嵌套 run + 内部 await
$outer = Coroutine::run(function() {
    $inner = Coroutine::run(function() { usleep(100000); return 20; });
    return Coroutine::await($inner) + 1;
});
echo "nested: ", Coroutine::await($outer), "\n";

// all 中某一项失败 -> 抛异常
try {
    Coroutine::all([
        Coroutine::run(function() { return "ok"; }),
        Coroutine::run(function() { throw new InvalidArgumentException("bad arg"); }),
    ]);
} catch (InvalidArgumentException $e) {
    echo "all threw: ", $e->getMessage(), "\n";
}

// 多个任务真正并发：3 个 usleep(200ms)
$t0 = microtime(true);
$hs = [];
for ($i = 0; $i < 3; $i++) {
    $hs[] = Coroutine::run(function() use ($i) { usleep(200000); return $i; });
}
Coroutine::all($hs);
$el = microtime(true) - $t0;
echo "3x200ms elapsed ~ ", $el < 0.5 ? "concurrent" : "serial(" . round($el, 2) . "s)", "\n";