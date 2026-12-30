package compiler_test

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPDOSQLite 验证 PDO + SQLite 的完整 API：建表、插入、预处理（位置/命名参数）、
// 查询、fetch 模式、事务回滚/提交、异常、exec 更新。
func TestPDOSQLite(t *testing.T) {
	dir := t.TempDir()
	dbFile := filepath.Join(dir, "test.db")
	// 注意：Windows 路径需在 PHP 字符串里转义；使用正斜杠
	dbPath := strings.ReplaceAll(dbFile, `\`, "/")
	out := runPHP(t, `<?php
$pdo = new PDO("sqlite:`+dbPath+`");
$pdo->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);
$pdo->exec("CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, age INTEGER)");
$st = $pdo->prepare("INSERT INTO users (name, age) VALUES (?, ?)");
$st->execute(["Alice", 30]);
$st->execute(["Bob", 25]);
$st = $pdo->prepare("INSERT INTO users (name, age) VALUES (:name, :age)");
$st->execute([":name" => "Carol", ":age" => 35]);
echo "last=", $pdo->lastInsertId(), "|";
$st = $pdo->query("SELECT id, name, age FROM users ORDER BY id");
echo json_encode($st->fetch(PDO::FETCH_ASSOC)), "|";
$st = $pdo->query("SELECT name, age FROM users ORDER BY id");
foreach ($st->fetchAll(PDO::FETCH_NUM) as $r) { echo $r[0], "=", $r[1], ","; }
echo "|";
$st = $pdo->query("SELECT name FROM users ORDER BY id");
echo $st->fetchColumn(), "|";
$st = $pdo->prepare("SELECT name FROM users WHERE age > ? ORDER BY age");
$st->execute([28]);
echo implode(",", array_column($st->fetchAll(PDO::FETCH_ASSOC), "name")), "|";
$pdo->beginTransaction();
$pdo->exec("INSERT INTO users (name, age) VALUES ('Temp', 99)");
$pdo->rollBack();
$st = $pdo->query("SELECT COUNT(*) AS c FROM users");
echo json_encode($st->fetch(PDO::FETCH_ASSOC)), "|";
$pdo->beginTransaction();
$pdo->exec("INSERT INTO users (name, age) VALUES ('Eve', 22)");
$pdo->commit();
$st = $pdo->query("SELECT COUNT(*) AS c FROM users");
echo json_encode($st->fetch(PDO::FETCH_ASSOC)), "|";
try { $pdo->query("SELEC broken");echo "no-exc"; } catch (PDOException $e) { echo "exc-ok"; }
echo "|", $pdo->exec("UPDATE users SET age = age + 1 WHERE name = 'Alice'");
$pdo->close();
`)
	want := `last=3|{"id":1,"name":"Alice","age":30}|Alice=30,Bob=25,Carol=35,|Alice|Alice,Carol|{"c":3}|{"c":4}|exc-ok|1`
	if out != want {
		t.Errorf("PDO SQLite 输出不匹配\n得到: %s\n期望: %s", out, want)
	}
}

// TestPDOMysqlError 验证 mysql DSN 无法连接时抛出清晰的 PDOException。
func TestPDOMysqlError(t *testing.T) {
	out := runPHP(t, `<?php
try {
    new PDO("mysql:host=127.0.0.1;port=1;dbname=x", "u", "p");
    echo "connected?!";
} catch (PDOException $e) {
    echo strpos($e->getMessage(), "PDO") !== false ? "pdo-error" : "other";
}
`)
	if out != "pdo-error" {
		t.Errorf("期望 PDOException，得到 %q", out)
	}
}

// TestPDOUnsupportedDSN 验证不支持的 DSN 报错。
func TestPDOUnsupportedDSN(t *testing.T) {
	out := runPHP(t, `<?php
try {
    new PDO("pgsql:host=localhost;dbname=x");
    echo "connected?!";
} catch (PDOException $e) {
    echo strpos($e->getMessage(), "unsupported") !== false ? "unsupported-ok" : $e->getMessage();
}
`)
	if out != "unsupported-ok" {
		t.Errorf("期望 unsupported DSN 报错，得到 %q", out)
	}
}

// TestPDOMysqlLive 在真实 MySQL 上验证 PDO（本机 MySQL 不可用时跳过）。
// 连接参数可用环境变量 PHPC_TEST_MYSQL_DSN 覆盖，默认 mysql:host=127.0.0.1;port=3306;dbname=phpc_test;charset=utf8mb4
func TestPDOMysqlLive(t *testing.T) {
	conn, err := net.DialTimeout("tcp", "127.0.0.1:3306", 300*time.Millisecond)
	if err != nil {
		t.Skip("本机 MySQL 未运行，跳过 MySQL 集成测试")
	}
	conn.Close()
	dsn := os.Getenv("PHPC_TEST_MYSQL_DSN")
	if dsn == "" {
		dsn = "mysql:host=127.0.0.1;port=3306;dbname=phpc_test;charset=utf8mb4"
	}
	user := os.Getenv("PHPC_TEST_MYSQL_USER")
	if user == "" {
		user = "root"
	}
	pass := os.Getenv("PHPC_TEST_MYSQL_PASS")
	if pass == "" {
		pass = "root"
	}
	out := runPHP(t, `<?php
$pdo = new PDO("`+dsn+`", "`+user+`", "`+pass+`");
$pdo->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);
$pdo->exec("DROP TABLE IF EXISTS phpc_pdo_test");
$pdo->exec("CREATE TABLE phpc_pdo_test (id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(50), age INT) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4");
$st = $pdo->prepare("INSERT INTO phpc_pdo_test (name, age) VALUES (?, ?)");
$st->execute(["Alice", 30]);
$st->execute(["Bob", 25]);
$st = $pdo->prepare("INSERT INTO phpc_pdo_test (name, age) VALUES (:name, :age)");
$st->execute([":name" => "张三", ":age" => 35]);
echo "last=", $pdo->lastInsertId(), "|";
$st = $pdo->query("SELECT id, name, age FROM phpc_pdo_test ORDER BY id");
echo json_encode($st->fetch(PDO::FETCH_ASSOC), JSON_UNESCAPED_UNICODE), "|";
$st = $pdo->prepare("SELECT name FROM phpc_pdo_test WHERE age > ? ORDER BY age");
$st->execute([26]);
echo implode(",", array_column($st->fetchAll(PDO::FETCH_ASSOC), "name")), "|";
$pdo->beginTransaction();
$pdo->exec("INSERT INTO phpc_pdo_test (name, age) VALUES ('Temp', 99)");
$pdo->rollBack();
$st = $pdo->query("SELECT COUNT(*) AS c FROM phpc_pdo_test");
echo json_encode($st->fetch(PDO::FETCH_ASSOC)), "|";
$pdo->beginTransaction();
$pdo->exec("INSERT INTO phpc_pdo_test (name, age) VALUES ('Eve', 22)");
$pdo->commit();
$st = $pdo->query("SELECT COUNT(*) AS c FROM phpc_pdo_test");
echo json_encode($st->fetch(PDO::FETCH_ASSOC)), "|";
try { $pdo->query("SELEC broken"); echo "no-exc"; } catch (PDOException $e) { echo "exc-ok"; }
$pdo->exec("DROP TABLE IF EXISTS phpc_pdo_test");
$pdo->close();
`+"\n")
	want := `last=3|{"id":1,"name":"Alice","age":30}|Alice,张三|{"c":3}|{"c":4}|exc-ok`
	if out != want {
		t.Errorf("PDO MySQL 输出不匹配\n得到: %s\n期望: %s", out, want)
	}
}

var _ = os.Stat
