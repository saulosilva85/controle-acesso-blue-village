package main

// Cadastro de equipamentos, antenas de tags e API de integração.

import (
	"bufio"
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type UnknownRead struct {
	Tag    string    `json:"tag"`
	Source string    `json:"source"`
	At     time.Time `json:"at"`
}

func (a *App) listDevices(w http.ResponseWriter, r *http.Request, _ User) error {
	// a senha nunca volta para o navegador
	return a.queryJSON(w, r.Context(), "SELECT id,name,type,host,username,active,coalesce(direction,'') AS direction FROM devices ORDER BY name")
}

// accessPoints lista os leitores faciais (só nome) para liberar ou bloquear moradores.
func (a *App) accessPoints(w http.ResponseWriter, r *http.Request, _ User) error {
	return a.queryJSON(w, r.Context(), "SELECT id,name FROM devices WHERE type NOT IN ('antena','controlid_uhf') ORDER BY name")
}

func (a *App) saveDevice(w http.ResponseWriter, r *http.Request, u User) error {
	var d Device
	if err := decode(r, &d); err != nil {
		return err
	}
	d.Name, d.Host = strings.TrimSpace(d.Name), strings.TrimSpace(d.Host)
	if d.Name == "" || d.Host == "" {
		return bad("Informe o nome e o endereço IP.")
	}
	if !faceTypes[d.Type] && d.Type != "antena" && d.Type != uhfType {
		return bad("Tipo inválido.")
	}
	if d.Type != "antena" && d.Type != uhfType {
		d.Direction = ""
	} else if d.Direction != "" && d.Direction != "entrada" && d.Direction != "saida" {
		return bad("Sentido inválido.")
	}
	if d.Type == "antena" {
		if _, _, err := net.SplitHostPort(d.Host); err != nil {
			return bad("Para antena, informe IP:porta (ex.: 192.168.0.50:6000).")
		}
	}
	var err error
	if d.Password, err = encrypt(d.Password); err != nil {
		return err
	}
	if id := pathID(r); id == 0 {
		_, err = a.pool().Exec(r.Context(), "INSERT INTO devices(name,type,host,username,password,active,direction) VALUES($1,$2,$3,$4,$5,$6,$7)",
			d.Name, d.Type, d.Host, d.Username, d.Password, d.Active, d.Direction)
	} else {
		var wasActive bool
		if err := a.pool().QueryRow(r.Context(), "SELECT active FROM devices WHERE id=$1", id).Scan(&wasActive); errors.Is(err, pgx.ErrNoRows) {
			return httpError{404, "Equipamento não encontrado."}
		} else if err != nil {
			return err
		}
		// se o endereço mudar, a senha precisa ser digitada novamente
		_, err = a.pool().Exec(r.Context(), `UPDATE devices SET name=$2,type=$3,username=$5,active=$7,direction=$8,
		  password=CASE WHEN $6<>'' THEN $6 WHEN host=$4 THEN password ELSE '' END, host=$4 WHERE id=$1`,
			id, d.Name, d.Type, d.Host, d.Username, d.Password, d.Active, d.Direction)
		if err == nil && d.Active && !wasActive {
			err = pgx.BeginFunc(r.Context(), a.pool(), func(tx pgx.Tx) error { return queueAll(r.Context(), tx) })
		}
	}
	if err != nil {
		return err
	}
	a.audit(r.Context(), who(u), created(pathID(r) == 0, "equipamento"), d.Name+" ("+d.Host+")")
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

func (a *App) deleteDevice(w http.ResponseWriter, r *http.Request, u User) error {
	removed := a.label(r.Context(), deviceLabel, pathID(r))
	if tag, err := a.pool().Exec(r.Context(), "DELETE FROM devices WHERE id=$1", pathID(r)); err != nil {
		return err
	} else if tag.RowsAffected() == 0 {
		return httpError{404, "Equipamento não encontrado."}
	}
	a.audit(r.Context(), who(u), "Excluiu equipamento", removed)
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

func (a *App) device(ctx context.Context, id int64) (d Device, err error) {
	err = a.pool().QueryRow(ctx, "SELECT id,name,type,host,username,password,active FROM devices WHERE id=$1", id).
		Scan(&d.ID, &d.Name, &d.Type, &d.Host, &d.Username, &d.Password, &d.Active)
	if err != nil {
		err = httpError{404, "Equipamento não encontrado."}
		return
	}
	d.openPassword()
	return
}

func (a *App) testDevice(w http.ResponseWriter, r *http.Request, _ User) error {
	d, err := a.device(r.Context(), pathID(r))
	if err != nil {
		return err
	}
	if d.Type == "antena" {
		c, err := net.DialTimeout("tcp", d.Host, 4*time.Second)
		if err != nil {
			return bad("Sem comunicação: " + err.Error())
		}
		c.Close()
	} else {
		drv, err := driverFor(d)
		if err == nil {
			err = drv.Test(r.Context())
		}
		if err != nil {
			return bad(err.Error())
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

func (a *App) syncDevice(w http.ResponseWriter, r *http.Request, u User) error {
	d, err := a.device(r.Context(), pathID(r))
	if err != nil {
		return err
	}
	drv, err := driverFor(d)
	if err != nil {
		return bad(err.Error())
	}
	if err := drv.Test(r.Context()); err != nil {
		return bad(err.Error())
	}
	a.audit(r.Context(), who(u), "Sincronizou equipamento", d.Name)
	if d.Type == uhfType {
		ok, failed := 0, 0
		ids, err := a.vehicleIDs(r.Context(), "SELECT id FROM vehicles ORDER BY id")
		if err != nil {
			return err
		}
		for _, id := range ids {
			if a.syncVehicle(r.Context(), d, id) != nil {
				failed++
			} else {
				ok++
			}
		}
		writeJSON(w, 200, map[string]int{"ok": ok, "failed": failed})
		return nil
	}
	ok, failed := 0, 0
	for _, k := range faceKinds {
		rows, err := a.pool().Query(r.Context(), "SELECT id FROM "+k.table+" WHERE (active AND coalesce(photo,'')<>'') OR NOT active OR id IN (SELECT "+k.column+" FROM "+k.sync+" WHERE device_id=$1)", d.ID)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if a.syncOne(r.Context(), d, k, id) != nil {
				failed++
			} else {
				ok++
			}
		}
	}
	writeJSON(w, 200, map[string]int{"ok": ok, "failed": failed})
	return nil
}

// registerRead decide se a tag está liberada e grava o evento.
func (a *App) registerRead(ctx context.Context, raw, source string) (bool, string, error) {
	tag := normTag(raw)
	var plate, model, name, block, apt string
	var active bool
	var resident, vehicle *int64
	err := a.pool().QueryRow(ctx, `SELECT r.id,v.id,v.plate,v.model,r.name,r.block,r.apartment,v.active AND r.active
	  FROM vehicles v JOIN residents r ON r.id=v.resident_id WHERE v.tag=$1`, tag).Scan(&resident, &vehicle, &plate, &model, &name, &block, &apt, &active)
	found := err == nil
	if err != nil && err.Error() != "no rows in result set" {
		return false, "", err
	}
	desc := "Tag não cadastrada"
	if found {
		desc = plate + " " + model + " - " + name + " (bloco " + block + ", ap " + apt + ")"
		if !active {
			desc += " - BLOQUEADO"
		}
	}
	allowed := found && active
	if allowed { // "source" é o nome do equipamento cadastrado
		if err := movePassage(ctx, a.pool(), *vehicle, "name", source, 0); err != nil {
			return false, "", err
		}
	}
	// a antena lê a mesma tag várias vezes: registra uma vez a cada 30 s
	key, now := source+"|"+tag, time.Now()
	a.smu.Lock()
	if len(a.lastRead) > 5000 {
		a.lastRead = map[string]time.Time{}
	}
	dup := now.Sub(a.lastRead[key]) < 30*time.Second
	a.lastRead[key] = now
	if !found && !dup {
		a.unknown = append([]UnknownRead{{tag, source, now}}, a.unknown...)
		if len(a.unknown) > 10 {
			a.unknown = a.unknown[:10]
		}
	}
	a.smu.Unlock()
	if dup {
		return allowed, desc, nil
	}
	_, err = a.pool().Exec(ctx, "INSERT INTO events(source,credential,allowed,description,resident_id) VALUES($1,$2,$3,$4,$5)", source, tag, allowed, desc, resident)
	return allowed, desc, err
}

func (a *App) validToken(r *http.Request) bool {
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	want := a.config().IntegrationToken
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// integrationAccess: POST {"tag":"123","origem":"Portaria"} com Authorization: Bearer <token>.
func (a *App) integrationAccess(w http.ResponseWriter, r *http.Request) {
	a.restore.RLock()
	defer a.restore.RUnlock()
	if !a.validToken(r) || a.pool() == nil {
		writeErr(w, httpError{401, "Token inválido."})
		return
	}
	var in struct{ Tag, Origem string }
	if err := decode(r, &in); err != nil || normTag(in.Tag) == "" {
		writeErr(w, bad("Informe a tag."))
		return
	}
	if in.Origem == "" {
		in.Origem = clientIP(r)
	}
	allowed, desc, err := a.registerRead(r.Context(), in.Tag, in.Origem)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"liberado": allowed, "descricao": desc})
}

func (a *App) integrationInfo(w http.ResponseWriter, _ *http.Request, _ User) error {
	writeJSON(w, 200, map[string]string{"token": a.config().IntegrationToken})
	return nil
}

// Antenas em modo "TCP servidor" enviam a tag como texto (uma leitura por linha).
// Protocolos binários proprietários exigem um parser específico aqui.
var tagLine = regexp.MustCompile(`^[0-9A-Fa-f\-: ]{4,64}$`)

func parseTagLine(s string) string {
	s = strings.Trim(s, "\x00\x02\x03 \t\r\n")
	if !tagLine.MatchString(s) {
		return ""
	}
	return normTag(s)
}

func splitLines(data []byte, eof bool) (int, []byte, error) {
	for i, c := range data {
		if c == '\r' || c == '\n' || c == 3 {
			return i + 1, data[:i], nil
		}
	}
	if eof && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func (a *App) readAntenna(ctx context.Context, name string, r io.Reader) error {
	s := bufio.NewScanner(r)
	s.Split(splitLines)
	for s.Scan() {
		if tag := parseTagLine(s.Text()); tag != "" {
			var err error
			guard("antena "+name, func() {
				a.restore.RLock()
				defer a.restore.RUnlock()
				_, _, err = a.registerRead(ctx, tag, name)
			})
			if err != nil {
				log.Println("antena", name, err)
			}
		}
	}
	return s.Err()
}

// runAntennas mantém uma conexão com cada antena ativa.
func (a *App) runAntennas(ctx context.Context) {
	running := map[string]context.CancelFunc{}
	for {
		if db := a.pool(); db != nil {
			want := map[string][2]string{}
			rows, err := db.Query(ctx, "SELECT name,host FROM devices WHERE type='antena' AND active")
			if err == nil {
				for rows.Next() {
					var n, h string
					if rows.Scan(&n, &h) == nil {
						want[n+"|"+h] = [2]string{n, h}
					}
				}
				rows.Close()
				for k, cancel := range running {
					if _, ok := want[k]; !ok {
						cancel()
						delete(running, k)
					}
				}
				for k, v := range want {
					if _, ok := running[k]; !ok {
						c, cancel := context.WithCancel(ctx)
						running[k] = cancel
						go a.antennaLoop(c, v[0], v[1])
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}

func (a *App) antennaLoop(ctx context.Context, name, host string) {
	for ctx.Err() == nil {
		d := net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
		conn, err := d.DialContext(ctx, "tcp", host)
		if err == nil {
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			_ = a.readAntenna(ctx, name, conn)
			stop()
			conn.Close()
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}
