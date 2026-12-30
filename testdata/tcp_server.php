<?php
// TCP echo 服务器示例：phpc run testdata/tcp_server.php
$tcp = new TcpServer("127.0.0.1:9000");
$tcp->onConnect(function($conn) {
    while (($line = $conn->readLine()) !== null) {
        $conn->write("echo: " . $line . "\n");
    }
    $conn->close();
});
$tcp->start();
