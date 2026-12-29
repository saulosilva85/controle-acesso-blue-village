package main

// Estabilidade e segurança: fila durável de envios aos aparelhos, proteção contra
// falhas em tarefas de fundo, log com rotação e validação do endereço acessado.

import (
	"context"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
)

// guard executa fn sem deixar uma falha inesperada derrubar o serviço inteiro.
func guard(name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("falha em %s: %v\n%s", name, r, debug.Stack())
		}
	}()
	fn()
}

func (a *App) deviceLock(id int64) *sync.Mutex {
	m, _ := a.locks.LoadOrStore(id, &sync.Mutex{})
	return m.(*sync.Mutex)
}

// markResident registra, na mesma transação do cadastro, o que falta enviar aos aparelhos.
// Se o envio for interrompido (queda, desligamento), a rotina de reenvio conclui depois.
// Aparelhos desativados são atualizados por completo ao serem reativados (queueAll).
func markResident(ctx context.Context, tx pgx.Tx, id int64) error {
	if _, err := tx.Exec(ctx, `INSERT INTO sync_status(resident_id,device_id,ok,message)
	  SELECT r.id,d.id,FALSE,'pendente' FROM residents r CROSS JOIN devices d
	  WHERE r.id=$1 AND d.type IN ('intelbras','controlid','hikvision')
	    AND (d.active OR EXISTS(SELECT 1 FROM sync_status s WHERE s.resident_id=r.id AND s.device_id=d.id)) AND (r.photo<>''
	    OR EXISTS(SELECT 1 FROM access_blocks b WHERE b.resident_id=r.id AND b.device_id=d.id)
	    OR EXISTS(SELECT 1 FROM sync_status s WHERE s.resident_id=r.id AND s.device_id=d.id))
	  ON CONFLICT (resident_id,device_id) DO UPDATE SET ok=FALSE,message='pendente'`, id); err != nil {
		return err
	}
	return markVehicles(ctx, tx, "v.resident_id=$1", id)
}

func markVehicles(ctx context.Context, tx pgx.Tx, where string, args ...any) error {
	_, err := tx.Exec(ctx, `INSERT INTO vehicle_sync(vehicle_id,device_id,ok,message)
	  SELECT v.id,d.id,FALSE,'pendente' FROM vehicles v CROSS JOIN devices d WHERE d.type='controlid_uhf'
	  AND (d.active OR EXISTS(SELECT 1 FROM vehicle_sync s WHERE s.vehicle_id=v.id AND s.device_id=d.id)) AND `+where+`
	  ON CONFLICT (vehicle_id,device_id) DO UPDATE SET ok=FALSE,message='pendente'`, args...)
	return err
}

// queueAll marca todos os cadastros para reenvio aos aparelhos ativos.
func queueAll(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, "SELECT id FROM residents")
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := markResident(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// allowedHost recusa nomes estranhos no endereço (ataque de "DNS rebinding").
func allowedHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if host == "localhost" || net.ParseIP(host) != nil {
		return true
	}
	name, err := os.Hostname()
	name = strings.ToLower(name)
	if err != nil {
		return false
	}
	if host == name {
		return true
	}
	// sufixos de rede interna: um nome como "servidor.site-qualquer.com" é recusado
	suffix, ok := strings.CutPrefix(host, name+".")
	return ok && (suffix == "local" || suffix == "lan" || suffix == "home" || suffix == "home.arpa" || suffix == "internal")
}

// openLog guarda o log em arquivo, mantendo apenas uma cópia anterior (até 10 MB cada).
func openLog() (*os.File, error) {
	path := filepath.Join(dataDir(), "sistema.log")
	if st, err := os.Stat(path); err == nil && st.Size() > 10<<20 {
		_ = os.Rename(path, path+".anterior")
	}
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

// ---- consistência após restaurar um backup ----

type enrolled struct {
	device  Device
	id      int64
	vehicle bool
	name    string
}

// enrolledNow lista o que está gravado nos aparelhos antes da restauração.
func (a *App) enrolledNow(ctx context.Context) (out []enrolled, err error) {
	rows, err := a.pool().Query(ctx, `SELECT d.id,d.name,d.type,d.host,d.username,d.password,s.resident_id,FALSE,r.name FROM sync_status s JOIN devices d ON d.id=s.device_id JOIN residents r ON r.id=s.resident_id
	  UNION ALL SELECT d.id,d.name,d.type,d.host,d.username,d.password,s.vehicle_id,TRUE,'' FROM vehicle_sync s JOIN devices d ON d.id=s.device_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e enrolled
		d := &e.device
		if err := rows.Scan(&d.ID, &d.Name, &d.Type, &d.Host, &d.Username, &d.Password, &e.id, &e.vehicle, &e.name); err != nil {
			return nil, err
		}
		d.openPassword()
		out = append(out, e)
	}
	return out, rows.Err()
}

// reconcile bloqueia nos aparelhos quem não existe no backup e marca todo o resto para reenvio.
func (a *App) reconcile(ctx context.Context, before []enrolled) ([]string, error) {
	warnings := []string{}
	unreachable := map[int64]bool{}
	for _, e := range before {
		table := "residents"
		if e.vehicle {
			table = "vehicles"
		}
		var exists bool
		if err := a.pool().QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM "+table+" WHERE id=$1)", e.id).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			continue
		}
		var err error
		if !unreachable[e.device.ID] {
			if e.vehicle {
				var c *controlID
				if c, err = openAntenna(ctx, e.device); err == nil {
					err = c.blockVehicle(ctx, e.id, "")
				}
			} else {
				var drv FaceDriver
				if drv, err = driverFor(e.device); err == nil {
					err = drv.Block(ctx, faceIDBase+e.id, e.name)
				}
			}
			unreachable[e.device.ID] = err != nil
		}
		if unreachable[e.device.ID] {
			kind, number := "morador", faceIDBase+e.id
			if e.vehicle {
				kind, number = "veículo", vehicleIDBase+e.id
			}
			warnings = append(warnings, e.device.Name+": bloqueie no aparelho o "+kind+" número "+strconv.FormatInt(number, 10))
		}
	}
	tx, err := a.pool().Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := queueAll(ctx, tx); err != nil {
		return nil, err
	}
	return warnings, tx.Commit(ctx)
}
