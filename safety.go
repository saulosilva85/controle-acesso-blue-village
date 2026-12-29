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
	"slices"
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
	if err := markFace(ctx, tx, residentFaces, id); err != nil {
		return err
	}
	return markVehicles(ctx, tx, "v.resident_id=$1", id)
}

func markFace(ctx context.Context, tx pgx.Tx, k faceKind, id int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO `+k.sync+`(`+k.column+`,device_id,ok,message)
	  SELECT p.id,d.id,FALSE,'pendente' FROM `+k.table+` p CROSS JOIN devices d
	  WHERE p.id=$1 AND d.type IN ('intelbras','controlid','hikvision')
	    AND (d.active OR EXISTS(SELECT 1 FROM `+k.sync+` s WHERE s.`+k.column+`=p.id AND s.device_id=d.id)) AND (coalesce(p.photo,'')<>''
	    OR NOT p.active
	    OR EXISTS(SELECT 1 FROM `+k.blocks+` b WHERE b.`+k.column+`=p.id AND b.device_id=d.id)
	    OR EXISTS(SELECT 1 FROM `+k.sync+` s WHERE s.`+k.column+`=p.id AND s.device_id=d.id))
	  ON CONFLICT (`+k.column+`,device_id) DO UPDATE SET ok=FALSE,message='pendente'`, id)
	return err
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
	for _, k := range faceKinds {
		rows, err := tx.Query(ctx, "SELECT id FROM "+k.table)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if k == residentFaces {
				err = markResident(ctx, tx, id)
			} else {
				err = markFace(ctx, tx, k, id)
			}
			if err != nil {
				return err
			}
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
	device Device
	id     int64
	table  string // residents, employees ou vehicles
	name   string
}

// enrolledNow lista o que está gravado nos aparelhos antes da restauração.
func (a *App) enrolledNow(ctx context.Context) (out []enrolled, err error) {
	query := `SELECT d.id,d.name,d.type,d.host,d.username,d.password,s.vehicle_id,'vehicles','' FROM vehicle_sync s JOIN devices d ON d.id=s.device_id`
	for _, k := range faceKinds {
		query += ` UNION ALL SELECT d.id,d.name,d.type,d.host,d.username,d.password,s.` + k.column + `,'` + k.table + `',p.name
		  FROM ` + k.sync + ` s JOIN devices d ON d.id=s.device_id JOIN ` + k.table + ` p ON p.id=s.` + k.column
	}
	rows, err := a.pool().Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e enrolled
		d := &e.device
		if err := rows.Scan(&d.ID, &d.Name, &d.Type, &d.Host, &d.Username, &d.Password, &e.id, &e.table, &e.name); err != nil {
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
		sync, column, base, kind := "vehicle_sync", "vehicle_id", int64(vehicleIDBase), "veículo"
		for _, k := range faceKinds {
			if k.table == e.table {
				sync, column, base, kind = k.sync, k.column, k.base, k.label
			}
		}
		var exists bool
		if err := a.pool().QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM "+e.table+" WHERE id=$1) AND EXISTS(SELECT 1 FROM devices WHERE id=$2)", e.id, e.device.ID).Scan(&exists); err != nil {
			return nil, err
		}
		if exists { // continua gravado no aparelho: reenvia a situação do backup (inclusive bloqueio)
			if _, err := a.pool().Exec(ctx, "INSERT INTO "+sync+"("+column+",device_id,ok,message) VALUES($1,$2,FALSE,'pendente') ON CONFLICT DO NOTHING", e.id, e.device.ID); err != nil {
				return nil, err
			}
			continue
		}
		var err error
		if !unreachable[e.device.ID] {
			if e.table == "vehicles" {
				var c *controlID
				if c, err = openAntenna(ctx, e.device); err == nil {
					err = c.blockVehicle(ctx, e.id, "")
				}
			} else {
				var drv FaceDriver
				if drv, err = driverFor(e.device); err == nil {
					err = drv.Block(ctx, base+e.id, e.name)
				}
			}
			unreachable[e.device.ID] = err != nil
		}
		if unreachable[e.device.ID] {
			warnings = append(warnings, e.device.Name+": bloqueie no aparelho o "+kind+" número "+strconv.FormatInt(base+e.id, 10))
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

// lockRecords trava as pessoas envolvidas, sempre na mesma ordem. Um aparelho lento
// atrasa só quem está sendo gravado, não os demais cadastros.
func (a *App) lockRecords(kind string, ids ...int64) (unlock func()) {
	slices.Sort(ids)
	var held []*sync.Mutex
	for _, id := range slices.Compact(ids) {
		if id == 0 {
			continue
		}
		m, _ := a.records.LoadOrStore(kind+strconv.FormatInt(id, 10), &sync.Mutex{})
		m.(*sync.Mutex).Lock()
		held = append(held, m.(*sync.Mutex))
	}
	return func() {
		for _, m := range held {
			m.Unlock()
		}
	}
}

// vehicleOwner é o morador atual do veículo (0 se não existir).
func (a *App) vehicleOwner(ctx context.Context, id int64) (owner int64) {
	_ = a.pool().QueryRow(ctx, "SELECT resident_id FROM vehicles WHERE id=$1", id).Scan(&owner)
	return owner
}
