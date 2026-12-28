package main

// Backup ao sair: quando um funcionário clica em "Sair", o servidor grava um backup
// na pasta escolhida pelo administrador. O arquivo nunca passa pelo navegador.

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const exitPrefix = "saida-bluevillage"

func (a *App) exitBackupStatus(w http.ResponseWriter, _ *http.Request, u User) error {
	dir := a.config().ExitBackupDir
	out := map[string]any{"enabled": dir != ""}
	if u.Role == "admin" {
		out["folder"] = dir
	}
	writeJSON(w, 200, out)
	return nil
}

func (a *App) setExitBackup(w http.ResponseWriter, r *http.Request, _ User) error {
	var in struct{ Folder string }
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Folder != "" {
		if !filepath.IsAbs(in.Folder) {
			return bad("Escolha uma pasta válida.")
		}
		in.Folder = filepath.Clean(in.Folder)
		f, err := os.CreateTemp(in.Folder, "teste-*.tmp")
		if err != nil {
			return bad("O sistema não consegue gravar nesta pasta. Escolha outra.")
		}
		f.Close()
		_ = os.Remove(f.Name())
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	cfg := a.cfg
	cfg.ExitBackupDir = in.Folder
	if err := saveConfig(cfg); err != nil {
		return err
	}
	a.cfg = cfg
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

func (a *App) runExitBackup(w http.ResponseWriter, r *http.Request, u User) error {
	dir := a.config().ExitBackupDir
	if dir == "" {
		writeJSON(w, 200, map[string]bool{"ok": true})
		return nil
	}
	a.exitMu.Lock()
	defer a.exitMu.Unlock()
	// a pasta não é recriada: se o pendrive ou HD saiu, o usuário precisa saber
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		log.Println("backup ao sair: pasta indisponível:", dir)
		return bad("A pasta de backup não está disponível. Avise o administrador.")
	}
	if err := a.saveBackupIn(context.WithoutCancel(r.Context()), dir, exitPrefix); err != nil {
		log.Println("backup ao sair:", err)
		return bad("Não foi possível gravar o backup (verifique o espaço em disco). Avise o administrador.")
	}
	log.Println("backup ao sair realizado por", u.Username)
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

type folderList struct {
	Path    string   `json:"path"` // vazio = lista de discos
	Parent  string   `json:"parent"`
	Folders []string `json:"folders"`
}

// listFolders permite escolher uma pasta do servidor, mesmo a partir de um computador cliente.
func (a *App) listFolders(w http.ResponseWriter, r *http.Request, _ User) error {
	out := folderList{Folders: []string{}}
	path := r.URL.Query().Get("path")
	if path == "" && runtime.GOOS == "windows" {
		for c := 'C'; c <= 'Z'; c++ {
			if _, err := os.Stat(string(c) + `:\`); err == nil {
				out.Folders = append(out.Folders, string(c)+`:\`)
			}
		}
		writeJSON(w, 200, out)
		return nil
	}
	if path == "" {
		path = "/"
	}
	if !filepath.IsAbs(path) {
		return bad("Pasta inválida.")
	}
	out.Path = filepath.Clean(path)
	if p := filepath.Dir(out.Path); p != out.Path {
		out.Parent = p
	}
	entries, err := os.ReadDir(out.Path)
	if err != nil {
		return bad("Não foi possível abrir esta pasta.")
	}
	for _, e := range entries {
		if n := e.Name(); e.IsDir() && !strings.HasPrefix(n, "$") && !strings.HasPrefix(n, ".") && n != "System Volume Information" {
			out.Folders = append(out.Folders, n)
		}
	}
	writeJSON(w, 200, out)
	return nil
}

func (a *App) createFolder(w http.ResponseWriter, r *http.Request, _ User) error {
	var in struct{ Path, Name string }
	if err := decode(r, &in); err != nil {
		return err
	}
	name := strings.TrimSpace(in.Name)
	if !filepath.IsAbs(in.Path) || name == "" || name == "." || name == ".." || strings.ContainsAny(name, `\/:*?"<>|`) {
		return bad("Informe um nome de pasta válido.")
	}
	full := filepath.Join(in.Path, name)
	if err := os.Mkdir(full, 0o700); err != nil {
		return bad("Não foi possível criar a pasta (ela já existe?).")
	}
	writeJSON(w, 200, map[string]string{"path": full})
	return nil
}
