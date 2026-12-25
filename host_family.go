package main

import (
	"fmt"
	"strings"
)

// requestHostName lowercases Host and strips a trailing :port.
// Bracketed IPv6 literals are left unchanged (not used for Host).
func requestHostName(host string) string {
	h := strings.ToLower(host)
	if strings.HasPrefix(h, "[") {
		return h
	}
	name, _, ok := strings.Cut(h, ":")
	if ok {
		return name
	}
	return h
}

// familyHostHint returns "ipv4" or "ipv6" when the request Host is a
// dedicated dual-stack name (ipv4.* / ipv6.*), otherwise "".
func familyHostHint(host string) string {
	h := requestHostName(host)
	switch {
	case strings.HasPrefix(h, "ipv4."):
		return "ipv4"
	case strings.HasPrefix(h, "ipv6."):
		return "ipv6"
	default:
		return ""
	}
}

// isIPOnlyHost reports whether Host is the plaintext-IP name (ip.*).
func isIPOnlyHost(host string) bool {
	label, rest, ok := strings.Cut(requestHostName(host), ".")
	return ok && label == "ip" && rest != ""
}

// locMapURL builds an OpenStreetMap deep link from an ipinfo "lat,lon" string.
func locMapURL(loc string) string {
	parts := strings.Split(loc, ",")
	if len(parts) != 2 {
		return ""
	}
	lat := strings.TrimSpace(parts[0])
	lon := strings.TrimSpace(parts[1])
	if lat == "" || lon == "" {
		return ""
	}
	return fmt.Sprintf("https://www.openstreetmap.org/?mlat=%s&mlon=%s#map=10/%s/%s", lat, lon, lat, lon)
}
