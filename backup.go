package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

const backupFormat = 1

type manifest struct {
	App     string    `json:"app"`
	Format  int       `json:"format"`
	Created time.Time `json:"created"`
}

// writeBackup grava um .zip com todas as tabelas (visão consistente, sem depender do pg_dump).
func (a *App) writeBackup(ctx context.Context, w io.Writer) error {
	tx, err := a.pool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	z := zip.NewWriter(w)
	f, err := z.Create("manifest.json")
	if err != nil {
		return err
	}
	if err := json.NewEncoder(f).Encode(manifest{"bluevillage", backupFormat, time.Now()}); err != nil {
		return err
	}
	for _, t := range tables {
		var data []byte
		if err := tx.QueryRow(ctx, "SELECT coalesce(json_agg(t),'[]') FROM "+t+" t").Scan(&data); err != nil {
			return err
		}
		f, err := z.Create(t + ".json")
		if err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			return err
		}
	}
	return z.Close()
}

func (a *App) saveBackupFile(ctx context.Context, prefix string) error {
	dir := filepath.Join(dataDir(), "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := a.writeBackup(ctx, &buf); err != nil {
		return err
	}
	name := filepath.Join(dir, prefix+"-"+time.Now().Format("20060102-150405")+".zip")
	if err := os.WriteFile(name, buf.Bytes(), 0o600); err != nil {
		return err
	}
	// mantém os 30 mais recentes de cada tipo
	old, _ := filepath.Glob(filepath.Join(dir, prefix+"-*.zip"))
	sort.Strings(old)
	for len(old) > 30 {
		_ = os.Remove(old[0])
		old = old[1:]
	}
	return nil
}

func (a *App) autoBackup(ctx context.Context) {
	for {
		if a.pool() != nil {
			today, _ := filepath.Glob(filepath.Join(dataDir(), "backups", "auto-"+time.Now().Format("20060102")+"-*.zip"))
			if len(today) == 0 {
				if err := a.saveBackupFile(ctx, "auto"); err != nil {
					log.Println("backup automático:", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

func (a *App) downloadBackup(w http.ResponseWriter, r *http.Request, _ User) error {
	var buf bytes.Buffer
	if err := a.writeBackup(r.Context(), &buf); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="backup-bluevillage-`+time.Now().Format("2006-01-02-1504")+`.zip"`)
	_, err := w.Write(buf.Bytes())
	return err
}

func (a *App) restoreData(ctx context.Context, data []byte) error {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return bad("Arquivo de backup inválido.")
	}
	read := func(name string) ([]byte, error) {
		f, err := z.Open(name)
		if err != nil {
			return nil, bad("Backup incompleto: falta " + name)
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 1<<30))
		if err != nil {
			return nil, bad("Backup corrompido: " + name)
		}
		return b, nil
	}
	b, err := read("manifest.json")
	if err != nil {
		return err
	}
	var m manifest
	if json.Unmarshal(b, &m) != nil || m.App != "bluevillage" || m.Format != backupFormat {
		return bad("Este arquivo não é um backup compatível.")
	}
	tx, err := a.pool().Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) // qualquer erro mantém os dados atuais
	if _, err := tx.Exec(ctx, "TRUNCATE vehicle_sync,access_blocks,sync_status,events,vehicles,devices,residents,employees RESTART IDENTITY"); err != nil {
		return err
	}
	for _, t := range tables {
		if _, err := z.Open(t + ".json"); err != nil && (t == "access_blocks" || t == "vehicle_sync") {
			continue // backup de versão anterior, sem essa tabela
		}
		rows, err := read(t + ".json")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO "+t+" SELECT * FROM json_populate_recordset(NULL::"+t+", $1::json)", string(rows)); err != nil {
			return bad("Falha ao restaurar " + t + ": " + err.Error())
		}
		if t != "sync_status" && t != "access_blocks" && t != "vehicle_sync" {
			if _, err := tx.Exec(ctx, "SELECT setval(pg_get_serial_sequence('"+t+"','id'), coalesce(max(id),0)+1, false) FROM "+t); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

func (a *App) restoreBackup(w http.ResponseWriter, r *http.Request, _ User) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512<<20))
	if err != nil {
		return bad("Arquivo muito grande ou envio interrompido.")
	}
	a.restore.Lock()
	defer a.restore.Unlock()
	if err := a.saveBackupFile(r.Context(), "antes-restauracao"); err != nil {
		return err
	}
	if err := a.restoreData(r.Context(), data); err != nil {
		return err
	}
	if err := ensureAdmin(r.Context(), a.pool()); err != nil {
		return err
	}
	if err := encryptDevicePasswords(r.Context(), a.pool()); err != nil {
		return err
	}
	a.smu.Lock()
	a.sessions = map[string]session{}
	a.smu.Unlock()
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}
