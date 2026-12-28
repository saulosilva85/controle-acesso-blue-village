//go:build windows

// Aplicativo de janela do Blue Village: mostra o sistema sem precisar abrir um navegador.
// No servidor abre o serviço local; no computador da portaria conecta ao servidor pela rede.
package main

import (
	"net/http"
	"os"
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
	postMessage   = user32.NewProc("PostMessageW")
)

const (
	swMaximize = 3
	swRestore  = 9
	wmClose    = 0x10
)

func init() { runtime.LockOSThread() } // a janela precisa ficar sempre na mesma thread

func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

// activateExisting traz para a frente a janela já aberta, em vez de abrir outra.
func activateExisting(replace bool) bool {
	_, err := windows.CreateMutex(nil, false, utf16("BlueVillageControleAcessoJanela"))
	if err != windows.ERROR_ALREADY_EXISTS {
		return false
	}
	if hwnd, _, _ := findWindow.Call(uintptr(unsafe.Pointer(utf16("webview"))), uintptr(unsafe.Pointer(utf16(title)))); hwnd != 0 {
		if replace { // "Configurar servidor" com o sistema aberto: fecha a janela antiga
			postMessage.Call(hwnd, wmClose, 0, 0)
			return false
		}
		showWindow.Call(hwnd, swRestore)
		setForeground.Call(hwnd)
	}
	return true
}

// useBrowser é a alternativa quando o componente de janela do Windows não está instalado.
func useBrowser(client bool) {
	next := " Por enquanto, o sistema será aberto no navegador."
	if client {
		next = ""
	}
	_, _ = windows.MessageBox(0, utf16("Este computador não tem o componente Microsoft Edge WebView2 Runtime, "+
		"necessário para abrir o sistema em janela própria.\n\nInstale-o a partir do site da Microsoft."+next), utf16(title), windows.MB_OK|windows.MB_ICONWARNING)
	if !client {
		_ = windows.ShellExecute(0, utf16("open"), utf16(address), nil, nil, windows.SW_SHOWNORMAL)
	}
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
	client := isClient()
	configure := client && len(os.Args) > 1 && os.Args[1] == "-config"
	if activateExisting(configure) {
		return
	}
	if v, err := webviewloader.GetInstalledVersion(); err != nil || v == "" {
		useBrowser(client)
		return
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus:     true,
		WindowOptions: webview2.WindowOptions{Title: title, Width: 1200, Height: 800, IconId: iconID, Center: true},
	})
	if w == nil {
		useBrowser(client)
		return
	}
	defer w.Destroy()
	w.SetSize(900, 600, webview2.HintMin)
	showWindow.Call(uintptr(w.Window()), swMaximize)

	if !client {
		// só no servidor: a janela de pastas do Windows mostra os discos deste computador
		var picking atomic.Bool
		_ = w.Bind("bvPickFolder", func() {
			if !picking.CompareAndSwap(false, true) {
				return
			}
			owner := uintptr(w.Window())
			go func() {
				defer picking.Store(false)
				if path := pickFolder(owner, "Escolha a pasta do backup"); path != "" {
					w.Dispatch(func() { w.Eval(js("bvFolderChosen", path)) })
				}
			}()
		})
	}

	switch {
	case client:
		runClient(w, configure)
	case serverReady():
		w.Navigate(address)
	default:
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
