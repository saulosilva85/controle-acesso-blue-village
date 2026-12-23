package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

// Config fica em %ProgramData%\BlueVillage\config.json no Windows.
type Config struct {
	Listen           string `json:"listen"`
	DatabaseURL      string `json:"database_url"`
	IntegrationToken string `json:"integration_token"`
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
	c := Config{Listen: ":8080"}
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
	return c, json.Unmarshal(b, &c)
}

func saveConfig(c Config) error {
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(configPath(), b, 0o600)
}
