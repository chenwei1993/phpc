<?php
// Requests 内置类演示（本地自包含：先用 HttpServer 起一个测试服务，再用 Requests 调它）
// 注：同一进程内的 HttpServer 单 VM 是协作式的，http 请求在阻塞点会释放锁，所以可以自调用。
// 使用：phpc.exe run testdata/requests_demo.php

$server = new HttpServer("127.0.0.1:0");
$server->onRequest(function ($req) {
    if ($req["path"] === "/json") {
        return ["status" => 200, "headers" => ["Content-Type" => "application/json"],
                "body" => json_encode(["ok" => true, "q" => $req["query"], "ua" => $req["headers"]["user-agent"] ?? ""])];
    }
    if ($req["path"] === "/echo") {
        return ["status" => 200, "headers" => ["Content-Type" => "application/json"],
                "body" => json_encode(["method" => $req["method"], "body" => $req["body"],
                                       "token" => $req["headers"]["x-token"] ?? ""])];
    }
    return ["status" => 404, "body" => "not found"];
});
$server->listen();
$base = "http://" . $server->addr();

// 1) GET + 查询参数 + JSON 解析
$r = Requests::get($base . "/json", ["params" => ["page" => 2, "name" => "张三"]]);
echo "1: ", $r->status, " ", ($r->ok ? "ok" : "fail"), " ", json_encode($r->json()["q"], JSON_UNESCAPED_UNICODE), "\n";

// 2) 会话：默认请求头 + POST JSON
$s = new Requests(["headers" => ["X-Token" => "abc"], "timeout" => 5]);
$r = $s->post($base . "/echo", ["json" => ["name" => "李四", "age" => 30]]);
$j = $r->json();
echo "2: ", $j["method"], " ", $j["token"], " ", $j["body"], "\n";

// 3) 表单提交
$r = $s->post($base . "/echo", ["data" => ["user" => "bob", "pwd" => "p@ss"]]);
echo "3: ", $r->json()["body"], "\n";

// 4) 404 不抛异常，raiseForStatus 才抛
$r = $s->get($base . "/missing");
echo "4: ", $r->status, " ", ($r->ok ? "ok" : "fail"), "\n";
try { $r->raiseForStatus(); } catch (RequestsException $e) { echo "   raised: ", $e->getMessage(), "\n"; }

// 5) 协程并发 3 个请求
$hs = [];
for ($i = 1; $i <= 3; $i++) {
    $hs[] = Coroutine::run(function () use ($base, $i) {
        return Requests::get($base . "/json?i=" . $i)->status;
    });
}
echo "5: ", implode(",", Coroutine::all($hs)), "\n";

$server->stop();
