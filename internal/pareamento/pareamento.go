// Package pareamento liga o aplicativo do computador da portaria ao servidor:
// valida o endereço, obtém o certificado do servidor e confere se ele é seguro de instalar.
package pareamento

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	HTTPPort  = "8080"
	HTTPSPort = "8443"
	caName    = "Blue Village - Controle de Acesso"
)

var computerName = regexp.MustCompile(`^[a-z0-9_-]{1,63}$`)

// Normalize aceita o que a pessoa digitar (IP, nome do computador ou endereço completo)
// e devolve só o servidor. Apenas endereços da rede interna são aceitos.
func Normalize(input string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(input))
	if _, rest, ok := strings.Cut(s, "://"); ok {
		s = rest
	}
	s, _, _ = strings.Cut(s, "/")
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	if ip := net.ParseIP(s); ip != nil {
		if ip.To4() != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
			return ip.String(), nil
		}
		return "", errors.New("Use o IP da rede interna do servidor (ex.: 192.168.0.10).")
	}
	if !computerName.MatchString(s) || strings.Trim(s, "0123456789") == "" {
		return "", errors.New("Informe o IP (ex.: 192.168.0.10) ou o nome do computador servidor.")
	}
	return s, nil
}

// CheckCA só aceita a autoridade certificadora gerada por este sistema, que vale
// apenas para endereços internos. Qualquer outro certificado não é instalado.
func CheckCA(c *x509.Certificate) error {
	refused := errors.New("O certificado recebido não é o do sistema Blue Village. Nada foi instalado.")
	if c.Subject.CommonName != caName || !c.IsCA || !c.BasicConstraintsValid || !c.MaxPathLenZero ||
		!c.PermittedDNSDomainsCritical || len(c.PermittedDNSDomains) == 0 || len(c.PermittedIPRanges) == 0 ||
		c.CheckSignatureFrom(c) != nil {
		return refused
	}
	for _, d := range c.PermittedDNSDomains {
		if !computerName.MatchString(d) || d == "com" || d == "br" || d == "net" || d == "org" {
			return refused
		}
	}
	for _, r := range c.PermittedIPRanges {
		last := make(net.IP, len(r.IP))
		for i := range r.IP {
			last[i] = r.IP[i] | ^r.Mask[i]
		}
		internal := func(ip net.IP) bool { return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() }
		ones, _ := r.Mask.Size()
		if ones < 8 || !internal(r.IP) || !internal(last) {
			return refused
		}
	}
	return nil
}

// Code é o código curto que a pessoa compara com o mostrado no servidor.
func Code(der []byte) string {
	s := sha256.Sum256(der)
	return fmt.Sprintf("%X-%X-%X-%X", s[0:2], s[2:4], s[4:6], s[6:8])
}

func client(roots *x509.CertPool) *http.Client {
	return &http.Client{
		Timeout:       6 * time.Second,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func get(ctx context.Context, c *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	r, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("resposta %d", r.StatusCode)
	}
	return io.ReadAll(io.LimitReader(r.Body, 64<<10))
}

// Ready informa se o sistema responde com um certificado confiável.
// roots nil usa os certificados instalados no Windows.
func Ready(ctx context.Context, host, httpsPort string, roots *x509.CertPool) error {
	_, err := get(ctx, client(roots), "https://"+net.JoinHostPort(host, httpsPort)+"/api/status")
	return err
}

// Fetch obtém o certificado do servidor, confere e testa a conexão segura com ele.
func Fetch(ctx context.Context, host, httpPort, httpsPort string) (*x509.Certificate, error) {
	data, err := get(ctx, client(nil), "http://"+net.JoinHostPort(host, httpPort)+"/certificado")
	if err != nil {
		return nil, errors.New("Não encontrei o sistema em " + host + ". Confira o IP, se o servidor está ligado e se os dois computadores estão na mesma rede.")
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("O servidor não enviou um certificado válido.")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, errors.New("O servidor não enviou um certificado válido.")
	}
	if err := CheckCA(cert); err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	if err := Ready(ctx, host, httpsPort, pool); err != nil {
		return nil, errors.New("A conexão segura com " + host + " falhou (porta " + httpsPort + "). Confira o firewall e a data e hora dos dois computadores.")
	}
	return cert, nil
}
