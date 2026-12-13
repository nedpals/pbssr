package fetch

import (
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

func sameOrigin(a, b url.URL) bool {
	return a.Scheme == b.Scheme && a.Host == b.Host
}

func normalizeAuthority(u *url.URL) error {
	u.Scheme = strings.ToLower(u.Scheme)
	if (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" || u.User != nil {
		return errors.New("expected an HTTP(S) URL without user information")
	}

	hostname, port := u.Hostname(), u.Port()
	authority := hostname
	host := strings.ToLower(hostname)
	if addr, err := netip.ParseAddr(hostname); err == nil && addr.Zone() == "" {
		host = addr.String()
		if addr.Is6() {
			authority = "[" + hostname + "]"
			host = "[" + host + "]"
		}
	} else if !validDNSName(hostname) {
		return errors.New("invalid hostname")
	}

	// Check the original authority too, including for URLs constructed in Go.
	if port != "" {
		authority += ":" + port
	}
	if u.Host != authority {
		return errors.New("invalid authority")
	}
	u.Host = host
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return errors.New("invalid port")
		}
		if !(n == 80 && u.Scheme == "http") && !(n == 443 && u.Scheme == "https") {
			u.Host += ":" + strconv.FormatUint(n, 10)
		}
	}
	return nil
}

func validDNSName(host string) bool {
	name := strings.TrimSuffix(host, ".")
	if len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func normalizeFetchURL(u *url.URL) error {
	if err := normalizeAuthority(u); err != nil {
		return err
	}
	if u.Path == "" {
		u.Path = "/"
	}
	// Go URL.Path and RequestURI must agree on segment boundaries before a
	// route policy examines the request and the router dispatches it.
	escaped := u.EscapedPath()
	if !strings.HasPrefix(escaped, "/") || strings.Contains(escaped, "//") {
		return errors.New("invalid request path")
	}
	for _, segment := range strings.Split(escaped, "/") {
		part, err := url.PathUnescape(segment)
		if err != nil || part == "." || part == ".." || strings.ContainsAny(part, "/\\") ||
			strings.ContainsFunc(part, func(c rune) bool { return c < ' ' || c == 0x7f }) {
			return errors.New("ambiguous request path")
		}
	}
	if strings.ContainsFunc(u.RawQuery, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
		return errors.New("invalid request query")
	}
	u.Fragment, u.RawFragment = "", ""
	return nil
}
