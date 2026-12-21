package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFormatRequestLogIncludesPeerPathAndStatus(t *testing.T) {
	got := formatRequestLog("203.0.113.10", "GET", "/.git/config", 404, 39*time.Microsecond)
	assert.Equal(t, "REQUEST: remote_addr=203.0.113.10 method=GET path=/.git/config status=404 latency=39µs", got)
}

func TestFormatRequestLogSanitizesControlCharacters(t *testing.T) {
	got := formatRequestLog("203.0.113.10", "GET", "/x\ninject", 200, time.Millisecond)
	assert.NotContains(t, got, "\n")
	assert.NotContains(t, got, "\r")
	assert.Contains(t, got, "path=/xinject")
}

func TestFormatRequestErrorLogIncludesPeerAndPath(t *testing.T) {
	got := formatRequestErrorLog("2001:db8::1", "POST", "/xmlrpc.php", errors.New("code=404, message=Not Found"))
	assert.Equal(t, "REQUEST_ERROR: remote_addr=2001:db8::1 method=POST path=/xmlrpc.php error=code=404, message=Not Found", got)
}

func TestRequestLoggerUsesTCPPeerAndOmitsQueryAndUserAgent(t *testing.T) {
	tmpl, err := NewEmbeddedRenderer()
	require.NoError(t, err)

	app := &Application{
		handler:  NewHandler(NewRequestProcessor(&NoOpDB{}, false, nil)),
		template: tmpl,
	}
	e := app.setupServer()

	var buf bytes.Buffer
	e.Logger.SetOutput(&buf)

	req := httptest.NewRequest(http.MethodGet, "/.git/config?raw=1&token=secret", nil)
	req.RemoteAddr = "203.0.113.10:54321"
	req.Header.Set("User-Agent", "scanner/1.0")
	req.Header.Set("X-Forwarded-For", "198.51.100.2")
	req.Header.Set("X-Real-IP", "198.51.100.3")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	var messages []string
	for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		var entry struct {
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		messages = append(messages, entry.Message)
	}
	logged := strings.Join(messages, "\n")
	assert.Contains(t, logged, "REQUEST: remote_addr=203.0.113.10 method=GET path=/.git/config status=404")
	assert.Contains(t, logged, "REQUEST_ERROR: remote_addr=203.0.113.10 method=GET path=/.git/config")
	assert.NotContains(t, logged, "raw=1")
	assert.NotContains(t, logged, "token=secret")
	assert.NotContains(t, logged, "scanner/1.0")
	assert.NotContains(t, logged, "query=")
	assert.NotContains(t, logged, "user_agent=")
	assert.NotContains(t, logged, "198.51.100.2")
	assert.NotContains(t, logged, "198.51.100.3")
	assert.Equal(t, 1, strings.Count(logged, "REQUEST: "))
}
