package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
	for _, t := range append([]string{"audit_log"}, tables...) {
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
	return a.saveBackupIn(ctx, dir, prefix)
}

func (a *App) saveBackupIn(ctx context.Context, dir, prefix string) error {
	var buf bytes.Buffer
	if err := a.writeBackup(ctx, &buf); err != nil {
		return err
	}
	name := filepath.Join(dir, prefix+"-"+time.Now().Format("20060102-150405")+".zip")
	if err := writeFileAtomic(name, buf.Bytes()); err != nil {
		return err
	}
	// mantém as 30 cópias mais recentes de cada tipo
	old, _ := filepath.Glob(filepath.Join(dir, prefix+"-*.zip"))
	sort.Strings(old)
	for len(old) > 30 {
		_ = os.Remove(old[0])
		old = old[1:]
	}
	return nil
}

// writeFileAtomic evita deixar um arquivo pela metade se o disco encher ou faltar energia.
func writeFileAtomic(name string, data []byte) error {
	f, err := os.OpenFile(name+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(name+".tmp", name)
}

func (a *App) downloadBackup(w http.ResponseWriter, r *http.Request, u User) error {
	a.audit(r.Context(), who(u), "Baixou um backup", "")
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
	// backup de versão anterior não traz perfis: mantém os atuais
	if _, err := z.Open("profiles.json"); err == nil {
		if _, err := tx.Exec(ctx, "TRUNCATE profiles"); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "TRUNCATE employee_sync,employee_blocks,vehicle_sync,access_blocks,sync_status,events,vehicles,devices,residents,employees"); err != nil {
		return err
	}
	for _, t := range tables {
		if _, err := z.Open(t + ".json"); err != nil && (t == "access_blocks" || t == "vehicle_sync" || t == "profiles" || strings.HasPrefix(t, "employee_")) {
			continue // backup de versão anterior, sem essa tabela
		}
		rows, err := read(t + ".json")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO "+t+" SELECT * FROM json_populate_recordset(NULL::"+t+", $1::json)", string(rows)); err != nil {
			return bad("Falha ao restaurar " + t + ": " + err.Error())
		}
		if t != "sync_status" && t != "access_blocks" && t != "vehicle_sync" && t != "profiles" && !strings.HasPrefix(t, "employee_") {
			if _, err := tx.Exec(ctx, "SELECT setval(s, greatest((SELECT coalesce(max(id),0)+1 FROM "+t+"), nextval(s)), false) FROM (SELECT pg_get_serial_sequence('"+t+"','id')::regclass AS s) q"); err != nil {
				return err
			}
		}
	}
	for key, name := range builtinNames {
		if _, err := tx.Exec(ctx, "UPDATE profiles SET name=$2 WHERE key=$1", key, name); err != nil {
			return err
		}
	}
	// restaurar não apaga os registros de atividades: os do backup são somados aos atuais
	if f, err := z.Open("audit_log.json"); err == nil {
		f.Close()
		rows, err := read("audit_log.json")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO audit_log(at,username,action,detail)
		  SELECT b.at,b.username,b.action,b.detail FROM json_populate_recordset(NULL::audit_log, $1::json) b
		  WHERE NOT EXISTS (SELECT 1 FROM audit_log a WHERE a.at=b.at AND a.username=b.username AND a.action=b.action AND a.detail=b.detail)`, string(rows)); err != nil {
			return bad("Falha ao restaurar os registros: " + err.Error())
		}
	}
	return tx.Commit(ctx)
}

func (a *App) restoreBackup(w http.ResponseWriter, r *http.Request, u User) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512<<20))
	if err != nil {
		return bad("Arquivo muito grande ou envio interrompido.")
	}
	a.restore.Lock()
	defer a.restore.Unlock()
	if err := a.saveBackupFile(r.Context(), "antes-restauracao"); err != nil {
		return err
	}
	before, err := a.enrolledNow(r.Context())
	if err != nil {
		return err
	}
	// depois de iniciada, a restauração termina mesmo que o navegador seja fechado
	r = r.WithContext(context.WithoutCancel(r.Context()))
	if err := a.restoreData(r.Context(), data); err != nil {
		return err
	}
	// os números dos cadastros mudaram: nenhuma sessão antiga pode continuar valendo
	a.smu.Lock()
	a.sessions = map[string]session{}
	a.smu.Unlock()
	if err := ensureAdmin(r.Context(), a.pool()); err != nil {
		return err
	}
	if err := encryptDevicePasswords(r.Context(), a.pool()); err != nil {
		return err
	}
	a.audit(r.Context(), who(u), "Restaurou um backup", "")
	warnings, err := a.reconcile(r.Context(), before)
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"ok": true, "warnings": warnings})
	return nil
}
