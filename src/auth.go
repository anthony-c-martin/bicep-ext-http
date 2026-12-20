package main

import (
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

// Bicep (>= 0.50) launches extensions with an authentication bootstrap frame on stdin, and requires the
// gRPC endpoint to use mutual TLS with the ephemeral identities it contains.
// See https://github.com/Azure/bicep/blob/main/src/Bicep.Local.Rpc/LocalExtensionAuthentication.cs
const (
	bootstrapVersion        = 1
	maxCertificateBytes     = 16 * 1024
	maxKeyNameBytes         = 256
	bootstrapReadTimeout    = 30 * time.Second
	bootstrapHeaderByteSize = 16
)

type extensionAuthentication struct {
	serverCertificate tls.Certificate
	clientCertificate []byte
}

func readBootstrapWithTimeout(input io.Reader) (*extensionAuthentication, error) {
	type result struct {
		auth *extensionAuthentication
		err  error
	}

	done := make(chan result, 1)
	go func() {
		auth, err := readBootstrap(input)
		done <- result{auth, err}
	}()

	select {
	case r := <-done:
		return r.auth, r.err
	case <-time.After(bootstrapReadTimeout):
		return nil, errors.New("timed out reading the authentication bootstrap")
	}
}

func readBootstrap(input io.Reader) (*extensionAuthentication, error) {
	header := make([]byte, bootstrapHeaderByteSize)
	if _, err := io.ReadFull(input, header); err != nil {
		return nil, fmt.Errorf("failed to read authentication bootstrap header: %w", err)
	}

	version := int32(binary.BigEndian.Uint32(header[0:4]))
	serverLength := int32(binary.BigEndian.Uint32(header[4:8]))
	clientLength := int32(binary.BigEndian.Uint32(header[8:12]))
	keyNameLength := int32(binary.BigEndian.Uint32(header[12:16]))

	if version != bootstrapVersion ||
		serverLength <= 0 || serverLength > maxCertificateBytes ||
		clientLength <= 0 || clientLength > maxCertificateBytes ||
		keyNameLength < 0 || keyNameLength > maxKeyNameBytes {
		return nil, errors.New("invalid authentication bootstrap")
	}

	// On Windows, Bicep passes a named CNG key reference rather than an exportable private key.
	if keyNameLength != 0 {
		return nil, errors.New("CNG key references in the authentication bootstrap are not supported")
	}

	serverBytes := make([]byte, serverLength)
	defer clear(serverBytes)
	if _, err := io.ReadFull(input, serverBytes); err != nil {
		return nil, fmt.Errorf("failed to read server identity: %w", err)
	}

	clientBytes := make([]byte, clientLength)
	if _, err := io.ReadFull(input, clientBytes); err != nil {
		return nil, fmt.Errorf("failed to read client identity: %w", err)
	}

	var trailing [1]byte
	if n, err := io.ReadFull(input, trailing[:]); n != 0 {
		return nil, errors.New("unexpected data after authentication bootstrap")
	} else if err != io.EOF {
		return nil, fmt.Errorf("failed to read authentication bootstrap terminator: %w", err)
	}

	privateKey, certificate, err := pkcs12.Decode(serverBytes, "")
	if err != nil {
		return nil, fmt.Errorf("failed to decode server identity: %w", err)
	}

	if _, err := x509.ParseCertificate(clientBytes); err != nil {
		return nil, fmt.Errorf("failed to parse client identity: %w", err)
	}

	return &extensionAuthentication{
		serverCertificate: tls.Certificate{
			Certificate: [][]byte{certificate.Raw},
			PrivateKey:  privateKey,
			Leaf:        certificate,
		},
		clientCertificate: clientBytes,
	}, nil
}

func (a *extensionAuthentication) tlsConfig() *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{a.serverCertificate},
		// The client identity is a self-signed, per-launch certificate, so pin it exactly rather than using a CA pool.
		ClientAuth: tls.RequireAnyClientCert,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 || subtle.ConstantTimeCompare(rawCerts[0], a.clientCertificate) != 1 {
				return errors.New("client certificate does not match the expected identity")
			}
			return nil
		},
	}
}
