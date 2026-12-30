<?php
// 基准测试：数组构建、遍历、求和（100 万）
$arr = [];
for ($i = 0; $i < 1000000; $i++) {
    $arr[] = $i;
}
$sum = 0;
foreach ($arr as $v) {
    $sum += $v;
}
echo $sum, "\n";
