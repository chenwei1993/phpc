<?php
// 更多语法特性测试
// 1. 三元与空合并
$x = null;
echo $x ?? "default", "\n";
$y = 0;
echo $y ?: "zero", "\n";
$a = ["k" => "v"];
echo $a["k"] ?? "none", "|", $a["missing"] ?? "none", "\n";

// 2. 类型转换
echo (int)"42abc", " ", (float)"3.14", " ", (string)123, " ", (bool)"0" ? "T" : "F", "\n";
echo "intval: ", intval("0x1A", 16), " ", gettype(1), " ", gettype(1.5), " ", gettype("s"), " ", gettype(null), "\n";

// 3. 比较
var_dump(1 == "1", 1 === "1", "abc" == "abc", null == false, 0 == false, [] == false);
var_dump(1 <=> 2, 2 <=> 1, 1 <=> 1);
var_dump("10" > "9", 10 > "9");

// 4. 字符串函数
$s = "Hello, World!";
echo substr($s, 0, 5), "|", strpos($s, "World"), "|", strrev($s), "\n";
echo str_pad("5", 3, "0", STR_PAD_LEFT), "|", str_repeat("ab", 3), "\n";
echo sprintf("%05d %.2f %s %x", 42, 3.14159, "hi", 255), "\n";
echo str_contains($s, "World") ? "yes" : "no", " ", str_starts_with($s, "Hello") ? "yes" : "no", "\n";
echo ucfirst("hello"), lcfirst("World"), ucwords("hello world"), "\n";
echo trim("  x  "), "|", str_split("abc"), "\n";
echo nl2br("a\nb"), "\n";
echo number_format(1234567.891, 2, ".", ","), "\n";
echo urlencode("a b&c=d"), "|", urldecode("a+b%26c%3Dd"), "\n";
echo base64_encode("hello"), "|", base64_decode("aGVsbG8="), "\n";
echo md5("hello"), "\n";

// 5. 数组函数
$arr = [3, 1, 2];
sort($arr);
echo implode(",", $arr), "\n";
$arr = ["b" => 2, "a" => 1];
ksort($arr);
print_r($arr);
$arr = [1, 2, 3, 4, 5];
echo implode(",", array_filter($arr, fn($v) => $v % 2 == 1)), "\n";
echo implode(",", array_slice($arr, 1, 3)), "\n";
echo implode(",", array_reverse($arr)), "\n";
echo implode(",", array_merge([1, 2], [3, 4])), "\n";
echo implode(",", array_unique([1, 2, 2, 3, 1])), "\n";
echo array_sum($arr), " ", array_product([2, 3, 4]), "\n";
echo json_encode(array_map(fn($x) => $x * 2, $arr)), "\n";
echo in_array(3, $arr) ? "found" : "no", "\n";
echo array_search(4, $arr), "\n";
print_r(array_count_values(["a", "b", "a", "c", "a"]));
$m = [["name" => "A", "age" => 10], ["name" => "B", "age" => 20]];
echo json_encode(array_column($m, "age", "name")), "\n";
echo implode(",", array_keys($arr)), "|", implode(",", array_values($arr)), "\n";
echo implode(",", range(1, 5)), "|", implode(",", range(5, 1, 2)), "\n";
echo implode(",", array_fill(0, 3, "x")), "\n";
echo json_encode(array_chunk([1, 2, 3, 4, 5], 2)), "\n";
$stack = [];
array_push($stack, "a");
array_push($stack, "b");
echo array_pop($stack), " ", count($stack), "\n";
$q = [1, 2, 3];
echo array_shift($q), " ", json_encode($q), "\n";
array_unshift($q, 0);
echo json_encode($q), "\n";

// 6. 数学函数
echo abs(-5), " ", floor(2.7), " ", ceil(2.3), " ", round(2.5), " ", round(2.567, 2), "\n";
echo max(1, 5, 3), " ", min([4, 2, 9]), " ", sqrt(16), " ", pow(2, 10), "\n";
echo intdiv(7, 2), " ", 7 % 2, " ", fmod(7.5, 2), "\n";

// 7. 时间
echo date("Y-m-d", 0), " ", date("H:i:s", 3600), "\n";
echo strlen(date("Y-m-d H:i:s")), "\n";

// 8. 变量函数与闭包递归
function double($x) { return $x * 2; }
$fn = "double";
echo $fn(21), "\n";
$fact = function($n) use (&$fact) {
    return $n <= 1 ? 1 : $n * $fact($n - 1);
};
echo "5! = ", $fact(5), "\n";

// 9. 可变变量
$varname = "hello";
$$varname = "world";
echo $hello, "\n";

// 10. 解构
[$p, $q] = [10, 20];
echo "$p $q\n";
["x" => $xx, "y" => $yy] = ["x" => 1, "y" => 2];
echo "$xx $yy\n";

// 11. 静态方法与类常量
class MathUtil {
    const PI = 3.14159;
    public static function square($x) { return $x * $x; }
}
echo MathUtil::PI, " ", MathUtil::square(5), " ", MathUtil::class, "\n";
echo "const=", MathUtil::PI * 2, "\n";

// 12. try/catch 嵌套与函数内异常
function mightThrow($n) {
    if ($n < 0) throw new InvalidArgumentException("negative: $n");
    return sqrt($n);
}
try {
    echo mightThrow(16), "\n";
    echo mightThrow(-1), "\n";
} catch (InvalidArgumentException $e) {
    echo "err: ", $e->getMessage(), "\n";
}
