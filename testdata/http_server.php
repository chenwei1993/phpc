<?php
$server = new HttpServer("127.0.0.1:0");
$server->onRequest(function($req) {
    if ($req["path"] === "/hello") {
        return "hello " . ($req["query"]["name"] ?? "world");
    }
    if ($req["path"] === "/json") {
        return ["status" => 200, "headers" => ["Content-Type" => "application/json"], "body" => json_encode(["ok" => true, "method" => $req["method"]])];
    }
    if ($req["path"] === "/echo") {
        return ["status" => 201, "body" => $req["body"]];
    }
    return ["status" => 404, "body" => "not found"];
});
$server->listen();
$addr = $server->addr();
$base = "http://" . $addr;

// 用内置 file_get_contents 发请求验证
$r1 = file_get_contents($base . "/hello?name=phpc");
echo "1: ", $r1, " [", $http_response_header[0] ?? "?", "]\n";

$r2 = file_get_contents($base . "/json");
echo "2: ", $r2, "\n";

$r3 = @file_get_contents($base . "/nope");
echo "3: ", $r3 === false ? "404-ok" : ("got " . $r3), "\n";

// 并发请求验证：3 个慢请求应并发完成
$server->onRequest(function($req) {
    if ($req["path"] === "/slow") {
        sleep(1);
        return "slow done";
    }
    return "fast";
});
$t0 = microtime(true);
$hs = [];
for ($i = 0; $i < 3; $i++) {
    $hs[] = Coroutine::run(function() use ($base) {
        return file_get_contents($base . "/slow");
    });
}
$results = Coroutine::all($hs);
$elapsed = microtime(true) - $t0;
echo "4: ", implode(",", $results), " in ", round($elapsed, 2), "s\n";

$server->stop();
echo "stopped\n";