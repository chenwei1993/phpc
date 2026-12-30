<?php
// 模拟命令行工具：读取参数并处理
$args = $argv ?? ["tool"];
echo "argc=", count($args), "\n";
for ($i = 1; $i < count($args); $i++) {
    echo "arg[$i]=", $args[$i], "\n";
}

// 生成一个小型的命令行计算器
if (count($args) >= 4 && $args[1] === "calc") {
    $a = (float)$args[2];
    $b = (float)$args[3];
    echo "sum=", $a + $b, " product=", $a * $b, "\n";
}

// 内存/时间
echo "today=", date("Y-m-d"), "\n";
