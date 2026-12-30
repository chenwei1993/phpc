<?php
// 基准测试：Collatz 序列（整数运算 + 分支 + 类型转换）
function collatzSteps($n) {
    $steps = 0;
    while ($n != 1) {
        if ($n % 2 == 0) {
            $n = (int)($n / 2);
        } else {
            $n = $n * 3 + 1;
        }
        $steps++;
    }
    return $steps;
}
$best = 0;
$bestN = 0;
for ($i = 1; $i <= 100000; $i++) {
    $s = collatzSteps($i);
    if ($s > $best) {
        $best = $s;
        $bestN = $i;
    }
}
echo $bestN, ":", $best, "\n";
