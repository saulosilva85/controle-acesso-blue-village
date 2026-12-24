package main

// HTTPS para os computadores clientes. O servidor cria uma autoridade certificadora própria
// (instalada uma vez em cada cliente) e emite o certificado com o nome e os IPs atuais.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func caPath() string { return filepath.Join(dataDir(), "certificado-bluevillage.crt") }

// Faixas de rede interna: a autoridade certificadora só vale para estes endereços.
var privateRanges = []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"}

func localNames() (names []string, ips []net.IP) {
	names = []string{"localhost"}
	if h, err := os.Hostname(); err == nil && h != "" {
		names = append(names, strings.ToLower(h))
	}
	ips = []net.IP{net.IPv4(127, 0, 0, 1)}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
			ips = append(ips, n.IP.To4())
		}
	}
	return
}

func serial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		panic(err)
	}
	return n
}

func newCA(names []string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tpl := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: "Blue Village - Controle de Acesso"},
		NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage:                    x509.KeyUsageCertSign,
		PermittedDNSDomainsCritical: true, PermittedDNSDomains: names,
	}
	for _, r := range privateRanges {
		_, n, _ := net.ParseCIDR(r)
		tpl.PermittedIPRanges = append(tpl.PermittedIPRanges, n)
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	return cert, key, err
}

// loadCA reaproveita a autoridade já instalada nos clientes; só cria outra se
// não existir ou se o nome do computador mudar.
func loadCA(names []string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	keyFile := filepath.Join(dataDir(), "ca.key")
	certPEM, e1 := os.ReadFile(caPath())
	stored, e2 := os.ReadFile(keyFile)
	if e1 == nil && e2 == nil {
		block, _ := pem.Decode(certPEM)
		plain, err := decrypt(string(stored))
		if block != nil && err == nil {
			cert, err1 := x509.ParseCertificate(block.Bytes)
			der, _ := pem.Decode([]byte(plain))
			if err1 == nil && der != nil && !slices.ContainsFunc(names, func(n string) bool { return !slices.Contains(cert.PermittedDNSDomains, n) }) {
				if key, err := x509.ParseECPrivateKey(der.Bytes); err == nil {
					return cert, key, nil
				}
			}
		}
	}
	cert, key, err := newCA(names)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	enc, err := encrypt(string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})))
	if err != nil {
		return nil, nil, err
	}
	if err := os.WriteFile(keyFile, []byte(enc), 0o600); err != nil {
		return nil, nil, err
	}
	return cert, key, os.WriteFile(caPath(), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0o644)
}

func issueCert(ca *x509.Certificate, caKey *ecdsa.PrivateKey, names []string, ips []net.IP) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tpl := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: "Blue Village"},
		NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().AddDate(0, 3, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: names, IPAddresses: ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, err
}

// tlsConfig renova o certificado sozinho quando o IP muda ou a validade se aproxima do fim.
func tlsConfig() (*tls.Config, error) {
	names, _ := localNames()
	ca, caKey, err := loadCA(names)
	if err != nil {
		return nil, err
	}
	mu := make(chan struct{}, 1)
	var current *tls.Certificate
	get := func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		mu <- struct{}{}
		defer func() { <-mu }()
		_, ips := localNames()
		stale := current == nil || time.Until(current.Leaf.NotAfter) < 15*24*time.Hour ||
			slices.ContainsFunc(ips, func(ip net.IP) bool { return current.Leaf.VerifyHostname(ip.String()) != nil })
		if stale {
			c, err := issueCert(ca, caKey, names, ips)
			if err != nil {
				return nil, err
			}
			current = c
		}
		return current, nil
	}
	if _, err := get(nil); err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: get}, nil
}
