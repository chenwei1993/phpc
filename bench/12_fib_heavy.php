<?php
// 基准测试：递归函数调用（fib(30)）
function fib($n) {
    if ($n < 2) return $n;
    return fib($n - 1) + fib($n - 2);
}
echo fib(30), "\n";
