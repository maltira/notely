package mailer

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func selfSignedCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "smtp.test.local"},
		DNSNames:     []string{"smtp.test.local", "localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, pool
}

func TestSMTPSenderNegotiatesSTARTTLSBeforeAuth(t *testing.T) {
	cert, pool := selfSignedCert(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	var sawSTARTTLS atomic.Bool
	var sawAuthAfterTLS atomic.Bool
	var gotData atomic.Value

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		r := bufio.NewReader(conn)
		writeLine := func(c net.Conn, s string) { _, _ = c.Write([]byte(s + "\r\n")) }

		writeLine(conn, "220 smtp.test.local ESMTP")
		inTLS := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			upper := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(upper, "EHLO "):
				writeLine(conn, "250-smtp.test.local")
				if !inTLS {
					writeLine(conn, "250-STARTTLS")
				}
				writeLine(conn, "250 AUTH PLAIN")
			case upper == "STARTTLS":
				sawSTARTTLS.Store(true)
				writeLine(conn, "220 Ready to start TLS")
				tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
				if err := tlsConn.Handshake(); err != nil {
					return
				}
				conn = tlsConn
				r = bufio.NewReader(conn)
				inTLS = true
			case strings.HasPrefix(upper, "AUTH PLAIN"):
				if inTLS {
					sawAuthAfterTLS.Store(true)
					writeLine(conn, "235 Authentication successful")
				} else {
					writeLine(conn, "530 Must issue STARTTLS first")
				}
			case strings.HasPrefix(upper, "MAIL FROM:"):
				writeLine(conn, "250 OK")
			case strings.HasPrefix(upper, "RCPT TO:"):
				writeLine(conn, "250 OK")
			case upper == "DATA":
				writeLine(conn, "354 End data with <CR><LF>.<CR><LF>")
				var b strings.Builder
				for {
					dl, err := r.ReadString('\n')
					if err != nil || strings.TrimRight(dl, "\r\n") == "." {
						break
					}
					b.WriteString(dl)
				}
				gotData.Store(b.String())
				writeLine(conn, "250 Queued")
			case upper == "QUIT":
				writeLine(conn, "221 Bye")
				return
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	sender := NewSMTPSender(host, port, "noreply@notely.local", "secret-pass")
	sender.tlsConfig = &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}

	if err := sender.SendTwoFactorCode(context.Background(), "alice@example.com", "123456"); err != nil {
		t.Fatalf("SendTwoFactorCode with STARTTLS failed: %v", err)
	}
	if !sawSTARTTLS.Load() || !sawAuthAfterTLS.Load() {
		t.Fatalf("expected STARTTLS before AUTH PLAIN (starttls=%v authAfterTLS=%v)", sawSTARTTLS.Load(), sawAuthAfterTLS.Load())
	}
	rawMsg, _ := gotData.Load().(string)
	if !strings.Contains(rawMsg, "Subject: =?utf-8?q?") || !strings.Contains(rawMsg, "123456") {
		t.Fatalf("unexpected MIME payload: %q", rawMsg)
	}

	// header injection через CRLF должен отклоняться до подключения
	if err := sender.SendTwoFactorCode(context.Background(), "bad\r\nBcc: evil@x.com", "123456"); err == nil {
		t.Fatal("expected CRLF header injection to be rejected")
	}
}
