//go:build windows

package main

// Janela padrão do Windows para escolher uma pasta (IFileOpenDialog).

import (
	"errors"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	coCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")

	clsidFileOpenDialog = windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidFileOpenDialog   = windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
)

// posições dos métodos nas tabelas virtuais das interfaces COM
const (
	comRelease     = 2
	dlgShow        = 3
	dlgSetOptions  = 9
	dlgGetOptions  = 10
	dlgSetTitle    = 17
	dlgGetResult   = 20
	itemGetName    = 5
	fosPickFolders = 0x20
	fosFileSystem  = 0x40
	sigdnFilePath  = 0x80058000
)

type comObject struct{ vtbl *[32]uintptr }

//go:uintptrescapes
func (o *comObject) call(method int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(o.vtbl[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return r
}

// pickFolder devolve a pasta escolhida, ou vazio se a pessoa cancelar.
func pickFolder(owner uintptr, title string) string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	if err == nil || errors.Is(err, syscall.Errno(1)) { // 1 = já iniciado nesta thread
		defer windows.CoUninitialize()
	}
	var dialog *comObject
	hr, _, _ := coCreateInstance.Call(uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0, 1, // no próprio processo
		uintptr(unsafe.Pointer(&iidFileOpenDialog)), uintptr(unsafe.Pointer(&dialog)))
	if hr != 0 || dialog == nil {
		return ""
	}
	defer dialog.call(comRelease)
	var options uint32
	dialog.call(dlgGetOptions, uintptr(unsafe.Pointer(&options)))
	dialog.call(dlgSetOptions, uintptr(options|fosPickFolders|fosFileSystem))
	dialog.call(dlgSetTitle, uintptr(unsafe.Pointer(utf16(title))))
	if dialog.call(dlgShow, owner) != 0 {
		return ""
	}
	var item *comObject
	if dialog.call(dlgGetResult, uintptr(unsafe.Pointer(&item))) != 0 || item == nil {
		return ""
	}
	defer item.call(comRelease)
	var path *uint16
	if item.call(itemGetName, sigdnFilePath, uintptr(unsafe.Pointer(&path))) != 0 || path == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(path))
	return windows.UTF16PtrToString(path)
}
