<?php
// 面向对象与高级特性测试
class Animal {
    public $name;
    protected static $count = 0;

    public function __construct($name) {
        $this->name = $name;
        static::$count++;
    }
    public function getName() {
        return $this->name;
    }
    public function speak() {
        return $this->name . " makes a sound";
    }
    public static function getCount() {
        return static::$count;
    }
}

class Dog extends Animal {
    public function speak() {
        return $this->getName() . " barks: Woof!";
    }
}

$d = new Dog("Rex");
$c = new Animal("Cat");
echo $d->speak(), "\n";
echo $c->speak(), "\n";
echo "instances=", Animal::getCount(), "\n";
echo "instanceof=", ($d instanceof Animal ? "yes" : "no"), "\n";

// 接口
interface Greeter {
    public function greet();
}
class Person implements Greeter {
    private $n;
    public function __construct($n) { $this->n = $n; }
    public function greet() { return "Hi, I'm " . $this->n; }
}
$p = new Person("Alice");
echo $p->greet(), "\n";
echo "is Greeter: ", ($p instanceof Greeter ? "yes" : "no"), "\n";

// 魔术方法
class Box {
    private $data = [];
    public function __set($k, $v) { $this->data[$k] = $v; }
    public function __get($k) { return $this->data[$k] ?? null; }
    public function __toString() { return "Box(" . count($this->data) . ")"; }
}
$b = new Box();
$b->foo = 42;
$b->bar = "hi";
echo "box.foo=", $b->foo, " box.bar=", $b->bar, " ", (string)$b, "\n";

// 静态变量
function counter() {
    static $n = 0;
    return ++$n;
}
echo counter(), counter(), counter(), "\n";

// 引用
$a = 10;
$b = &$a;
$b = 20;
echo "ref a=$a b=$b\n";

function addOne(&$x) {
    $x++;
}
$v = 5;
addOne($v);
echo "after addOne: $v\n";

// foreach 按引用
$nums = [1, 2, 3];
foreach ($nums as &$n) {
    $n *= 10;
}
unset($n);
print_r($nums);

// 异常
try {
    throw new RuntimeException("boom", 42);
} catch (RuntimeException $e) {
    echo "caught: ", $e->getMessage(), " code=", $e->getCode(), "\n";
} finally {
    echo "finally done\n";
}

try {
    try {
        throw new Exception("inner");
    } catch (RuntimeException $e) {
        echo "wrong\n";
    }
} catch (Exception $e) {
    echo "outer caught: ", $e->getMessage(), "\n";
}

// 类型提示、可变参数、展开
function sum(...$nums) {
    return array_sum($nums);
}
echo "sum=", sum(1, 2, 3, 4), "\n";
$args = [5, 6, 7];
// echo sum(...$args), "\n";
