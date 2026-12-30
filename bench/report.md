# 性能测试报告（v2：加入 AOT 编译）

测试日期：2026-12-30
环境：Windows 11，12th Gen Intel(R) Core(TM) i5-12400，Go 1.27.4，PHP 8.2.9 (cli, NTS)
对比对象：

- **phpc VM**：本项目解释执行路径（Go 栈式虚拟机执行字节码）
- **phpc AOT**：本项目 AOT 路径（类型推断 → 强类型 Go 源码 → `go build` 原生程序，P0 原型）
- **php**：官方 PHP 8.2.9 CLI（Zend VM，未启用 OPcache/JIT）

## 一、测试方法

- 每个 benchmark 独立进程运行 **5 次**，取中位数（单位 ms）。
- 使用 `bench/runner3` 自动执行三种方式并校验输出一致（表最后一列 `ok`）。
- 进程启动开销（空程序，10 次中位数）：
  - phpc AOT 原生程序 ≈ **8.3 ms**
  - phpc VM（`phpc run`）≈ **10.7 ms**
  - php ≈ **37.7 ms**
- AOT 编译时间：约 **0.46 s/个**（一次性成本，调用 `go build`；不计入运行时间）。

## 二、结果总览

| benchmark | 内容 | AOT (ms) | VM (ms) | PHP (ms) | AOT/PHP | VM/PHP |
|---|---|---:|---:|---:|---:|---:|
| 11_loop_heavy | 500 万次 for 循环 + 整数累加 | **11.4** | 349.8 | 124.9 | **0.09x** | 2.8x |
| 12_fib_heavy | fib(30) 递归（~270 万次调用） | **10.7** | 650.2 | 121.4 | **0.09x** | 5.4x |
| 13_array_heavy | 100 万元素数组构建 + foreach | n/a | 210.7 | 71.6 | – | 2.9x |
| 14_string_heavy | 20 万次字符串 `.=` 追加 | **9.7** | 28.5 | 42.5 | **0.23x** | 0.7x |
| 15_object_heavy | 30 万次对象创建 + 方法调用 | n/a | 412.9 | 75.1 | – | 5.5x |
| 16_closure_heavy | 30 万次 array_map/filter 回调 | n/a | 267.4 | 66.1 | – | 4.0x |
| 17_sort_heavy | 20 万随机数 usort（比较器闭包） | n/a | 1138.3 | 186.6 | – | 6.1x |
| 18_mixed | 文本词频统计（综合） | n/a | 48.5 | 39.0 | – | 1.2x |
| 20_prime_count | 20 万以内素数计数（试除，嵌套循环） | **16.3** | 381.1 | 128.1 | **0.13x** | 3.0x |
| 21_string_build | 10 万次 `$s .= "item-"` | **8.0** | 21.1 | 40.7 | **0.20x** | 0.5x |
| 22_collatz | 10 万个数的 Collatz 步数搜索 | **43.5** | 1221.7 | 390.1 | **0.11x** | 3.1x |

> 倍率 = 被测耗时 ÷ PHP 耗时（**越小越好，< 1 表示比 PHP 快**）。
> AOT 列中的毫秒数**包含 ~8ms 进程启动**；AOT 实际执行时间 ≈ 表中数值 − 8ms。
> `n/a` = P0 原型的 AOT 不支持该特性（数组/对象/闭包），此时使用 VM 执行。

## 三、结论

1. **AOT 覆盖的场景全面领先 PHP**：5 个可 AOT 的 benchmark 全部比 PHP 快 **4~11 倍**
   （0.09x~0.23x），且比 VM 快 **2~60 倍**。
2. **AOT 对数值/循环/递归最显著**：
   - `11_loop_heavy`：VM 349.8ms → AOT 11.4ms（**31x**），相对 PHP **11x 快**
   - `12_fib_heavy`：VM 650.2ms → AOT 10.7ms（**61x**），相对 PHP **11x 快**
   - `22_collatz`：VM 1221.7ms → AOT 43.5ms（**28x**），相对 PHP **9x 快**
   - `20_prime_count`：VM 381.1ms → AOT 16.3ms（**23x**），相对 PHP **7.9x 快**
3. **AOT 的字符串拼接同样快**：`14_string_heavy` 9.7ms、`21_string_build` 8.0ms，
   比 PHP 快 4~5 倍。实现上 AOT 给每个字符串变量配了 `strings.Builder`，`.=` 追加是
   O(1)，读取时再合并——这是本轮新修的坑（最初生成 Go 的 `+=` 导致 O(n²)，比 PHP 慢 148x）。
4. **VM 路径维持上次水平**：数组/对象/闭包等 AOT 未覆盖的本仍走 VM，比 PHP 慢 2.9~6.1x。
   这些场景（`13_array`、`15_object`、`16_closure`、`17_sort`、`18_mixed`）是 P1/P2 的目标。

## 四、相对上次报告的提升

上次报告（仅 VM）与本次对比：

| benchmark | 上次 VM | 本次 AOT | 本次 VM | AOT vs 上次 VM |
|---|---:|---:|---:|---:|
| 11_loop_heavy | 357.8 | 11.4 | 349.8 | **31x** |
| 12_fib_heavy | 625.0 | 10.7 | 650.2 | **58x** |
| 14_string_heavy | 27.9 | 9.7 | 28.5 | **2.9x** |
| 20_prime_count | （新增） | 16.3 | 381.1 | **23x**（相对 VM） |
| 21_string_build | （新增） | 8.0 | 21.1 | **2.6x**（相对 VM） |
| 22_collatz | （新增） | 43.5 | 1221.7 | **28x**（相对 VM） |

## 五、AOT 的边界

- **P0 覆盖**：标量变量（int/float/string/bool/null）、算术/比较/逻辑/位运算、字符串连接、
  三目、复合赋值、自增自减、if/while/do-while/for、break/continue、用户函数
  （递归/默认参数）、echo/return、`strlen/intval/floatval/strval/boolval`、类型转换、字符串插值。
- **P0 不支持**（会明确报错，不会生成错误代码）：数组（`13_array_heavy`、`18_mixed`）、
  对象（`15_object_heavy`）、闭包（`16_closure_heavy`、`17_sort_heavy`）、引用参数、
  变量类型冲突（同一变量既赋值 int 又赋值 string）。
- `13_array_heavy` 等 4 个数组/对象/闭包 benchmark 的 AOT 支持在 **P1/P2 阶段**计划内。

## 六、复现方式

```bash
go build -o phpc.exe .

# 三种方式对比（AOT / VM / PHP），5 次中位数
go build -o bench_runner.exe ./bench/runner3
./bench_runner.exe . 5

# 单独编译并运行 AOT 程序
./phpc.exe aot bench/11_loop_heavy.php -o out/loop.exe
./out/loop.exe

# 只生成 Go 源码查看
./phpc.exe aot-gen bench/11_loop_heavy.php -o out/loop.aot.go

# AOT 正确性测试
go test ./aot/
```

## 附：benchmark 文件

| 文件 | 内容 | AOT 支持 |
|---|---|---|
| `bench/11_loop_heavy.php` | 500 万次 for 循环 + 整数累加 | ✅ |
| `bench/12_fib_heavy.php` | fib(30) 递归 | ✅ |
| `bench/13_array_heavy.php` | 100 万元素数组构建 + foreach | ❌（VM） |
| `bench/14_string_heavy.php` | 20 万次字符串 `.=` 追加 | ✅ |
| `bench/15_object_heavy.php` | 30 万次对象创建 + 方法调用 | ❌（VM） |
| `bench/16_closure_heavy.php` | 30 万次 array_map/array_filter 回调 | ❌（VM） |
| `bench/17_sort_heavy.php` | 20 万随机数 usort（比较器闭包） | ❌（VM） |
| `bench/18_mixed.php` | 文本词频统计（综合） | ❌（VM） |
| `bench/20_prime_count.php` | 20 万以内素数计数 | ✅ |
| `bench/21_string_build.php` | 10 万次 `$s .= "item-"` | ✅ |
| `bench/22_collatz.php` | 10 万个数的 Collatz 步数搜索 | ✅ |
