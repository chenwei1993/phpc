<?php
// Coroutine::all —— 保序返回
$hs = [];
foreach ([3, 1, 2] as $sec) {
    $hs[] = Coroutine::run(function() use ($sec) {
        usleep($sec * 100000);
        return "r$sec";
    });
}
echo "all: ", implode(",", Coroutine::all($hs)), "\n";

// Coroutine::allSettled —— 不抛异常，返回每项状态
$bad = Coroutine::run(function() { throw new RuntimeException("boom"); });
$good = Coroutine::run(function() { return 42; });
$settled = Coroutine::allSettled([$good, $bad]);
echo "settled0: ", json_encode($settled[0]), "\n";
echo "settled1: ", json_encode($settled[1]), "\n";

// Coroutine::race —— 取最快完成的
$r = Coroutine::race([
    Coroutine::run(function() { usleep(300000); return "slow"; }),
    Coroutine::run(function() { usleep(50000); return "fast"; }),
]);
echo "race: ", $r, "\n";

// 异常在 await 处抛出，可 catch
try {
    Coroutine::await($bad);
} catch (RuntimeException $e) {
    echo "caught: ", $e->getMessage(), "\n";
}

// await 超时
$slow = Coroutine::run(function() { sleep(2); return "late"; });
try {
    Coroutine::await($slow, 100);
} catch (RuntimeException $e) {
    echo "timeout: ", $e->getMessage(), "\n";
}

// 非协程值 await 原样返回
echo "plain: ", Coroutine::await(123), "\n";

// 调用函数名 / 方法
function work($x) { return $x * 2; }
echo "fn: ", Coroutine::await(Coroutine::run('work', 21)), "\n";
class Svc { public function go($x) { return "svc-$x"; } }
$svc = new Svc();
echo "method: ", Coroutine::await(Coroutine::run([$svc, 'go'], 7)), "\n";