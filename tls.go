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

package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/go-sql-driver/mysql"
)

// customTLSConfig is the name of the TLS configuration built from the TLS files, as tls= in the DSN selects it.
const customTLSConfig = "custom"

// tlsFiles holds the files the exporter connects to ProxySQL with.
type tlsFiles struct {
	caFile     string
	certFile   string
	keyFile    string
	skipVerify bool
}

// given reports whether any of the files is set.
func (f tlsFiles) given() bool {
	return f.caFile != "" || f.certFile != "" || f.keyFile != ""
}

// config returns the TLS configuration built from the files.
func (f tlsFiles) config() (*tls.Config, error) {
	cfg := &tls.Config{ //nolint:exhaustruct
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: f.skipVerify, //nolint:gosec
	}

	if f.caFile != "" {
		pem, err := os.ReadFile(filepath.Clean(f.caFile))
		if err != nil {
			return nil, fmt.Errorf("failed to read the CA file: %w", err)
		}

		cfg.RootCAs = x509.NewCertPool()
		if !cfg.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("no PEM certificates found in the CA file %s", f.caFile) //nolint:err113
		}
	}

	switch {
	case f.certFile != "" && f.keyFile != "":
		cert, err := tls.LoadX509KeyPair(f.certFile, f.keyFile)
		if err != nil {
			return nil, fmt.Errorf("failed to load the client certificate and key: %w", err)
		}

		cfg.Certificates = []tls.Certificate{cert}
	case f.certFile != "" || f.keyFile != "":
		return nil, errors.New("the client certificate and key files must be given together") //nolint:err113
	}

	return cfg, nil
}

// dsnWithTLSFiles registers the TLS configuration built from the files and returns the DSN that selects it,
// or returns the DSN unchanged when no file is given.
func dsnWithTLSFiles(dsn string, files tlsFiles) (string, error) {
	if !files.given() {
		return dsn, nil
	}

	tlsCfg, err := files.config()
	if err != nil {
		return "", err
	}

	err = mysql.RegisterTLSConfig(customTLSConfig, tlsCfg)
	if err != nil {
		return "", fmt.Errorf("failed to register the TLS configuration: %w", err)
	}

	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return "", fmt.Errorf("failed to parse DATA_SOURCE_NAME: %w", err)
	}

	cfg.TLSConfig = customTLSConfig

	return cfg.FormatDSN(), nil
}
