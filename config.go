package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Config fica em %ProgramData%\BlueVillage\config.json no Windows.
type Config struct {
	Listen           string `json:"listen"`
	ListenTLS        string `json:"listen_tls"` // HTTPS para os computadores da rede
	DatabaseURL      string `json:"database_url"`
	IntegrationToken string `json:"integration_token"`
	// backup agendado; pasta vazia = desativado
	BackupDir   string    `json:"backup_dir,omitempty"`
	BackupTime  string    `json:"backup_time,omitempty"` // HH:MM, horário do servidor
	BackupSince time.Time `json:"backup_since"`
	BackupLast  time.Time `json:"backup_last"`
	BackupError string    `json:"backup_error,omitempty"`
}

func dataDir() string {
	if d := os.Getenv("BV_DATA"); d != "" {
		return d
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("ProgramData"), "BlueVillage")
	}
	return "./data"
}

func configPath() string { return filepath.Join(dataDir(), "config.json") }

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func loadConfig() (Config, error) {
	c := Config{Listen: ":8080", ListenTLS: ":8443"}
	if err := os.MkdirAll(dataDir(), 0o700); err != nil {
		return c, err
	}
	b, err := os.ReadFile(configPath())
	if errors.Is(err, os.ErrNotExist) {
		c.IntegrationToken = randomHex(24)
		return c, saveConfig(c)
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, err
	}
	stored := c.DatabaseURL
	if c.DatabaseURL, err = decrypt(stored); err != nil {
		// chave de outro computador ou perdida: refaz a configuração inicial
		log.Println("não foi possível ler a senha do banco:", err)
		c.DatabaseURL = ""
		return c, nil
	}
	if stored != "" && !strings.HasPrefix(stored, encPrefix) {
		return c, saveConfig(c) // criptografa instalações antigas
	}
	return c, nil
}

// saveConfig grava a conexão (que contém a senha do banco) criptografada.
func saveConfig(c Config) error {
	var err error
	if c.DatabaseURL, err = encrypt(c.DatabaseURL); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(configPath(), b, 0o600)
}
