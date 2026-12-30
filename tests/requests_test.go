package compiler_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// requestsTestServer 启动测试用 HTTP 服务，模拟各类接口：
//
//	/echo          回显 method / 查询参数（单值化）/ 关键请求头 / 请求体
//	/json          JSON 响应
//	/status/{code} 返回指定状态码
//	/redirect      302 跳转到 /echo?from=redirect
//	/loop          无限 302 循环（测试 max_redirects）
//	/cookie/set    下发 Cookie sid=abc123
//	/cookie/who    回显请求里的 Cookie sid
//	/auth          Basic 认证 admin:secret
//	/slow          延迟 400ms
//	/upload        multipart 上传回显
//	/gzip          gzip 压缩响应
//	/headers       多值响应头 X-Multi
//	/text          纯文本（非 JSON）
func requestsTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q := map[string]string{}
		for k, vs := range r.URL.Query() {
			q[k] = strings.Join(vs, ",")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"method": r.Method,
			"query":  q,
			"headers": map[string]string{
				"x-test":       r.Header.Get("X-Test"),
				"content-type": r.Header.Get("Content-Type"),
				"user-agent":   r.Header.Get("User-Agent"),
			},
			"body": string(body),
		})
	})
	mux.HandleFunc("/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"name":"phpc","nums":[1,2.5,3],"nested":{"ok":true},"n":null}`)
	})
	mux.HandleFunc("/status/", func(w http.ResponseWriter, r *http.Request) {
		code := strings.TrimPrefix(r.URL.Path, "/status/")
		n := 0
		for _, c := range code {
			n = n*10 + int(c-'0')
		}
		w.WriteHeader(n)
		io.WriteString(w, "status "+code)
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/echo?from=redirect", http.StatusFound)
	})
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	mux.HandleFunc("/cookie/set", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "abc123", Path: "/"})
		io.WriteString(w, "set")
	})
	mux.HandleFunc("/cookie/who", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("sid")
		if err != nil {
			io.WriteString(w, "none")
			return
		}
		io.WriteString(w, c.Value)
	})
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "admin" || p != "secret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(401)
			io.WriteString(w, "unauthorized")
			return
		}
		io.WriteString(w, "welcome "+u)
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		io.WriteString(w, "slow")
	})
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		out := map[string]any{}
		for k, vs := range r.MultipartForm.Value {
			out["field:"+k] = strings.Join(vs, ",")
		}
		for k, fhs := range r.MultipartForm.File {
			for _, fh := range fhs {
				f, _ := fh.Open()
				b, _ := io.ReadAll(f)
				f.Close()
				out["file:"+k] = string(b)
				out["filename:"+k] = fh.Filename
				out["type:"+k] = fh.Header.Get("Content-Type")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/gzip", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		io.WriteString(gz, "hello gzip")
		gz.Close()
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "text/plain")
		w.Write(buf.Bytes())
	})
	mux.HandleFunc("/headers", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("X-Multi", "a")
		w.Header().Add("X-Multi", "b")
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "hdrs")
	})
	mux.HandleFunc("/text", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "plain text body")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// TestRequestsBasic 验证静态调用：GET/POST/JSON/查询参数/请求头/状态码/raiseForStatus。
func TestRequestsBasic(t *testing.T) {
	srv := requestsTestServer(t)
	out := runPHP(t, `<?php
$base = "`+srv.URL+`";

// 1) GET + params（别名 query）
$r = Requests::get($base . "/echo", ["params" => ["a" => "1", "b" => "x y"]]);
echo "1:", $r->status, " ", ($r->ok ? "ok" : "bad"), " ", $r->reason, "|";
$j = $r->json();
echo "m=", $j["method"], " a=", $j["query"]["a"], " b=", $j["query"]["b"], "|";

// 2) 请求头 + JSON body
$r = Requests::post($base . "/echo", [
    "headers" => ["X-Test" => "hello"],
    "json" => ["name" => "张三", "age" => 30],
]);
$j = $r->json();
echo "2:", $j["method"], " ", $j["headers"]["x-test"], " ", $j["headers"]["content-type"], " ", $j["body"], "|";

// 3) 表单提交（data 数组 -> application/x-www-form-urlencoded）
$r = Requests::post($base . "/echo", ["data" => ["user" => "bob", "pwd" => "p@ss"]]);
$j = $r->json();
echo "3:", $j["headers"]["content-type"], " ", $j["body"], "|";

// 4) 原始字符串 body
$r = Requests::put($base . "/echo", ["data" => "raw-body"]);
echo "4:", $r->json()["body"], "|";

// 5) DELETE / PATCH / HEAD / OPTIONS
echo "5:", Requests::delete($base . "/echo")->json()["method"], ",",
    Requests::patch($base . "/echo")->json()["method"], ",",
    Requests::head($base . "/echo")->status, ",",
    Requests::options($base . "/echo")->json()["method"], "|";

// 6) 自定义方法
echo "6:", Requests::request("GET", $base . "/echo")->json()["method"], "|";

// 7) 非 2xx 不抛异常；raiseForStatus 抛出 RequestsException
$r = Requests::get($base . "/status/404");
echo "7:", $r->status, " ", ($r->ok ? "ok" : "fail"), " ", $r->body, "|";
try {
    $r->raiseForStatus();
    echo "no-exc|";
} catch (RequestsException $e) {
    echo "raised ", strpos($e->getMessage(), "404") !== false ? "404" : "?", "|";
}

// 8) 响应头（小写键）、text() 与 header() 默认值
$r = Requests::get($base . "/headers");
echo "8:", $r->header("content-type"), " ", $r->text(), " ", $r->header("x-multi"), " ", $r->header("x-none", "def"), "|";
`)
	want := `1:200 ok OK|m=GET a=1 b=x y|2:POST hello application/json {"name":"张三","age":30}|3:application/x-www-form-urlencoded user=bob&pwd=p%40ss|4:raw-body|5:DELETE,PATCH,200,OPTIONS|6:GET|7:404 fail status 404|raised 404|8:text/plain hdrs a, b def|`
	if out != want {
		t.Errorf("Requests 基础输出不匹配\n得到: %s\n期望: %s", out, want)
	}
}

// TestRequestsJSON 验证 json() 的类型映射、对象模式与非法 JSON 抛异常。
func TestRequestsJSON(t *testing.T) {
	srv := requestsTestServer(t)
	out := runPHP(t, `<?php
$r = Requests::get("`+srv.URL+`/json");
$j = $r->json();                       // 默认关联数组
echo $j["name"], "|", $j["nums"][1], "|", $j["nested"]["ok"] ? "true" : "false", "|", $j["n"] === null ? "null" : "notnull", "|";
$o = $r->json(false);                  // 对象模式
echo $o->name, "|", $o->nested->ok ? "true" : "false", "|";
// 非 JSON 响应 -> RequestsException
try { Requests::get("`+srv.URL+`/text")->json(); echo "no-exc"; } catch (RequestsException $e) { echo "exc"; }
`)
	want := `phpc|2.5|true|null|phpc|true|exc`
	if out != want {
		t.Errorf("Requests json() 输出不匹配\n得到: %s\n期望: %s", out, want)
	}
}

// TestRequestsRedirectCookieSession 验证重定向控制、Cookie 会话、默认选项合并与 download。
func TestRequestsRedirectCookieSession(t *testing.T) {
	srv := requestsTestServer(t)
	out := runPHP(t, `<?php
$base = "`+srv.URL+`";

// 1) 跟随重定向（默认）
$r = Requests::get($base . "/redirect");
echo "1:", $r->status, " ", $r->url, " ", $r->json()["query"]["from"], "|";

// 2) 禁止重定向 -> 返回 302 本身
$r = Requests::get($base . "/redirect", ["allow_redirects" => false]);
echo "2:", $r->status, " ", $r->header("location"), "|";

// 3) 超过最大重定向次数 -> RequestsException
try {
    Requests::get($base . "/loop", ["max_redirects" => 3]);
    echo "no-exc|";
} catch (RequestsException $e) {
    echo "3:", strpos($e->getMessage(), "redirects") !== false ? "exc-redir" : "exc-other", "|";
}

// 4) 静态调用：每次独立 Cookie（第二次请求不带 Cookie）
Requests::get($base . "/cookie/set");
echo "4:", Requests::get($base . "/cookie/who")->body, "|";

// 5) 会话：Cookie 自动保存；默认选项（headers/timeout）合并，本次调用 headers 覆盖同名键
$s = new Requests(["headers" => ["X-Test" => "session", "Accept" => "application/json"], "timeout" => 5]);
$s->get($base . "/cookie/set");
echo "5:", $s->get($base . "/cookie/who")->body, "|";
$r = $s->get($base . "/echo", ["headers" => ["X-Test" => "override"]]);
$j = $r->json();
echo "6:", $j["headers"]["x-test"], " ", $j["headers"]["user-agent"], "|";

// 7) 显式 cookies 选项
echo "7:", Requests::get($base . "/cookie/who", ["cookies" => ["sid" => "explicit"]])->body, "|";

// 8) setHeader / setOption
$s->setHeader("X-Test", "set-header");
echo "8:", $s->get($base . "/echo")->json()["headers"]["x-test"], "|";
$s2 = new Requests(["headers" => ["X-Test" => "a"]]);
$s2->setOption("headers", ["X-Test" => "b"]);
echo "9:", $s2->get($base . "/echo")->json()["headers"]["x-test"], "|";

// 10) clearCookies
$s->clearCookies();
echo "10:", $s->get($base . "/cookie/who")->body, "|";

// 11) download
$tmp = sys_get_temp_dir() . "/phpc_requests_dl_" . getmypid() . ".txt";
$r = $s->download($base . "/text", $tmp);
echo "11:", $r->status, " ", (file_exists($tmp) ? file_get_contents($tmp) : "missing"), "|";
@unlink($tmp);

// 12) base_url 选项
$s3 = new Requests(["base_url" => $base]);
echo "12:", $s3->get("/echo?x=1")->json()["query"]["x"], "|";
`)
	want := `1:200 ` + srv.URL + `/echo?from=redirect redirect|2:302 /echo?from=redirect|3:exc-redir|4:none|5:abc123|6:override phpc-Requests/0.1|7:explicit|8:set-header|9:b|10:none|11:200 plain text body|12:1|`
	if out != want {
		t.Errorf("Requests 重定向/Cookie/会话输出不匹配\n得到: %s\n期望: %s", out, want)
	}
}

// TestRequestsAuthUploadGzipTimeout 验证 Basic 认证、multipart 上传、gzip 解压、超时、错误 URL、save()。
func TestRequestsAuthUploadGzipTimeout(t *testing.T) {
	srv := requestsTestServer(t)
	dir := t.TempDir()
	up := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(up, []byte("file-content-123"), 0644); err != nil {
		t.Fatal(err)
	}
	upPath := strings.ReplaceAll(up, `\`, `/`)

	out := runPHP(t, `<?php
$base = "`+srv.URL+`";

// 1) Basic 认证：失败 / 成功；也可以传 "user:pass" 字符串
$r = Requests::get($base . "/auth");
echo "1:", $r->status, "|";
$r = Requests::get($base . "/auth", ["auth" => ["admin", "secret"]]);
echo "2:", $r->status, " ", $r->body, "|";
echo "3:", Requests::get($base . "/auth", ["auth" => "admin:secret"])->status, "|";

// 2) multipart 上传：文件路径 + 字符串内容 + 普通表单字段（数组字段编码为 JSON）
$r = Requests::post($base . "/upload", [
    "data" => ["title" => "报告", "tags" => ["a", "b"]],
    "files" => [
        "doc" => "`+upPath+`",
        "memo" => ["content" => "inline-content", "filename" => "memo.txt", "type" => "text/plain"],
        "extra" => ["content" => "abc", "filename" => "extra.bin"],
    ],
]);
$j = $r->json();
echo "4:", $j["field:title"], "|", $j["field:tags"], "|", $j["file:doc"], "|", $j["filename:doc"], "|",
    $j["file:memo"], "|", $j["filename:memo"], "|", $j["type:memo"], "|", $j["filename:extra"], "|", $j["type:extra"], "|";

// 3) gzip 响应自动解压
echo "5:", Requests::get($base . "/gzip")->body, "|";

// 4) 超时：0.4s 的响应配 0.1s 超时 -> RequestsException
try {
    Requests::get($base . "/slow", ["timeout" => 0.1]);
    echo "no-exc|";
} catch (RequestsException $e) {
    echo "6:", strpos($e->getMessage(), "timed out") !== false ? "timeout-exc" : $e->getMessage(), "|";
}

// 5) 非法 URL
try {
    Requests::get("not a url");
    echo "no-exc|";
} catch (RequestsException $e) {
    echo "7:bad-url|";
}

// 6) 连接失败（端口 1）
try {
    Requests::get("http://127.0.0.1:1/x", ["timeout" => 1]);
    echo "no-exc|";
} catch (RequestsException $e) {
    echo "8:conn-exc|";
}

// 7) 响应 save() 与 request() 指定 method
$tmp = sys_get_temp_dir() . "/phpc_requests_save_" . getmypid() . ".txt";
$r = Requests::request("GET", $base . "/text");
$n = $r->save($tmp);
echo "9:", $n, " ", (file_get_contents($tmp) === $r->body ? "same" : "diff"), "|";
@unlink($tmp);

// 8) 自定义 UA 选项
echo "10:", Requests::get($base . "/echo", ["user_agent" => "my-agent/1.0"])->json()["headers"]["user-agent"], "|";
`)
	want := `1:401|2:200 welcome admin|3:200|4:报告|["a","b"]|file-content-123|hello.txt|inline-content|memo.txt|text/plain|extra.bin|application/octet-stream|5:hello gzip|6:timeout-exc|7:bad-url|8:conn-exc|9:15 same|10:my-agent/1.0|`
	if out != want {
		t.Errorf("Requests 认证/上传/gzip/超时输出不匹配\n得到: %s\n期望: %s", out, want)
	}
}

// TestRequestsConcurrent 验证在 Coroutine 中并发发起多个 Requests 请求（阻塞点释放 VM 锁，总耗时接近单次）。
func TestRequestsConcurrent(t *testing.T) {
	var inflight, maxInflight int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&inflight, 1)
		for {
			m := atomic.LoadInt32(&maxInflight)
			if n <= m || atomic.CompareAndSwapInt32(&maxInflight, m, n) {
				break
			}
		}
		time.Sleep(300 * time.Millisecond)
		atomic.AddInt32(&inflight, -1)
		io.WriteString(w, r.URL.Query().Get("id"))
	}))
	defer srv.Close()

	out := runPHP(t, `<?php
$t0 = microtime(true);
$handles = [];
for ($i = 1; $i <= 4; $i++) {
    $handles[] = Coroutine::run(function () use ($i) {
        return Requests::get("`+srv.URL+`/?id=" . $i)->body;
    });
}
$res = Coroutine::all($handles);
$elapsed = microtime(true) - $t0;
echo implode(",", $res), "|", ($elapsed < 1.0 ? "fast" : "slow");
`)
	if !strings.HasPrefix(out, "1,2,3,4|") || !strings.HasSuffix(out, "|fast") {
		t.Errorf("Requests 并发输出不匹配: %s", out)
	}
	if m := atomic.LoadInt32(&maxInflight); m < 2 {
		t.Errorf("期望多个请求并发执行，maxInflight=%d", m)
	}
}
