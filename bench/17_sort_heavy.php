<?php
// 基准测试：usort 排序（20 万随机整数）
$arr = [];
$seed = 12345;
for ($i = 0; $i < 200000; $i++) {
    $seed = ($seed * 1103515245 + 12345) % 2147483648;
    $arr[] = $seed % 100000;
}
usort($arr, fn($a, $b) => $a <=> $b);
echo $arr[0], " ", $arr[count($arr) - 1], "\n";
