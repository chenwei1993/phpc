<?php
// 综合测试：变量、运算、控制流、函数、数组、字符串
echo "Hello, phpc!\n";

$a = 10;
$b = 3;
echo "a+b = ", $a + $b, "\n";
echo "a/b = ", $a / $b, "\n";
echo "a%b = ", $a % $b, "\n";
echo "a**b = ", $a ** $b, "\n";

// 字符串插值
$name = "World";
echo "Hello, $name!\n";
echo "Sum: {$a}+{$b}=" . ($a + $b) . "\n";

// 数组
$arr = [1, 2, 3, "x" => 10, "y" => 20];
$arr[] = 99;
echo "count=", count($arr), "\n";
foreach ($arr as $k => $v) {
    echo "$k => $v\n";
}

// 函数
function fib($n) {
    if ($n < 2) return $n;
    return fib($n - 1) + fib($n - 2);
}
echo "fib(10) = ", fib(10), "\n";

// 闭包
$mul = function($x) use ($b) {
    return $x * $b;
};
echo "mul(7) = ", $mul(7), "\n";

// 箭头函数
$add = fn($x, $y) => $x + $y;
echo "add(3,4) = ", $add(3, 4), "\n";

// 控制流
for ($i = 0; $i < 5; $i++) {
    if ($i == 2) continue;
    if ($i == 4) break;
    echo "i=$i ";
}
echo "\n";

$i = 0;
while ($i < 3) {
    echo "w$i ";
    $i++;
}
echo "\n";

// switch
$day = "Tue";
switch ($day) {
    case "Mon":
        echo "Monday\n";
        break;
    case "Tue":
        echo "Tuesday\n";
        break;
    default:
        echo "Other\n";
}

// 字符串函数
$s = "hello world";
echo strtoupper($s), " | ", ucwords($s), " | ", strlen($s), "\n";
echo str_replace("world", "php", $s), "\n";
echo implode(",", array_map(fn($x) => $x * 2, [1, 2, 3])), "\n";
echo json_encode(["a" => 1, "b" => [1, 2, 3]]), "\n";
