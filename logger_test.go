package main

import (
	"bytes"
	"io"
	"log"
	"os"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingSyslogSink struct {
	msgs   []string
	closed bool
}

func (r *recordingSyslogSink) Info(m string) error {
	r.msgs = append(r.msgs, m)
	return nil
}

func (r *recordingSyslogSink) Close() error {
	r.closed = true
	return nil
}

func TestSyslogWriter_Write(t *testing.T) {
	t.Run("nil sink", func(t *testing.T) {
		sw := &SyslogWriter{writer: nil}
		testMsg := "Test log message\n"
		n, err := sw.Write([]byte(testMsg))
		require.NoError(t, err)
		assert.Equal(t, len(testMsg), n)
	})

	t.Run("strips trailing newline", func(t *testing.T) {
		sink := &recordingSyslogSink{}
		sw := &SyslogWriter{writer: sink}
		n, err := sw.Write([]byte("hello\n"))
		require.NoError(t, err)
		assert.Equal(t, 6, n)
		require.Len(t, sink.msgs, 1)
		assert.Equal(t, "hello", sink.msgs[0])
	})

	t.Run("keeps message without newline", func(t *testing.T) {
		sink := &recordingSyslogSink{}
		sw := &SyslogWriter{writer: sink}
		_, err := sw.Write([]byte("plain"))
		require.NoError(t, err)
		require.Equal(t, []string{"plain"}, sink.msgs)
	})
}

func TestSetupLogger_NoSyslog(t *testing.T) {
	var buf bytes.Buffer
	writer := setupLogger(nil)
	require.NotNil(t, writer)
	assert.Equal(t, os.Stdout, writer)

	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	log.Print("test message")
	assert.Contains(t, buf.String(), "test message")
}

func TestSetupLogger_WithSyslog(t *testing.T) {
	sink := &recordingSyslogSink{}
	writer := setupLogger(sink)
	require.NotNil(t, writer)
	_, ok := writer.(*SyslogWriter)
	assert.True(t, ok)

	log.Print("via syslog")
	require.NotEmpty(t, sink.msgs)
	assert.Contains(t, sink.msgs[len(sink.msgs)-1], "via syslog")
}

func TestConfigureEchoLogger(t *testing.T) {
	t.Run("stdout fallback", func(t *testing.T) {
		e := echo.New()
		configureEchoLogger(e, nil)
		require.NotNil(t, e.Logger)
		assert.NotNil(t, e.Logger.Output())
	})

	t.Run("syslog sink", func(t *testing.T) {
		e := echo.New()
		sink := &recordingSyslogSink{}
		configureEchoLogger(e, sink)
		require.NotNil(t, e.Logger.Output())
		_, err := io.WriteString(e.Logger.Output(), "echo-line\n")
		require.NoError(t, err)
		require.NotEmpty(t, sink.msgs)
		assert.Equal(t, "echo-line", sink.msgs[0])
	})
}

func TestGetContentType_AllTypes(t *testing.T) {
	tests := []struct {
		filename string
		expected string
	}{
		{"favicon.ico", "image/x-icon"},
		{"icon.png", "image/png"},
		{"manifest.webmanifest", "application/manifest+json"},
		{"robots.txt", "text/plain; charset=utf-8"},
		{"sitemap.xml", "application/xml; charset=utf-8"},
		{"unknown.file", "application/octet-stream"},
	}

	for _, tt := range tests {
		t.Run(tt.filename, func(t *testing.T) {
			result := getContentType(tt.filename)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestApplicationLogging(t *testing.T) {
	// Capture log output
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(log.Writer())

	// Create minimal config for testing
	config := &Config{
		ListenPortHTTP:  8080,
		ListenPortHTTPS: 0, // Disable HTTPS for testing
	}

	// Test configuration logging
	logConfigSettings(config)

	output := buf.String()
	assert.Contains(t, output, "HTTP port: 8080")
	assert.Contains(t, output, "HTTPS port: 0")
}

func TestVersionVariable(t *testing.T) {
	assert.NotEmpty(t, versionString())
	assert.Equal(t, "X-IPThing-Version", versionHeader)
}
