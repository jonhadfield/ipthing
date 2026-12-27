package main

import (
	"crypto/tls"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleRoot_BrowserResponse(t *testing.T) {
	// Setup
	e := echo.New()
	e.IPExtractor = echo.ExtractIPDirect()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.10:12345"
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	// Create handler with embedded renderer
	renderer, err := NewEmbeddedRenderer()
	require.NoError(t, err)
	e.Renderer = renderer

	db := &NoOpDB{}
	rp := NewRequestProcessor(db, false, e.Logger)
	handler := NewHandler(rp)

	// Execute
	err = handler.HandleRoot(c)

	// Assert
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "<html lang=\"en\">")
	assert.Contains(t, body, "What is my IP address?")
	assert.Contains(t, body, `name="description"`)
	assert.Contains(t, body, `rel="canonical"`)
	assert.Contains(t, body, "curl https://ipthing.net")
	assert.Contains(t, body, `content="https://ipthing.net/og-image.png"`)
	assert.Contains(t, body, `name="twitter:image"`)
	assert.Contains(t, body, `name="twitter:title"`)
	assert.Contains(t, body, `name="twitter:description"`)
	assert.Contains(t, body, `property="og:locale"`)
	assert.Contains(t, body, `"@type": "Organization"`)
	assert.Contains(t, body, `"@type": "WebSite"`)
	assert.Contains(t, body, "<main>")
	assert.Contains(t, body, `aria-label="Site"`)
	assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
	assert.Contains(t, body, "https://stats.ipthing.net/")
	assert.Contains(t, body, "https://ip.ipthing.net/")
	assert.Contains(t, body, "https://ipv4.ipthing.net/")
	assert.Contains(t, body, "https://ipv6.ipthing.net/")
	assert.Contains(t, body, "https://github.com/jonhadfield/ipthing")
	assert.NotContains(t, body, `"@type": "FAQPage"`)
	assert.Contains(t, body, `data-nosnippet`)
	assert.Contains(t, body, "Does IPThing trust X-Forwarded-For?")
	assert.Contains(t, body, "never used as the client IP")
	assert.Contains(t, body, "TCP or QUIC peer")
	assert.Contains(t, body, ">Network</td>")
	assert.Contains(t, body, ">Request</td>")
	assert.Contains(t, body, "curl https://ipthing.net/ip")
	assert.Contains(t, body, "curl https://ip.ipthing.net")
	assert.NotContains(t, body, ">X-Forwarded-For</td>")
	ldStart := strings.Index(body, `<script type="application/ld+json">`)
	require.Greater(t, ldStart, -1)
	ld := body[ldStart+len(`<script type="application/ld+json">`):]
	ldEnd := strings.Index(ld, "</script>")
	require.Greater(t, ldEnd, -1)
	ldJSON := ld[:ldEnd]
	assert.True(t, json.Valid([]byte(ldJSON)), "homepage JSON-LD must be valid JSON")
	assert.NotContains(t, ldJSON, "Does IPThing trust X-Forwarded-For?")
	assert.Contains(t, ldJSON, `"@type": "WebApplication"`)
}

func TestHandleRoot_BrowserEscapesXSSInUserAgent(t *testing.T) {
	e := echo.New()
	e.IPExtractor = echo.ExtractIPDirect()
	renderer, err := NewEmbeddedRenderer()
	require.NoError(t, err)
	e.Renderer = renderer

	payload := `<script>alert(1)</script>`
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.10:12345"
	req.Header.Set("User-Agent", "Mozilla/5.0 "+payload)
	req.Header.Set("Referer", "https://evil.example/"+payload)
	req.Header.Set("X-Forwarded-For", payload)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	handler := NewHandler(NewRequestProcessor(&NoOpDB{}, false, e.Logger))
	require.NoError(t, handler.HandleRoot(c))

	body := rec.Body.String()
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, body, "<script>alert(1)</script>")
	assert.Contains(t, body, "&lt;script&gt;alert(1)&lt;/script&gt;")
}

func TestSecurityHeadersMiddleware(t *testing.T) {
	e := echo.New()
	e.Use(securityHeadersMiddleware())
	e.GET("/", func(c echo.Context) error {
		return c.String(http.StatusOK, "ok")
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	csp := rec.Header().Get("Content-Security-Policy")
	assert.Contains(t, csp, "default-src 'none'")
	assert.Contains(t, csp, "style-src 'unsafe-inline'")
	assert.Contains(t, csp, "img-src 'self'")
	assert.Contains(t, csp, "manifest-src 'self'")
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "no-referrer", rec.Header().Get("Referrer-Policy"))
}

func TestPrivacyPage(t *testing.T) {
	renderer, err := NewEmbeddedRenderer()
	require.NoError(t, err)

	app := &Application{
		handler:  NewHandler(NewRequestProcessor(&NoOpDB{}, false, nil)),
		template: renderer,
	}
	e := app.setupServer()

	req := httptest.NewRequest(http.MethodGet, "/privacy", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "Request bodies are not stored")
	assert.Contains(t, body, "[redacted]")
	assert.Contains(t, body, "retained indefinitely")
	assert.Contains(t, body, "stats.ipthing.net")
	assert.Contains(t, body, "jonhadfield/ipthing-analysis")
	assert.Contains(t, body, `rel="canonical"`)
	assert.Contains(t, body, "https://ipthing.net/privacy")
	assert.Contains(t, body, `name="viewport"`)
	assert.Contains(t, body, `content="https://ipthing.net/og-image.png"`)
	assert.Contains(t, body, `name="twitter:image"`)
	assert.Contains(t, body, `name="twitter:title"`)
	assert.Contains(t, body, `name="twitter:description"`)
	assert.Contains(t, body, `"@type": "BreadcrumbList"`)
	assert.Contains(t, body, `property="og:title"`)
	assert.Contains(t, body, "https://ip.ipthing.net/")
	assert.Equal(t, "public, max-age=600", rec.Header().Get("Cache-Control"))

	headReq := httptest.NewRequest(http.MethodHead, "/privacy", nil)
	headRec := httptest.NewRecorder()
	e.ServeHTTP(headRec, headReq)
	assert.Equal(t, http.StatusOK, headRec.Code)
	assert.Empty(t, headRec.Body.String())
	assert.Contains(t, headRec.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, "0", headRec.Header().Get("Content-Length"))
}

func TestDocsPages(t *testing.T) {
	renderer, err := NewEmbeddedRenderer()
	require.NoError(t, err)

	app := &Application{
		handler:  NewHandler(NewRequestProcessor(&NoOpDB{}, false, nil)),
		template: renderer,
	}
	e := app.setupServer()

	pages := []struct {
		path        string
		canonical   string
		mustContain string
	}{
		{"/curl", "https://ipthing.net/curl", "curl https://ipthing.net"},
		{"/ipv6", "https://ipthing.net/ipv6", "curl -6"},
		{"/headers", "https://ipthing.net/headers", "X-Forwarded-For"},
		{"/tls", "https://ipthing.net/tls", "JA4"},
	}
	for _, page := range pages {
		t.Run(page.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, page.path, nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusOK, rec.Code)
			body := rec.Body.String()
			assert.Contains(t, body, `rel="canonical"`)
			assert.Contains(t, body, page.canonical)
			assert.Contains(t, body, page.mustContain)
			assert.Contains(t, body, `name="twitter:image"`)
			assert.Contains(t, body, `name="twitter:title"`)
			assert.Contains(t, body, `name="twitter:description"`)
			assert.Contains(t, body, `"@type": "BreadcrumbList"`)
			assert.NotContains(t, body, `"@type": "FAQPage"`)
			assert.Contains(t, body, "<main>")
			assert.Contains(t, body, "https://stats.ipthing.net/")
			assert.Contains(t, body, "https://ip.ipthing.net/")
			assert.Contains(t, body, "https://ipv4.ipthing.net/")
			assert.Contains(t, body, "https://ipv6.ipthing.net/")
			assert.Equal(t, "public, max-age=600", rec.Header().Get("Cache-Control"))
		})
		t.Run(page.path+" HEAD", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodHead, page.path, nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Empty(t, rec.Body.String())
			assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
			assert.Equal(t, "0", rec.Header().Get("Content-Length"))
		})
	}
}

func TestNotFoundPathIsRecorded(t *testing.T) {
	renderer, err := NewEmbeddedRenderer()
	require.NoError(t, err)

	db := &recordingDB{}
	app := &Application{
		handler:  NewHandler(NewRequestProcessor(db, true, nil)),
		template: renderer,
	}
	e := app.setupServer()

	req := httptest.NewRequest(http.MethodGet, "/.env", nil)
	req.RemoteAddr = "203.0.113.77:9"
	req.Header.Set("User-Agent", "scanner/1.0")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)

	require.Eventually(t, func() bool {
		return db.getSaved() != nil
	}, time.Second, 10*time.Millisecond)

	saved := db.getSaved()
	assert.Equal(t, "/.env", saved.Path)
	assert.Equal(t, http.StatusNotFound, saved.StatusCode)
	assert.Equal(t, "error", saved.ResponseFormat)
	assert.Equal(t, "203.0.113.77", saved.IP)
}

func TestTruncateForLog(t *testing.T) {
	assert.Equal(t, "short", truncateForLog("short", 10))
	assert.Equal(t, "abcdefghij", truncateForLog("abcdefghijklmnopqrstuvwxyz", 10))
	assert.Equal(t, "abc", truncateForLog("abc", 0))
}

func TestSEOStaticRoutes(t *testing.T) {
	renderer, err := NewEmbeddedRenderer()
	require.NoError(t, err)

	app := &Application{
		handler:  NewHandler(NewRequestProcessor(&NoOpDB{}, false, nil)),
		template: renderer,
	}
	e := app.setupServer()

	t.Run("robots.txt", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Header().Get("Content-Type"), "text/plain")
		body := rec.Body.String()
		assert.Contains(t, body, "User-agent: *")
		assert.Contains(t, body, "Sitemap: https://ipthing.net/sitemap.xml")
		assertAssetHEAD(t, e, "/robots.txt", rec)
	})

	t.Run("sitemap.xml", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Header().Get("Content-Type"), "application/xml")

		var doc struct {
			URLs []struct {
				Loc string `xml:"loc"`
			} `xml:"url"`
		}
		require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &doc))

		got := make([]string, 0, len(doc.URLs))
		for _, u := range doc.URLs {
			got = append(got, u.Loc)
		}
		want := []string{
			"https://ipthing.net/",
			"https://ipthing.net/curl",
			"https://ipthing.net/ipv6",
			"https://ipthing.net/headers",
			"https://ipthing.net/tls",
			"https://ipthing.net/privacy",
		}
		assert.Equal(t, want, got, "sitemap locs must match indexable HTML routes")

		for _, loc := range got {
			path := strings.TrimPrefix(loc, "https://ipthing.net")
			if path == "" {
				path = "/"
			}
			pageReq := httptest.NewRequest(http.MethodGet, path, nil)
			pageReq.Header.Set("User-Agent", "Mozilla/5.0")
			pageRec := httptest.NewRecorder()
			e.ServeHTTP(pageRec, pageReq)
			assert.Equal(t, http.StatusOK, pageRec.Code, "sitemap loc %s must serve 200", loc)
			assert.Contains(t, pageRec.Body.String(), `rel="canonical"`)
		}
		assertAssetHEAD(t, e, "/sitemap.xml", rec)
	})

	t.Run("og-image.png", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/og-image.png", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "image/png", rec.Header().Get("Content-Type"))
		assertAssetHEAD(t, e, "/og-image.png", rec)
	})

	t.Run("site.webmanifest", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/site.webmanifest", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Header().Get("Content-Type"), "application/manifest+json")
		assert.Contains(t, rec.Body.String(), `"name": "IPThing"`)
		assert.Contains(t, rec.Body.String(), `"start_url": "/"`)
		assert.Contains(t, rec.Body.String(), `"src": "/android-chrome-192x192.png"`)
		assert.NotContains(t, rec.Body.String(), "https://ipthing.net/")
		assert.Equal(t, "public, max-age=86400", rec.Header().Get("Cache-Control"))
		assertAssetHEAD(t, e, "/site.webmanifest", rec)
	})

	t.Run("llms.txt", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/llms.txt", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Header().Get("Content-Type"), "text/plain")
		body := rec.Body.String()
		assert.Contains(t, body, "https://ipthing.net/")
		assert.Contains(t, body, "https://ipthing.net/ip")
		assert.Contains(t, body, "https://ip.ipthing.net/")
		assert.Contains(t, body, "https://ipthing.net/ipv6")
		assert.Equal(t, "public, max-age=3600", rec.Header().Get("Cache-Control"))
		assertAssetHEAD(t, e, "/llms.txt", rec)
	})

	t.Run("og-image cache", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/og-image.png", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "public, max-age=604800, immutable", rec.Header().Get("Cache-Control"))
	})
}

func assertAssetHEAD(t *testing.T, e *echo.Echo, path string, getRec *httptest.ResponseRecorder) {
	t.Helper()
	req := httptest.NewRequest(http.MethodHead, path, nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Body.String())
	assert.Equal(t, getRec.Header().Get("Content-Type"), rec.Header().Get("Content-Type"))
	assert.Equal(t, strconv.Itoa(getRec.Body.Len()), rec.Header().Get("Content-Length"))
}

func TestHandleIP_PlainText(t *testing.T) {
	e := echo.New()
	e.IPExtractor = echo.ExtractIPDirect()

	req := httptest.NewRequest(http.MethodGet, "/ip", nil)
	req.RemoteAddr = "203.0.113.50:54321"
	req.Header.Set("User-Agent", "curl/8.0.0")
	req.Header.Set("X-Forwarded-For", "198.51.100.2")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	handler := NewHandler(NewRequestProcessor(&NoOpDB{}, false, e.Logger))
	require.NoError(t, handler.HandleIP(c))

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/plain")
	assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
	assert.Equal(t, "203.0.113.50\n", rec.Body.String())
}

func TestHandleIP_ViaRouteAndHEAD(t *testing.T) {
	app := &Application{
		handler: NewHandler(NewRequestProcessor(&NoOpDB{}, false, nil)),
	}
	e := app.setupServer()

	req := httptest.NewRequest(http.MethodGet, "/ip", nil)
	req.RemoteAddr = "198.51.100.9:9999"
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "198.51.100.9\n", rec.Body.String())

	// HEAD must use the same peer; assertAssetHEAD omits RemoteAddr.
	headReq := httptest.NewRequest(http.MethodHead, "/ip", nil)
	headReq.RemoteAddr = "198.51.100.9:9999"
	headRec := httptest.NewRecorder()
	e.ServeHTTP(headRec, headReq)
	assert.Equal(t, http.StatusOK, headRec.Code)
	assert.Empty(t, headRec.Body.String())
	assert.Equal(t, rec.Header().Get("Content-Type"), headRec.Header().Get("Content-Type"))
	assert.Equal(t, strconv.Itoa(rec.Body.Len()), headRec.Header().Get("Content-Length"))
}

func TestIPOnlyHost_PlainTextOnly(t *testing.T) {
	renderer, err := NewEmbeddedRenderer()
	require.NoError(t, err)

	app := &Application{
		handler:  NewHandler(NewRequestProcessor(&NoOpDB{}, false, nil)),
		template: renderer,
	}
	e := app.setupServer()

	paths := []string{"/", "/ip", "/curl", "/headers", "/tls", "/privacy", "/robots.txt", "/no-such-path"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Host = "ip.ipthing.net"
			req.RemoteAddr = "203.0.113.77:12345"
			req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
			req.Header.Set("Accept", "text/html")
			req.Header.Set("X-Forwarded-For", "198.51.100.2")
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Contains(t, rec.Header().Get("Content-Type"), "text/plain")
			assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
			assert.Equal(t, "203.0.113.77\n", rec.Body.String())
			assert.NotContains(t, rec.Body.String(), "<html")
			assert.NotContains(t, rec.Body.String(), "IPAddr")
		})
	}

	headReq := httptest.NewRequest(http.MethodHead, "/", nil)
	headReq.Host = "ip.ipthing.net:443"
	headReq.RemoteAddr = "203.0.113.77:12345"
	headRec := httptest.NewRecorder()
	e.ServeHTTP(headRec, headReq)
	assert.Equal(t, http.StatusOK, headRec.Code)
	assert.Empty(t, headRec.Body.String())
	assert.Contains(t, headRec.Header().Get("Content-Type"), "text/plain")

	apexReq := httptest.NewRequest(http.MethodGet, "/", nil)
	apexReq.Host = "ipthing.net"
	apexReq.RemoteAddr = "203.0.113.77:12345"
	apexReq.Header.Set("User-Agent", "Mozilla/5.0")
	apexRec := httptest.NewRecorder()
	e.ServeHTTP(apexRec, apexReq)
	assert.Equal(t, http.StatusOK, apexRec.Code)
	assert.Contains(t, apexRec.Body.String(), "<html")
}

func TestHandleRoot_JSONResponse(t *testing.T) {
	// Setup
	e := echo.New()
	e.IPExtractor = echo.ExtractIPDirect()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.50:54321"
	req.Header.Set("User-Agent", "curl/7.68.0")
	// Spoofable headers must not become IPAddr.
	req.Header.Set("Cf-Connecting-Ip", "198.51.100.1")
	req.Header.Set("X-Forwarded-For", "198.51.100.2")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	db := &NoOpDB{}
	rp := NewRequestProcessor(db, false, e.Logger)
	handler := NewHandler(rp)

	// Execute
	err := handler.HandleRoot(c)

	// Assert
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))

	// Verify JSON structure
	var responseData map[string]interface{}
	err = json.Unmarshal(rec.Body.Bytes(), &responseData)
	require.NoError(t, err)
	assert.Equal(t, "203.0.113.50", responseData["IPAddr"])
	assert.Equal(t, "curl/7.68.0", responseData["UserAgent"])
	assert.Equal(t, "198.51.100.2", responseData["XFF"])
	assert.Equal(t, "198.51.100.1", responseData["CfConnectingIP"])
	_, hasVisitor := responseData["Visitor"]
	assert.False(t, hasVisitor, "empty Visitor must be omitted")
}

func TestHandleRoot_AcceptPrefersHTML(t *testing.T) {
	e := echo.New()
	e.IPExtractor = echo.ExtractIPDirect()
	renderer, err := NewEmbeddedRenderer()
	require.NoError(t, err)
	e.Renderer = renderer

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.50:54321"
	req.Header.Set("User-Agent", "SEOAudit/1.0")
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	handler := NewHandler(NewRequestProcessor(&NoOpDB{}, false, e.Logger))
	require.NoError(t, handler.HandleRoot(c))

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
	assert.Contains(t, rec.Body.String(), "What is my IP address?")
}

func TestHandleRoot_AcceptJSONStillJSON(t *testing.T) {
	e := echo.New()
	e.IPExtractor = echo.ExtractIPDirect()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.50:54321"
	req.Header.Set("User-Agent", "SEOAudit/1.0")
	req.Header.Set("Accept", "application/json, text/html;q=0.8")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	handler := NewHandler(NewRequestProcessor(&NoOpDB{}, false, e.Logger))
	require.NoError(t, handler.HandleRoot(c))

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
}

func TestRootAcceptsNonGETMethods(t *testing.T) {
	app := &Application{
		handler: NewHandler(NewRequestProcessor(&NoOpDB{}, false, nil)),
	}
	e := app.setupServer()

	methods := []string{
		http.MethodGet,
		http.MethodPost,
		http.MethodPut,
		http.MethodPatch,
		http.MethodDelete,
		http.MethodOptions,
		http.MethodHead,
		http.MethodTrace,
		echo.PROPFIND,
		echo.REPORT,
		"QUERY", // RFC 10008; registered in extraRootMethods
		"COPY",
		"MOVE",
		"MKCOL",
		"LOCK",
		"UNLOCK",
		"PROPPATCH",
		"SEARCH",
		"PURGE",
		"ACL",
		"TOTALLY-MADE-UP", // not registered; must hit 405 fallback
	}

	for i, method := range methods {
		t.Run(method, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", strings.NewReader(`{"probe":true}`))
			req.Method = method
			// Unique peer per method so the per-IP rate limiter does not interfere.
			req.RemoteAddr = fmt.Sprintf("203.0.113.%d:9", 10+i)
			req.Header.Set("User-Agent", "scanner/1.0")
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			e.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code, "method %s should not 405", method)
			if method != http.MethodHead {
				assert.Contains(t, rec.Body.String(), fmt.Sprintf("203.0.113.%d", 10+i))
				assert.Contains(t, rec.Body.String(), method)
			}
		})
	}
}

func TestBuildResponseData_WithTLS(t *testing.T) {
	// Setup
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.TLS = &tls.ConnectionState{
		Version:            tls.VersionTLS13,
		CipherSuite:        tls.TLS_AES_128_GCM_SHA256,
		ServerName:         "example.com",
		NegotiatedProtocol: "h2",
	}

	httpReq := &HTTPRequest{
		IP:                    "192.168.1.1",
		Method:                "GET",
		Path:                  "/",
		TLSVersion:            tls.VersionTLS13,
		TLSCipherSuite:        tls.TLS_AES_128_GCM_SHA256,
		TLSServerName:         "example.com",
		TLSNegotiatedProtocol: "h2",
	}

	db := &NoOpDB{}
	rp := NewRequestProcessor(db, false, nil)
	handler := NewHandler(rp)

	// Execute
	data := handler.buildResponseData(req, httpReq, nil)

	// Assert
	assert.Equal(t, "TLS 1.3", data["TLSVersion"])
	assert.Equal(t, "TLS_AES_128_GCM_SHA256", data["TLSCipherSuite"])
	assert.Equal(t, "example.com", data["TLSServerName"])
	assert.Equal(t, "h2", data["TLSNegotiatedProtocol"])
	assert.Equal(t, false, data["TLSDidResume"])
	headers, ok := data["Headers"].([]headerEntry)
	require.True(t, ok)
	_ = headers
}

func TestBuildResponseData_NewInspectorFields(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "ipv4.ipthing.net"
	req.Header.Set("Cf-Connecting-Ip", "198.51.100.9")
	req.Header.Set("Sec-CH-UA-Model", "Pixel")
	req.Header.Set("Cookie", "a=1; b=2")
	req.TLS = &tls.ConnectionState{
		Version:     tls.VersionTLS13,
		CipherSuite: tls.TLS_AES_128_GCM_SHA256,
		DidResume:   true,
		CurveID:     tls.X25519,
	}

	httpReq := &HTTPRequest{
		IP:           "203.0.113.50",
		IPFamily:     "ipv4",
		PTRHostname:  "host.example.net",
		Method:       "GET",
		Path:         "/",
		TLSVersion:   tls.VersionTLS13,
		TLSDidResume: true,
		TLSCurve:     tls.X25519.String(),
		JA3:          "abc",
		JA4:          "t13d1516h2_test",
		HasCookies:   true,
		CookieNames:  "a,b",
	}

	handler := NewHandler(NewRequestProcessor(&NoOpDB{}, false, nil))
	data := handler.buildResponseData(req, httpReq, &IPInfo{
		Loc: "32.7831,-96.8067",
	})

	assert.Equal(t, "ipv4", data["IPFamily"])
	assert.Equal(t, "ipv4", data["FamilyHost"])
	assert.Equal(t, "32.7831,-96.8067", data["Loc"])
	assert.Equal(t, "https://www.openstreetmap.org/?mlat=32.7831&mlon=-96.8067#map=10/32.7831/-96.8067", data["LocMapURL"])
	assert.Equal(t, "host.example.net", data["PTRHostname"])
	assert.Equal(t, "198.51.100.9", data["CfConnectingIP"])
	assert.Equal(t, "Pixel", data["SecCHUAModel"])
	assert.Equal(t, true, data["TLSDidResume"])
	assert.Equal(t, tls.X25519.String(), data["TLSCurve"])
	assert.Equal(t, "abc", data["JA3"])
	assert.Equal(t, "t13d1516h2_test", data["JA4"])
	assert.Equal(t, []string{"a", "b"}, data["CookieNames"])
}

func TestBuildResponseData_WithCloudflareHeaders(t *testing.T) {
	// Setup
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Cf-IPcountry", "US")
	req.Header.Set("Cf-Visitor", `{"scheme":"https"}`)

	httpReq := &HTTPRequest{
		IP:     "192.168.1.1",
		Method: "GET",
		Path:   "/",
	}

	db := &NoOpDB{}
	rp := NewRequestProcessor(db, false, nil)
	handler := NewHandler(rp)

	// Execute
	data := handler.buildResponseData(req, httpReq, nil)

	// Assert
	assert.Equal(t, "US", data["Country"])
	assert.Equal(t, `{"scheme":"https"}`, data["Visitor"])
}

func TestBuildResponseData_WithIPInfo(t *testing.T) {
	// Setup
	req := httptest.NewRequest(http.MethodGet, "/", nil)

	httpReq := &HTTPRequest{
		IP:     "203.0.113.50",
		Method: "GET",
		Path:   "/",
	}

	ipInfo := &IPInfo{
		IP:      "203.0.113.50",
		Country: "GB",
		City:    "London",
		Org:     "Example ISP",
	}

	db := &NoOpDB{}
	rp := NewRequestProcessor(db, false, nil)
	handler := NewHandler(rp)

	// Execute
	data := handler.buildResponseData(req, httpReq, ipInfo)

	// Assert
	assert.Equal(t, "GB", data["Country"])
	assert.Equal(t, "London", data["City"])
	assert.Equal(t, "Example ISP", data["Org"])
}

func TestWWWRedirectsToApex(t *testing.T) {
	renderer, err := NewEmbeddedRenderer()
	require.NoError(t, err)

	app := &Application{
		handler:  NewHandler(NewRequestProcessor(&NoOpDB{}, false, nil)),
		template: renderer,
	}
	e := app.setupServer()

	req := httptest.NewRequest(http.MethodGet, "/privacy?x=1", nil)
	req.Host = "www.ipthing.net"
	req.TLS = &tls.ConnectionState{}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "https://ipthing.net/privacy?x=1", rec.Header().Get("Location"))

	apex := httptest.NewRequest(http.MethodGet, "/privacy", nil)
	apex.Host = "ipthing.net"
	apex.TLS = &tls.ConnectionState{}
	apexRec := httptest.NewRecorder()
	e.ServeHTTP(apexRec, apex)
	assert.Equal(t, http.StatusOK, apexRec.Code)

	// Plain HTTP stays available: www keeps the scheme, and browsers are not upgraded.
	const browserUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36"
	httpWWW := httptest.NewRequest(http.MethodGet, "/privacy", nil)
	httpWWW.Host = "www.ipthing.net"
	httpWWW.Header.Set("User-Agent", browserUA)
	httpWWWRec := httptest.NewRecorder()
	e.ServeHTTP(httpWWWRec, httpWWW)
	assert.Equal(t, http.StatusMovedPermanently, httpWWWRec.Code)
	assert.Equal(t, "http://ipthing.net/privacy", httpWWWRec.Header().Get("Location"))

	httpApex := httptest.NewRequest(http.MethodGet, "/privacy", nil)
	httpApex.Host = "ipthing.net"
	httpApex.Header.Set("User-Agent", browserUA)
	httpApexRec := httptest.NewRecorder()
	e.ServeHTTP(httpApexRec, httpApex)
	assert.Equal(t, http.StatusOK, httpApexRec.Code)
	assert.Empty(t, httpApexRec.Header().Get("Strict-Transport-Security"))
}
