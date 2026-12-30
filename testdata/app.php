<?php
// 实用脚本：简易 JSON 配置合并工具（测试综合能力）
function mergeConfig(array $base, array $override): array {
    foreach ($override as $key => $value) {
        if (isset($base[$key]) && is_array($base[$key]) && is_array($value)) {
            $base[$key] = mergeConfig($base[$key], $value);
        } else {
            $base[$key] = $value;
        }
    }
    return $base;
}

$default = [
    "name" => "app",
    "debug" => false,
    "db" => ["host" => "localhost", "port" => 3306, "user" => "root"],
    "tags" => ["a", "b"],
];
$custom = [
    "debug" => true,
    "db" => ["port" => 5432, "password" => "secret"],
    "tags" => ["c"],
];

$config = mergeConfig($default, $custom);
echo json_encode($config, JSON_PRETTY_PRINT), "\n";

// 读取配置（模拟）
$host = $config["db"]["host"];
$port = $config["db"]["port"];
echo "dsn: mysql:host=$host;port=$port\n";
echo "debug: ", $config["debug"] ? "enabled" : "disabled", "\n";

// 计算器：表达式求值（递归下降，演示闭包与递归）
$expr = "2 + 3 * (4 - 1)";
function evalExpr(string $s): float {
    $pos = 0;
    $len = strlen($s);
    $parseExpr = null;
    $parseTerm = null;
    $parseFactor = null;
    $skip = function() use (&$pos, $len, $s) {
        while ($pos < $len && $s[$pos] === ' ') $pos++;
    };
    $parseFactor = function() use (&$pos, &$parseExpr, $skip, $s) {
        $skip();
        if ($s[$pos] === '(') {
            $pos++;
            $v = $parseExpr();
            $skip();
            $pos++; // ')'
            return $v;
        }
        $start = $pos;
        while ($pos < strlen($s) && ($s[$pos] === '.' || ctype_digit($s[$pos]))) $pos++;
        return (float)substr($s, $start, $pos - $start);
    };
    $parseTerm = function() use (&$pos, &$parseFactor, $skip, $s) {
        $v = $parseFactor();
        while (true) {
            $skip();
            if ($pos >= strlen($s)) break;
            $op = $s[$pos];
            if ($op !== '*' && $op !== '/') break;
            $pos++;
            $r = $parseFactor();
            $v = $op === '*' ? $v * $r : $v / $r;
        }
        return $v;
    };
    $parseExpr = function() use (&$pos, &$parseTerm, $skip, $s) {
        $v = $parseTerm();
        while (true) {
            $skip();
            if ($pos >= strlen($s)) break;
            $op = $s[$pos];
            if ($op !== '+' && $op !== '-') break;
            $pos++;
            $r = $parseTerm();
            $v = $op === '+' ? $v + $r : $v - $r;
        }
        return $v;
    };
    return $parseExpr();
}
echo "$expr = ", evalExpr($expr), "\n";
