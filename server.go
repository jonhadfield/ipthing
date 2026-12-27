package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "github.com/joho/godotenv/autoload"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/quic-go/quic-go/http3"
	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
)

func main() {
	printVersion, err := parseCLI(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}
	if printVersion {
		fmt.Println(versionString())
		return
	}

	// Initialize application
	app, err := initializeApplication()
	if err != nil {
		log.Fatalf("Failed to initialize application: %v", err)
	}
	defer app.cleanup()

	// Log successful startup
	log.Printf("ipthing application initialized successfully")
	log.Printf("Version: %s", versionString())
	if version != "" && version != versionString() {
		log.Printf("Build details: %s", version)
	}

	// Setup and start servers
	app.startServers()
}

// Application holds all application dependencies
type Application struct {
	config           *Config
	db               Database
	dbDefined        bool
	template         *EmbeddedRenderer
	handler          *Handler
	tlsHello         *tlsHelloStore
	syslogWriter     syslogSink
	rateLimiterStore middleware.RateLimiterStore
}

// initializeApplication sets up all application dependencies
func initializeApplication() (*Application, error) {
	// Setup syslog
	syslogWriter, err := setupSyslog()
	if err != nil {
		log.Printf("Warning: Syslog not available, using stderr: %v", err)
	} else {
		log.Printf("Syslog configured successfully")
	}

	// Configure logging
	setupLogger(syslogWriter)
	log.Printf("Starting ipthing initialization")

	// Load configuration (env from systemd still applies when config.json is absent)
	config, err := ReadConfig("config.json")
	if err != nil {
		log.Printf("Warning: %v", err)
		config = GetDefaultConfig()
		applyEnvironmentOverrides(config)
		applyLegacyEnvironmentVariables(config)
		handleLegacyPortConfig(config)
	}
	log.Printf("Configuration loaded: HTTP port=%d, HTTPS port=%d", config.ListenPortHTTP, config.ListenPortHTTPS)

	// Initialize embedded template renderer
	template, err := NewEmbeddedRenderer()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize embedded templates: %w", err)
	}
	log.Printf("Template renderer initialized")

	// Initialize database
	db, dbDefined, err := NewDatabase(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create database: %w", err)
	}

	if dbDefined {
		log.Printf("Database type: %s", config.DatabaseType)
		if err := db.Connect(); err != nil {
			return nil, fmt.Errorf("failed to connect to database: %w", err)
		}
		log.Printf("Database connected successfully")

		if err := db.Migrate(); err != nil {
			return nil, fmt.Errorf("failed to run database migrations: %w", err)
		}
		log.Printf("Database migrations completed")
	} else {
		log.Printf("No database configured, using in-memory storage")
	}

	// Initialize request processor and handler
	tlsHello := newTLSHelloStore()
	requestProcessor := NewRequestProcessor(db, dbDefined, nil) // logger will be set later
	requestProcessor.SetTLSHelloStore(tlsHello)
	handler := NewHandler(requestProcessor)
	log.Printf("Request handler initialized")

	return &Application{
		config:           config,
		db:               db,
		dbDefined:        dbDefined,
		template:         template,
		handler:          handler,
		tlsHello:         tlsHello,
		syslogWriter:     syslogWriter,
		rateLimiterStore: newRateLimiterStore(),
	}, nil
}

// cleanup closes database connections and other resources
func (app *Application) cleanup() {
	log.Printf("Starting application shutdown")

	if app.handler != nil && app.handler.requestProcessor != nil {
		app.handler.requestProcessor.Close()
	}

	if app.dbDefined && app.db != nil {
		log.Printf("Closing database connection")
		if err := app.db.Close(); err != nil {
			log.Printf("Error closing database: %v", err)
		} else {
			log.Printf("Database connection closed successfully")
		}
	}

	if app.syslogWriter != nil {
		log.Printf("Closing syslog connection")
		if err := app.syslogWriter.Close(); err != nil {
			log.Printf("Error closing syslog: %v", err)
		}
	}

	log.Printf("Application shutdown complete")
}

// setupServer configures the Echo server with middleware and routes
func (app *Application) setupServer() *echo.Echo {
	e := echo.New()

	// Direct-facing deployment: trust the TCP peer only (see AGENTS.md).
	e.IPExtractor = echo.ExtractIPDirect()

	// 301 www.ipthing.net to the apex (keeping the scheme) before routing so only one host is indexed.
	e.Pre(middleware.NonWWWRedirect())
	// ip.ipthing.net is plaintext IP only: rewrite every path onto /ip before routing
	// so browsers, docs URLs, and unknown paths cannot return HTML or JSON.
	e.Pre(ipOnlyHostRewrite())

	// Configure Echo logger to use syslog
	configureEchoLogger(e, app.syslogWriter)

	// Set the logger for request processor now that we have the echo instance
	app.handler.requestProcessor.logger = e.Logger

	// Operational request logs include the TCP peer, method, path, and status
	// so host security tooling can attribute probes. Query strings and
	// User-Agent stay out of these logs. Forwarding headers are never trusted
	// as the client IP.
	e.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		LogStatus:   true,
		LogURIPath:  true,
		LogError:    true,
		LogMethod:   true,
		LogLatency:  true,
		LogRemoteIP: true,
		LogValuesFunc: func(c echo.Context, v middleware.RequestLoggerValues) error {
			remoteAddr := c.RealIP()
			e.Logger.Info(formatRequestLog(remoteAddr, v.Method, v.URIPath, v.Status, v.Latency))
			if v.Error != nil {
				e.Logger.Error(formatRequestErrorLog(remoteAddr, v.Method, v.URIPath, v.Error))
			}
			return nil
		},
	}))
	e.Use(middleware.Recover())
	e.Use(middleware.GzipWithConfig(middleware.GzipConfig{
		Level: 5,
		Skipper: func(c echo.Context) bool {
			path := c.Request().URL.Path
			return strings.HasSuffix(path, ".png") || strings.HasSuffix(path, ".ico")
		},
	}))
	e.Use(versionHeaderMiddleware())
	e.Use(rateLimitMiddleware(app.sharedRateLimiterStore()))
	// Bound handler work (e.g. ipinfo.io). Slow-client DoS is handled by server read timeouts.
	e.Use(middleware.ContextTimeout(8 * time.Second))
	e.Use(clacksOverheadMiddleware())
	e.Use(securityHeadersMiddleware())
	e.Use(app.databaseMiddleware())

	applyServerTimeouts(e)

	// Configure TLS
	e.AutoTLSManager.Cache = autocert.DirCache("/var/www/.cache")

	// Set template renderer
	e.Renderer = app.template

	// Unknown methods on / still hit the inspector (Echo's Any is not a true catch-all).
	e.HTTPErrorHandler = app.rootMethodFallback(e)

	// Setup routes
	app.setupRoutes(e)

	return e
}

// extraRootMethods are verbs beyond Echo's Any() set (WebDAV, caches, RFC 10008 QUERY, etc.).
var extraRootMethods = []string{
	"QUERY", // RFC 10008
	"COPY", "MOVE", "MKCOL", "LOCK", "UNLOCK", "PROPPATCH", "SEARCH", "PURGE",
	"LINK", "UNLINK", "VIEW", "CHECKOUT", "CHECKIN", "MERGE", "ACL", "ORDERPATCH",
	"UPDATE", "VERSION-CONTROL", "BASELINE-CONTROL", "LABEL", "MKACTIVITY",
	"MKWORKSPACE", "BIND", "REBIND", "UNBIND",
}

// rootMethodFallback serves / for methods Echo would otherwise answer with 405,
// and records unmatched paths (404) for analytics without serving the inspector.
func (app *Application) rootMethodFallback(e *echo.Echo) echo.HTTPErrorHandler {
	return func(err error, c echo.Context) {
		var he *echo.HTTPError
		if errors.As(err, &he) && he.Code == http.StatusMethodNotAllowed {
			path := c.Request().URL.Path
			if path == "/" || path == "" {
				if herr := app.rootHandler(c); herr != nil {
					e.DefaultHTTPErrorHandler(herr, c)
				}
				return
			}
		}
		if errors.As(err, &he) && he.Code == http.StatusNotFound {
			app.recordNotFound(c)
		}
		e.DefaultHTTPErrorHandler(err, c)
	}
}

// recordNotFound persists a 404 probe path for analytics (same async path as /).
func (app *Application) recordNotFound(c echo.Context) {
	if app.handler == nil || app.handler.requestProcessor == nil {
		return
	}
	rp := app.handler.requestProcessor
	clientIP := rp.extractClientIP(c)
	httpReq := rp.buildHTTPRequest(c.Request().Context(), c.Request(), clientIP)
	httpReq.StatusCode = http.StatusNotFound
	httpReq.ResponseFormat = "error"
	rp.QueueStore(httpReq)
}

// databaseMiddleware injects database dependencies into context
func (app *Application) databaseMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set("db", app.db)
			c.Set("dbDefined", app.dbDefined)
			return next(c)
		}
	}
}

// newRateLimiterStore creates the shared in-memory limiter used by all listeners.
func newRateLimiterStore() middleware.RateLimiterStore {
	return middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
		Rate:  5,
		Burst: 10,
	})
}

// sharedRateLimiterStore returns the app-wide store so HTTP and HTTPS/H3 share one budget.
func (app *Application) sharedRateLimiterStore() middleware.RateLimiterStore {
	if app.rateLimiterStore == nil {
		app.rateLimiterStore = newRateLimiterStore()
	}
	return app.rateLimiterStore
}

// rateLimitMiddleware caps each client IP at 5 requests per second with a burst of 10.
// Static assets are skipped so a browser page load is not blocked by favicon fetches.
// Pass the same store to every Echo instance so listeners share one per-IP budget.
func rateLimitMiddleware(store middleware.RateLimiterStore) echo.MiddlewareFunc {
	if store == nil {
		store = newRateLimiterStore()
	}
	return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		Store: store,
		Skipper: func(c echo.Context) bool {
			switch c.Request().URL.Path {
			case "/favicon.ico", "/favicon-16x16.png", "/favicon-32x32.png", "/apple-touch-icon.png",
				"/android-chrome-192x192.png", "/android-chrome-512x512.png",
				"/og-image.png", "/site.webmanifest", "/robots.txt", "/sitemap.xml", "/llms.txt":
				return true
			default:
				return false
			}
		},
		IdentifierExtractor: func(c echo.Context) (string, error) {
			return c.RealIP(), nil
		},
	})
}

// clacksOverheadMiddleware adds the GNU Terry Pratchett Clacks header to every response.
func clacksOverheadMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Response().Header().Set("X-Clacks-Overhead", "GNU Terry Pratchett")
			return next(c)
		}
	}
}

// securityHeadersMiddleware sets a tight CSP for the metadata page (inline CSS only, no scripts).
func securityHeadersMiddleware() echo.MiddlewareFunc {
	const csp = "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			h := c.Response().Header()
			h.Set("Content-Security-Policy", csp)
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Referrer-Policy", "no-referrer")
			return next(c)
		}
	}
}

// setupRoutes configures all application routes
func (app *Application) setupRoutes(e *echo.Echo) {
	// Cap request bodies (1 MiB): we inspect metadata, not process payloads.
	e.Use(app.requestBodyLimitMiddleware())

	// Embedded static files. GET+HEAD so crawlers probing robots/sitemap/og-image are not 405'd.
	assetFS := GetAssetFS()
	getHead := []string{http.MethodGet, http.MethodHead}
	e.Match(getHead, "/favicon.ico", app.serveEmbeddedAsset(assetFS, "favicon.ico"))
	e.Match(getHead, "/favicon-16x16.png", app.serveEmbeddedAsset(assetFS, "favicon-16x16.png"))
	e.Match(getHead, "/favicon-32x32.png", app.serveEmbeddedAsset(assetFS, "favicon-32x32.png"))
	e.Match(getHead, "/apple-touch-icon.png", app.serveEmbeddedAsset(assetFS, "apple-touch-icon.png"))
	e.Match(getHead, "/android-chrome-192x192.png", app.serveEmbeddedAsset(assetFS, "android-chrome-192x192.png"))
	e.Match(getHead, "/android-chrome-512x512.png", app.serveEmbeddedAsset(assetFS, "android-chrome-512x512.png"))
	e.Match(getHead, "/og-image.png", app.serveEmbeddedAsset(assetFS, "og-image.png"))
	e.Match(getHead, "/site.webmanifest", app.serveEmbeddedAsset(assetFS, "site.webmanifest"))
	e.Match(getHead, "/robots.txt", app.serveEmbeddedAsset(assetFS, "robots.txt"))
	e.Match(getHead, "/sitemap.xml", app.serveEmbeddedAsset(assetFS, "sitemap.xml"))
	e.Match(getHead, "/llms.txt", app.serveEmbeddedAsset(assetFS, "llms.txt"))
	// GET+HEAD so crawlers that probe with HEAD do not get 405 on indexable HTML.
	e.Match([]string{http.MethodGet, http.MethodHead}, "/privacy", app.viewHandler("privacy"))
	e.Match([]string{http.MethodGet, http.MethodHead}, "/curl", app.viewHandler("curl"))
	e.Match([]string{http.MethodGet, http.MethodHead}, "/ipv6", app.viewHandler("ipv6"))
	e.Match([]string{http.MethodGet, http.MethodHead}, "/headers", app.viewHandler("headers"))
	e.Match([]string{http.MethodGet, http.MethodHead}, "/tls", app.viewHandler("tls"))
	// Same method set as / so ip.ipthing.net still returns the address after rewrite.
	e.Any("/ip", app.ipHandler)
	e.Match(extraRootMethods, "/ip", app.ipHandler)

	// Accept Echo's built-in Any methods plus common scanner/WebDAV verbs.
	// Truly unknown methods still reach rootMethodFallback on 405 for "/".
	e.Any("/", app.rootHandler)
	e.Match(extraRootMethods, "/", app.rootHandler)
}

// ipOnlyHostRewrite sends every request on the ip.* host to /ip before routing.
func ipOnlyHostRewrite() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if isIPOnlyHost(c.Request().Host) {
				c.Request().URL.Path = "/ip"
			}
			return next(c)
		}
	}
}

// ipHandler returns the peer IP as text/plain.
func (app *Application) ipHandler(c echo.Context) error {
	return app.handler.HandleIP(c)
}

// viewHandler renders a named HTML template with no request data.
func (app *Application) viewHandler(name string) echo.HandlerFunc {
	return func(c echo.Context) error {
		h := c.Response().Header()
		h.Set("Cache-Control", "public, max-age=600")
		if c.Request().Method == http.MethodHead {
			h.Set(echo.HeaderContentType, echo.MIMETextHTMLCharsetUTF8)
			h.Set(echo.HeaderContentLength, "0")
			return c.NoContent(http.StatusOK)
		}
		return c.Render(http.StatusOK, name, nil)
	}
}

// serveEmbeddedAsset creates a handler for serving embedded static assets
func (app *Application) serveEmbeddedAsset(assetFS fs.FS, filename string) echo.HandlerFunc {
	return func(c echo.Context) error {
		file, err := assetFS.Open(filename)
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound)
		}
		defer func() {
			if closeErr := file.Close(); closeErr != nil {
				log.Printf("Error closing file %s: %v", filename, closeErr)
			}
		}()

		h := c.Response().Header()
		setAssetCacheControl(h, filename)
		if c.Request().Method == http.MethodHead {
			h.Set(echo.HeaderContentType, getContentType(filename))
			if info, err := file.Stat(); err == nil {
				h.Set(echo.HeaderContentLength, strconv.FormatInt(info.Size(), 10))
			}
			return c.NoContent(http.StatusOK)
		}

		return c.Stream(http.StatusOK, getContentType(filename), file)
	}
}

// setAssetCacheControl sets crawl-friendly cache headers for embedded static files.
func setAssetCacheControl(h http.Header, filename string) {
	switch {
	case strings.HasSuffix(filename, ".png"), strings.HasSuffix(filename, ".ico"):
		h.Set("Cache-Control", "public, max-age=604800, immutable")
	case filename == "sitemap.xml", filename == "robots.txt", filename == "llms.txt":
		h.Set("Cache-Control", "public, max-age=3600")
	case filename == "site.webmanifest":
		h.Set("Cache-Control", "public, max-age=86400")
	}
}

// getContentType returns the appropriate content type for a file
func getContentType(filename string) string {
	switch {
	case strings.HasSuffix(filename, ".ico"):
		return "image/x-icon"
	case strings.HasSuffix(filename, ".png"):
		return "image/png"
	case strings.HasSuffix(filename, ".webmanifest"):
		return "application/manifest+json"
	case strings.HasSuffix(filename, ".txt"):
		return "text/plain; charset=utf-8"
	case strings.HasSuffix(filename, ".xml"):
		return "application/xml; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

// rootHandler wraps the main handler and adds request dumping
func (app *Application) rootHandler(c echo.Context) error {
	// Dump request for debugging (existing functionality)
	//_ = dumpRequest(c.Request())

	// Delegate to main handler
	return app.handler.HandleRoot(c)
}

// startServers starts HTTP, HTTPS (TCP), and HTTP/3 (QUIC) servers based on configuration
func (app *Application) startServers() {
	// Set default ports if not configured
	httpPort := app.config.ListenPortHTTP
	if httpPort <= 0 {
		httpPort = 8080
	}

	httpsPort := app.config.ListenPortHTTPS
	if httpsPort <= 0 {
		httpsPort = 443
	}

	// Setup signal handling for graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)

	// Always start HTTP server
	httpServer := app.setupServer()
	go func() {
		log.Printf("Starting HTTP server on port %d", httpPort)
		if err := httpServer.Start(fmt.Sprintf(":%d", httpPort)); err != nil && err != http.ErrServerClosed {
			log.Printf("HTTP server error: %v", err)
		}
	}()
	log.Printf("HTTP server started successfully on port %d", httpPort)

	// Start HTTPS (HTTP/1.1 + HTTP/2) and HTTP/3 if TLS is enabled
	var httpsServer *echo.Echo
	var h3Server *http3.Server
	if app.config.ListenPortHTTPS != 0 {
		httpsServer = app.setupServer()
		configureAutoTLS(httpsServer, app.config.HostWhitelist)
		h3Server = newHTTP3Server(httpsServer, httpsPort, app.tlsHello)
		httpsServer.Use(altSvcMiddleware(h3Server))

		addr := fmt.Sprintf(":%d", httpsPort)
		go func() {
			log.Printf("Starting HTTPS server (HTTP/1.1+HTTP/2) on port %d", httpsPort)
			if err := startHTTPSAutoTLS(httpsServer, addr, app.tlsHello); err != nil && err != http.ErrServerClosed {
				log.Printf("HTTPS server error: %v", err)
			}
		}()
		go func() {
			log.Printf("Starting HTTP/3 (QUIC) server on UDP port %d", httpsPort)
			if err := h3Server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("HTTP/3 server error: %v", err)
			}
		}()
		log.Printf("HTTPS/HTTP3 servers started successfully on port %d", httpsPort)
	}

	// Wait for interrupt signal
	log.Printf("Servers running. Press Ctrl+C to stop.")
	<-quit
	log.Printf("Received shutdown signal, starting graceful shutdown")

	// Create shutdown context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Shutdown HTTP server
	log.Printf("Shutting down HTTP server")
	if err := httpServer.Shutdown(ctx); err != nil {
		log.Printf("HTTP server shutdown error: %v", err)
	} else {
		log.Printf("HTTP server shut down successfully")
	}

	// Shutdown HTTPS server if running
	if httpsServer != nil {
		log.Printf("Shutting down HTTPS server")
		if err := httpsServer.Shutdown(ctx); err != nil {
			log.Printf("HTTPS server shutdown error: %v", err)
		} else {
			log.Printf("HTTPS server shut down successfully")
		}
	}

	if h3Server != nil {
		log.Printf("Shutting down HTTP/3 server")
		if err := h3Server.Close(); err != nil {
			log.Printf("HTTP/3 server shutdown error: %v", err)
		} else {
			log.Printf("HTTP/3 server shut down successfully")
		}
	}

	log.Printf("All servers shut down successfully")
}

func applyServerTimeouts(e *echo.Echo) {
	// Defend against slowloris / slow-body clients at the net/http layer.
	// Echo's Timeout middleware is discouraged; these server timeouts are the right tool.
	for _, s := range []*http.Server{e.Server, e.TLSServer} {
		s.ReadHeaderTimeout = 5 * time.Second
		s.ReadTimeout = 10 * time.Second
		s.WriteTimeout = 15 * time.Second
		s.IdleTimeout = 60 * time.Second
	}
}

func configureAutoTLS(e *echo.Echo, hostWhitelist []string) {
	e.AutoTLSManager.HostPolicy = autocert.HostWhitelist(hostWhitelist...)
	e.AutoTLSManager.Cache = autocert.DirCache("/var/www/.cache")
}

// startHTTPSAutoTLS is Echo StartAutoTLS plus ClientHello fingerprint capture (JA3/JA4).
// Echo's StartAutoTLS replaces TLSConfig, so we configure it ourselves.
func startHTTPSAutoTLS(e *echo.Echo, address string, store *tlsHelloStore) error {
	s := e.TLSServer
	cfg := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: e.AutoTLSManager.GetCertificate,
		GetConfigForClient: func(chi *tls.ClientHelloInfo) (*tls.Config, error) {
			store.Remember(chi)
			return nil, nil
		},
	}
	cfg.NextProtos = append(cfg.NextProtos, acme.ALPNProto)
	if !e.DisableHTTP2 {
		cfg.NextProtos = append(cfg.NextProtos, "h2")
	}
	s.TLSConfig = cfg
	s.Addr = address
	prev := s.ConnState
	s.ConnState = func(c net.Conn, state http.ConnState) {
		store.ConnState(c, state)
		if prev != nil {
			prev(c, state)
		}
	}
	return e.StartServer(s)
}

func newHTTP3Server(e *echo.Echo, listenPort int, store *tlsHelloStore) *http3.Server {
	tlsConf := &tls.Config{
		GetCertificate: e.AutoTLSManager.GetCertificate,
		NextProtos:     []string{acme.ALPNProto, http3.NextProtoH3},
		MinVersion:     tls.VersionTLS13,
		GetConfigForClient: func(chi *tls.ClientHelloInfo) (*tls.Config, error) {
			store.Remember(chi)
			return nil, nil
		},
	}
	return &http3.Server{
		Handler:     e,
		Addr:        fmt.Sprintf(":%d", listenPort),
		Port:        listenPort,
		TLSConfig:   http3.ConfigureTLSConfig(tlsConf),
		IdleTimeout: 60 * time.Second,
	}
}

func altSvcMiddleware(h3 *http3.Server) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if h3 != nil {
				_ = h3.SetQUICHeaders(c.Response().Header())
			}
			return next(c)
		}
	}
}
