# 为什么内置 HTTP 服务器达不到纯 Go 的性能？

用 `go test -bench` 对 `HttpServer` 的各个阶段做了分段测量（同一台 i5-12400，无真实网络，只用
`httptest.ResponseRecorder` 模拟 ResponseWriter）。

## 一、实测分解（ns/op，越小越好）

| 阶段 | simple handler | JSON handler | 说明 |
|---|---:|---:|---|
| Go `net/http` + 写响应（`httptest` 开销） | ~1,140 | ~1,140 | 纯 Go 等价 handler 的基准（含 recorder） |
| 请求转换 `buildHTTPRequest` | 1,685 | 1,685 | Go `*http.Request` → PHP 关联数组（58 allocs） |
| PHP 回调执行 `callPHPCallback` | 1,450 | 9,228 | VM 解释执行 handler（39 / 177 allocs） |
| 响应转换 `coerceHTTPResponse` | 435 | 606 | PHP 返回值 → `httpResponse` |
| **完整 handler 路径** | **8,285** | **14,250** | 含 recorder 与锁；111 / 254 allocs |
| 纯 Go 等价 handler | 1,140 | – | 相同逻辑用 Go 写 |

**按这些数字拆解一个请求的耗时（simple）：**

```
8,285 ns  =  1,140（net/http + 写响应，基准线）
           + 1,685（请求转换）
           + 1,450（PHP 回调）
           +   435（响应转换）
           + ~3,500（vm.mu 竞争 + httptest recorder 本身的开销 + 调度）
```

- 请求转换 + PHP 回调 + 响应转换 = **3,570 ns**，已经超过纯 Go 的 1,140 ns 基准线本身。
- 用真实网络（保持连接、无 httptest 开销）测得 ~16,000 ns/req（62k req/s），纯 Go 基线为 ~10,800 ns/req（92k req/s）——**差距约 1.5 倍**。

## 二、差距来自哪里（按影响排序）

### 1. VM 解释执行 PHP 回调（最大头，JSON 场景占 65%）

PHP 代码是解释执行的，每条字节码要经历「取指 → switch 分发 → 操作数栈 push/pop → 接口装箱」。
`jsonHandler` 里有数组字面量、字符串拼接、`json_encode` 调用，一次调用要执行上百条字节码。
实测 `callPHPCallback(json)` 要 **9,228 ns**（而简单字符串拼接的 simple handler 只要 1,450 ns）。

profile（`-cpuprofile`）中 `handleHTTPRequest` 的 13.9% 时间里，`runFrame` 占 7.4%，
`jsonEncode`（Go 触发 PHP 调用）占 2.9%，`Array.Set/Get/NormalizeKey` 占 3.6%。

### 2. 请求/响应与 PHP 数组之间的转换（每次请求固定成本）

`buildHTTPRequest` 把 `*http.Request` 转成 PHP 数组：`method`/`uri`/`path`/`body`/`remote` +
解析 query（字符串 split + URL decode）+ 遍历 headers 并 `strings.ToLower` 每个键 + 写入
PHP 数组（字符串键需要走 `NormalizeKey` + 惰性索引）。**1,685 ns + 58 次分配**。

`coerceHTTPResponse` 再把 PHP 返回值（关联数组）读回 Go 字符串/状态码/headers，**435~606 ns**。

纯 Go 的 handler 直接用 `r.URL.Query().Get("name")`（零分配、无需遍历 headers），没有这一层。

### 3. 分配与 GC 压力（内存 profile）

一次 JSON 请求约分配 **12 KB / 254 次**（simple 是 6 KB / 111 次），而纯 Go 只有 1.4 KB / 11 次。
主要来源（`-memprofile`，全部 368 MB 采样）：

| 分配点 | 占比 | 来源 |
|---|---:|---|
| `Array.Clone` | 14.5% | 变量赋值时的数组写时复制（值语义） |
| `Array.buildStrIdx` / `syncIdxAppend` | 15.6% | PHP 数组的惰性索引 map |
| `Array.Set` | 18.3% | 每次写键都做 `NormalizeKey` + 索引维护 |
| `NormalizeKey` | 4.4% | 键规范化（字符串 ↔ 整数判断） |
| `NewArray` | 3.8% | 每个数组字面量都要 `&Array{}` |

Go 的 GC 需要扫描这些堆对象，高并发时 GC 占用明显（profile 里 GC 相关 ~20%）。

### 4. 全局 VM 锁 `vm.mu`（并发瓶颈）

所有 PHP 回调都在**同一把互斥锁**下串行执行（VM 不是线程安全的，状态共享）。
16 并发压测时，goroutine 要在锁上排队；测试显示这是吞吐无法随并发线性增长的原因之一
（16 并发 61k req/s，64 并发 47k req/s 反而下降）。

### 5. `net/http` + `httptest` 本身的开销

即使纯 Go 的基线在 `httptest.ResponseRecorder` 下也要 1,140 ns（11 allocs）。这属于双方共有的成本；
在真实网络下两边都要再加 socket 读写。

## 三、和 `php -S` 对比为什么能快 10 倍

`php -S` 是**单进程、每请求重新引导脚本**（加载/编译 PHP 文件、初始化超全局变量），每次请求都是
完整的一次 PHP 执行周期；而 `phpc serve` 只启动一次 VM、常驻内存，每请求只是「调一个已经编译好的
函数」。所以 phpc 虽比纯 Go 慢 1.5x，却比 `php -S` 快 10~17 倍。

## 四、如果要更接近纯 Go，可以做什么

| 优化 | 预期收益 | 成本 |
|---|---|---|
| 请求/响应转换复用缓冲区（对象池）、headers 不 `ToLower` 遍历、惰性解析 query | 减少 ~1,500ns / 40 allocs | 低 |
| PHP 数组索引结构优化（延迟建索引、减少 `NormalizeKey`） | 减少 5~10% 的分配 | 中 |
| 把 `HttpServer` 的 handler **AOT 编译**成 Go（限定为简单标量 handler） | handler 部分接近纯 Go | 大（需扩展 AOT） |
| 多 worker（多个 VM 实例、SO_REUSEPORT） | 绕过单 VM 锁，吞吐线性扩展 | 大 |
| 热点 PHP 函数内联（如 `json_encode` 直接走 Go） | JSON 场景 10~20% | 中 |
| 减少 `Array.Clone`（写时复制真正按引用计数） | 分配减 15% | 中 |

**结论**：差距主要来自**解释执行 PHP 代码**（不可避免的原型级 VM 成本）和**Go↔PHP 值转换/分配**；
1.5x 的差距在「Go 网络层 + 解释执行 PHP handler」这个架构下是合理的。要抹平它，需要
「AOT 编译 handler」或「多 VM 并行」这类较大改动，而不是微优化。
