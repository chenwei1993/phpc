<?php
// 基准测试：字符串拼接（重复 20 万次）
$s = "";
for ($i = 0; $i < 200000; $i++) {
    $s .= "abcde";
}
echo strlen($s), "\n";
