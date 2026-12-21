package main

import (
	"fmt"
	"strings"
	"time"
)

// sanitizeLogField strips control characters and caps length so a client cannot
// inject extra log lines or flood operational logs.
func sanitizeLogField(s string) string {
	s = truncateForLog(s, maxLoggedPathLen)
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func formatRequestLog(remoteAddr, method, path string, status int, latency time.Duration) string {
	return fmt.Sprintf(
		"REQUEST: remote_addr=%s method=%s path=%s status=%d latency=%s",
		sanitizeLogField(remoteAddr),
		sanitizeLogField(method),
		sanitizeLogField(path),
		status,
		latency,
	)
}

func formatRequestErrorLog(remoteAddr, method, path string, err error) string {
	return fmt.Sprintf(
		"REQUEST_ERROR: remote_addr=%s method=%s path=%s error=%v",
		sanitizeLogField(remoteAddr),
		sanitizeLogField(method),
		sanitizeLogField(path),
		err,
	)
}
