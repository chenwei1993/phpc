<?php
// PDO + MySQL 真实测试（运行前设置环境变量：PHPC_MYSQL_DSN / PHPC_MYSQL_USER / PHPC_MYSQL_PASS）
$dsn = getenv("PHPC_MYSQL_DSN") ?: "mysql:host=127.0.0.1;port=3306;dbname=phpc_test;charset=utf8mb4";
$user = getenv("PHPC_MYSQL_USER") ?: "root";
$pass = getenv("PHPC_MYSQL_PASS") ?: "";
$pdo = new PDO($dsn, $user, $pass);
$pdo->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);

// 清理 + 建表
$pdo->exec("DROP TABLE IF EXISTS users");
$pdo->exec("CREATE TABLE users (id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(50), age INT) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4");

// 预处理：位置参数
$st = $pdo->prepare("INSERT INTO users (name, age) VALUES (?, ?)");
$st->execute(["Alice", 30]);
$st->execute(["Bob", 25]);
echo "lastInsertId: ", $pdo->lastInsertId(), "\n";

// 预处理：命名参数
$st = $pdo->prepare("INSERT INTO users (name, age) VALUES (:name, :age)");
$st->execute([":name" => "Carol", ":age" => 35]);
$st = $pdo->prepare("INSERT INTO users (name, age) VALUES (:name, :age)");
$st->bindValue(":name", "Dave");
$st->bindValue(":age", 40);
$st->execute();

// query + fetch(ASSOC)
$st = $pdo->query("SELECT id, name, age FROM users ORDER BY id");
echo "first: ", json_encode($st->fetch(PDO::FETCH_ASSOC), JSON_UNESCAPED_UNICODE), "\n";

// fetchAll(NUM)
$st = $pdo->query("SELECT name, age FROM users ORDER BY id");
foreach ($st->fetchAll(PDO::FETCH_NUM) as $r) {
    echo "row: ", $r[0], "=", $r[1], "\n";
}

// fetchAll(ASSOC) + array_column
$st = $pdo->prepare("SELECT name, age FROM users WHERE age > ? ORDER BY age");
$st->execute([28]);
echo "older: ", implode(",", array_column($st->fetchAll(PDO::FETCH_ASSOC), "name")), "\n";

// 事务回滚
$pdo->beginTransaction();
$pdo->exec("INSERT INTO users (name, age) VALUES ('Temp', 99)");
$pdo->rollBack();
$st = $pdo->query("SELECT COUNT(*) AS c FROM users");
echo "after rollback: ", json_encode($st->fetch(PDO::FETCH_ASSOC)), "\n";

// 事务提交
$pdo->beginTransaction();
$pdo->exec("INSERT INTO users (name, age) VALUES ('Eve', 22)");
$pdo->commit();
$st = $pdo->query("SELECT COUNT(*) AS c FROM users");
echo "after commit: ", json_encode($st->fetch(PDO::FETCH_ASSOC)), "\n";

// 异常
try {
    $pdo->query("SELEC broken");
    echo "no exception?!\n";
} catch (PDOException $e) {
    echo "caught: yes\n";
}

// 字符串转义
echo "quote: ", $pdo->quote("it's ok"), "\n";

// Unicode 中文
$st = $pdo->prepare("INSERT INTO users (name, age) VALUES (?, ?)");
$st->execute(["张三", 28]);
$st = $pdo->prepare("SELECT name FROM users WHERE name = ?");
$st->execute(["张三"]);
echo "unicode: ", $st->fetchColumn(), "\n";

// FETCH_OBJ
$st = $pdo->query("SELECT name, age FROM users WHERE name = 'Bob'");
$o = $st->fetch(PDO::FETCH_OBJ);
echo "obj: ", $o->name, "/", $o->age, "\n";

// 更新
$n = $pdo->exec("UPDATE users SET age = age + 1 WHERE name = 'Alice'");
echo "updated: ", $n, "\n";

// 连接关闭后表保留
