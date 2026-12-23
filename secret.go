package main

// Criptografia reversível (AES-256-GCM) das senhas que o sistema precisa reutilizar:
// a do PostgreSQL e as dos leitores faciais. As senhas de login usam bcrypt (sem volta).

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const encPrefix = "enc:v1:"

var keyMu sync.Mutex

// secretKey lê (ou cria) a chave do servidor. No Windows ela é protegida pela DPAPI.
func secretKey() ([]byte, error) {
	keyMu.Lock()
	defer keyMu.Unlock()
	if err := os.MkdirAll(dataDir(), 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dataDir(), "secret.key")
	b, err := os.ReadFile(path)
	if err == nil {
		return unprotectKey(b)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	protected, err := protectKey(key)
	if err != nil {
		return nil, err
	}
	return key, os.WriteFile(path, protected, 0o600)
}

func newGCM() (cipher.AEAD, error) {
	key, err := secretKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func encrypt(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	g, err := newGCM()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return encPrefix + base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, []byte(plain), nil)), nil
}

// decrypt devolve o texto original; valores antigos (sem prefixo) são devolvidos como estão.
func decrypt(value string) (string, error) {
	data, ok := strings.CutPrefix(value, encPrefix)
	if !ok {
		return value, nil
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return "", err
	}
	g, err := newGCM()
	if err != nil {
		return "", err
	}
	if len(raw) < g.NonceSize() {
		return "", errors.New("valor criptografado inválido")
	}
	out, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], nil)
	return string(out), err
}
