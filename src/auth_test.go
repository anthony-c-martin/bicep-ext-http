package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	extension "bicep_local_providers/http/bicep.azure.com/protos/extension"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"software.sslmate.com/src/go-pkcs12"
)

func createCertificate(t *testing.T, name string, usage x509.ExtKeyUsage) (*ecdsa.PrivateKey, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-5 * time.Minute),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return key, cert
}

func buildBootstrap(t *testing.T, server []byte, client []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, v := range []int32{bootstrapVersion, int32(len(server)), int32(len(client)), 0} {
		binary.Write(&buf, binary.BigEndian, v)
	}
	buf.Write(server)
	buf.Write(client)
	return buf.Bytes()
}

type failedBootstrapReader struct {
	err error
}

func (r failedBootstrapReader) Read([]byte) (int, error) {
	return 0, r.err
}

func TestReadBootstrapRejectsInvalidFrames(t *testing.T) {
	serverKey, serverCert := createCertificate(t, "server", x509.ExtKeyUsageServerAuth)
	_, clientCert := createCertificate(t, "client", x509.ExtKeyUsageClientAuth)
	pfx, err := pkcs12.Modern.Encode(serverKey, serverCert, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	valid := buildBootstrap(t, pfx, clientCert.Raw)
	if _, err := readBootstrap(bytes.NewReader(valid)); err != nil {
		t.Fatalf("expected valid bootstrap to parse: %v", err)
	}

	wrongVersion := bytes.Clone(valid)
	binary.BigEndian.PutUint32(wrongVersion, 2)

	withKeyName := bytes.Clone(valid)
	binary.BigEndian.PutUint32(withKeyName[12:], 4)

	cases := map[string][]byte{
		"truncated":     valid[:len(valid)-1],
		"trailing data": append(bytes.Clone(valid), 0),
		"wrong version": wrongVersion,
		"key name":      withKeyName,
	}
	for name, input := range cases {
		if _, err := readBootstrap(bytes.NewReader(input)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}

	readErr := errors.New("stdin read failed")
	input := io.MultiReader(bytes.NewReader(valid), failedBootstrapReader{readErr})
	if _, err := readBootstrap(input); !errors.Is(err, readErr) {
		t.Errorf("expected stdin error instead of EOF, got %v", err)
	}
}

func TestServerRequiresExpectedClientCertificate(t *testing.T) {
	serverKey, serverCert := createCertificate(t, "server", x509.ExtKeyUsageServerAuth)
	clientKey, clientCert := createCertificate(t, "client", x509.ExtKeyUsageClientAuth)
	otherKey, otherCert := createCertificate(t, "other", x509.ExtKeyUsageClientAuth)
	pfx, err := pkcs12.Modern.Encode(serverKey, serverCert, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	auth, err := readBootstrap(bytes.NewReader(buildBootstrap(t, pfx, clientCert.Raw)))
	if err != nil {
		t.Fatal(err)
	}

	// t.TempDir() can exceed the unix socket path length limit on macOS.
	dir, err := os.MkdirTemp("", "bicep-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(auth.tlsConfig())))
	extension.RegisterBicepExtensionServer(server, newServer())
	go server.Serve(listener)
	defer server.Stop()

	ping := func(key *ecdsa.PrivateKey, cert *x509.Certificate) error {
		roots := x509.NewCertPool()
		roots.AddCert(serverCert)
		creds := credentials.NewTLS(&tls.Config{
			ServerName:   "localhost",
			RootCAs:      roots,
			Certificates: []tls.Certificate{{Certificate: [][]byte{cert.Raw}, PrivateKey: key}},
		})
		conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(creds))
		if err != nil {
			return err
		}
		defer conn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err = extension.NewBicepExtensionClient(conn).Ping(ctx, &extension.Empty{})
		return err
	}

	if err := ping(clientKey, clientCert); err != nil {
		t.Fatalf("expected ping with the bootstrapped client certificate to succeed: %v", err)
	}
	if err := ping(otherKey, otherCert); err == nil {
		t.Fatal("expected ping with an unexpected client certificate to fail")
	}
}
