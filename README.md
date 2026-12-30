# phpc — PHP 子集编译器（Go 实现）

把 PHP 代码编译为字节码，再由 Go 实现的虚拟机执行；也可以把字节码内嵌进可执行文件，生成独立运行的单文件程序。

## 快速开始

```bash
# 编译编译器本身
go build -o phpc.exe .

# 直接运行 PHP 脚本（编译为字节码后由虚拟机执行）
./phpc.exe run testdata/test1.php

# 生成独立可执行文件（把字节码追加到 phpc 本体副本的末尾）
./phpc.exe build testdata/test1.php -o out/test1.exe
./out/test1.exe

# 只生成字节码文件
./phpc.exe compile testdata/test1.php -o out/test1.phpc

# AOT 编译为原生 Go 可执行文件（P0 原型：标量/算术/控制流/函数）
./phpc.exe aot bench/11_loop_heavy.php -o out/loop.exe
./phpc.exe aot-gen bench/11_loop_heavy.php -o out/loop.aot.go   # 只生成 Go 源码

# 以内置 HTTP 服务器运行脚本（脚本定义 handleRequest($req)）
./phpc.exe serve testdata/serve_script.php 127.0.0.1:8080

# 反汇编查看字节码
./phpc.exe disasm testdata/test1.php
./phpc.exe disasm out/test1.phpc

# 运行单元测试
go test ./tests/
```

## 架构

```
PHP 源码
   │
   ▼
lexer（词法分析）        词法单元 Token，处理 <?php ?> 混排、字符串插值、heredoc
   │
   ▼
parser（语法分析）       AST 抽象语法树
   │
   ▼
compiler（编译）         字节码 bytecode.Program（gob 可序列化）
   │
   ▼
vm（虚拟机）             执行字节码，实现 PHP 值语义、对象模型、内置函数
```

| 目录 | 说明 |
|---|---|
| `lexer/` | 词法分析器 |
| `ast/` | AST 节点定义 |
| `parser/` | 语法分析器（递归下降 + 优先级爬升） |
| `bytecode/` | 字节码指令集与数据结构 |
| `compiler/` | AST → 字节码编译器 |
| `value/` | 值类型（有序关联数组）与内置常量 |
| `vm/` | 虚拟机：执行器、值语义、对象模型、内置函数库、反汇编器 |
| `aot/` | AOT 编译后端（P0 原型）：类型推断 + PHP 子集 → 强类型 Go 源码 |
| `bench/` | 性能基准脚本、对比工具与报告 |
| `tests/` | Go 单元测试 |
| `testdata/` | PHP 测试脚本 |

## 支持的语言特性

**基础**：变量、常量、全部算术/比较/逻辑/位运算符、三元与 `?:`、`??`、类型转换、字符串插值（`$x`、`{$x}`、`$a[i]`、`$o->p`）、heredoc/nowdoc、单引号/双引号转义。

**流程控制**：`if/elseif/else`、`while`、`do...while`、`for`、`foreach`（按值与按引用）、`switch`（含贯穿）、`break/continue`（支持层级）、替代语法 `if (...): ... endif;`（用于模板）。

**函数**：具名函数、递归、默认参数、引用参数 `&$x`、可变参数 `...$args`、返回引用、匿名函数 `function() use (...)`、箭头函数 `fn() =>`、递归闭包、可变函数 `$f()`。

**数组**：字面量 `[]`/`array()`、`=>`、嵌套、追加 `$a[]`、解构 `[$a, $b] = ...` 与 `["k" => $v] = ...`、值语义（写时复制）、引用遍历 `foreach ($a as &$v)`。

**面向对象**：类、继承、`abstract`/`final`、接口、trait、`public/protected/private`、静态属性/方法/常量、类常量、`self::`/`static::`/`parent::`、`instanceof`、构造函数、魔术方法 `__construct`/`__get`/`__set`/`__toString`/`__call`/`__callStatic`/`__invoke`、`clone`、`Class::class`。

**异常**：`try/catch/finally`、多个 catch 分支、异常继承层次、跨函数传播、未捕获异常报错。

**其他**：`global`、`static` 变量、引用赋值 `$a = &$b`、变量变量 `$$name`、`isset`/`empty`/`unset`、`match` 表达式、nullsafe `?->`、`define()`/`defined()`/`constant()`、include/require（编译期静态路径或运行时动态编译）。

**协程 / 异步（内置类 `Coroutine`）**：全部是普通 PHP 语法，不需要任何注解或关键字。

| 方法 | 作用 |
|---|---|
| `Coroutine::run(callable $fn, ...$args): Coroutine` | 在协程中执行 callable（闭包 / 箭头函数 / 函数名 / `[$obj,'m']` / `[Class,'m']`），立即返回句柄 |
| `Coroutine::await($handle [, $timeoutMs]): mixed` | 等待句柄完成并返回结果（异常在此抛出；`$timeoutMs` 超时抛 `RuntimeException`；非协程值原样返回） |
| `Coroutine::all(array $handles): array` | 等全部完成，按输入顺序返回结果数组；任一失败则抛异常 |
| `Coroutine::allSettled(array $handles): array` | 等全部完成，返回每项 `['ok' => bool, 'value' => mixed, 'error' => string]`，不抛异常 |
| `Coroutine::race(array $handles): mixed` | 等最先完成的一个，返回其结果 |
| `Coroutine::isDone($handle): bool` | 非阻塞查询是否完成 |

多个任务在 `sleep`/`usleep`/HTTP 请求/嵌套 `await` 等阻塞点协作并发执行（VM 用一把互斥锁保证字节码串行执行，在阻塞点释放锁并让出，让其他协程运行）。普通函数调用保持**同步**——只有 `Coroutine::run` 才启动并发。

**内置函数**（约 200 个）：字符串、数组（含排序/回调/集合运算）、数学、JSON、文件 I/O、时间日期、正则（PCRE 风格）、类型判断、哈希/编码、输出控制、超全局变量 `$argv`/`$argc` 等。

## 设计要点

- **值语义**：数组赋值时深拷贝（写时复制语义用克隆模拟），对象与闭包保持引用；引用（`&`）通过共享变量单元（`Cell`）实现。
- **栈式虚拟机**：每个函数有独立的槽位表（局部变量）、操作数栈、常量池与指令序列。
- **闭包**：`use` 按值捕获时复制单元、按引用捕获时共享单元；箭头函数自动按值捕获所有被引用的外层变量。
- **异常处理**：指令级处理器栈（`PushHandler`/`PopHandler`/`EnterFinally`/`EndFinally`），支持 try→catch→finally 状态机与嵌套。
- **单文件产物**：`build` 把 gob 序列化的字节码 + 长度 + 魔数 `PHPCBC01` 追加到 `phpc` 可执行文件副本末尾；程序启动时检测尾部魔数，有则直接运行内嵌程序。
- **异步并发**：`Coroutine::run(...)` 立即返回协程句柄（`Coroutine` 类实例），任务在独立的 Go 协程中执行；VM 用一把互斥锁保证字节码串行执行，在 `Coroutine::await()`、`sleep`、`usleep`、HTTP 请求等阻塞点释放锁并让出，实现多个任务真正并发等待。

### 协程示例

```php
<?php
function fetch($name, $url) {
    $html = file_get_contents($url);
    return $name . ":" . strlen($html);
}

$t0 = microtime(true);
$a = Coroutine::run('fetch', "baidu", "https://www.baidu.com");
$b = Coroutine::run('fetch', "example", "https://example.com");
// 两个请求并发进行，而不是串行等待
echo Coroutine::await($a), "\n", Coroutine::await($b), "\n";
echo "elapsed: ", round(microtime(true) - $t0, 2), "s\n";
```

```php
<?php
function task($name, $sec) {
    echo "[$name] start\n";
    sleep($sec);
    echo "[$name] done\n";
    return $name;
}
$t1 = Coroutine::run('task', "A", 1);
$t2 = Coroutine::run('task', "B", 1);
$t3 = Coroutine::run('task', "C", 1);
// 三个任务并发等待，总耗时约 1 秒
echo Coroutine::await($t1), Coroutine::await($t2), Coroutine::await($t3), "\n";

// 闭包用 Coroutine::run，批量等待用 Coroutine::all
$tasks = [];
for ($i = 1; $i <= 3; $i++) {
    $tasks[] = Coroutine::run(function() use ($i) {
        sleep(1);
        return $i * 10;
    });
}
print_r(Coroutine::all($tasks));

// 容错：allSettled 不抛异常；race 取最快
$settled = Coroutine::allSettled([
    Coroutine::run(fn() => 1),
    Coroutine::run(function() { throw new RuntimeException("oops"); }),
]);
echo $settled[1]['error'], "\n";
echo Coroutine::race([
    Coroutine::run(function() { usleep(200000); return "slow"; }),
    Coroutine::run(function() { usleep(50000); return "fast"; }),
]), "\n";
```

## 性能

基准测试对比见 [bench/report.md](bench/report.md)。测试脚本在 `bench/`，
运行方式：

```bash
go build -o phpc.exe .
go build -o bench_runner.exe ./bench/runner2
./bench_runner.exe bench 5
```

简要结论（对比 PHP 8.2.9，5 次中位数）：

| 场景 | phpc | PHP | 倍率 |
|---|---:|---:|---:|
| 500 万次循环累加 | 357.8ms | 124.8ms | 2.9x |
| fib(30) 递归 | 625.0ms | 107.5ms | 5.8x |
| 100 万元素数组 + foreach | 212.8ms | 66.8ms | 3.2x |
| 20 万次字符串拼接 | 27.9ms | 42.7ms | **0.7x** |
| 30 万次对象创建/方法调用 | 405.1ms | 63.3ms | 6.4x |
| 30 万次闭包回调 | 259.6ms | 58.9ms | 4.4x |
| 20 万随机数 usort | 1108.9ms | 172.3ms | 6.4x |
| 文本词频统计（综合） | 49.4ms | 38.0ms | 1.3x |

### 内置网络服务器性能

完整报告见 [bench/report_server.md](bench/report_server.md)。16 并发、真实处理器（路由 + JSON）：

| 服务器 | 吞吐 | p50 | 对比 |
|---|---:|---:|---|
| **phpc serve**（简单回显） | **61,756 req/s** | 0.00ms | 比 `php -S` 快 **16.9x**；达纯 Go `net/http` 基线的 67% |
| **phpc serve**（JSON API） | **32,347 req/s** | 0.52ms | 比 `php -S` 快 **9.8x** |
| **phpc TcpServer**（echo） | **54,211 req/s** | 0.51ms | – |
| **phpc UdpServer**（echo） | **65,078 req/s** | 0.00ms | – |
| php -S（简单回显） | 3,662 req/s | 4.17ms | – |
| Go net/http（raw 基线） | 92,416 req/s | 0.00ms | – |

- 20 个 `sleep(1)` 请求并发 1.01s 完成（串行需 20s）
- 64KB 响应 10,742 req/s（704 MB/s）；1KB JSON 42,548 req/s
- 对比 `php -S` 是单进程开发服务器；生产 PHP 通常用 FPM 多 worker，这里只衡量单进程并发能力。

## AOT 编译（P0 原型）

`phpc aot <script.php>` 把 PHP 子集静态编译为**强类型 Go 源码**，再调用 `go build` 产出原生可执行文件。

- **类型推断**：对局部变量、参数、返回值做迭代推断（int / float / string / bool / null），
  类型无法确定（数组、对象、引用、混用）的代码会**明确报错**，不会生成错误代码。
- **P0 支持范围**：标量变量、算术/比较/逻辑/位运算、字符串连接、三目、复合赋值、自增自减、
  if/while/do-while/for、break/continue、用户函数（递归/默认参数）、echo/return、
  `strlen/intval/floatval/strval/boolval`、类型转换、字符串插值。
- **P0 实测（对比 PHP 8.2.9，5 次中位数）**：

| benchmark | VM 解释执行 | PHP 8.2 | AOT 原生 | AOT vs PHP |
|---|---:|---:|---:|---:|
| 11_loop_heavy（500 万次循环） | 349.8ms | 124.9ms | **11.4ms** | **11x 快** |
| 12_fib_heavy（fib(30)） | 650.2ms | 121.4ms | **10.7ms** | **11x 快** |
| 14_string_heavy（20 万次 .=） | 28.5ms | 42.5ms | **9.7ms** | **4.4x 快** |
| 20_prime_count（素数计数） | 381.1ms | 128.1ms | **16.3ms** | **7.9x 快** |
| 21_string_build（10 万次 .=） | 21.1ms | 40.7ms | **8.0ms** | **5.1x 快** |
| 22_collatz（10 万 Collatz） | 1221.7ms | 390.1ms | **43.5ms** | **9.0x 快** |

  （AOT 耗时含进程启动 ~8ms；AOT 编译本身约 0.5s，一次性成本。完整数据见 [bench/report.md](bench/report.md)。）

```bash
go build -o phpc.exe .
./phpc.exe aot bench/11_loop_heavy.php -o out/loop.exe
./out/loop.exe
```

## 内置网络服务器

三个内置类，API 全部是普通 PHP 语法。**并发模型**：Go 监听循环每收到一个请求/连接/数据包就起一个 goroutine，获取 VM 锁后调用 PHP 回调；回调里的 `sleep`、`file_get_contents`、`Requests::get`、`Coroutine::await` 等阻塞操作会释放锁，让其他请求/连接继续处理（与 Swoole 单 worker 类似的协作式并发）。

### HTTP 服务器 `HttpServer`

```php
<?php
$server = new HttpServer("127.0.0.1:8080");
$server->onRequest(function($req) {
    // $req: ['method','uri','path','query'(数组),'headers'(小写键),'body','remote']
    $name = $req['query']['name'] ?? 'world';
    if ($req['path'] === '/json') {
        return ['status' => 200, 'headers' => ['Content-Type' => 'application/json'],
                'body' => json_encode(['hello' => $name])];
    }
    return "hello $name";            // 字符串返回值 -> 200 text/html
});
$server->start();                    // 阻塞运行；$server->listen() 只绑定不阻塞
```

- 返回值：字符串（200 `text/html`）或数组 `['status','headers','body']`；处理函数抛异常自动返回 500。
- `onRequest($fn)` 返回 `$this` 可链式；`addr()` 返回实际监听地址（`127.0.0.1:0` 自动分配端口）；`stop()` 优雅停止。
- 静态快捷键：`HttpServer::serve('127.0.0.1:8080', $handler)`。

**生产化选项：**

| 方法 | 说明 |
|---|---|
| `setTimeout($ms)` | 每次请求的 handler 执行超时（默认 30000ms）；超时后返回 500 并记日志，防止死循环卡住整个 VM |
| `setAccessLog($bool)` | 开关访问日志（带时间戳，输出到 stderr） |
| `stats()` | 返回 `['requests' => n, 'errors' => n, 'active' => n]` |

**内建保护**：HTTP 服务器自带 `ReadHeaderTimeout=10s` / `ReadTimeout=30s` / `WriteTimeout=60s` / `IdleTimeout=120s` / `MaxHeaderBytes=1MB`；handler 内发生 Go panic 时自动 recover、记录堆栈并返回 500，不会崩进程，也不会泄漏 VM 锁；进程收到 `SIGINT`/`SIGTERM` 时优雅关闭所有已启动的服务器（等待在途请求，最多 10 秒）。

### TCP 服务器 `TcpServer` + `TcpConn`

```php
<?php
$tcp = new TcpServer("127.0.0.1:9000");
$tcp->onConnect(function($conn) {
    while (($line = $conn->readLine()) !== null) {
        $conn->write("echo: " . $line . "\n");
    }
    $conn->close();
});
$tcp->start();
```

- `TcpConn` 方法：`read($n)`、`readLine()`、`write($data)`、`close()`、`remoteAddr()`、`isOpen()`（读操作阻塞时释放 VM 锁）。
- 简化模式：`$tcp->onData(function($conn, $data) { ... })` 按块回调，无需自己写读循环。
- 静态快捷键：`TcpServer::serve('127.0.0.1:9000', $handler)`。

### UDP 服务器 `UdpServer`

```php
<?php
$udp = new UdpServer("127.0.0.1:9001");
$udp->onPacket(function($data, $addr) use ($udp) {
    $udp->sendTo("reply: " . $data, $addr);   // $addr 为 "ip:port"
});
$udp->start();
```

- `sendTo($data, $addr)` 向指定地址回包；静态快捷键 `UdpServer::serve($addr, $handler)`。

### `phpc serve` 命令

```bash
# 脚本定义 handleRequest($req)，返回同 HttpServer 回调约定
phpc serve testdata/serve_script.php 127.0.0.1:8080

# 多 VM（多 worker）模式：N 个独立 VM 共享同一个监听器，多核并行 + 请求隔离
phpc serve testdata/serve_script.php 127.0.0.1:8080 --workers 4
phpc serve testdata/serve_script.php 127.0.0.1:8080 -w 4
phpc serve testdata/serve_script.php --workers=4        # 不传地址时用脚本里的地址或默认 127.0.0.1:8080
PHPC_WORKERS=4 phpc serve testdata/serve_script.php     # 环境变量
```

### 多 VM（4 种开启方式）

不只有 `--workers`，以下方式都可以（**脚本内声明**适合 `phpc run` / `phpc build` 生成的程序，不需要命令行参数）：

| 方式 | 写法 | 适用场景 |
|---|---|---|
| 1. 命令行参数 | `phpc serve app.php 127.0.0.1:8080 --workers 4`（或 `-w 4` / `--workers=4`） | `phpc serve` 启动 |
| 2. 环境变量 | `PHPC_WORKERS=4 phpc serve app.php` | 容器 / 部署脚本，无需改代码 |
| 3. 构造函数选项 | `new HttpServer("127.0.0.1:8080", ["workers" => 4])` | **脚本内声明**，`phpc run` / `phpc build` 产物同样生效 |
| 4. 链式方法 | `$s->setWorkers(4);`（在 `start()`/`listen()` 之前） | 同上，方便动态计算 worker 数 |

```php
<?php
// 脚本内声明多 VM：用 phpc run 或 phpc build 生成 exe 直接运行即为多 VM，不需要 --workers
$s = new HttpServer("127.0.0.1:8080", ["workers" => 4]);
// 或：$s = new HttpServer("127.0.0.1:8080"); $s->setWorkers(4);
$s->onRequest(function($req) {
    return "hello " . ($req['query']['name'] ?? 'world');
});
$s->start();
```

说明：
- `phpc serve` 的 `--workers N` 会**覆盖**脚本里的 `workers` 设置。
- 地址优先级：命令行显式地址 > 脚本 `new HttpServer(addr)` 的地址 > 默认 `127.0.0.1:8080`。
- 脚本内声明的多 VM 在 worker 初始化时会把 `HttpServer` 的 `timeout` / `access_log` 选项一并应用。

多 VM 会创建 N 个互相独立的 VM 实例（各自有自己的 `vm.mu`、`globals`、类、静态变量、常量），
由**一个共享的 Go 监听器**接收请求，按「当前在途请求数最少 + 轮询」分发给各 worker：

- **多核并行**：不同 worker 的 PHP 代码可同时在不同 CPU 核上执行（单 VM 时所有请求共享一把锁）。
- **请求隔离**：全局变量、类静态属性、`define()` 常量在每个 worker 中各有一份，不再跨 worker 泄漏。
- **同一 worker 内**仍保持原有协作式并发（`sleep`/`file_get_contents`/`Coroutine::await` 阻塞时释放锁）。
- 支持脚本两种写法：定义 `handleRequest($req)`，或自己在顶层 `new HttpServer(...)->onRequest(...)`。
- worker 内 `$s->stats()` 返回整个池的聚合统计（含 `workers` 字段）。
- `$s->stop()` 在多 VM 模式下会关闭整个池。

**在线介绍页**：<https://chenwei1993.github.io/phpc/>（源码在 `docs/index.html`）。

**注意**：因为请求落在哪个 worker 不确定，跨请求的状态（计数、缓存等）必须放到外部存储（文件/数据库/缓存），
不能依赖全局变量或静态属性。顶层初始化代码会对每个 worker 各执行一次，需保证幂等。

实测（i5-12400 6 核，JSON handler）：1→8 worker 吞吐 36k→56k req/s；
CPU 密集 handler（2 万次循环）1→8 worker 吞吐 512→1408 req/s（2.75x）。

### 数据库 PDO（MySQL / SQLite）

内置 `PDO` / `PDOStatement` / `PDOException`，用 Go 的 `database/sql` 实现，支持 **MySQL** 和 **SQLite**（纯 Go 驱动，无需 cgo）：

```php
<?php
// MySQL
$pdo = new PDO("mysql:host=127.0.0.1;port=3306;dbname=test;charset=utf8mb4", "root", "root");
// SQLite：$pdo = new PDO("sqlite:/path/to/app.db"); 或 new PDO("sqlite::memory:")

$pdo->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);

// 查询
$st = $pdo->query("SELECT id, name FROM users ORDER BY id");
$rows = $st->fetchAll(PDO::FETCH_ASSOC);     // 也支持 FETCH_NUM / FETCH_BOTH / FETCH_OBJ
$one  = $pdo->query("SELECT name FROM users WHERE id = 1")->fetchColumn();

// 预处理：位置参数 ? 和命名参数 :name
$st = $pdo->prepare("INSERT INTO users (name, age) VALUES (?, ?)");
$st->execute(["Alice", 30]);
$st = $pdo->prepare("INSERT INTO users (name, age) VALUES (:name, :age)");
$st->execute([":name" => "Bob", ":age" => 25]);
$st->bindValue(":name", "Carol");              // 也可 bindValue / bindParam
$st->bindValue(":age", 35);
$st->execute();

// 事务
$pdo->beginTransaction();
try {
    $pdo->exec("UPDATE accounts SET balance = balance - 100 WHERE id = 1");
    $pdo->exec("UPDATE accounts SET balance = balance + 100 WHERE id = 2");
    $pdo->commit();
} catch (PDOException $e) {
    $pdo->rollBack();
}

echo $pdo->lastInsertId();   // 最近一次 INSERT 的自增 ID
echo $pdo->quote("it's");    // 按驱动正确转义
$pdo->close();               // 可选：显式关闭（也可不调用，脚本/GC 时自动关闭）
```

| 类 | 方法 |
|---|---|
| `PDO` | `__construct($dsn, $user, $pass, $options)`、`query($sql, ...$params)`、`exec($sql)`、`prepare($sql)`、`beginTransaction()`、`commit()`、`rollBack()`、`lastInsertId()`、`quote($s)`、`setAttribute()`、`getAttribute()`、`close()` |
| `PDOStatement` | `execute($params)`、`bindValue($param, $value)`、`bindParam($param, $value)`、`fetch($mode)`、`fetchAll($mode)`、`fetchColumn($n)`、`rowCount()`、`columnCount()`、`closeCursor()` |
| 常量 | `PDO::FETCH_ASSOC` / `FETCH_NUM` / `FETCH_BOTH` / `FETCH_OBJ`、`PDO::ATTR_ERRMODE`、`PDO::ERRMODE_EXCEPTION` / `ERRMODE_SILENT`、`PDO::ATTR_DEFAULT_FETCH_MODE` 等 |

**实现说明与注意事项：**

- **DSN 只支持 `mysql:` 与 `sqlite:`**；其它驱动（pgsql 等）会抛 `PDOException: unsupported DSN driver`。
- **结果集在 `query`/`execute` 时即缓冲到内存**（读完并关闭 `rows`），所以可以在同一个 PDO 上「先 fetch 一行，再执行别的语句 / 开启事务」而不会死锁；代价是大结果集（百万行）会占用内存，只取前几行时也照常缓冲。
- **SQLite 限制单连接**（`SetMaxOpenConns(1)`）：避免 `:memory:` 多连接各自一个库、以及 SQLite 写锁冲突；事务内所有语句走同一个 `sql.Tx`。
- **MySQL 事务**使用 `sql.Tx` 专用连接，`exec`/`query`/`prepare()->execute()` 都会自动路由到当前事务。
- **多 VM 模式下**每个 worker 有自己的 PDO 连接（顶层 `new PDO(...)` 会按 worker 各执行一次），MySQL 的连接数 = worker 数，注意 `max_connections`。
- `quote()`：SQLite 用 `''` 转义，MySQL 用 `\'` 转义。
- 原生 `bindParam` 按当前值绑定（拿不到 PHP 变量引用单元，等价于 `bindValue`）。
- 出错时默认抛 `PDOException`（`ERRMODE_EXCEPTION` 为默认行为）。

### HTTP 客户端 Requests（参考 Python requests）

内置类 `Requests` / `RequestsResponse` / `RequestsException`，用于在脚本里发 HTTP 请求（取代只能 GET 的 `file_get_contents`）。网络 I/O 期间释放 VM 锁，**在 `Coroutine` 与 `HttpServer` 回调里可并发执行**。

```php
<?php
// 1) 静态调用：每次请求独立 Cookie
$r = Requests::get("https://api.example.com/users", ["params" => ["page" => 2]]);
echo $r->status, " ", $r->ok ? "ok" : "fail", "\n";
$users = $r->json();                       // 解析 JSON 为关联数组（默认），$r->json(false) 返回对象

// 2) 会话：Cookie 自动保存，选项（headers/timeout/auth/...）作为默认值合并进每次请求
$s = new Requests(["headers" => ["X-Token" => "abc"], "timeout" => 10]);
$s->post("https://api.example.com/login", ["json" => ["user" => "bob", "pass" => "p@ss"]]);
$r = $s->get("https://api.example.com/me");  // 自动带 Cookie 与 X-Token
echo $r->status, " ", $r->header("content-type"), "\n";
```

**全部请求方法**（静态 `Requests::get(...)` 或实例 `$s->get(...)` 均可）：

| 方法 | 说明 |
|---|---|
| `get($url, $options)` / `post` / `put` / `patch` / `delete` / `head` / `options` | 常用方法；`$options` 可省略 |
| `request($method, $url, $options)` | 任意方法 |
| `download($url, $save_to, $options)` | GET 并把响应体写入文件，返回响应对象 |
| `setHeader($name, $value)` / `setOption($name, $value)` | 会话方法：设置默认请求头 / 默认选项（返回 `$this`） |
| `clearCookies()` | 会话方法：清空 Cookie |

**请求选项 `$options`**（键名不区分大小写；会话默认选项会被合并，`headers`/`cookies` 按键合并，其余被本次覆盖）：

| 选项 | 类型 | 说明 |
|---|---|---|
| `params`（别名 `query`） | array | 追加到 URL 查询串，支持嵌套数组 `a[b]=1` |
| `data`（别名 `form`/`body`） | array \| string | 数组 → `application/x-www-form-urlencoded`；字符串 → 原始请求体 |
| `json` | mixed | 以 JSON 序列化为请求体，并设置 `Content-Type: application/json` |
| `files` | array | `multipart/form-data` 文件上传：`["field" => "路径"]` 或 `["field" => ["path" => ..., "filename" => ..., "type" => ...]]` 或 `["field" => ["content" => "...", "filename" => "..."]]`；可与 `data` 表单字段一起用 |
| `headers` | array | 请求头；值为数组时发送多行同名头；`Host` 设置到 `req.Host` |
| `cookies` | array | 附加到本次请求的 Cookie |
| `auth` | array \| string | Basic 认证：`["user", "pass"]` 或 `"user:pass"`；也可自行在 `headers` 里写 `Authorization` |
| `timeout` | float | 总超时秒数（含连接与读取），默认 30；超时抛 `RequestsException`；`0` 表示不限 |
| `allow_redirects`（别名 `follow_redirects`） | bool | 是否跟随重定向，默认 `true` |
| `max_redirects` | int | 最大重定向次数，默认 10，超出抛异常 |
| `verify` | bool | 是否校验 TLS 证书，默认 `true`；`false` 跳过（仅用于自签名测试环境） |
| `proxy` | string | 代理地址，如 `"http://127.0.0.1:7890"`；不设则使用环境变量代理 |
| `user_agent` | string | 默认 `phpc-Requests/0.1`（也可用 `headers` 的 `User-Agent` 覆盖） |
| `referer` / `content_type` | string | 快捷设置 `Referer` / `Content-Type`（请求头里已有则不覆盖） |
| `base_url` | string | 当 `$url` 不含 `://` 时自动拼在前面（如 `$s->get("/me")`） |

**`RequestsResponse` 对象**（可直接读属性，也有 `get*` 别名方法）：

| 成员 | 说明 |
|---|---|
| `$r->status` | 状态码（int）；`$r->getStatusCode()` |
| `$r->ok` | 是否 `< 400`（bool） |
| `$r->reason` | 状态短语（`"OK"` / `"Not Found"`） |
| `$r->url` | 最终 URL（跟随重定向后） |
| `$r->body` / `$r->text` / `$r->text()` | 响应体字符串 |
| `$r->headers` | 响应头数组（键小写；多值用 `", "` 连接）；`$r->header("content-type", $default = null)` |
| `$r->cookies` | 响应的 `Set-Cookie`：`["name" => "value"]` |
| `$r->elapsed` | 请求耗时（秒，float） |
| `$r->json($assoc = true)` | 解析 JSON 响应（默认关联数组，`false` 返回对象）；非法 JSON 抛 `RequestsException` |
| `$r->raiseForStatus()` | 状态码 ≥ 400 时抛 `RequestsException` |
| `$r->save($path)` | 把响应体写入文件，返回写入字节数 |

**注意：**

- 与 requests 一致，**HTTP 4xx/5xx 不抛异常**，通过 `$r->ok` 或 `raiseForStatus()` 判断；只有网络错误、超时、非法 URL 才抛 `RequestsException`。
- 必须带 `http://` 或 `https://`（或配合 `base_url`），否则抛 `RequestsException: invalid URL`。
- Cookie 通过 Go 的 `net/http/cookiejar` 按域名/路径自动管理；静态调用每次请求用独立 Cookie 罐，实例调用才持久化。
- 传输层按 `verify` + `proxy` 复用 `http.Transport` 连接池；根证书使用系统证书库（Windows 下自动使用系统证书）。
- 多 VM 模式下每个 worker 各有自己的会话/连接池；跨 worker 不共享 Cookie。
- `HttpServer` 回调里调用 `Requests::get` 访问外部接口是安全的（阻塞时释放 VM 锁，其他请求继续处理）。

## 限制

- `eval` 无法编译为静态字节码（编译期报错）。
- 生成器（`yield`）、反射、动态类名 `new $class`、动态属性名 `$obj->{$name}` 暂不支持。
- 命名空间仅解析不生效；`use` 语句被忽略。
- 引用赋值的数组元素写回（`$c = &$arr[0]; $c = 1;`）为近似语义。
- 未实现完整的 PHP 类型系统（类型声明被解析但不做强制检查）。
- 性能为解释执行级别，未做 JIT/优化。
- 服务器默认是**单 VM、单进程**模型（所有请求共享 VM 状态）；可用 `phpc serve --workers N` 启用多 VM
  （N 个独立 VM 并行，状态隔离），但仍是单进程、无跨进程隔离；如需对外暴露，请前置
  Nginx/Caddy 等反向代理负责 TLS 与限流。

## 示例

```php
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
```
