// Copyright 2026 Percona LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//   http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//nolint:exhaustruct,paralleltest // The cases set only the fields they need, and share the driver-wide TLS configuration.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeTestCertificates writes a self-signed CA and a client certificate and key it signed, and returns their paths.
func writeTestCertificates(t *testing.T) (string, string, string) {
	t.Helper()

	dir := t.TempDir()
	write := func(name, blockType string, der []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}), 0o600))
		return path
	}

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	require.NoError(t, err)

	clientKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	clientTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "stats"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	clientDER, err := x509.CreateCertificate(rand.Reader, clientTemplate, caTemplate, &clientKey.PublicKey, caKey)
	require.NoError(t, err)
	clientKeyDER, err := x509.MarshalECPrivateKey(clientKey)
	require.NoError(t, err)

	return write("ca.pem", "CERTIFICATE", caDER),
		write("client-cert.pem", "CERTIFICATE", clientDER),
		write("client-key.pem", "EC PRIVATE KEY", clientKeyDER)
}

func TestDSNWithTLSFiles(t *testing.T) { //nolint:funlen
	const dsn = "stats:stats@tcp(127.0.0.1:6032)/?tls=true"
	caFile, certFile, keyFile := writeTestCertificates(t)

	t.Run("keeps the DSN without TLS flags", func(t *testing.T) {
		actual, err := dsnWithTLSFiles(dsn, tlsFiles{})
		require.NoError(t, err)
		assert.Equal(t, dsn, actual)
	})

	t.Run("skips verification without files", func(t *testing.T) {
		actual, err := dsnWithTLSFiles("stats:stats@tcp(127.0.0.1:6032)/", tlsFiles{skipVerify: true})
		require.NoError(t, err)
		assert.Equal(t, "stats:stats@tcp(127.0.0.1:6032)/?tls=custom", actual)

		cfg, err := mysql.ParseDSN(actual)
		require.NoError(t, err)
		require.NotNil(t, cfg.TLS)
		assert.True(t, cfg.TLS.InsecureSkipVerify)
	})

	t.Run("replaces a tls setting the driver doesn't know and keeps the other parameters", func(t *testing.T) {
		actual, err := dsnWithTLSFiles("stats:p?ss/w&rd@tcp(127.0.0.1:6032)/?timeout=2s&tls=unregistered", tlsFiles{caFile: caFile})
		require.NoError(t, err)
		assert.Equal(t, "stats:p?ss/w&rd@tcp(127.0.0.1:6032)/?timeout=2s&tls=custom", actual)
	})

	t.Run("never falls back to plaintext", func(t *testing.T) {
		actual, err := dsnWithTLSFiles("stats:stats@tcp(127.0.0.1:6032)/?tls=preferred", tlsFiles{caFile: caFile})
		require.NoError(t, err)

		cfg, err := mysql.ParseDSN(actual)
		require.NoError(t, err)
		assert.Equal(t, "custom", cfg.TLSConfig)
		assert.False(t, cfg.AllowFallbackToPlaintext)
	})

	t.Run("connects with the files", func(t *testing.T) {
		actual, err := dsnWithTLSFiles(dsn, tlsFiles{caFile: caFile, certFile: certFile, keyFile: keyFile})
		require.NoError(t, err)
		assert.Equal(t, "stats:stats@tcp(127.0.0.1:6032)/?tls=custom", actual)

		cfg, err := mysql.ParseDSN(actual)
		require.NoError(t, err)
		require.NotNil(t, cfg.TLS)
		assert.NotNil(t, cfg.TLS.RootCAs)
		assert.Len(t, cfg.TLS.Certificates, 1)
		assert.False(t, cfg.TLS.InsecureSkipVerify)
		// The driver verifies the host name against the address in the DSN.
		assert.Equal(t, "127.0.0.1", cfg.TLS.ServerName)
	})

	t.Run("connects with the CA alone and skips verification when asked", func(t *testing.T) {
		actual, err := dsnWithTLSFiles("stats:stats@tcp(127.0.0.1:6032)/", tlsFiles{caFile: caFile, skipVerify: true})
		require.NoError(t, err)

		cfg, err := mysql.ParseDSN(actual)
		require.NoError(t, err)
		require.NotNil(t, cfg.TLS)
		assert.Empty(t, cfg.TLS.Certificates)
		assert.True(t, cfg.TLS.InsecureSkipVerify)
	})

	t.Run("refuses a certificate without its key", func(t *testing.T) {
		_, err := dsnWithTLSFiles(dsn, tlsFiles{caFile: caFile, certFile: certFile})
		require.EqualError(t, err, "the client certificate and key files must be given together")
	})

	t.Run("refuses a CA file without certificates", func(t *testing.T) {
		_, err := dsnWithTLSFiles(dsn, tlsFiles{caFile: keyFile})
		require.EqualError(t, err, "no PEM certificates found in the CA file "+keyFile)
	})

	t.Run("refuses a missing file", func(t *testing.T) {
		_, err := dsnWithTLSFiles(dsn, tlsFiles{caFile: filepath.Join(t.TempDir(), "missing.pem")})
		require.ErrorContains(t, err, "failed to read the CA file: open ")
	})
}
