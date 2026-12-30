<?php
// 用法：phpc serve <script.php> [addr]
// 脚本里定义一个函数 handleRequest($req)，返回响应字符串或数组；
// phpc serve 会把它挂到 HttpServer 上并启动。
function handleRequest($req) {
    return "hello from phpc serve: " . $req["path"];
}