<?php
// 基准测试：闭包与箭头函数回调（30 万）
$arr = range(1, 300000);
$squares = array_map(fn($x) => $x * $x, $arr);
$sum = array_sum($squares);
$even = array_filter($arr, fn($x) => $x % 2 === 0);
echo $sum, " ", count($even), "\n";
