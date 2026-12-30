<?php
class Greeter {
    public function __construct(private string $name) {}
    public function greet(): string {
        return "Hello, {$this->name}!";
    }
}

$g = new Greeter("phpc");
echo $g->greet(), PHP_EOL;

$nums = array_filter([1, 2, 3, 4, 5], fn($n) => $n % 2 === 1);
echo implode(", ", array_map(fn($n) => $n * $n, $nums)), PHP_EOL;