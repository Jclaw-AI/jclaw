package server

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const AppRegisterPortsEnv = "JCLAW_CORE_APP_REGISTER_PORTS"

const DefaultAppRegisterPorts = "3400-3499"

type PortAllowlist struct {
	ranges [][2]int
}

func ParsePortAllowlist(spec string) (PortAllowlist, error) {
	var out PortAllowlist
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		low, high, isRange := strings.Cut(part, "-")
		if !isRange {
			high = low
		}
		lo, err := parsePort(low)
		if err != nil {
			return PortAllowlist{}, fmt.Errorf("port allowlist %q: %w", part, err)
		}
		hi, err := parsePort(high)
		if err != nil {
			return PortAllowlist{}, fmt.Errorf("port allowlist %q: %w", part, err)
		}
		if lo > hi {
			return PortAllowlist{}, fmt.Errorf("port allowlist %q: range is reversed", part)
		}
		out.ranges = append(out.ranges, [2]int{lo, hi})
	}
	if len(out.ranges) == 0 {
		return PortAllowlist{}, errors.New("port allowlist is empty")
	}
	return out, nil
}

func MustParsePortAllowlist(spec string) PortAllowlist {
	allowlist, err := ParsePortAllowlist(spec)
	if err != nil {
		panic(err)
	}
	return allowlist
}

func parsePort(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != raw {
		return 0, fmt.Errorf("invalid port %q", raw)
	}
	return port, nil
}

func (p PortAllowlist) Allows(port int) bool {
	for _, r := range p.ranges {
		if port >= r[0] && port <= r[1] {
			return true
		}
	}
	return false
}

func WithAppRegisterPorts(allowlist PortAllowlist) Option {
	return func(s *Server) {
		if len(allowlist.ranges) > 0 {
			s.appRegisterPorts = allowlist
		}
	}
}

var errAppBaseURLNotAllowed = errors.New("base_url not allowed")

func validateAPIRegisterBaseURL(raw string, ports PortAllowlist) error {
	text := strings.TrimSpace(raw)
	parsed, err := url.Parse(text)
	if err != nil {
		return fmt.Errorf("%w: %v", errAppBaseURLNotAllowed, err)
	}
	reject := func(reason string) error {
		return fmt.Errorf("%w: %s; only http://127.0.0.1:<port> or http://[::1]:<port> with an allowlisted port", errAppBaseURLNotAllowed, reason)
	}
	if parsed.Scheme != "http" {
		return reject("scheme must be http")
	}
	if parsed.Opaque != "" || parsed.User != nil {
		return reject("userinfo is not allowed")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return reject("path is not allowed")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return reject("query or fragment is not allowed")
	}
	portText := parsed.Port()
	if portText == "" {
		return reject("explicit port is required")
	}
	if parsed.Host != "127.0.0.1:"+portText && parsed.Host != "[::1]:"+portText {
		return reject("host must be 127.0.0.1 or [::1]")
	}
	port, err := parsePort(portText)
	if err != nil {
		return reject(err.Error())
	}
	if !ports.Allows(port) {
		return reject(fmt.Sprintf("port %d is not in %s", port, AppRegisterPortsEnv))
	}
	return nil
}
