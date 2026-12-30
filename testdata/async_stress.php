<?php
// 高并发压力测试：20 个协程交替执行，检查共享变量（全局 $counter）是否正确累加
$counter = 0;
function work($id) {
    global $counter;
    for ($i = 0; $i < 100; $i++) {
        $counter = $counter + 1;
        if ($i % 10 == 0) usleep(1000);
    }
    return $id;
}
$jobs = [];
for ($i = 0; $i < 20; $i++) {
    $jobs[] = Coroutine::run('work', $i);
}
Coroutine::all($jobs);
echo "counter=$counter\n";
