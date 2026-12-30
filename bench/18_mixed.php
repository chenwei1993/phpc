<?php
// 基准测试：综合负载（计算 + 数组 + 字符串 + 对象混合）
// 模拟一个简单的文本处理任务：统计词频并输出 Top N
$text = "";
for ($i = 0; $i < 2000; $i++) {
    $text .= "the quick brown fox jumps over the lazy dog ";
}
$words = explode(" ", trim($text));
$freq = [];
foreach ($words as $w) {
    if (!isset($freq[$w])) {
        $freq[$w] = 0;
    }
    $freq[$w]++;
}
arsort($freq);
$top = array_slice($freq, 0, 5, true);
foreach ($top as $w => $n) {
    echo "$w=$n ";
}
echo "\n";
