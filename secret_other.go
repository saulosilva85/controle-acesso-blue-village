//go:build !windows

package main

// Fora do Windows (desenvolvimento) a chave fica protegida apenas pelas permissões do arquivo.
func protectKey(key []byte) ([]byte, error)    { return key, nil }
func unprotectKey(data []byte) ([]byte, error) { return data, nil }
