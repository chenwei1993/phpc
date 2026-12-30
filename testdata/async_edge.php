<?php
// 边界场景：await 普通值、异常传播、all 抛异常
function bad($i) {
    usleep(100000);
    if ($i == 2) throw new RuntimeException("bad $i");
    return $i;
}
$j1 = Coroutine::run('bad', 1);
$j2 = Coroutine::run('bad', 2);
$j3 = Coroutine::run('bad', 3);
try {
    echo Coroutine::await($j1), " ", Coroutine::await($j2), "\n";
} catch (RuntimeException $e) {
    echo "caught: ", $e->getMessage(), "\n";
}
echo "j3: ", Coroutine::await($j3), "\n";

// await 非协程值原样返回
function plain() { return 42; }
echo "plain: ", Coroutine::await(plain()), "\n";
echo "plain2: ", Coroutine::await("hello"), "\n";

// Coroutine::all 遇到异常
function ok($v) { usleep(50000); return $v; }
function boom() { usleep(50000); throw new LogicException("inner boom"); }
try {
    Coroutine::all([Coroutine::run('ok', 1), Coroutine::run('boom'), Coroutine::run('ok', 3)]);
} catch (LogicException $e) {
    echo "all caught: ", $e->getMessage(), "\n";
}

// 普通函数调用保持同步，不受 Coroutine 影响
function normal($x) { return $x * 2; }
echo "normal: ", normal(5), "\n";
