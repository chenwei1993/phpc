package vm

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"time"

	"phpc/value"
)

// httpGet 使用 Go 标准库发起 HTTP GET 请求，返回响应体字符串。
// 成功时会把响应头写入 PHP 风格的 $http_response_header 全局变量（与 PHP 行为一致）。
// 默认超时 15 秒；自动处理 gzip 压缩响应。
func (vm *VM) httpGet(url string) (string, error) {
	// 15 秒超时，避免请求挂死
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	// 伪装浏览器 UA，避免部分站点直接拒绝
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	req.Header.Set("Accept-Encoding", "gzip")

	// 使用带 CookieJar 的客户端：某些站点（如百度）要求保留跳转过程中的 Cookie
	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar:     jar,
		Timeout: 15 * time.Second,
		// 最多跟随 10 次重定向
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			return nil
		},
	}
	// 为每个重定向后的请求也设置浏览器头（http.Client 会复制原始请求的 Header，无需额外处理）
	// HTTP 请求是阻塞操作：释放 VM 锁让其他协程运行
	saved := vm.saveFrame()
	resp, err := client.Do(req)
	vm.restoreFrame(saved)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	// 组装 $http_response_header（PHP 格式："HTTP/1.1 200 OK" 加上各个头）
	headers := value.NewArray()
	headers.Append(fmt.Sprintf("HTTP/%d.%d %s", resp.ProtoMajor, resp.ProtoMinor, resp.Status))
	for k, vs := range resp.Header {
		for _, v := range vs {
			headers.Append(k + ": " + v)
		}
	}
	vm.globals["http_response_header"] = &Cell{Val: headers}
	// PHP 中 $http_response_header 是调用 file_get_contents 作用域内的局部变量。
	// 如果当前帧已经为它分配了槽位（编译期把该名字视为普通变量），直接写入；
	// 否则动态分配一个槽位并记录到 nameSlots（供 $$var 等动态访问）。
	if vm.curFrame != nil {
		vm.ensureNameSlots(vm.curFrame)
		if slot, ok := vm.curFrame.nameSlots["http_response_header"]; ok {
			vm.curFrame.slots[slot].Val = headers
		} else {
			slot := int32(len(vm.curFrame.slots))
			vm.curFrame.slots = append(vm.curFrame.slots, &Cell{Val: headers})
			vm.curFrame.nameSlots["http_response_header"] = slot
			// 同步到槽位名表，保证后续按名字查找能找到
			if int(slot) < len(vm.curFrame.fn.SlotNames) {
				vm.curFrame.fn.SlotNames[slot] = "http_response_header"
			}
		}
	}

	// 非 2xx 状态码：PHP 的 file_get_contents 默认返回 false（除非 ignore_errors 上下文）
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %s", resp.Status)
	}

	var reader io.Reader = resp.Body
	// 处理 gzip 压缩
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			return "", err
		}
		defer gz.Close()
		reader = gz
	}
	saved = vm.saveFrame()
	b, err := io.ReadAll(reader)
	vm.restoreFrame(saved)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
