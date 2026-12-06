package auth

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// OriginSpec is a parsed and canonicalized HTTP/HTTPS origin.
type OriginSpec struct {
	Scheme        string // "http" | "https"
	Hostname      string // lowercase hostname without IPv6 brackets
	Port          string // explicit port, or "" when omitted/default
	EffectivePort string // always populated ("80", "443", or explicit port)
	IsDefaultPort bool
	IsHTTPS       bool
	Origin        string // canonical RFC 6454 origin (e.g. "https://as.test", "http://127.0.0.1:4810")
	Authority     string // canonical Host authority (e.g. "as.test", "127.0.0.1:4810")
}

// ParseOriginURL parses an HTTP/HTTPS base URL into a canonical OriginSpec.
func ParseOriginURL(raw string) (*OriginSpec, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("origin URL is empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid origin URL %q: %w", raw, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("origin URL %q must use http or https scheme", raw)
	}
	if u.User != nil {
		return nil, fmt.Errorf("origin URL %q must not contain userinfo", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("origin URL %q must not contain query or fragment", raw)
	}
	if u.Path != "" && u.Path != "/" {
		return nil, fmt.Errorf("origin URL %q must not contain a path", raw)
	}
	hostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if hostname == "" {
		return nil, fmt.Errorf("origin URL %q is missing a host", raw)
	}
	port := u.Port()
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("origin URL %q has invalid port %q", raw, port)
		}
	}
	defaultPort := "80"
	isHTTPS := false
	if scheme == "https" {
		defaultPort = "443"
		isHTTPS = true
	}
	effectivePort := port
	if effectivePort == "" {
		effectivePort = defaultPort
	}
	isDefault := effectivePort == defaultPort
	canonicalHost := hostname
	if strings.Contains(hostname, ":") {
		canonicalHost = "[" + hostname + "]"
	}
	authority := canonicalHost
	explicitPort := ""
	if !isDefault {
		authority = net.JoinHostPort(hostname, effectivePort)
		explicitPort = effectivePort
	}
	return &OriginSpec{
		Scheme:        scheme,
		Hostname:      hostname,
		Port:          explicitPort,
		EffectivePort: effectivePort,
		IsDefaultPort: isDefault,
		IsHTTPS:       isHTTPS,
		Origin:        scheme + "://" + authority,
		Authority:     authority,
	}, nil
}

// MatchesAuthority returns true if an incoming HTTP Host header matches spec.
func (s *OriginSpec) MatchesAuthority(hostHeader string) bool {
	if s == nil || hostHeader == "" {
		return false
	}
	if strings.ContainsAny(hostHeader, " \t\r\n/@\\") {
		return false
	}
	reqHost, reqPort, ok := splitHostHeader(hostHeader)
	if !ok {
		return false
	}
	if !strings.EqualFold(reqHost, s.Hostname) {
		return false
	}
	if s.IsDefaultPort {
		return reqPort == "" || reqPort == s.EffectivePort
	}
	return reqPort == s.EffectivePort
}

func splitHostHeader(hostHeader string) (host, port string, ok bool) {
	if strings.HasPrefix(hostHeader, "[") {
		if strings.HasSuffix(hostHeader, "]") {
			inner := hostHeader[1 : len(hostHeader)-1]
			if inner == "" || strings.ContainsAny(inner, "[]") {
				return "", "", false
			}
			return inner, "", true
		}
		h, p, err := net.SplitHostPort(hostHeader)
		if err != nil || h == "" || p == "" {
			return "", "", false
		}
		return h, p, true
	}
	if strings.Contains(hostHeader, ":") {
		h, p, err := net.SplitHostPort(hostHeader)
		if err != nil || h == "" || p == "" {
			return "", "", false
		}
		return h, p, true
	}
	return hostHeader, "", true
}

// OriginsEqual reports whether two OriginSpecs have the exact same canonical origin.
func OriginsEqual(a, b *OriginSpec) bool {
	if a == nil || b == nil {
		return false
	}
	return a.Origin == b.Origin
}

// SameHostDifferentPort reports whether two OriginSpecs share a hostname while
// differing in port (or scheme).
func SameHostDifferentPort(a, b *OriginSpec) bool {
	if a == nil || b == nil {
		return false
	}
	return a.Hostname == b.Hostname && a.Origin != b.Origin
}
