<?php
// HTTP 并发 + 异常 + 嵌套协程
function fetch($name, $url) {
    $t = microtime(true);
    $r = file_get_contents($url);
    return $name . ":" . strlen($r) . ":" . round(microtime(true) - $t, 2);
}
$t0 = microtime(true);
$jobs = [];
$jobs[] = Coroutine::run('fetch', "baidu", "https://www.baidu.com");
$jobs[] = Coroutine::run('fetch', "baidu2", "https://www.baidu.com");
$jobs[] = Coroutine::run('fetch', "example", "https://example.com");
foreach ($jobs as $j) {
    echo Coroutine::await($j), "\n";
}
echo "total ", round(microtime(true) - $t0, 2), "s\n";

// 异常传播
function fail() {
    throw new RuntimeException("async boom");
}
try {
    Coroutine::await(Coroutine::run('fail'));
} catch (RuntimeException $e) {
    echo "caught: ", $e->getMessage(), "\n";
}

// 嵌套协程
function inner($x) { sleep(1); return $x * 2; }
function outer($x) { return Coroutine::await(Coroutine::run('inner', $x)) + 1; }
echo "nested: ", Coroutine::await(Coroutine::run('outer', 21)), "\n";
