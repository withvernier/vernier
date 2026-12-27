package pluginapi

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// ConfigFieldCACertPEM is the canonical optional config_schema field name
	// for custom PEM-encoded Root CA certificates in self-hosted HTTP plugins.
	ConfigFieldCACertPEM = "ca_cert_pem"

	// MaxCACertPEMBytes bounds the accepted PEM bundle size to prevent memory abuse.
	MaxCACertPEMBytes = 64 << 10

	maxCACertBlocks = 16
)

// ErrInvalidCACertPEM indicates that a ca_cert_pem config value failed size,
// PEM framing, block type, or X.509 certificate validation.
var ErrInvalidCACertPEM = errors.New("pluginapi: invalid ca_cert_pem")

// ExtractCACertPEM reads the optional ca_cert_pem string from a plugin config map.
// Missing or nil values return "", nil.
func ExtractCACertPEM(cfg map[string]any) (string, error) {
	if cfg == nil {
		return "", nil
	}
	raw, ok := cfg[ConfigFieldCACertPEM]
	if !ok || raw == nil {
		return "", nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%w: must be a string", ErrInvalidCACertPEM)
	}
	return s, nil
}

// ParseCACertPEM validates and parses one or more PEM-encoded X.509 CA certificates.
// Empty or whitespace-only input returns nil, nil so callers can treat ca_cert_pem as optional.
func ParseCACertPEM(raw string) ([]*x509.Certificate, error) {
	if len(raw) > MaxCACertPEMBytes {
		return nil, fmt.Errorf("%w: exceeds max size of %d bytes", ErrInvalidCACertPEM, MaxCACertPEMBytes)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if !utf8.ValidString(trimmed) || strings.ContainsRune(trimmed, 0) {
		return nil, fmt.Errorf("%w: must be valid UTF-8 without NUL bytes", ErrInvalidCACertPEM)
	}

	var certs []*x509.Certificate
	rest := []byte(trimmed)
	for len(bytes.TrimSpace(rest)) > 0 {
		block, next := pem.Decode(rest)
		if block == nil {
			return nil, fmt.Errorf("%w: contains non-PEM or malformed data", ErrInvalidCACertPEM)
		}
		if block.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("%w: unsupported PEM block type %q (expected CERTIFICATE)", ErrInvalidCACertPEM, block.Type)
		}
		if len(certs) >= maxCACertBlocks {
			return nil, fmt.Errorf("%w: exceeds max certificate count (%d)", ErrInvalidCACertPEM, maxCACertBlocks)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid X.509 certificate: %w", ErrInvalidCACertPEM, err)
		}
		certs = append(certs, cert)
		rest = next
	}
	if len(certs) == 0 {
		return nil, fmt.Errorf("%w: no CERTIFICATE blocks found", ErrInvalidCACertPEM)
	}
	return certs, nil
}

// BuildTLSConfig builds a *tls.Config that trusts the system root CAs plus any
// certificates supplied in caCertPEM, without weakening TLS verification
// (InsecureSkipVerify is always false and MinVersion is TLS 1.2).
// When caCertPEM is empty or whitespace-only, BuildTLSConfig returns nil, nil.
func BuildTLSConfig(caCertPEM string) (*tls.Config, error) {
	certs, err := ParseCACertPEM(caCertPEM)
	if err != nil {
		return nil, err
	}
	if len(certs) == 0 {
		return nil, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	for _, cert := range certs {
		pool.AddCert(cert)
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
	}, nil
}
