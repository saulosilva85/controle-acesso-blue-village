//go:build windows

// Aplicativo de janela do Blue Village: mostra o sistema (que roda como serviço do
// Windows neste computador) sem precisar abrir um navegador.
package main

import (
	"net/http"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

const (
	title   = "Blue Village - Controle de acesso"
	address = "http://localhost:8080"
	iconID  = 2 // ícone gravado em rsrc_windows_amd64.syso
)

var (
	user32        = windows.NewLazySystemDLL("user32.dll")
	findWindow    = user32.NewProc("FindWindowW")
	showWindow    = user32.NewProc("ShowWindow")
	setForeground = user32.NewProc("SetForegroundWindow")
)

const (
	swMaximize = 3
	swRestore  = 9
)

func init() { runtime.LockOSThread() } // a janela precisa ficar sempre na mesma thread

func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

// activateExisting traz para a frente a janela já aberta, em vez de abrir outra.
func activateExisting() bool {
	_, err := windows.CreateMutex(nil, false, utf16("BlueVillageControleAcessoJanela"))
	if err != windows.ERROR_ALREADY_EXISTS {
		return false
	}
	if hwnd, _, _ := findWindow.Call(uintptr(unsafe.Pointer(utf16("webview"))), uintptr(unsafe.Pointer(utf16(title)))); hwnd != 0 {
		showWindow.Call(hwnd, swRestore)
		setForeground.Call(hwnd)
	}
	return true
}

// useBrowser é a alternativa quando o componente de janela do Windows não está instalado.
func useBrowser() {
	_, _ = windows.MessageBox(0, utf16("Este computador não tem o componente Microsoft Edge WebView2 Runtime, "+
		"necessário para abrir o sistema em janela própria.\n\nInstale-o a partir do site da Microsoft. "+
		"Por enquanto, o sistema será aberto no navegador."), utf16(title), windows.MB_OK|windows.MB_ICONWARNING)
	_ = windows.ShellExecute(0, utf16("open"), utf16(address), nil, nil, windows.SW_SHOWNORMAL)
}

func page(message string) string {
	return `<!doctype html><meta charset="utf-8"><body style="margin:0;height:100vh;display:flex;align-items:center;` +
		`justify-content:center;text-align:center;background:#0f1b2d;color:#e6eefb;font:18px Segoe UI,sans-serif">` +
		`<div><h2 style="color:#4aa3f5">Blue Village Residence</h2><p>` + message + `</p></div>`
}

func serverReady() bool {
	c := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	r, err := c.Get(address + "/api/status")
	if err != nil {
		return false
	}
	r.Body.Close()
	return r.StatusCode == http.StatusOK
}

func main() {
	if activateExisting() {
		return
	}
	if v, err := webviewloader.GetInstalledVersion(); err != nil || v == "" {
		useBrowser()
		return
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus:     true,
		WindowOptions: webview2.WindowOptions{Title: title, Width: 1200, Height: 800, IconId: iconID, Center: true},
	})
	if w == nil {
		useBrowser()
		return
	}
	defer w.Destroy()
	w.SetSize(900, 600, webview2.HintMin)
	showWindow.Call(uintptr(w.Window()), swMaximize)

	if serverReady() {
		w.Navigate(address)
	} else {
		// logo após ligar o computador o serviço pode demorar um pouco
		w.SetHtml(page("Iniciando o sistema..."))
		go func() {
			var opened, warned atomic.Bool
			for start := time.Now(); !opened.Load(); time.Sleep(2 * time.Second) {
				switch {
				case serverReady():
					w.Dispatch(func() {
						if !opened.Swap(true) {
							w.Navigate(address)
						}
					})
				case time.Since(start) > time.Minute:
					w.Dispatch(func() {
						if !opened.Load() && !warned.Swap(true) {
							w.SetHtml(page("O sistema ainda não respondeu. Verifique se o serviço " +
								"<b>Blue Village - Controle de Acesso</b> está iniciado em services.msc."))
						}
					})
				}
			}
		}()
	}
	w.Run()
}
