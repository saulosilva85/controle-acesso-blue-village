package main

// Backup agendado: o servidor grava um backup todos os dias, no horário e na pasta
// escolhidos pelo administrador, mesmo sem ninguém usando o sistema.

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	autoPrefix = "auto-bluevillage"
	retryAfter = 10 * time.Minute
)

// lastSchedule devolve o horário agendado mais recente (hoje ou ontem).
func lastSchedule(now time.Time, hhmm string) (time.Time, bool) {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		return time.Time{}, false
	}
	s := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	if s.After(now) {
		s = s.AddDate(0, 0, -1)
	}
	return s, true
}

// backupTick faz o backup se o horário chegou. Se o servidor estava desligado na hora,
// faz assim que voltar; se falhar, tenta de novo a cada 10 minutos.
func (a *App) backupTick(ctx context.Context, now time.Time) {
	cfg := a.config()
	due, ok := lastSchedule(now, cfg.BackupTime)
	if !ok || cfg.BackupDir == "" || !cfg.BackupSince.Before(due) || !cfg.BackupLast.Before(due) || a.pool() == nil {
		return
	}
	a.exitMu.Lock()
	wait := now.Sub(a.backupTried) < retryAfter
	if !wait {
		a.backupTried = now
	}
	a.exitMu.Unlock()
	if wait {
		return
	}
	a.restore.RLock()
	defer a.restore.RUnlock()
	message := ""
	// a pasta não é recriada: se o pendrive ou HD saiu, o administrador precisa saber
	if st, err := os.Stat(cfg.BackupDir); err != nil || !st.IsDir() {
		message = "A pasta de backup não está disponível."
	} else if err := a.saveBackupIn(ctx, cfg.BackupDir, autoPrefix); err != nil {
		log.Println("backup agendado:", err)
		message = "Não foi possível gravar o backup. Verifique o espaço em disco e o arquivo de log."
	}
	if message == "" {
		a.audit(ctx, systemUser, "Backup agendado realizado", cfg.BackupDir)
	} else if message != cfg.BackupError { // não repete a cada nova tentativa
		a.audit(ctx, systemUser, "Backup agendado falhou", message)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.BackupDir != cfg.BackupDir || a.cfg.BackupTime != cfg.BackupTime {
		return // o agendamento mudou enquanto o backup era gravado
	}
	a.cfg.BackupError = message
	if message == "" {
		a.cfg.BackupLast = now
		log.Println("backup agendado gravado em", cfg.BackupDir)
	}
	if err := saveConfig(a.cfg); err != nil {
		log.Println("backup agendado:", err)
	}
}

func (a *App) scheduledBackups(ctx context.Context) {
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			guard("backup agendado", func() { a.backupTick(ctx, time.Now()) })
		}
	}
}

func (a *App) backupSchedule(w http.ResponseWriter, _ *http.Request, _ User) error {
	c := a.config()
	out := map[string]any{"folder": c.BackupDir, "time": c.BackupTime, "error": c.BackupError, "last": ""}
	if !c.BackupLast.IsZero() {
		out["last"] = c.BackupLast.Format("02/01/2006 às 15:04")
	}
	writeJSON(w, 200, out)
	return nil
}

func (a *App) setBackupSchedule(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct{ Folder, Time string }
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Folder != "" || in.Time != "" {
		if !filepath.IsAbs(in.Folder) {
			return bad("Escolha a pasta do backup.")
		}
		if _, ok := lastSchedule(time.Now(), in.Time); !ok {
			return bad("Escolha o horário do backup.")
		}
		in.Folder = filepath.Clean(in.Folder)
		f, err := os.CreateTemp(in.Folder, "teste-*.tmp")
		if err != nil {
			return bad("O sistema não consegue gravar nesta pasta. Escolha outra.")
		}
		f.Close()
		_ = os.Remove(f.Name())
	}
	action, detail := "Agendou o backup", "todos os dias às "+in.Time+" em "+in.Folder
	if in.Folder == "" {
		action, detail = "Desativou o backup agendado", ""
	}
	a.mu.Lock()
	cfg := a.cfg
	cfg.BackupDir, cfg.BackupTime, cfg.BackupError = in.Folder, in.Time, ""
	cfg.BackupSince = time.Now() // vale a partir do próximo horário
	err := saveConfig(cfg)
	if err == nil {
		a.cfg = cfg
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	a.audit(r.Context(), who(u), action, detail)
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
