//go:build windows

package main

// Modo "computador da portaria": o sistema roda em outro computador da rede.

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
	"github.com/saulosilva85/controle-acesso-blue-village/internal/pareamento"
	"golang.org/x/sys/windows"
)

// isClient: o instalador grava cliente.txt ao lado do programa nos computadores da portaria.
func isClient() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(filepath.Dir(exe), "cliente.txt"))
	return err == nil
}

func serverFile() string {
	dir, _ := os.UserConfigDir()
	return filepath.Join(dir, "BlueVillage", "servidor.txt")
}

func savedServer() string {
	b, err := os.ReadFile(serverFile())
	if err != nil {
		return ""
	}
	host, err := pareamento.Normalize(string(b))
	if err != nil {
		return ""
	}
	return host
}

func saveServer(host string) error {
	if err := os.MkdirAll(filepath.Dir(serverFile()), 0o700); err != nil {
		return err
	}
	return os.WriteFile(serverFile(), []byte(host), 0o600)
}

// trust instala o certificado do servidor para o usuário atual do Windows,
// que exibe a própria pergunta de confirmação.
func trust(cert *x509.Certificate) error {
	store, err := windows.CertOpenStore(windows.CERT_STORE_PROV_SYSTEM_W, 0, 0,
		windows.CERT_SYSTEM_STORE_CURRENT_USER, uintptr(unsafe.Pointer(utf16("ROOT"))))
	if err != nil {
		return err
	}
	defer windows.CertCloseStore(store, 0)
	c, err := windows.CertCreateCertificateContext(windows.X509_ASN_ENCODING, &cert.Raw[0], uint32(len(cert.Raw)))
	if err != nil {
		return err
	}
	defer windows.CertFreeCertificateContext(c)
	return windows.CertAddCertificateContextToStore(store, c, windows.CERT_STORE_ADD_REPLACE_EXISTING, nil)
}

type connector struct {
	w       webview2.WebView
	mu      sync.Mutex
	onSetup bool // as funções abaixo só valem enquanto a tela de conexão está aberta
	host    string
	cert    *x509.Certificate
}

func js(function string, args ...string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		b, _ := json.Marshal(a)
		quoted[i] = string(b)
	}
	return function + "(" + strings.Join(quoted, ",") + ")"
}

func (c *connector) open(host string) {
	c.mu.Lock()
	c.onSetup = false
	c.mu.Unlock()
	c.w.Navigate("https://" + net.JoinHostPort(host, pareamento.HTTPSPort))
}

func (c *connector) setup(address, message string) {
	c.mu.Lock()
	c.onSetup, c.cert = true, nil
	c.mu.Unlock()
	// json.Marshal escapa < e >, então o texto não consegue fechar o script
	c.w.SetHtml(pareamento.SetupPage + "<script>" + js("bvStart", address, message) + "</script>")
}

func (c *connector) active() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.onSetup
}

func (c *connector) connect(input string) {
	if !c.active() {
		return
	}
	go func() {
		show := func(script string) { c.w.Dispatch(func() { c.w.Eval(script) }) }
		host, err := pareamento.Normalize(input)
		if err != nil {
			show(js("fail", err.Error()))
			return
		}
		ctx := context.Background()
		// certificado já instalado neste computador: entra direto
		if pareamento.Ready(ctx, host, pareamento.HTTPSPort, nil) == nil {
			c.w.Dispatch(func() { _ = saveServer(host); c.open(host) })
			return
		}
		cert, err := pareamento.Fetch(ctx, host, pareamento.HTTPPort, pareamento.HTTPSPort)
		if err != nil {
			show(js("fail", err.Error()))
			return
		}
		c.mu.Lock()
		c.host, c.cert = host, cert
		c.mu.Unlock()
		show(js("askCode", pareamento.Code(cert.Raw)))
	}()
}

func (c *connector) confirm() {
	c.mu.Lock()
	host, cert, ok := c.host, c.cert, c.onSetup
	c.mu.Unlock()
	if !ok || cert == nil {
		return
	}
	go func() { // fora da janela, para a pergunta do Windows não travar a tela
		err := trust(cert)
		if err == nil {
			err = saveServer(host)
		}
		if errors.Is(err, windows.ERROR_CANCELLED) {
			err = errors.New("O certificado não foi instalado. Tente novamente e responda Sim.")
		}
		c.w.Dispatch(func() {
			if err != nil {
				c.w.Eval(js("fail", err.Error()))
				return
			}
			c.open(host)
		})
	}()
}

// runClient mostra o sistema do servidor, pedindo o endereço quando necessário.
func runClient(w webview2.WebView, configure bool) {
	c := &connector{w: w}
	_ = w.Bind("bvConnect", c.connect)
	_ = w.Bind("bvConfirm", c.confirm)
	host := savedServer()
	if host == "" || configure {
		c.setup(host, "")
		return
	}
	w.SetHtml(page("Conectando ao servidor " + host + "..."))
	go func() {
		for start := time.Now(); time.Since(start) < 30*time.Second; time.Sleep(2 * time.Second) {
			if pareamento.Ready(context.Background(), host, pareamento.HTTPSPort, nil) == nil {
				w.Dispatch(func() { c.open(host) })
				return
			}
		}
		w.Dispatch(func() {
			c.setup(host, "Não foi possível conectar ao servidor. Verifique se ele está ligado, ou corrija o IP.")
		})
	}()
}
