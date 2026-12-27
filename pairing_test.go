package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/saulosilva85/controle-acesso-blue-village/internal/pareamento"
)

func TestPareamento(t *testing.T) {
	t.Setenv("BV_DATA", t.TempDir())
	app := newApp(context.Background(), Config{})
	secure := app.startHTTPS("127.0.0.1:0", app.routes())
	if secure == nil {
		t.Fatal("HTTPS não iniciou")
	}
	defer secure.Close()
	plain := httptest.NewServer(app.routes())
	defer plain.Close()
	_, port, _ := net.SplitHostPort(plain.Listener.Addr().String())
	ctx := context.Background()

	if pareamento.Ready(ctx, "127.0.0.1", app.httpsPort(), nil) == nil {
		t.Fatal("certificado ainda não instalado não deveria ser aceito")
	}
	cert, err := pareamento.Fetch(ctx, "127.0.0.1", port, app.httpsPort())
	if err != nil {
		t.Fatal(err)
	}
	if len(pareamento.Code(cert.Raw)) != 19 {
		t.Fatal("código: " + pareamento.Code(cert.Raw))
	}

	// outra autoridade, sem as restrições, nunca é instalada
	fake := httptest.NewTLSServer(http.NotFoundHandler())
	defer fake.Close()
	if pareamento.CheckCA(fake.Certificate()) == nil {
		t.Fatal("certificado estranho aceito")
	}
	broad, _, err := newCA([]string{"com"})
	if err != nil {
		t.Fatal(err)
	}
	if pareamento.CheckCA(broad) == nil {
		t.Fatal("autoridade para qualquer site .com aceita")
	}

	for in, want := range map[string]string{" https://192.168.0.10:8443/ ": "192.168.0.10", "PC-Portaria": "pc-portaria", "10.0.0.5": "10.0.0.5"} {
		if got, err := pareamento.Normalize(in); err != nil || got != want {
			t.Fatalf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "8.8.8.8", "site.com", "192.168.0", "a b"} {
		if _, err := pareamento.Normalize(bad); err == nil {
			t.Fatalf("aceitou %q", bad)
		}
	}
}
