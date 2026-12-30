# 内置网络服务器性能测试报告

测试日期：2026-12-30
环境：Windows 11，12th Gen Intel(R) Core(TM) i5-12400，Go 1.27.4，PHP 8.2.9 (cli, NTS)
对比对象：
- **phpc serve**：本项目内置 `HttpServer`（Go `net/http` + VM 解释执行 PHP 回调）
- **php -S**：官方 PHP 8.2.9 内置开发服务器（单进程、每请求复用）
- **Go net/http（raw）**：纯 Go 基线，无 PHP 层，仅用于估算 VM 层开销
- **phpc TcpServer / UdpServer**：本项目内置 TCP / UDP 服务器

## 一、测试方法

- 并发连接数 **16**，每连接请求数 500~1000（见各表），客户端为 Go `net/http`（keep-alive 连接池）。
- 表中 `req/s` = 总请求数 ÷ 总耗时；延迟为端到端往返（含网络栈与解析）。
- HTTP 处理器为真实逻辑（路由判断 + 查询参数 + JSON 编码），与 `php -S` 运行等价 PHP 脚本对比。

## 二、HTTP 服务器：简单回显（`hello $name`）

| 服务器 | 请求数 | 吞吐 | 总耗时 | p50 | p90 | p99 | max |
|---|---:|---:|---:|---:|---:|---:|---:|
| **phpc serve** | 8000 | **61,756 req/s** | 129ms | 0.00ms | 0.60ms | 1.59ms | 3.70ms |
| php -S | 8000 | 3,662 req/s | 2184ms | 4.17ms | 5.00ms | 8.28ms | 43.06ms |
| Go net/http（raw 基线，16k req） | 16000 | 92,416 req/s | 173ms | 0.00ms | 0.63ms | 1.37ms | 10.40ms |

- **phpc serve 比 php -S 快 16.9 倍**；phpc 已达纯 Go `net/http` 基线的 **67%**（约 1.5x 的开销来自 VM 解释 PHP 回调与请求/响应转换）。

## 三、HTTP 服务器：真实 JSON API（路由 + 数组构造 + json_encode）

| 服务器 | 请求数 | 吞吐 | 总耗时 | p50 | p90 | p99 | max |
|---|---:|---:|---:|---:|---:|---:|---:|
| **phpc serve (JSON)** | 8000 | **32,347 req/s** | 247ms | 0.52ms | 1.06ms | 1.66ms | 3.44ms |
| php -S (JSON) | 8000 | 3,292 req/s | 2430ms | 4.73ms | 5.46ms | 6.56ms | 8.93ms |

- **phpc serve 快 9.8 倍**（JSON 编解码、数组操作占用更多 VM 时间，差距缩小到 ~10x，仍大幅领先）。

## 四、TCP / UDP 服务器（16 并发，echo 回显）

| 服务器 | 请求数 | 吞吐 | p50 | p99 | max |
|---|---:|---:|---:|---:|---:|
| **phpc TcpServer** | 8000 | **54,211 req/s** | 0.51ms | 1.06ms | 3.25ms |
| **phpc UdpServer** | 8000 | **65,078 req/s** | 0.00ms | 1.05ms | 1.90ms |

（64 并发时：TcpServer 56,555 req/s，UdpServer 66,360 req/s，吞吐基本持平，无明显下降。）

## 五、高并发与大响应体

| 场景 | 结果 |
|---|---|
| 20 个并发请求，每个 handler `sleep(1)`（`phpc serve`） | **1.01s 完成**（串行需 20s）→ 20 倍并发加速 |
| 64 并发 × 300 请求（简单回显） | 47,685 req/s（vs 16 并发 61,756：客户端线程/上下文切换成瓶颈） |
| 1KB JSON 响应（16 并发 × 1000） | 42,548 req/s，44.4 MB/s |
| 64KB 文本响应（16 并发 × 300） | 10,742 req/s，**704 MB/s** |

## 六、结论

1. **HTTP 服务器**：phpc serve 吞吐 **32k~62k req/s**，比 `php -S` 快 **10~17 倍**，延迟 p50 在 0.5ms 左右（php -S 约 4.5ms）。即使处理真实 JSON 逻辑仍有 ~10x 优势。
2. **TCP / UDP 服务器**：吞吐 54k~66k req/s，p50 < 1ms，64 并发下吞吐稳定，未见锁竞争或协程调度退化。
3. **异步并发验证**：20 个 `sleep(1)` 的请求 1.01 秒全部返回，证明 handler 里的阻塞操作（`sleep`、`file_get_contents`、`Coroutine::await`）确实会释放 VM 锁让其他请求继续处理。
4. **VM 开销**：对比纯 Go `net/http` 的 92k req/s，phpc serve 的 62k req/s 意味着 VM 解释执行 PHP 回调约占 1/3 时间——说明这套“Go 承载网络层 + VM 执行 PHP 处理器”的架构开销可控。

> 注意：`php -S` 是单进程开发服务器（每请求串行）；生产环境 PHP 通常用 FPM + Nginx（多 worker 进程），吞吐会高很多。这里的对比用于衡量本项目的单进程并发能力；phpc 目前同样是**单 VM 协程模型**，没有多 worker。

## 七、复现方式

```bash
go build -o phpc.exe .

# HTTP + TCP + UDP 总览（并发 16 / 每并发 500~200 请求）
go build -o bench_server.exe ./bench/serverbench
./bench_server.exe ./phpc.exe 16 500

# 真实 JSON API 对比 php -S + 慢请求并发
go build -o bench_server2.exe ./bench/serverbench2
./bench_server2.exe ./phpc.exe 16 500

# 纯 Go net/http 基线
go build -o bench_gohttp.exe ./bench/serverbench3
./bench_gohttp.exe

# 大响应体（1KB / 64KB）
go build -o bench_big.exe ./bench/serverbench4
./bench_big.exe ./phpc.exe
```
