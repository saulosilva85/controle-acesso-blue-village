package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// DPAPI no escopo da máquina: o arquivo da chave não abre em outro computador.
const dpapiFlags = windows.CRYPTPROTECT_LOCAL_MACHINE | windows.CRYPTPROTECT_UI_FORBIDDEN

func blob(b []byte) *windows.DataBlob {
	return &windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
}

func takeBlob(b windows.DataBlob) []byte {
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(b.Data)))
	return append([]byte(nil), unsafe.Slice(b.Data, b.Size)...)
}

func protectKey(key []byte) ([]byte, error) {
	var out windows.DataBlob
	if err := windows.CryptProtectData(blob(key), nil, nil, 0, nil, dpapiFlags, &out); err != nil {
		return nil, err
	}
	return takeBlob(out), nil
}

func unprotectKey(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, windows.ERROR_INVALID_DATA
	}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(blob(data), nil, nil, 0, nil, dpapiFlags, &out); err != nil {
		return nil, err
	}
	return takeBlob(out), nil
}
