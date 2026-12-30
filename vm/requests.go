package vm

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"phpc/value"
)

// 本文件实现内置 HTTP 客户端类 Requests（参考 Python 的 requests 库）：
//
//   - 静态调用（无会话）：Requests::get/post/put/patch/delete/head/options/request；
//   - 实例调用（会话）：$s = new Requests([默认选项])，$s->get(...)，
//     会话内自动保存 Cookie（CookieJar），默认选项（headers/timeout/auth/...）会合并进每次请求；
//   - 返回 RequestsResponse 对象：status / ok / reason / url / body / text / headers / cookies / elapsed，
//     方法 json() / text() / header() / raiseForStatus() / save() 以及若干 get* 别名；
//   - 支持选项：headers、params（别名 query）、data（别名 form/body）、json、files（multipart 上传）、
//     cookies、auth（Basic 认证）、timeout（秒）、allow_redirects、max_redirects、verify、
//     proxy、user_agent、referer、base_url；
//   - 网络错误 / 超时 / 非法 URL 抛 RequestsException；
//   - 网络 I/O 期间释放 VM 锁（saveFrame/restoreFrame），因此在 Coroutine 与 HttpServer 回调中可并发执行；
//   - 默认不把 HTTP 4xx/5xx 当作异常（与 requests 一致），由 $resp->ok / raiseForStatus() 判断。

// requestsSession 是会话状态：Cookie 罐 + 默认选项（new Requests([...]) 创建的实例对应一个会话）。
type requestsSession struct {
	jar     http.CookieJar
	options *value.Array // 会话默认选项（键统一小写）
}

// requestsSessionFor 取出对象关联的会话；静态调用（this == nil）时创建一个临时会话（每次请求独立的 Cookie 罐）。
func (vm *VM) requestsSessionFor(this *Object) *requestsSession {
	if this != nil {
		if s, ok := this.Native.(*requestsSession); ok && s != nil {
			return s
		}
	}
	jar, _ := cookiejar.New(nil)
	return &requestsSession{jar: jar, options: value.NewArray()}
}

// requestsMergeOptions 合并会话默认选项与本次调用选项，返回新数组（不修改入参）。
// 规则：
//   - 选项键名统一转小写（选项名本身不区分大小写）；
//   - headers 与 cookies 是“按键名合并”：同名键（headers 不区分大小写）由本次调用覆盖，其余保留；
//   - 其余选项由本次调用直接覆盖（例如 timeout / json / data）。
func requestsMergeOptions(base, over *value.Array) *value.Array {
	out := value.NewArray()
	copyInto := func(src *value.Array, overwrite bool) {
		if src == nil {
			return
		}
		for _, k := range src.Keys() {
			v, _ := src.Get(k)
			low := strings.ToLower(ToString(k))
			if low == "headers" || low == "cookies" {
				newMap, ok := deref(v).(*value.Array)
				if !ok {
					if !overwrite {
						out.Set(low, cloneVal(v))
					}
					continue
				}
				merged := value.NewArray()
				if ov, ok := out.Get(low); ok {
					if oldArr, ok := deref(ov).(*value.Array); ok {
						for _, okk := range oldArr.Keys() {
							ovv, _ := oldArr.Get(okk)
							merged.Set(okk, cloneVal(ovv))
						}
					}
				}
				for _, nk := range newMap.Keys() {
					nv, _ := newMap.Get(nk)
					nks := ToString(nk)
					for _, ek := range merged.Keys() {
						if strings.EqualFold(ToString(ek), nks) {
							merged.Delete(ek)
						}
					}
					merged.Set(nks, cloneVal(nv))
				}
				out.Set(low, merged)
				continue
			}
			out.Set(low, cloneVal(v))
		}
	}
	copyInto(base, false)
	copyInto(over, true)
	return out
}

// requestsOpt 按顺序查找选项（键已小写），返回解引用后的值。
func requestsOpt(opts *value.Array, keys ...string) (any, bool) {
	if opts == nil {
		return nil, false
	}
	for _, k := range keys {
		if v, ok := opts.Get(k); ok {
			return deref(v), true
		}
	}
	return nil, false
}

// requestsOptStr 读取字符串选项。
func requestsOptStr(opts *value.Array, keys ...string) string {
	if v, ok := requestsOpt(opts, keys...); ok && v != nil {
		return ToString(v)
	}
	return ""
}

// requestsOptArray 读取数组选项。
func requestsOptArray(opts *value.Array, keys ...string) *value.Array {
	if v, ok := requestsOpt(opts, keys...); ok {
		if arr, ok := v.(*value.Array); ok {
			return arr
		}
	}
	return nil
}

// requestsOptBool 读取布尔选项，缺失时返回默认值。
func requestsOptBool(opts *value.Array, def bool, keys ...string) bool {
	if v, ok := requestsOpt(opts, keys...); ok && v != nil {
		return ToBool(v)
	}
	return def
}

// requestsOptFloat 读取浮点选项（用于 timeout）。
func requestsOptFloat(opts *value.Array, def float64, keys ...string) float64 {
	if v, ok := requestsOpt(opts, keys...); ok && v != nil {
		return ToFloat(v)
	}
	return def
}

// requestsOptInt 读取整数选项。
func requestsOptInt(opts *value.Array, def int, keys ...string) int {
	if v, ok := requestsOpt(opts, keys...); ok && v != nil {
		return int(ToInt(v))
	}
	return def
}

// requestsEncodeForm 按插入顺序把数组编码为 a=1&b=2 形式（等价 PHP http_build_query）：
// 嵌套数组编码为 key[sub]=value，空数组编码为 key=。
func requestsEncodeForm(arr *value.Array) string {
	var parts []string
	var walk func(prefix string, a *value.Array)
	walk = func(prefix string, a *value.Array) {
		for _, k := range a.Keys() {
			v, _ := a.Get(k)
			v = deref(v)
			key := ToString(k)
			if prefix != "" {
				key = prefix + "[" + key + "]"
			}
			if sub, ok := v.(*value.Array); ok {
				if sub.Len() == 0 {
					parts = append(parts, url.QueryEscape(key)+"=")
					continue
				}
				walk(key, sub)
				continue
			}
			parts = append(parts, url.QueryEscape(key)+"="+url.QueryEscape(ToString(v)))
		}
	}
	walk("", arr)
	return strings.Join(parts, "&")
}

// requestsEscapeQuotes 转义 multipart Content-Disposition 里的引号与反斜杠。
func requestsEscapeQuotes(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

// requestsFormValue 把 multipart 普通字段值转为字符串（数组字段编码为 JSON）。
func requestsFormValue(v any) string {
	if arr, ok := v.(*value.Array); ok {
		if s, err := jsonEncode(arr, false, false); err == nil {
			return s
		}
	}
	return ToString(v)
}

// requestsBuildMultipart 构造 multipart/form-data 请求体。
// files 的每个键是表单字段名，值可以是：
//   - 字符串：文件路径（以 basename 作为上传文件名）
//   - 数组：["path" => 路径] 或 ["content" => 内容]，可选 "filename"、"type"（MIME 类型）
//
// form 为普通表单字段（数组，嵌套数组会以 JSON 字符串作为字段值）。
func requestsBuildMultipart(files, form *value.Array) ([]byte, string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if form != nil {
		for _, k := range form.Keys() {
			v, _ := form.Get(k)
			if err := w.WriteField(ToString(k), requestsFormValue(deref(v))); err != nil {
				return nil, "", err
			}
		}
	}
	for _, k := range files.Keys() {
		field := ToString(k)
		v, _ := files.Get(k)
		v = deref(v)
		var filename, ctype string
		var data []byte
		switch x := v.(type) {
		case string:
			b, err := os.ReadFile(x)
			if err != nil {
				return nil, "", fmt.Errorf("files[%s]: %w", field, err)
			}
			data = b
			filename = filepath.Base(x)
			ctype = mime.TypeByExtension(filepath.Ext(x))
		case *value.Array:
			path := ""
			if pv, ok := x.Get("path"); ok {
				path = ToString(deref(pv))
			}
			if cv, ok := x.Get("content"); ok {
				data = []byte(ToString(deref(cv)))
			} else if path != "" {
				b, err := os.ReadFile(path)
				if err != nil {
					return nil, "", fmt.Errorf("files[%s]: %w", field, err)
				}
				data = b
			} else {
				return nil, "", fmt.Errorf("files[%s]: needs \"path\" or \"content\"", field)
			}
			if fv, ok := x.Get("filename"); ok {
				filename = ToString(deref(fv))
			}
			if filename == "" {
				if path != "" {
					filename = filepath.Base(path)
				} else {
					filename = field
				}
			}
			if tv, ok := x.Get("type"); ok {
				ctype = ToString(deref(tv))
			}
			if ctype == "" && path != "" {
				ctype = mime.TypeByExtension(filepath.Ext(path))
			}
		default:
			return nil, "", fmt.Errorf("files[%s]: unsupported value type", field)
		}
		if ctype == "" {
			ctype = "application/octet-stream"
		}
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`,
			requestsEscapeQuotes(field), requestsEscapeQuotes(filename)))
		h.Set("Content-Type", ctype)
		part, err := w.CreatePart(h)
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(data); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}

// 传输层缓存：按 verify / proxy 复用 http.Transport（共享连接池，避免每次请求新建连接）。
var (
	requestsTransportMu sync.Mutex
	requestsTransports  = map[string]*http.Transport{}
)

// requestsTransport 返回符合 verify / proxy 设置的 http.Transport（带缓存）。
// verify=false 时跳过 TLS 证书校验；proxy 为空时使用环境变量代理。
func requestsTransport(verify bool, proxy string) (*http.Transport, error) {
	key := strconv.FormatBool(verify) + "|" + proxy
	requestsTransportMu.Lock()
	defer requestsTransportMu.Unlock()
	if t, ok := requestsTransports[key]; ok {
		return t, nil
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	if proxy != "" {
		pu, err := url.Parse(proxy)
		if err != nil || pu.Scheme == "" || pu.Host == "" {
			return nil, fmt.Errorf("invalid proxy %q", proxy)
		}
		tr.Proxy = http.ProxyURL(pu)
	}
	if !verify {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	requestsTransports[key] = tr
	return tr, nil
}

// requestsIsTimeout 判断网络错误是否为超时。
func requestsIsTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// requestsPerform 执行一次 HTTP 请求并返回 RequestsResponse 对象。
// 网络 I/O（等待响应、读取响应体）期间释放 VM 锁，协程与 HTTP 服务器可并发运行。
func (vm *VM) requestsPerform(sess *requestsSession, method, rawURL string, optsArg any) (any, error) {
	startTime := time.Now()
	var over *value.Array
	if a, ok := deref(optsArg).(*value.Array); ok {
		over = a
	}
	opts := requestsMergeOptions(sess.options, over)

	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = http.MethodGet
	}

	// ---------- 地址与查询参数 ----------
	rawURL = strings.TrimSpace(rawURL)
	if base := requestsOptStr(opts, "base_url"); base != "" && !strings.Contains(rawURL, "://") {
		rawURL = strings.TrimRight(base, "/") + "/" + strings.TrimLeft(rawURL, "/")
	}
	// 直接对原始字符串做 URL 编码拼接（不经过 url.Parse+Query()，避免重复编码）
	if params := requestsOptArray(opts, "params", "query"); params != nil && params.Len() > 0 {
		if encoded := requestsEncodeForm(params); encoded != "" {
			if strings.Contains(rawURL, "?") {
				rawURL += "&" + encoded
			} else {
				rawURL += "?" + encoded
			}
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, vm.throwNew("RequestsException", "Requests: invalid URL \""+rawURL+"\" (only http:// and https:// are supported)")
	}

	// ---------- 请求体 ----------
	var body []byte
	contentType := ""
	if files := requestsOptArray(opts, "files"); files != nil && files.Len() > 0 {
		form := requestsOptArray(opts, "data", "form")
		b, ct, e := requestsBuildMultipart(files, form)
		if e != nil {
			return nil, vm.throwNew("RequestsException", "Requests: "+e.Error())
		}
		body = b
		contentType = ct
	} else if jv, ok := requestsOpt(opts, "json"); ok && jv != nil {
		s, e := jsonEncode(jv, false, false)
		if e != nil {
			return nil, vm.throwNew("RequestsException", "Requests: json encode failed: "+e.Error())
		}
		body = []byte(s)
		contentType = "application/json"
	} else if dv, ok := requestsOpt(opts, "data", "form", "body"); ok && dv != nil {
		switch x := dv.(type) {
		case *value.Array:
			body = []byte(requestsEncodeForm(x))
			contentType = "application/x-www-form-urlencoded"
		case string:
			body = []byte(x)
		default:
			body = []byte(ToString(x))
		}
	}

	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, u.String(), bodyReader)
	if err != nil {
		return nil, vm.throwNew("RequestsException", "Requests: "+err.Error())
	}

	// ---------- 请求头 ----------
	hasAccept, hasUA := false, false
	if hdrs := requestsOptArray(opts, "headers"); hdrs != nil {
		for _, k := range hdrs.Keys() {
			name := ToString(k)
			v, _ := hdrs.Get(k)
			v = deref(v)
			lname := strings.ToLower(name)
			if lname == "host" {
				req.Host = ToString(v)
				continue
			}
			if arr, ok := v.(*value.Array); ok {
				for i := 0; i < arr.Len(); i++ {
					_, ev := arr.At(i)
					req.Header.Add(name, ToString(deref(ev)))
				}
			} else {
				req.Header.Set(name, ToString(v))
			}
			if lname == "accept" {
				hasAccept = true
			}
			if lname == "user-agent" {
				hasUA = true
			}
		}
	}
	if !hasUA {
		ua := requestsOptStr(opts, "user_agent")
		if ua == "" {
			ua = "phpc-Requests/0.1"
		}
		req.Header.Set("User-Agent", ua)
	}
	if !hasAccept {
		req.Header.Set("Accept", "*/*")
	}
	if contentType == "" {
		contentType = requestsOptStr(opts, "content_type")
	}
	if contentType != "" && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", contentType)
	}
	if ref := requestsOptStr(opts, "referer"); ref != "" && req.Header.Get("Referer") == "" {
		req.Header.Set("Referer", ref)
	}

	// ---------- Basic 认证 ----------
	if av, ok := requestsOpt(opts, "auth"); ok && av != nil {
		var user, pass string
		switch x := av.(type) {
		case *value.Array:
			if x.Len() > 0 {
				_, ev := x.At(0)
				user = ToString(deref(ev))
			}
			if x.Len() > 1 {
				_, ev := x.At(1)
				pass = ToString(deref(ev))
			}
		case string:
			parts := strings.SplitN(x, ":", 2)
			user = parts[0]
			if len(parts) > 1 {
				pass = parts[1]
			}
		default:
			user = ToString(x)
		}
		if req.Header.Get("Authorization") == "" {
			req.SetBasicAuth(user, pass)
		}
	}

	// ---------- Cookie（显式传入的；会话 Cookie 由 Jar 在发送时自动附加） ----------
	if ck := requestsOptArray(opts, "cookies"); ck != nil {
		for _, k := range ck.Keys() {
			v, _ := ck.Get(k)
			req.AddCookie(&http.Cookie{Name: ToString(k), Value: ToString(deref(v))})
		}
	}

	// ---------- 客户端配置 ----------
	verify := requestsOptBool(opts, true, "verify")
	allowRedirects := requestsOptBool(opts, true, "allow_redirects", "follow_redirects")
	maxRedirects := requestsOptInt(opts, 10, "max_redirects")
	if maxRedirects <= 0 {
		maxRedirects = 10
	}
	tr, err := requestsTransport(verify, requestsOptStr(opts, "proxy"))
	if err != nil {
		return nil, vm.throwNew("RequestsException", "Requests: "+err.Error())
	}
	timeoutSec := requestsOptFloat(opts, 30, "timeout")
	var ctx context.Context
	var cancel context.CancelFunc
	if timeoutSec > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), time.Duration(timeoutSec*float64(time.Second)))
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	defer cancel()
	req = req.WithContext(ctx)
	client := &http.Client{
		Transport: tr,
		Jar:       sess.jar,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if !allowRedirects {
				return http.ErrUseLastResponse
			}
			if len(via) >= maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			return nil
		},
	}

	// ---------- 发送（释放 VM 锁，允许其他协程/请求运行） ----------
	saved := vm.saveFrame()
	resp, err := client.Do(req)
	vm.restoreFrame(saved)
	if err != nil {
		if requestsIsTimeout(err) || ctx.Err() == context.DeadlineExceeded {
			return nil, vm.throwNew("RequestsException", fmt.Sprintf("Requests: request timed out after %gs (%s %s)", timeoutSec, method, u.String()))
		}
		return nil, vm.throwNew("RequestsException", "Requests: "+method+" "+u.String()+" failed: "+err.Error())
	}

	// ---------- 读取响应体（同样释放 VM 锁） ----------
	// 未手动设置 Accept-Encoding 时 Go 的 Transport 会自动解压 gzip（resp.Uncompressed=true）；
	// 如果用户显式设置了 Accept-Encoding 并收到 gzip 响应，这里手动解压。
	var reader io.Reader = resp.Body
	if !resp.Uncompressed && strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		if gz, gerr := gzip.NewReader(resp.Body); gerr == nil {
			reader = gz
		}
	}
	saved = vm.saveFrame()
	b, rerr := io.ReadAll(reader)
	vm.restoreFrame(saved)
	_ = resp.Body.Close()
	elapsed := time.Since(startTime).Seconds()
	if rerr != nil {
		if requestsIsTimeout(rerr) || ctx.Err() == context.DeadlineExceeded {
			return nil, vm.throwNew("RequestsException", fmt.Sprintf("Requests: request timed out after %gs (%s %s)", timeoutSec, method, u.String()))
		}
		return nil, vm.throwNew("RequestsException", "Requests: read response body failed: "+rerr.Error())
	}

	// ---------- 组装 RequestsResponse ----------
	headersArr := value.NewArray()
	for k, vs := range resp.Header {
		headersArr.Set(strings.ToLower(k), strings.Join(vs, ", "))
	}
	cookiesArr := value.NewArray()
	for _, c := range resp.Cookies() {
		cookiesArr.Set(c.Name, c.Value)
	}
	reason := resp.Status
	if i := strings.IndexByte(reason, ' '); i >= 0 {
		reason = reason[i+1:]
	}
	finalURL := u.String()
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	cls := vm.findClass("RequestsResponse")
	obj := vm.newObjectRaw(cls)
	obj.Props["status"] = &Cell{Val: int64(resp.StatusCode)}
	obj.Props["reason"] = &Cell{Val: reason}
	obj.Props["ok"] = &Cell{Val: resp.StatusCode < 400}
	obj.Props["url"] = &Cell{Val: finalURL}
	obj.Props["body"] = &Cell{Val: string(b)}
	obj.Props["text"] = &Cell{Val: string(b)}
	obj.Props["headers"] = &Cell{Val: headersArr}
	obj.Props["cookies"] = &Cell{Val: cookiesArr}
	obj.Props["elapsed"] = &Cell{Val: elapsed}
	return obj, nil
}

// registerRequestsClass 注册内置类 Requests、RequestsResponse（以及 RequestsException 在 builtins_misc.go 中注册）。
func (vm *VM) registerRequestsClass() {
	// ---------- RequestsResponse ----------
	rc := &Class{Name: "RequestsResponse", Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, Builtin: true}
	rc.Methods["json"] = &Method{Name: "json", Native: func(vm *VM, this *Object, args []any) (any, error) {
		assoc := true
		if len(args) > 0 && deref(args[0]) != nil {
			assoc = ToBool(deref(args[0]))
		}
		body := ""
		if c, ok := this.Props["body"]; ok {
			body = ToString(deref(c.Val))
		}
		dec := json.NewDecoder(strings.NewReader(body))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, vm.throwNew("RequestsException", "RequestsResponse::json(): invalid JSON body: "+err.Error())
		}
		return fromJSONValue(v, assoc, vm), nil
	}}
	rc.Methods["text"] = &Method{Name: "text", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if c, ok := this.Props["body"]; ok {
			return ToString(deref(c.Val)), nil
		}
		return "", nil
	}}
	rc.Methods["header"] = &Method{Name: "header", Native: func(vm *VM, this *Object, args []any) (any, error) {
		name := strings.ToLower(argStr(args, 0))
		if c, ok := this.Props["headers"]; ok {
			if arr, ok := deref(c.Val).(*value.Array); ok {
				if v, ok := arr.Get(name); ok {
					return v, nil
				}
			}
		}
		if len(args) > 1 {
			return deref(args[1]), nil
		}
		return nil, nil
	}}
	rc.Methods["raiseforstatus"] = &Method{Name: "raiseForStatus", Native: func(vm *VM, this *Object, args []any) (any, error) {
		status := int64(0)
		if c, ok := this.Props["status"]; ok {
			status = ToInt(deref(c.Val))
		}
		if status < 400 {
			return nil, nil
		}
		kind := "Client Error"
		if status >= 500 {
			kind = "Server Error"
		}
		reason, u := "", ""
		if c, ok := this.Props["reason"]; ok {
			reason = ToString(deref(c.Val))
		}
		if c, ok := this.Props["url"]; ok {
			u = ToString(deref(c.Val))
		}
		return nil, vm.throwNew("RequestsException", fmt.Sprintf("%d %s: %s for url: %s", status, kind, reason, u))
	}}
	rc.Methods["save"] = &Method{Name: "save", Native: func(vm *VM, this *Object, args []any) (any, error) {
		path := argStr(args, 0)
		body := ""
		if c, ok := this.Props["body"]; ok {
			body = ToString(deref(c.Val))
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			return nil, vm.throwNew("RequestsException", "RequestsResponse::save(): cannot write "+path+": "+err.Error())
		}
		return int64(len(body)), nil
	}}
	rc.Methods["getstatuscode"] = &Method{Name: "getStatusCode", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if c, ok := this.Props["status"]; ok {
			return c.Val, nil
		}
		return int64(0), nil
	}}
	rc.Methods["getbody"] = &Method{Name: "getBody", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if c, ok := this.Props["body"]; ok {
			return cloneVal(c.Val), nil
		}
		return "", nil
	}}
	rc.Methods["getheaders"] = &Method{Name: "getHeaders", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if c, ok := this.Props["headers"]; ok {
			return cloneVal(c.Val), nil
		}
		return value.NewArray(), nil
	}}
	rc.Methods["geturl"] = &Method{Name: "getUrl", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if c, ok := this.Props["url"]; ok {
			return c.Val, nil
		}
		return "", nil
	}}
	vm.classes["requestsresponse"] = rc
	vm.classOrder = append(vm.classOrder, rc)

	// ---------- Requests ----------
	c := &Class{Name: "Requests", Methods: map[string]*Method{}, StaticProps: map[string]*Cell{}, Consts: map[string]any{}, Builtin: true}

	// __construct(array $options = []) —— 创建会话；选项作为默认值合并进后续每次请求
	c.Methods["__construct"] = &Method{Name: "__construct", Native: func(vm *VM, this *Object, args []any) (any, error) {
		jar, _ := cookiejar.New(nil)
		sess := &requestsSession{jar: jar, options: value.NewArray()}
		if len(args) > 0 {
			if arr, ok := deref(args[0]).(*value.Array); ok {
				sess.options = requestsMergeOptions(nil, arr)
			}
		}
		this.Native = sess
		return nil, nil
	}}

	// 通用请求方法生成器：get/post/put/patch/delete/head/options($url, $options = [])
	makeDo := func(method, display string) *Method {
		return &Method{Name: display, Native: func(vm *VM, this *Object, args []any) (any, error) {
			if len(args) < 1 {
				return nil, vm.throwNew("ArgumentCountError", "Requests::"+display+"() expects at least 1 argument ($url)")
			}
			var opts any
			if len(args) > 1 {
				opts = args[1]
			}
			return vm.requestsPerform(vm.requestsSessionFor(this), method, ToString(deref(args[0])), opts)
		}}
	}
	for _, m := range []string{"get", "post", "put", "patch", "delete", "head", "options"} {
		c.Methods[m] = makeDo(strings.ToUpper(m), m)
	}

	// request(string $method, string $url, array $options = []): RequestsResponse
	c.Methods["request"] = &Method{Name: "request", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if len(args) < 2 {
			return nil, vm.throwNew("ArgumentCountError", "Requests::request() expects at least 2 arguments ($method, $url)")
		}
		var opts any
		if len(args) > 2 {
			opts = args[2]
		}
		return vm.requestsPerform(vm.requestsSessionFor(this), ToString(deref(args[0])), ToString(deref(args[1])), opts)
	}}

	// download(string $url, string $save_to, array $options = []): RequestsResponse
	// 发起 GET 并把响应体写入文件，返回响应对象。
	c.Methods["download"] = &Method{Name: "download", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if len(args) < 2 {
			return nil, vm.throwNew("ArgumentCountError", "Requests::download() expects at least 2 arguments ($url, $save_to)")
		}
		var opts any
		if len(args) > 2 {
			opts = args[2]
		}
		saveTo := ToString(deref(args[1]))
		res, err := vm.requestsPerform(vm.requestsSessionFor(this), "GET", ToString(deref(args[0])), opts)
		if err != nil {
			return nil, err
		}
		obj, ok := res.(*Object)
		if !ok {
			return res, nil
		}
		body := ""
		if cell, ok := obj.Props["body"]; ok {
			body = ToString(deref(cell.Val))
		}
		if werr := os.WriteFile(saveTo, []byte(body), 0644); werr != nil {
			return nil, vm.throwNew("RequestsException", "Requests::download(): cannot write "+saveTo+": "+werr.Error())
		}
		return obj, nil
	}}

	// setHeader(string $name, string $value): $this —— 设置会话默认请求头（同名不区分大小写覆盖）
	c.Methods["setheader"] = &Method{Name: "setHeader", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if this == nil {
			return nil, vm.throwNew("Error", "Requests::setHeader() must be called on an instance (new Requests(...))")
		}
		sess := vm.requestsSessionFor(this)
		name := argStr(args, 0)
		val := argStr(args, 1)
		hdrs := value.NewArray()
		if old := requestsOptArray(sess.options, "headers"); old != nil {
			for _, k := range old.Keys() {
				if strings.EqualFold(ToString(k), name) {
					continue
				}
				v, _ := old.Get(k)
				hdrs.Set(k, cloneVal(v))
			}
		}
		hdrs.Set(name, val)
		sess.options.Set("headers", hdrs)
		return this, nil
	}}

	// setOption(string $name, mixed $value): $this —— 设置会话默认选项（如 "timeout" => 10）
	c.Methods["setoption"] = &Method{Name: "setOption", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if this == nil {
			return nil, vm.throwNew("Error", "Requests::setOption() must be called on an instance (new Requests(...))")
		}
		sess := vm.requestsSessionFor(this)
		name := strings.ToLower(argStr(args, 0))
		var val any
		if len(args) > 1 {
			val = cloneArg(args[1])
		}
		sess.options.Set(name, val)
		return this, nil
	}}

	// clearCookies(): bool —— 清空会话 Cookie
	c.Methods["clearcookies"] = &Method{Name: "clearCookies", Native: func(vm *VM, this *Object, args []any) (any, error) {
		if this == nil {
			return nil, vm.throwNew("Error", "Requests::clearCookies() must be called on an instance (new Requests(...))")
		}
		sess := vm.requestsSessionFor(this)
		sess.jar, _ = cookiejar.New(nil)
		return true, nil
	}}

	vm.classes["requests"] = c
	vm.classOrder = append(vm.classOrder, c)
}
