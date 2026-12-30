<?php
// UDP 回显服务器示例：phpc run testdata/udp_server.php
$udp = new UdpServer("127.0.0.1:9001");
$udp->onPacket(function($data, $addr) use ($udp) {
    $udp->sendTo("reply: " . $data, $addr);
});
$udp->start();
