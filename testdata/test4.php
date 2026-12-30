<?php
// 综合测试：排序、引用、全局、静态、字符串构建
$nums = [5, 3, 8, 1, 9, 2];
sort($nums);
echo "sorted: ", implode(",", $nums), "\n";
rsort($nums);
echo "rsort: ", implode(",", $nums), "\n";
$assoc = ["banana" => 3, "apple" => 1, "cherry" => 2];
asort($assoc);
echo "asort: ", json_encode($assoc), "\n";
ksort($assoc);
echo "ksort: ", json_encode($assoc), "\n";
arsort($assoc);
echo "arsort: ", json_encode($assoc), "\n";

// 用户排序
$people = [
    ["name" => "Tom", "age" => 30],
    ["name" => "Ann", "age" => 25],
    ["name" => "Bob", "age" => 35],
];
usort($people, fn($a, $b) => $a["age"] <=> $b["age"]);
echo "by age: ", implode(",", array_column($people, "name")), "\n";

// 回调函数
function apply($arr, $fn) {
    $out = [];
    foreach ($arr as $v) {
        $out[] = $fn($v);
    }
    return $out;
}
echo "apply: ", implode(",", apply([1, 2, 3], fn($x) => $x * $x)), "\n";

// 递归 + 数组操作：阶乘表
function fact($n) {
    return $n <= 1 ? 1 : $n * fact($n - 1);
}
for ($i = 1; $i <= 10; $i++) {
    echo "fact($i)=", fact($i), " ";
}
echo "\n";

// 字符串处理：词频统计
$text = "the quick brown fox jumps over the lazy dog the end";
$words = explode(" ", $text);
$freq = [];
foreach ($words as $w) {
    if (!isset($freq[$w])) {
        $freq[$w] = 0;
    }
    $freq[$w]++;
}
arsort($freq);
$top = array_slice($freq, 0, 3, true);
foreach ($top as $w => $n) {
    echo "$w: $n\n";
}

// 构建 HTML 表格
$rows = [
    ["id" => 1, "name" => "Alice"],
    ["id" => 2, "name" => "Bob"],
];
echo "<table>\n";
foreach ($rows as $r) {
    echo "<tr><td>", $r["id"], "</td><td>", htmlspecialchars($r["name"]), "</td></tr>\n";
}
echo "</table>\n";

// 异常处理链
function level3($x) {
    if ($x < 0) throw new RuntimeException("negative");
    return $x;
}
function level2($x) {
    try {
        return level3($x);
    } catch (RuntimeException $e) {
        throw new LogicException("wrapped: " . $e->getMessage());
    }
}
try {
    level2(-5);
} catch (Exception $e) {
    echo "final: ", $e->getMessage(), "\n";
}

// 类常量与静态属性
class Config {
    const VERSION = "1.0.0";
    public static $settings = [];
    public static function set($k, $v) {
        self::$settings[$k] = $v;
    }
    public static function get($k, $default = null) {
        return self::$settings[$k] ?? $default;
    }
}
Config::set("debug", true);
Config::set("name", "demo");
echo "version=", Config::VERSION, " debug=", Config::get("debug") ? "on" : "off",
    " missing=", Config::get("missing", "none"), "\n";
