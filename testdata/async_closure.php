<?php
// 闭包内通过普通函数间接调用协程，以及闭包 use 捕获句柄
function helper($sec) {
    sleep($sec);
    return "helped";
}
$t0 = microtime(true);
$tasks = [];
for ($i = 0; $i < 3; $i++) {
    $tasks[] = Coroutine::run(function() use ($i) {
        return helper(1) . "-$i";
    });
}
echo implode(",", Coroutine::all($tasks)), " in ", round(microtime(true) - $t0, 2), "s\n";

// 闭包 use 捕获句柄，在另一个协程里 await
$t0 = microtime(true);
$c1 = Coroutine::run(function() { return "one"; });
$c2 = Coroutine::run(function() use ($c1) {
    return "two(" . Coroutine::await($c1) . ")";
});
echo Coroutine::await($c2), " in ", round(microtime(true) - $t0, 2), "s\n";
