package chat

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type redisCacheClient struct {
	addr     string
	password string
	db       int
	timeout  time.Duration
}

func newRedisCacheClient(addr string, redisURL string) *redisCacheClient {
	client := &redisCacheClient{timeout: 1500 * time.Millisecond}
	if parsed := parseRedisURL(redisURL); parsed != nil {
		client.addr = parsed.addr
		client.password = parsed.password
		client.db = parsed.db
	}
	if strings.TrimSpace(addr) != "" {
		client.addr = normalizeRedisAddr(addr)
	}
	if strings.TrimSpace(client.addr) == "" {
		return nil
	}
	return client
}

type parsedRedisURL struct {
	addr     string
	password string
	db       int
}

func parseRedisURL(raw string) *parsedRedisURL {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return &parsedRedisURL{addr: normalizeRedisAddr(raw)}
	}
	out := &parsedRedisURL{addr: normalizeRedisAddr(u.Host)}
	if u.User != nil {
		if password, ok := u.User.Password(); ok {
			out.password = password
		}
	}
	if path := strings.Trim(strings.TrimSpace(u.Path), "/"); path != "" {
		if db, err := strconv.Atoi(path); err == nil && db >= 0 {
			out.db = db
		}
	}
	return out
}

func normalizeRedisAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	if strings.Contains(addr, "://") {
		if parsed := parseRedisURL(addr); parsed != nil {
			return parsed.addr
		}
	}
	if strings.Contains(addr, "/") {
		addr = strings.TrimPrefix(strings.Split(addr, "/")[0], "/")
	}
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return addr
	}
	return addr + ":6379"
}

func (c *redisCacheClient) get(ctx context.Context, key string) (string, error) {
	value, err := c.do(ctx, "GET", key)
	if err != nil || value == nil {
		return "", err
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("redis GET returned %T", value)
	}
	return text, nil
}

func (c *redisCacheClient) do(ctx context.Context, args ...string) (any, error) {
	if c == nil || strings.TrimSpace(c.addr) == "" {
		return nil, fmt.Errorf("redis address is empty")
	}
	dialer := net.Dialer{Timeout: c.timeout}
	conn, err := dialer.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	deadline := time.Now().Add(c.timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)
	reader := bufio.NewReader(conn)
	if c.password != "" {
		if err := writeRESPCommand(conn, "AUTH", c.password); err != nil {
			return nil, err
		}
		if _, err := readRESP(reader); err != nil {
			return nil, err
		}
	}
	if c.db > 0 {
		if err := writeRESPCommand(conn, "SELECT", strconv.Itoa(c.db)); err != nil {
			return nil, err
		}
		if _, err := readRESP(reader); err != nil {
			return nil, err
		}
	}
	if err := writeRESPCommand(conn, args...); err != nil {
		return nil, err
	}
	return readRESP(reader)
}

func writeRESPCommand(w io.Writer, args ...string) error {
	if _, err := fmt.Fprintf(w, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, arg := range args {
		if _, err := fmt.Fprintf(w, "$%d\r\n%s\r\n", len(arg), arg); err != nil {
			return err
		}
	}
	return nil
}

func readRESP(r *bufio.Reader) (any, error) {
	prefix, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	switch prefix {
	case '+':
		line, err := readRESPLine(r)
		return line, err
	case '-':
		line, _ := readRESPLine(r)
		return nil, errors.New(line)
	case ':':
		line, err := readRESPLine(r)
		if err != nil {
			return nil, err
		}
		return strconv.ParseInt(line, 10, 64)
	case '$':
		line, err := readRESPLine(r)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(line)
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return string(buf[:n]), nil
	case '*':
		line, err := readRESPLine(r)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(line)
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, nil
		}
		out := make([]any, 0, n)
		for i := 0; i < n; i++ {
			item, err := readRESP(r)
			if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unexpected redis response prefix %q", prefix)
	}
}

func readRESPLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
}
