<?php
// 基础并发示例：用 Coroutine::run 启动 3 个任务，Coroutine::await 等待结果
function task($name, $sec) {
    echo "[$name] start\n";
    sleep($sec);
    echo "[$name] done\n";
    return $name . " result";
}

$t1 = Coroutine::run('task', "A", 1);
$t2 = Coroutine::run('task', "B", 1);
$t3 = Coroutine::run('task', "C", 1);
echo "started 3 tasks\n";
echo Coroutine::await($t1), "\n";
echo Coroutine::await($t2), "\n";
echo Coroutine::await($t3), "\n";
echo "all done\n";
