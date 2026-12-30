<?php
// 基准测试：对象创建与方法调用（30 万次）
class Point {
    public $x;
    public $y;
    public function __construct($x, $y) { $this->x = $x; $this->y = $y; }
    public function dist2() { return $this->x * $this->x + $this->y * $this->y; }
}
$total = 0;
for ($i = 0; $i < 300000; $i++) {
    $p = new Point($i, $i + 1);
    $total += $p->dist2();
}
echo $total, "\n";
