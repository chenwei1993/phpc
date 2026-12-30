<?php
// 基准测试：素数计数（试除法，纯整数运算 + 嵌套循环）
function isPrime($n) {
    if ($n < 2) return false;
    if ($n == 2) return true;
    if ($n % 2 == 0) return false;
    $d = 3;
    while ($d * $d <= $n) {
        if ($n % $d == 0) return false;
        $d += 2;
    }
    return true;
}
$count = 0;
for ($i = 1; $i <= 200000; $i++) {
    if (isPrime($i)) {
        $count++;
    }
}
echo $count, "\n";
