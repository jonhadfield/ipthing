package main

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

type MariaDB struct {
	BaseDB
	connectionString string
}

func NewMariaDB(connectionString string) *MariaDB {
	return &MariaDB{
		connectionString: connectionString,
	}
}

func mariaDBDSN(dsn string) string {
	if strings.Contains(dsn, "parseTime=") {
		return dsn
	}
	if strings.Contains(dsn, "?") {
		return dsn + "&parseTime=true"
	}
	return dsn + "?parseTime=true"
}

func (m *MariaDB) Connect() error {
	db, err := sql.Open("mysql", mariaDBDSN(m.connectionString))
	if err != nil {
		return fmt.Errorf("failed to open MariaDB database: %w", err)
	}

	configureRemoteDBPool(db)

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return fmt.Errorf("failed to ping MariaDB database: %w", err)
	}

	m.db = db
	return nil
}

func (m *MariaDB) Migrate() error {
	ipInfoSchema := `
	CREATE TABLE IF NOT EXISTS ip_info (
		ip VARCHAR(45) PRIMARY KEY,
		city VARCHAR(255),
		region VARCHAR(255),
		country VARCHAR(255),
		loc VARCHAR(255),
		org VARCHAR(255),
		postal VARCHAR(20),
		timezone VARCHAR(100),
		hostname VARCHAR(255),
		bogon BOOLEAN,
		last_update TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
	);`

	httpRequestSchema := `
	CREATE TABLE IF NOT EXISTS http_requests (
		id INT AUTO_INCREMENT PRIMARY KEY,
		ip VARCHAR(45) NOT NULL,
		method VARCHAR(10) NOT NULL,
		path VARCHAR(1024) NOT NULL,
		user_agent TEXT,
		referer TEXT,
		headers TEXT,
		query_params TEXT,
		timestamp TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		tls_version INT,
		tls_cipher_suite INT,
		tls_server_name VARCHAR(255),
		tls_negotiated_protocol VARCHAR(50),
		proto VARCHAR(20),
		content_length BIGINT,
		remote_addr VARCHAR(100),
		request_uri TEXT,
		host VARCHAR(255),
		scheme VARCHAR(10),
		content_type VARCHAR(255),
		body TEXT,
		has_cookies BOOLEAN,
		cookie_names TEXT,
		claimed_xff TEXT,
		cf_connecting_ip VARCHAR(45),
		duration_ms BIGINT,
		response_format VARCHAR(10),
		status_code INT,
		tls_did_resume BOOLEAN,
		tls_curve VARCHAR(64),
		tls_client_subject TEXT,
		ja3 VARCHAR(64),
		ja4 VARCHAR(64),
		ip_family VARCHAR(8),
		ptr_hostname VARCHAR(255),
		FOREIGN KEY (ip) REFERENCES ip_info(ip)
	);`

	if _, err := m.db.Exec(ipInfoSchema); err != nil {
		return fmt.Errorf("failed to create ip_info table: %w", err)
	}

	if _, err := m.db.Exec(httpRequestSchema); err != nil {
		return fmt.Errorf("failed to create http_requests table: %w", err)
	}

	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_requests_ip ON http_requests(ip)`,
		`CREATE INDEX IF NOT EXISTS idx_requests_timestamp ON http_requests(timestamp)`,
		`CREATE INDEX IF NOT EXISTS idx_requests_fingerprint ON http_requests(ip, path(191), query_params(191), user_agent(191))`,
	} {
		if _, err := m.db.Exec(stmt); err != nil {
			return fmt.Errorf("failed to create indexes: %w", err)
		}
	}

	for _, stmt := range []string{
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS has_cookies BOOLEAN`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS claimed_xff TEXT`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS cf_connecting_ip VARCHAR(45)`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS duration_ms BIGINT`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS response_format VARCHAR(10)`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS status_code INT`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS cookie_names TEXT`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS tls_did_resume BOOLEAN`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS tls_curve VARCHAR(64)`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS tls_client_subject TEXT`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS ja3 VARCHAR(64)`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS ja4 VARCHAR(64)`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS ip_family VARCHAR(8)`,
		`ALTER TABLE http_requests ADD COLUMN IF NOT EXISTS ptr_hostname VARCHAR(255)`,
	} {
		if _, err := m.db.Exec(stmt); err != nil {
			return fmt.Errorf("failed to migrate http_requests columns: %w", err)
		}
	}

	return nil
}

func (m *MariaDB) SaveIPInfo(info *IPInfo) error {
	query := `
	INSERT INTO ip_info (ip, city, region, country, loc, org, postal, timezone, hostname, bogon, last_update)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON DUPLICATE KEY UPDATE
		city = VALUES(city),
		region = VALUES(region),
		country = VALUES(country),
		loc = VALUES(loc),
		org = VALUES(org),
		postal = VALUES(postal),
		timezone = VALUES(timezone),
		hostname = VALUES(hostname),
		bogon = VALUES(bogon),
		last_update = VALUES(last_update)`

	_, err := m.db.Exec(query, info.IP, info.City, info.Region, info.Country, info.Loc, info.Org, info.Postal, info.Timezone, info.Hostname, info.Bogon, info.LastUpdate)
	return err
}

func (m *MariaDB) GetIPInfo(ip string) (*IPInfo, error) {
	query := `
	SELECT ip, city, region, country, loc, org, postal, timezone, hostname, bogon, last_update
	FROM ip_info WHERE ip = ?`

	var info IPInfo
	err := m.db.QueryRow(query, ip).Scan(&info.IP, &info.City, &info.Region, &info.Country, &info.Loc, &info.Org, &info.Postal, &info.Timezone, &info.Hostname, &info.Bogon, &info.LastUpdate)
	if err != nil {
		return nil, err
	}

	return &info, nil
}

func (m *MariaDB) IsDuplicateRequest(fingerprint *RequestFingerprint, timeWindow time.Duration) (bool, error) {
	query := `
	SELECT COUNT(*) FROM http_requests
	WHERE ip = ? AND path = ? AND query_params = ? AND user_agent = ?
	AND timestamp > ?`

	cutoffTime := time.Now().Add(-timeWindow)
	var count int
	err := m.db.QueryRow(query, fingerprint.IP, fingerprint.Path, fingerprint.QueryParams, fingerprint.UserAgent, cutoffTime).Scan(&count)
	if err != nil {
		return false, err
	}

	return count > 0, nil
}

func (m *MariaDB) SaveHTTPRequest(req *HTTPRequest) error {
	query := `
	INSERT INTO http_requests (ip, method, path, user_agent, referer, headers, query_params, timestamp,
		tls_version, tls_cipher_suite, tls_server_name, tls_negotiated_protocol,
		tls_did_resume, tls_curve, tls_client_subject, ja3, ja4,
		proto, content_length, remote_addr, request_uri, host, scheme, content_type, body,
		has_cookies, cookie_names, claimed_xff, cf_connecting_ip, duration_ms, response_format, status_code,
		ip_family, ptr_hostname)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

	result, err := m.db.Exec(query,
		req.IP, req.Method, req.Path, req.UserAgent, req.Referer, req.Headers, req.QueryParams, req.Timestamp,
		req.TLSVersion, req.TLSCipherSuite, req.TLSServerName, req.TLSNegotiatedProtocol,
		req.TLSDidResume, req.TLSCurve, req.TLSClientSubject, req.JA3, req.JA4,
		req.Proto, req.ContentLength, req.RemoteAddr, req.RequestURI, req.Host, req.Scheme,
		req.ContentType, req.Body,
		req.HasCookies, req.CookieNames, req.ClaimedXFF, req.CfConnectingIP, req.DurationMs, req.ResponseFormat, req.StatusCode,
		req.IPFamily, req.PTRHostname,
	)
	if err != nil {
		return err
	}

	id, err := result.LastInsertId()
	if err != nil {
		return err
	}

	req.ID = id
	return nil
}
