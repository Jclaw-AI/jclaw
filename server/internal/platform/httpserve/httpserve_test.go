package httpserve

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestServeLetsInFlightRequestFinish(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, "done")
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, "test", listener, NewServer("", handler), 5*time.Second) }()

	got := make(chan string, 1)
	go func() {
		resp, err := http.Get("http://" + listener.Addr().String())
		if err != nil {
			got <- "error: " + err.Error()
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		got <- string(body)
	}()
	<-started
	cancel()
	if body := <-got; body != "done" {
		t.Fatalf("在途请求被切断: %q", body)
	}
	if err := <-served; err != nil {
		t.Fatalf("平滑关停应返回 nil: %v", err)
	}
}

func TestServeCancelsLongLivedRequestsAfterDrain(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, "test", listener, NewServer("", handler), 10*time.Second) }()

	resp, err := http.Get("http://" + listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	<-started
	begin := time.Now()
	cancel()
	if err := <-served; err != nil {
		t.Fatalf("长连接在 drain 后应被取消并平滑关停: %v", err)
	}
	if took := time.Since(begin); took > LongLivedDrain+2*time.Second {
		t.Fatalf("关停耗时 %s,长连接拖住了关停", took)
	}
}

func TestNewServerSetsHeaderTimeout(t *testing.T) {
	server := NewServer(":0", http.NotFoundHandler())
	if server.ReadHeaderTimeout <= 0 || server.IdleTimeout <= 0 {
		t.Fatalf("超时必须设置: %+v", server)
	}
	if server.ReadTimeout != 0 || server.WriteTimeout != 0 {
		t.Fatal("不能设整体读写超时,会误杀 SSE / 大文件 / LLM 长回复")
	}
	if ShutdownGrace >= 20*time.Second {
		t.Fatal("关停宽限必须小于 compose stop_grace_period(20s)")
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	slow := NewServer("", http.NotFoundHandler())
	slow.ReadHeaderTimeout = 200 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = Serve(ctx, "test", listener, slow, time.Second) }()

	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n"))
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 512)
	for {
		if _, err := conn.Read(buf); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("服务端没有在 ReadHeaderTimeout 后断开慢速连接")
			}
			return
		}
	}
}
