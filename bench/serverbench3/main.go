// Command bench_gohttp 是 HTTP 服务器的 Go 原生基线（net/http，纯 Go 无 PHP 层），
// 用于估计 phpc serve 的 VM 层开销占比。
package main

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		if name == "" {
			name = "world"
		}
		io.WriteString(w, "hello "+name)
	})
	srv := &http.Server{Addr: "127.0.0.1:18099", Handler: mux}
	go srv.ListenAndServe()
	time.Sleep(200 * time.Millisecond)
	defer srv.Close()

	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 16, MaxConnsPerHost: 16}}
	conc, per := 16, 1000
	var mu sync.Mutex
	var lats []time.Duration
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < conc; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < per; j++ {
				t0 := time.Now()
				resp, err := client.Get("http://127.0.0.1:18099/hello?name=bench")
				if err == nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
				mu.Lock()
				lats = append(lats, time.Since(t0))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	el := time.Since(start)
	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	ms := func(i int) string { return fmt.Sprintf("%.2f", float64(lats[i].Microseconds())/1000) }
	n := len(lats)
	fmt.Printf("%-18s %8d req  %8.0f req/s  total %6.0fms  p50=%sms p90=%sms p99=%sms max=%sms\n",
		"Go net/http (raw)", n, float64(n)/el.Seconds(), float64(el.Milliseconds()),
		ms(n*50/100), ms(n*90/100), ms(n*99/100), ms(n-1))
}
