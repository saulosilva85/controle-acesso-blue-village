package main

// Antenas Control iD iDUHF / iDUHF Lite: o próprio aparelho decide e abre o portão.
// O sistema grava os veículos nele (Access API) e importa o registro de leituras.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const uhfType = "controlid_uhf"

// Numeração reservada, para não colidir com quem já está gravado direto nos aparelhos.
const (
	faceIDBase     int64 = 900_000_000
	employeeIDBase int64 = 700_000_000
	// usuário da antena, sem acesso, que guarda as tags trocadas
	parkedTagsID  int64 = 800_000_000
	vehicleIDBase int64 = 800_000_000
)

const accessGranted = 7 // código de "acesso concedido" da Access API

var areaCodeRe = regexp.MustCompile(`^\s*(\d{1,5})\s*,\s*(\d{1,10})\s*$`)

// antennaValue separa o objeto e o valor de um código "C:" ou "U:".
func antennaValue(code string) (object string, value any, err error) {
	kind, text, ok := strings.Cut(code, ":")
	if !ok {
		return "", nil, errors.New("tag sem código para a antena: use uma leitura da própria antena")
	}
	if kind != "C" {
		return "uhf_tags", text, nil
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return "", nil, errors.New("código da tag inválido")
	}
	return "cards", n, nil
}

// antennaCode define o que gravar na antena. Formatos: "C:<número>" (modo Standard,
// objeto cards) ou "U:<hex>" (modo Extended, objeto uhf_tags).
func antennaCode(typed string) string {
	if m := areaCodeRe.FindStringSubmatch(typed); m != nil {
		area, _ := strconv.ParseUint(m[1], 10, 32)
		code, _ := strconv.ParseUint(m[2], 10, 32)
		return "C:" + strconv.FormatUint(area<<32+code, 10)
	}
	if d, err := strconv.ParseUint(strings.TrimSpace(typed), 10, 32); err == nil && d > 0 {
		// Número decimal impresso (Wiegand): parte alta é a área, 16 bits finais o código.
		return "C:" + strconv.FormatUint((d>>16)<<32|d&0xFFFF, 10)
	}
	return ""
}

func (d *controlID) api(ctx context.Context, action string, body any, out any) error {
	b, err := d.json(ctx, "POST", "/"+action+".fcgi?session="+d.session, body)
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func (d *controlID) load(ctx context.Context, object string, extra map[string]any) ([]map[string]any, error) {
	body := map[string]any{"object": object}
	for k, v := range extra {
		body[k] = v
	}
	var out map[string][]map[string]any
	if err := d.api(ctx, "load_objects", body, &out); err != nil {
		return nil, err
	}
	return out[object], nil
}

func (d *controlID) create(ctx context.Context, object string, v map[string]any) error {
	return d.api(ctx, "create_objects", map[string]any{"object": object, "values": []any{v}}, nil)
}

func num(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case string:
		i, _ := strconv.ParseInt(n, 10, 64)
		return i
	}
	return 0
}

// accessRule garante uma regra "sempre liberado" do sistema em todos os portais.
func (d *controlID) accessRule(ctx context.Context) (int64, error) {
	find := func() (int64, error) {
		rules, err := d.load(ctx, "access_rules", nil)
		for _, r := range rules {
			if r["name"] == "BlueVillage" {
				return num(r["id"]), nil
			}
		}
		return 0, err
	}
	id, err := find()
	if err != nil {
		return 0, err
	}
	if id == 0 {
		if err := d.create(ctx, "access_rules", map[string]any{"name": "BlueVillage", "type": 1, "priority": 0}); err != nil {
			return 0, err
		}
		if id, err = find(); err != nil || id == 0 {
			return 0, errors.New("a antena não criou a regra de acesso")
		}
	}
	// completa os vínculos caso uma tentativa anterior tenha parado no meio
	link := func(object, source, column string) error {
		items, err := d.load(ctx, source, nil)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return fmt.Errorf("a antena não tem %s configurado", source)
		}
		if source == "time_zones" {
			items = items[:1] // horário padrão "sempre"
		}
		links, err := d.load(ctx, object, nil)
		if err != nil {
			return err
		}
		have := map[int64]bool{}
		for _, l := range links {
			if num(l["access_rule_id"]) == id {
				have[num(l[column])] = true
			}
		}
		for _, it := range items {
			if !have[num(it["id"])] {
				if err := d.create(ctx, object, map[string]any{"access_rule_id": id, column: num(it["id"])}); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := link("portal_access_rules", "portals", "portal_id"); err != nil {
		return 0, err
	}
	return id, link("access_rule_time_zones", "time_zones", "time_zone_id")
}

// sameValue compara o valor de uma tag lida da antena com o do cadastro.
func sameValue(object string, stored, v any) bool {
	if object == "cards" {
		return num(stored) == v
	}
	return fmt.Sprint(stored) == v
}

// moveTag passa a tag já gravada para outro usuário da antena, sem apagá-la.
func (d *controlID) moveTag(ctx context.Context, object string, id, uid int64) error {
	return d.api(ctx, "modify_objects", map[string]any{"object": object, "values": map[string]any{"user_id": uid},
		"where": map[string]any{object: map[string]any{"id": id}}}, nil)
}

// park guarda uma tag trocada em um usuário sem nenhuma regra de acesso: ela continua
// gravada na antena, mas não abre o portão.
func (d *controlID) park(ctx context.Context, object string, id int64) error {
	holder, err := d.findUser(ctx, parkedTagsID)
	if err != nil {
		return err
	}
	if holder == nil {
		if err := d.create(ctx, "users", map[string]any{"id": parkedTagsID, "name": "Tags sem acesso", "registration": "BV0", "password": ""}); err != nil {
			return err
		}
	}
	if err := d.revoke(ctx, parkedTagsID); err != nil {
		return err
	}
	return d.moveTag(ctx, object, id, parkedTagsID)
}

// setTag deixa o usuário da antena com a tag do cadastro. Nenhuma tag é apagada: a que
// foi trocada vai para o usuário sem acesso e a reaproveitada muda de dono.
func (d *controlID) setTag(ctx context.Context, uid int64, object string, v any) error {
	used, err := d.load(ctx, object, map[string]any{"where": map[string]any{object: map[string]any{"value": v}}})
	if err != nil {
		return err
	}
	found := false
	for _, u := range used {
		if !sameValue(object, u["value"], v) {
			continue
		}
		owner := num(u["user_id"])
		if owner == uid {
			found = true
			continue
		}
		// tag de um cadastro do sistema já sem acesso (excluído ou trocado): passa para o novo
		if owner >= parkedTagsID && owner < faceIDBase {
			rules, err := d.load(ctx, "user_access_rules", map[string]any{"where": map[string]any{"user_access_rules": map[string]any{"user_id": owner}}})
			if err != nil {
				return err
			}
			if len(rules) == 0 {
				if err := d.moveTag(ctx, object, num(u["id"]), uid); err != nil {
					return err
				}
				found = true
				continue
			}
		}
		return fmt.Errorf("esta tag já está gravada na antena no usuário %d; altere esse cadastro antigo na antena", owner)
	}
	if !found {
		if err := d.create(ctx, object, map[string]any{"value": v, "user_id": uid}); err != nil {
			return err
		}
	}
	for _, other := range []string{"cards", "uhf_tags"} {
		have, err := d.load(ctx, other, map[string]any{"where": map[string]any{other: map[string]any{"user_id": uid}}})
		if err != nil {
			return err
		}
		for _, h := range have {
			if other == object && sameValue(object, h["value"], v) {
				continue
			}
			if err := d.park(ctx, other, num(h["id"])); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *controlID) findUser(ctx context.Context, uid int64) (map[string]any, error) {
	users, err := d.load(ctx, "users", map[string]any{"where": map[string]any{"users": map[string]any{"id": uid}}})
	if err != nil || len(users) == 0 {
		return nil, err
	}
	return users[0], nil
}

func (d *controlID) putVehicle(ctx context.Context, vid int64, name, code string) error {
	uid := vehicleIDBase + vid
	object, v, err := antennaValue(code)
	if err != nil {
		// a tag nova não pode ser gravada: a anterior não pode continuar abrindo o portão
		return errors.Join(err, d.revoke(ctx, uid))
	}
	rule, err := d.accessRule(ctx)
	if err != nil {
		return err
	}
	user, err := d.findUser(ctx, uid)
	if err != nil {
		return err
	}
	if user == nil {
		err = d.create(ctx, "users", map[string]any{"id": uid, "name": name, "registration": "BV" + strconv.FormatInt(vid, 10), "password": ""})
	} else if user["name"] != name {
		err = d.api(ctx, "modify_objects", map[string]any{"object": "users", "values": map[string]any{"name": name},
			"where": map[string]any{"users": map[string]any{"id": uid}}}, nil)
	}
	if err != nil {
		return err
	}
	if err := d.setTag(ctx, uid, object, v); err != nil {
		return errors.Join(err, d.revoke(ctx, uid))
	}
	links, err := d.load(ctx, "user_access_rules", map[string]any{"where": map[string]any{"user_access_rules": map[string]any{"user_id": uid}}})
	if err != nil {
		return err
	}
	for _, l := range links {
		if num(l["access_rule_id"]) == rule {
			return nil
		}
	}
	return d.create(ctx, "user_access_rules", map[string]any{"user_id": uid, "access_rule_id": rule})
}

// blockVehicle tira o acesso do veículo sem apagar o cadastro nem a tag da antena.
func (d *controlID) blockVehicle(ctx context.Context, vid int64, code string) error {
	uid := vehicleIDBase + vid
	if err := d.revoke(ctx, uid); err != nil {
		return err
	}
	user, err := d.findUser(ctx, uid)
	if err != nil || user == nil {
		return err // nunca foi gravado: não há o que manter
	}
	object, v, err := antennaValue(code)
	if err != nil {
		return nil // sem código: mantém o que está na antena
	}
	return d.setTag(ctx, uid, object, v)
}

// ---- sincronização de veículos ----

func (a *App) uhfDevices(ctx context.Context) ([]Device, error) {
	rows, err := a.pool().Query(ctx, `SELECT id,name,type,host,username,password,active FROM devices d WHERE type=$1 AND (active OR EXISTS(
	  SELECT 1 FROM vehicle_sync s JOIN vehicles v ON v.id=s.vehicle_id JOIN residents r ON r.id=v.resident_id
	  WHERE s.device_id=d.id AND NOT s.ok AND NOT (v.active AND r.active))) ORDER BY id`, uhfType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.ID, &d.Name, &d.Type, &d.Host, &d.Username, &d.Password, &d.Active); err != nil {
			return nil, err
		}
		d.openPassword()
		out = append(out, d)
	}
	return out, rows.Err()
}

func openAntenna(ctx context.Context, d Device) (*controlID, error) {
	drv, err := driverFor(d)
	if err != nil {
		return nil, err
	}
	c, ok := drv.(*controlID)
	if !ok {
		return nil, errors.New("equipamento não é uma antena Control iD")
	}
	return c, c.Test(ctx)
}

// syncVehicle grava o veículo liberado na antena; desativado perde o acesso, mas a tag fica.
func (a *App) syncVehicle(ctx context.Context, d Device, vid int64) error {
	ctx = context.WithoutCancel(ctx)
	lock := a.deviceLock(d.ID)
	lock.Lock()
	defer lock.Unlock()
	var name, plate, code, tag string
	var allowed bool
	if err := a.pool().QueryRow(ctx, `SELECT r.name,v.plate,coalesce(v.antenna_code,''),v.tag,v.active AND r.active
	  FROM vehicles v JOIN residents r ON r.id=v.resident_id WHERE v.id=$1`, vid).Scan(&name, &plate, &code, &tag, &allowed); err != nil {
		return err
	}
	if allowed && !d.Active {
		return nil // antena desativada só recebe bloqueios
	}
	if code == "" {
		code = antennaCode(tag)
	}
	c, err := openAntenna(ctx, d)
	if err == nil {
		if allowed {
			err = c.putVehicle(ctx, vid, plate+" "+name, code)
		} else {
			err = c.blockVehicle(ctx, vid, code)
		}
	}
	msg := "sincronizado"
	if err != nil {
		msg = err.Error()
	}
	if _, e := a.pool().Exec(ctx, `INSERT INTO vehicle_sync(vehicle_id,device_id,ok,message) VALUES($1,$2,$3,$4)
	  ON CONFLICT (vehicle_id,device_id) DO UPDATE SET ok=$3,message=$4`, vid, d.ID, err == nil, msg); e != nil {
		return e
	}
	return err
}

// syncVehicles atualiza os veículos informados em todas as antenas.
func (a *App) syncVehicles(ctx context.Context, ids ...int64) []string {
	devs, err := a.uhfDevices(context.WithoutCancel(ctx))
	if err != nil {
		return []string{err.Error()}
	}
	return inParallel(devs, func(d Device) (warnings []string) {
		for _, id := range ids {
			if err := a.syncVehicle(ctx, d, id); err != nil {
				warnings = append(warnings, d.Name+": "+err.Error())
			}
		}
		return warnings
	})
}

// blockVehicles bloqueia nas antenas (inclusive desativadas) antes da exclusão do cadastro,
// que já os marcou como inativos.
func (a *App) blockVehicles(ctx context.Context, ids ...int64) []string {
	ctx = context.WithoutCancel(ctx)
	var failed []string
	for _, id := range ids {
		// todas as antenas ativas, mesmo sem registro de envio, e as desativadas onde foi gravado
		rows, err := a.pool().Query(ctx, `SELECT d.id,d.name,d.type,d.host,d.username,d.password,d.active FROM devices d
		  WHERE d.type='controlid_uhf' AND (d.active OR EXISTS(SELECT 1 FROM vehicle_sync s WHERE s.vehicle_id=$1 AND s.device_id=d.id))`, id)
		if err != nil {
			return []string{err.Error()}
		}
		var devs []Device
		for rows.Next() {
			var d Device
			if err := rows.Scan(&d.ID, &d.Name, &d.Type, &d.Host, &d.Username, &d.Password, &d.Active); err != nil {
				rows.Close()
				return []string{err.Error()}
			}
			d.openPassword()
			devs = append(devs, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return []string{err.Error()}
		}
		for _, d := range devs {
			if err := a.syncVehicle(ctx, d, id); err != nil {
				failed = append(failed, d.Name+" ("+err.Error()+")")
			}
		}
	}
	return failed
}

func (a *App) vehicleIDs(ctx context.Context, sql string, args ...any) ([]int64, error) {
	rows, err := a.pool().Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (a *App) retryVehicles(ctx context.Context) {
	devs, err := a.uhfDevices(ctx)
	if err != nil {
		return
	}
	for _, d := range devs {
		ids, err := a.vehicleIDs(ctx, "SELECT vehicle_id FROM vehicle_sync WHERE device_id=$1 AND NOT ok", d.ID)
		if err != nil || len(ids) == 0 {
			continue
		}
		if _, err := openAntenna(ctx, d); err != nil {
			continue
		}
		for _, id := range ids {
			if err := a.syncVehicle(ctx, d, id); err != nil {
				log.Println("reenvio para", d.Name, err)
			}
		}
	}
}

// ---- leituras registradas pela antena ----

// pollAntenna importa as leituras novas. Na primeira vez só marca o ponto de partida.
func (a *App) pollAntenna(ctx context.Context, d Device) error {
	c, err := openAntenna(ctx, d)
	if err != nil {
		return err
	}
	var last *int64
	if err := a.pool().QueryRow(ctx, "SELECT last_log FROM devices WHERE id=$1", d.ID).Scan(&last); err != nil {
		return err
	}
	if last == nil {
		logs, err := c.load(ctx, "access_logs", map[string]any{"order": []string{"id", "descending"}, "limit": 1})
		if err != nil {
			return err
		}
		var max int64
		if len(logs) > 0 {
			max = num(logs[0]["id"])
		}
		_, err = a.pool().Exec(ctx, "UPDATE devices SET last_log=$2 WHERE id=$1", d.ID, max)
		return err
	}
	logs, err := c.load(ctx, "access_logs", map[string]any{"where": map[string]any{"access_logs": map[string]any{"id": map[string]any{">": *last}}}, "order": []string{"id"}, "limit": 200})
	if err != nil {
		return err
	}
	if len(logs) == 0 && *last > 0 { // antena trocada ou restaurada: a numeração recomeçou
		newest, err := c.load(ctx, "access_logs", map[string]any{"order": []string{"id", "descending"}, "limit": 1})
		if err != nil {
			return err
		}
		if len(newest) == 0 || num(newest[0]["id"]) < *last {
			_, err = a.pool().Exec(ctx, "UPDATE devices SET last_log=NULL WHERE id=$1", d.ID)
			return err
		}
	}
	// relógio da antena agora: a diferença para o horário da leitura diz há quanto tempo ela foi feita,
	// sem depender do fuso configurado no aparelho
	var clock int64
	if len(logs) > 0 {
		var info map[string]any
		if err := c.api(ctx, "system_information", map[string]any{}, &info); err == nil {
			clock = num(info["time"])
		}
	}
	for _, l := range logs {
		if err := a.importRead(ctx, d, l, clock); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) importRead(ctx context.Context, d Device, l map[string]any, clock int64) error {
	code := ""
	if s, _ := l["uhf_tag"].(string); s != "" && s != "0" {
		code = "U:" + s
	} else if n := num(l["card_value"]); n > 0 {
		code = "C:" + strconv.FormatInt(n, 10)
	}
	allowed, uid := num(l["event"]) == accessGranted, num(l["user_id"])
	desc := "Tag não cadastrada no sistema"
	var plate, model, name, block, apt string
	var resident, vehicle *int64
	err := a.pool().QueryRow(ctx, `SELECT r.id,v.id,v.plate,v.model,r.name,r.block,r.apartment FROM vehicles v JOIN residents r ON r.id=v.resident_id
	  WHERE v.id=$1 OR ($2<>'' AND v.antenna_code=$2) ORDER BY (v.id=$1) DESC LIMIT 1`, uid-vehicleIDBase, code).Scan(&resident, &vehicle, &plate, &model, &name, &block, &apt)
	found := err == nil
	if found {
		desc = plate + " " + model + " - " + name + " (bloco " + block + ", ap " + apt + ")"
	} else if allowed && uid > 0 {
		desc = fmt.Sprintf("Cadastro feito direto na antena (usuário %d)", uid)
	}
	// a antena repete a leitura enquanto o carro está parado; compara o horário da própria
	// antena, para leituras acumuladas não virarem uma só
	key, at := d.Name+"|"+code+"|"+strconv.FormatBool(allowed), time.Unix(num(l["time"]), 0)
	if num(l["time"]) == 0 {
		at = time.Now()
	}
	a.smu.Lock()
	if len(a.lastRead) > 5000 {
		a.lastRead = map[string]time.Time{}
	}
	previous, seen := a.lastRead[key]
	a.smu.Unlock()
	dup := seen && at.Sub(previous).Abs() < 30*time.Second
	tx, err := a.pool().Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if !dup && code != "" {
		if _, err := tx.Exec(ctx, "INSERT INTO events(at,source,credential,allowed,description,resident_id) VALUES(now()-make_interval(secs=>$6),$1,$2,$3,$4,$5)",
			d.Name, code, allowed, desc, resident, readAge(clock, num(l["time"]))); err != nil {
			return err
		}
	}
	if found && allowed {
		if err := movePassage(ctx, tx, *vehicle, "id", d.ID, readAge(clock, num(l["time"]))); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE devices SET last_log=$2 WHERE id=$1", d.ID, num(l["id"])); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	a.smu.Lock()
	a.lastRead[key] = at
	if !found && !dup && code != "" {
		a.unknown = append([]UnknownRead{{code, d.Name, time.Now()}}, a.unknown...)
		if len(a.unknown) > 10 {
			a.unknown = a.unknown[:10]
		}
	}
	a.smu.Unlock()
	return nil
}

func (a *App) runAntennaLogs(ctx context.Context) {
	failing := map[int64]bool{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
		guard("leitura das antenas", func() {
			a.restore.RLock()
			defer a.restore.RUnlock()
			if a.pool() == nil {
				return
			}
			devs, _ := a.uhfDevices(ctx)
			for _, d := range devs {
				err := a.pollAntenna(ctx, d)
				if err != nil && !failing[d.ID] {
					log.Println("antena", d.Name, err) // registra só a primeira falha
				}
				failing[d.ID] = err != nil
			}
		})
	}
}

// readAge são os segundos passados desde a leitura; zero se a antena não informar os horários.
func readAge(clock, read int64) float64 {
	if age := clock - read; clock > 0 && read > 0 && age > 0 {
		return float64(age)
	}
	return 0
}
