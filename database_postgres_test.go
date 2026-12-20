package main

import (
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openTestPostgres(t *testing.T) *PostgresDB {
	t.Helper()
	dsn := os.Getenv("IPTHING_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("IPTHING_TEST_POSTGRES_URL not set")
	}

	db := NewPostgresDB(dsn)
	require.NoError(t, db.Connect())
	t.Cleanup(func() { _ = db.Close() })

	_, err := db.db.Exec(`DROP TABLE IF EXISTS http_requests`)
	require.NoError(t, err)
	_, err = db.db.Exec(`DROP TABLE IF EXISTS ip_info`)
	require.NoError(t, err)
	require.NoError(t, db.Migrate())
	return db
}

func TestPostgres_RoundTrip(t *testing.T) {
	db := openTestPostgres(t)

	now := time.Now().UTC().Truncate(time.Second)
	info := &IPInfo{
		IP:         "203.0.113.50",
		City:       "Dallas",
		Region:     "Texas",
		Country:    "US",
		Loc:        "32.78,-96.80",
		Org:        "AS65536 Example",
		Postal:     "75201",
		Timezone:   "America/Chicago",
		Hostname:   "example.invalid",
		Bogon:      false,
		LastUpdate: now,
	}
	require.NoError(t, db.SaveIPInfo(info))

	got, err := db.GetIPInfo(info.IP)
	require.NoError(t, err)
	assert.Equal(t, info.IP, got.IP)
	assert.Equal(t, info.City, got.City)
	assert.Equal(t, info.Region, got.Region)
	assert.Equal(t, info.Country, got.Country)
	assert.Equal(t, info.Loc, got.Loc)
	assert.Equal(t, info.Org, got.Org)
	assert.Equal(t, info.Postal, got.Postal)
	assert.Equal(t, info.Timezone, got.Timezone)
	assert.Equal(t, info.Hostname, got.Hostname)
	assert.Equal(t, info.Bogon, got.Bogon)
	assert.WithinDuration(t, now, got.LastUpdate, time.Second)

	_, err = db.GetIPInfo("198.51.100.1")
	assert.ErrorIs(t, err, sql.ErrNoRows)

	req := &HTTPRequest{
		IP:          info.IP,
		Method:      "GET",
		Path:        "/",
		UserAgent:   "curl/8.0.0",
		Headers:     `{"Accept":["*/*"]}`,
		QueryParams: `{"q":["1"]}`,
		Timestamp:   now,
		Proto:       "HTTP/2.0",
		RemoteAddr:  "203.0.113.50:443",
		Host:        "ipthing.net",
		Scheme:      "https",
		IPFamily:    "ipv4",
		HasCookies:  true,
		CookieNames: "session",
		JA4:         "t13d",
		StatusCode:  200,
	}
	require.NoError(t, db.SaveHTTPRequest(req))
	assert.Greater(t, req.ID, int64(0))

	fp := &RequestFingerprint{
		IP:          req.IP,
		Path:        req.Path,
		QueryParams: req.QueryParams,
		UserAgent:   req.UserAgent,
	}
	dup, err := db.IsDuplicateRequest(fp, 5*time.Minute)
	require.NoError(t, err)
	assert.True(t, dup)

	other, err := db.IsDuplicateRequest(&RequestFingerprint{
		IP:          req.IP,
		Path:        "/other",
		QueryParams: req.QueryParams,
		UserAgent:   req.UserAgent,
	}, 5*time.Minute)
	require.NoError(t, err)
	assert.False(t, other)
}

func TestPostgres_MigrateIsIdempotent(t *testing.T) {
	db := openTestPostgres(t)
	require.NoError(t, db.Migrate())
}

func TestPostgres_ReplaceIPInfo(t *testing.T) {
	db := openTestPostgres(t)
	require.NoError(t, db.SaveIPInfo(&IPInfo{IP: "203.0.113.1", City: "Old", LastUpdate: time.Now()}))
	require.NoError(t, db.SaveIPInfo(&IPInfo{IP: "203.0.113.1", City: "New", LastUpdate: time.Now()}))

	got, err := db.GetIPInfo("203.0.113.1")
	require.NoError(t, err)
	assert.Equal(t, "New", got.City)
}

func TestIsPostgresInsufficientPrivilege(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "unrelated", err: errors.New("connection refused"), want: false},
		{name: "pq 42501", err: &pq.Error{Code: "42501", Message: "permission denied"}, want: true},
		{name: "pq other code", err: &pq.Error{Code: "23505", Message: "duplicate"}, want: false},
		{name: "must be owner text", err: errors.New(`must be owner of table http_requests`), want: true},
		{name: "permission denied text", err: errors.New("permission denied for table ip_info"), want: true},
		{
			name: "wrapped pq 42501",
			err:  errors.Join(errors.New("migrate"), &pq.Error{Code: "42501"}),
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, isPostgresInsufficientPrivilege(tt.err))
		})
	}
}

func TestHandleSchemaDDLError_NonPrivilege(t *testing.T) {
	p := NewPostgresDB("postgres://unused")
	err := p.handleSchemaDDLError(errors.New("syntax error"), "ip_info")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create ip_info table")
	assert.Contains(t, err.Error(), "syntax error")
	assert.False(t, isPostgresInsufficientPrivilege(err))
}
