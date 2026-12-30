<?php
// PDO + SQLite 完整测试：建表、插入、查询、预处理（位置/命名参数）、事务、fetch 模式、异常
$dbFile = sys_get_temp_dir() . "/phpc_pdo_test.db";
@unlink($dbFile);

$pdo = new PDO("sqlite:" . $dbFile);
$pdo->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);

// 1) 建表 + exec 返回影响行数
$n = $pdo->exec("CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, age INTEGER)");
echo "create: ", $n, "\n";

// 2) 预处理：位置参数 + 命名参数
$stmt = $pdo->prepare("INSERT INTO users (name, age) VALUES (?, ?)");
$stmt->execute(["Alice", 30]);
$stmt->execute(["Bob", 25]);

$stmt = $pdo->prepare("INSERT INTO users (name, age) VALUES (:name, :age)");
$stmt->execute([":name" => "Carol", ":age" => 35]);
$stmt = $pdo->prepare("INSERT INTO users (name, age) VALUES (:name, :age)");
$stmt->bindValue(":name", "Dave");
$stmt->bindValue(":age", 40);
$stmt->execute();

echo "lastInsertId: ", $pdo->lastInsertId(), "\n";

// 3) query + fetch(ASSOC)
$stmt = $pdo->query("SELECT id, name, age FROM users ORDER BY id");
$row = $stmt->fetch(PDO::FETCH_ASSOC);
echo "first: ", json_encode($row), "\n";

// 4) fetchAll(NUM)
$stmt = $pdo->query("SELECT name, age FROM users ORDER BY id");
foreach ($stmt->fetchAll(PDO::FETCH_NUM) as $r) {
    echo "row: ", $r[0], "=", $r[1], "\n";
}

// 5) fetchColumn
$stmt = $pdo->query("SELECT name FROM users ORDER BY id");
echo "col: ", $stmt->fetchColumn(), "\n";

// 6) 预处理 SELECT + 参数
$stmt = $pdo->prepare("SELECT name FROM users WHERE age > ? ORDER BY age");
$stmt->execute([28]);
echo "older: ", implode(",", array_column($stmt->fetchAll(PDO::FETCH_ASSOC), "name")), "\n";

// 7) 事务：回滚后数据不存在
$pdo->beginTransaction();
$pdo->exec("INSERT INTO users (name, age) VALUES ('Temp', 99)");
$pdo->rollBack();
$stmt = $pdo->query("SELECT COUNT(*) AS c FROM users");
echo "after rollback: ", json_encode($stmt->fetch(PDO::FETCH_ASSOC)), "\n";

// 8) 事务：提交
$pdo->beginTransaction();
$pdo->exec("INSERT INTO users (name, age) VALUES ('Eve', 22)");
$pdo->commit();
$stmt = $pdo->query("SELECT COUNT(*) AS c FROM users");
echo "after commit: ", json_encode($stmt->fetch(PDO::FETCH_ASSOC)), "\n";

// 9) 异常：语法错误 / 约束
try {
    $pdo->query("SELEC broken");
    echo "no exception?!\n";
} catch (PDOException $e) {
    echo "caught: ", (strlen($e->getMessage()) > 0 ? "yes" : "no"), "\n";
}

// 10) exec 更新
$n = $pdo->exec("UPDATE users SET age = age + 1 WHERE name = 'Alice'");
echo "updated: ", $n, "\n";
$stmt = $pdo->prepare("SELECT age FROM users WHERE name = ?");
$stmt->execute(["Alice"]);
echo "alice age: ", $stmt->fetchColumn(), "\n";

@unlink($dbFile);
