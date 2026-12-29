package main

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

// queryJSON devolve o resultado de um SELECT como lista JSON.
func (a *App) queryJSON(w http.ResponseWriter, ctx context.Context, sql string, args ...any) error {
	var out []byte
	if err := a.pool().QueryRow(ctx, "SELECT coalesce(json_agg(t),'[]') FROM ("+sql+") t", args...).Scan(&out); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, err := w.Write(out)
	return err
}

func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

var (
	nonDigit = regexp.MustCompile(`\D`)
	nonAlnum = regexp.MustCompile(`[^A-Z0-9]`)
	plateRe  = regexp.MustCompile(`^[A-Z]{3}[0-9][A-Z0-9][0-9]{2}$`) // antiga e Mercosul
)

func normPlate(s string) string { return nonAlnum.ReplaceAllString(strings.ToUpper(s), "") }

// normTag remove separadores e zeros à esquerda, para o número digitado bater com o lido.
func normTag(s string) string {
	t := nonAlnum.ReplaceAllString(strings.ToUpper(s), "")
	if z := strings.TrimLeft(t, "0"); z != "" {
		return z
	}
	return t
}

// ---- funcionários ----

type Employee struct {
	Name     string `json:"name"`
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
	CPF      string `json:"cpf"`
	Phone    string `json:"phone"`
	Active   bool   `json:"active"`
	Photo    string `json:"photo"` // JPEG em base64; "keep" mantém a atual
	Consent  bool   `json:"consent"`
	Reason   string `json:"inactive_reason"`
	// leitores faciais em que o funcionário NÃO pode entrar; ausente = não alterar
	Blocked *[]int64 `json:"blocked"`
}

// visibleRoles são os perfis cujos dados pessoais o usuário pode ver: os que ele pode cadastrar.
func (a *App) visibleRoles(ctx context.Context, u User) ([]string, error) {
	rows, err := a.pool().Query(ctx, "SELECT key FROM profiles")
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, k := range keys {
		_, perms, err := a.profile(ctx, k)
		if err != nil {
			return nil, err
		}
		if u.manages(k, perms) {
			out = append(out, k)
		}
	}
	return out, nil
}

func (a *App) listEmployees(w http.ResponseWriter, r *http.Request, u User) error {
	roles, err := a.visibleRoles(r.Context(), u)
	if err != nil {
		return err
	}
	return a.queryJSON(w, r.Context(), `SELECT e.id,e.name,e.username,e.role,
	  CASE WHEN e.role=ANY($1) OR e.id=$2 THEN e.cpf ELSE '' END AS cpf,CASE WHEN e.role=ANY($1) OR e.id=$2 THEN e.phone ELSE '' END AS phone,e.active,coalesce(e.consent,FALSE) AS consent,coalesce(e.photo,'')<>'' AS has_photo,
	  CASE WHEN e.role=ANY($1) OR e.id=$2 THEN coalesce(e.inactive_reason,'') ELSE '' END AS inactive_reason,
	  CASE WHEN e.role=ANY($1) OR e.id=$2 THEN e.inactive_at END AS inactive_at,CASE WHEN e.role=ANY($1) OR e.id=$2 THEN coalesce(e.inactive_by,'') ELSE '' END AS inactive_by,
	  (SELECT coalesce(json_agg(b.device_id),'[]') FROM employee_blocks b WHERE b.employee_id=e.id) AS blocked,
	  (SELECT string_agg(d.name||': '||s.message, '; ') FROM employee_sync s JOIN devices d ON d.id=s.device_id WHERE s.employee_id=e.id AND NOT s.ok) AS sync_error,
	  (SELECT count(*) FROM employee_sync s WHERE s.employee_id=e.id AND s.ok AND s.message<>'bloqueado') AS synced
	  FROM employees e ORDER BY e.name`, roles, u.ID)
}

func (a *App) saveEmployee(w http.ResponseWriter, r *http.Request, u User) error {
	var e Employee
	if err := decode(r, &e); err != nil {
		return err
	}
	e.Name, e.Username = strings.TrimSpace(e.Name), strings.ToLower(strings.TrimSpace(e.Username))
	id := pathID(r)
	defer a.lockRecords("e", id)()
	if e.CPF = nonDigit.ReplaceAllString(e.CPF, ""); e.CPF != "" && len(e.CPF) != 11 {
		return bad("O CPF deve ter 11 números.")
	}
	if e.Password == "blue@blue" {
		return bad("Escolha uma senha diferente da senha padrão.")
	}
	if e.Name == "" || e.Username == "" {
		return bad("Informe nome e usuário.")
	}
	roleName, rolePerms, err := a.profile(r.Context(), e.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return bad("Perfil inválido.")
	} else if err != nil {
		return err
	}
	if (id == 0 || e.Password != "") && (len(e.Password) < 6 || len(e.Password) > 72) {
		return bad("A senha deve ter de 6 a 72 caracteres.")
	}
	// quem não é administrador só cadastra quem tem menos permissões que ele
	if !u.manages(e.Role, rolePerms) {
		return httpError{403, "Seu perfil não permite cadastrar funcionários com o perfil " + roleName + "."}
	}
	if id != 0 && u.Role != adminRole {
		var role string
		if err := a.pool().QueryRow(r.Context(), "SELECT role FROM employees WHERE id=$1", id).Scan(&role); err != nil {
			return httpError{404, "Funcionário não encontrado."}
		}
		_, current, err := a.profile(r.Context(), role)
		if err != nil || !u.manages(role, current) {
			return httpError{403, "Seu perfil não permite alterar este funcionário."}
		}
	}
	if id == u.ID && (!e.Active || e.Role != u.Role) {
		return bad("Você não pode desativar ou mudar o perfil do próprio usuário.")
	}
	if id != 0 {
		var current string
		if err := a.pool().QueryRow(r.Context(), "SELECT username FROM employees WHERE id=$1", id).Scan(&current); errors.Is(err, pgx.ErrNoRows) {
			return httpError{404, "Funcionário não encontrado."}
		} else if err != nil {
			return err
		}
		if current == "admin" && e.Username != "admin" {
			return bad("O nome de usuário do admin do sistema não pode ser alterado.")
		}
	}
	if err := checkReason(e.Active, &e.Reason); err != nil {
		return err
	}
	keepPhoto := e.Photo == "keep"
	if keepPhoto {
		e.Photo = ""
	}
	if err := checkPhoto(e.Photo, keepPhoto, e.Consent, "funcionário"); err != nil {
		return err
	}
	hash := ""
	if e.Password != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(e.Password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		hash = string(h)
	}
	isNew := id == 0
	tx, err := a.pool().Begin(r.Context())
	if err != nil {
		return err
	}
	defer tx.Rollback(r.Context())
	if isNew {
		err = tx.QueryRow(r.Context(), "INSERT INTO employees(name,username,password_hash,role,cpf,phone,active,consent,photo) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id",
			e.Name, e.Username, hash, e.Role, e.CPF, e.Phone, e.Active, e.Consent, e.Photo).Scan(&id)
	} else {
		_, err = tx.Exec(r.Context(), `UPDATE employees SET name=$2,username=$3,password_hash=coalesce(nullif($4,''),password_hash),role=$5,cpf=$6,phone=$7,active=$8,
		  consent=$9,photo=CASE WHEN $11 THEN photo ELSE $10 END WHERE id=$1`, id, e.Name, e.Username, hash, e.Role, e.CPF, e.Phone, e.Active, e.Consent, e.Photo, keepPhoto)
	}
	if err != nil {
		return err
	}
	if err := saveReason(r.Context(), tx, "employees", id, e.Reason, who(u)); err != nil {
		return err
	}
	if e.Blocked != nil {
		if _, err := tx.Exec(r.Context(), "DELETE FROM employee_blocks WHERE employee_id=$1", id); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), "INSERT INTO employee_blocks(employee_id,device_id) SELECT $1,id FROM devices WHERE id=ANY($2)", id, *e.Blocked); err != nil {
			return err
		}
	}
	if err := markFace(r.Context(), tx, employeeFaces, id); err != nil {
		return err
	}
	if err := tx.Commit(r.Context()); err != nil {
		return err
	}
	r = r.WithContext(context.WithoutCancel(r.Context()))
	saved := e.Name + " (" + e.Username + "), perfil " + roleName
	if !e.Active {
		saved += ", INATIVO (motivo: " + e.Reason + ")"
	}
	if !isNew && e.Password != "" {
		saved += ", senha redefinida"
	}
	a.audit(r.Context(), who(u), created(isNew, "funcionário"), saved)
	if !isNew && (e.Password != "" || !e.Active) {
		a.dropSessions(r, id) // senha trocada ou acesso suspenso encerra as sessões abertas
	}
	writeJSON(w, 200, map[string]any{"id": id, "warnings": a.syncPerson(r.Context(), employeeFaces, id)})
	return nil
}

func (a *App) deleteEmployee(w http.ResponseWriter, r *http.Request, u User) error {
	id := pathID(r)
	if id == u.ID {
		return bad("Você não pode excluir o próprio usuário.")
	}
	var username string
	if err := a.pool().QueryRow(r.Context(), "SELECT username FROM employees WHERE id=$1", id).Scan(&username); err != nil {
		return httpError{404, "Funcionário não encontrado."}
	}
	if username == "admin" {
		return bad("O usuário admin do sistema não pode ser excluído.")
	}
	removed := a.label(r.Context(), employeeLabel, id)
	defer a.lockRecords("e", id)()
	// desativa antes: perde o acesso ao sistema e nenhum reenvio grava a pessoa de novo
	if _, err := a.pool().Exec(r.Context(), "UPDATE employees SET active=FALSE,inactive_reason=coalesce(inactive_reason,'Exclusão pendente'),inactive_at=coalesce(inactive_at,now()) WHERE id=$1", id); err != nil {
		return err
	}
	a.dropSessions(r, id)
	if _, err := a.pool().Exec(r.Context(), "UPDATE employee_sync SET ok=FALSE,message='pendente' WHERE employee_id=$1", id); err != nil {
		return err
	}
	if failed := a.blockOnDevices(r.Context(), employeeFaces, id); len(failed) > 0 {
		a.audit(r.Context(), who(u), "Desativou funcionário (exclusão pendente nos aparelhos)", removed)
		return httpError{409, "O funcionário foi DESATIVADO, mas não excluído, pois não foi possível bloquear o acesso em: " + strings.Join(failed, "; ") + ". Tente excluir novamente quando o equipamento estiver acessível. Se o aparelho foi retirado de vez, exclua-o em Equipamentos."}
	}
	if _, err := a.pool().Exec(r.Context(), "DELETE FROM employees WHERE id=$1", id); err != nil {
		return err
	}
	a.audit(r.Context(), who(u), "Excluiu funcionário", removed)
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

func (a *App) changePassword(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct{ Current, New string }
	if err := decode(r, &in); err != nil {
		return err
	}
	var hash string
	if err := a.pool().QueryRow(r.Context(), "SELECT password_hash FROM employees WHERE id=$1", u.ID).Scan(&hash); err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Current)) != nil {
		return bad("Senha atual incorreta.")
	}
	if len(in.New) < 6 || len(in.New) > 72 || in.New == "blue@blue" {
		return bad("A nova senha deve ter de 6 a 72 caracteres e ser diferente da padrão.")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(in.New), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if _, err = a.pool().Exec(r.Context(), "UPDATE employees SET password_hash=$2 WHERE id=$1", u.ID, string(h)); err != nil {
		return err
	}
	a.dropSessions(r, u.ID)
	a.audit(r.Context(), who(u), "Alterou a própria senha", "")
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

// ---- moradores ----

type Resident struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CPF       string `json:"cpf"`
	RG        string `json:"rg"`
	Phone     string `json:"phone"`
	Email     string `json:"email"`
	Block     string `json:"block"`
	Apartment string `json:"apartment"`
	Kind      string `json:"kind"`
	Notes     string `json:"notes"`
	Photo     string `json:"photo"` // JPEG em base64
	Consent   bool   `json:"consent"`
	Active    bool   `json:"active"`
	Reason    string `json:"inactive_reason"` // obrigatório quando inativo
	// leitores faciais em que o morador NÃO pode entrar; ausente = não alterar
	Blocked *[]int64 `json:"blocked"`
}

func (a *App) listResidents(w http.ResponseWriter, r *http.Request, u User) error {
	// quem só cadastra veículos recebe apenas o necessário para escolher o morador
	if !u.can(permResidents) {
		return a.queryJSON(w, r.Context(), "SELECT id,name,block,apartment FROM residents ORDER BY name LIMIT 1000")
	}
	return a.queryJSON(w, r.Context(), `SELECT r.id,r.name,r.cpf,r.rg,r.phone,r.email,r.block,r.apartment,r.kind,r.notes,r.consent,r.active,
	  coalesce(r.inactive_reason,'') AS inactive_reason,r.inactive_at,coalesce(r.inactive_by,'') AS inactive_by,
	  r.photo<>'' AS has_photo,
	  (SELECT coalesce(json_agg(b.device_id),'[]') FROM access_blocks b WHERE b.resident_id=r.id) AS blocked,
	  (SELECT string_agg(d.name, ', ' ORDER BY d.name) FROM access_blocks b JOIN devices d ON d.id=b.device_id WHERE b.resident_id=r.id) AS blocked_names,
	  (SELECT count(*) FROM vehicles v WHERE v.resident_id=r.id) AS vehicles,
	  (SELECT string_agg(d.name||': '||s.message, '; ') FROM sync_status s JOIN devices d ON d.id=s.device_id WHERE s.resident_id=r.id AND NOT s.ok) AS sync_error,
	  (SELECT count(*) FROM sync_status s WHERE s.resident_id=r.id AND s.ok AND s.message<>'bloqueado') AS synced
	  FROM residents r
	  WHERE $1='' OR r.name ILIKE '%'||$1||'%' OR r.cpf ILIKE '%'||$1||'%' OR r.apartment ILIKE $1 OR r.block ILIKE $1
	  ORDER BY r.name LIMIT 1000`, strings.TrimSpace(r.URL.Query().Get("q")))
}

func (a *App) residentPhoto(w http.ResponseWriter, r *http.Request, _ User) error {
	var p string
	if err := a.pool().QueryRow(r.Context(), "SELECT photo FROM residents WHERE id=$1", pathID(r)).Scan(&p); err != nil {
		return httpError{404, "Sem foto."}
	}
	writeJSON(w, 200, map[string]string{"photo": p})
	return nil
}

// checkPhoto valida a foto facial e exige o consentimento (LGPD).
func checkPhoto(photo string, keep, consent bool, who string) error {
	if photo != "" {
		raw, err := base64.StdEncoding.DecodeString(photo)
		if err != nil || http.DetectContentType(raw) != "image/jpeg" || len(raw) > 100*1024 {
			return bad("A foto deve ser um JPEG de até 100 KB.")
		}
	}
	if (photo != "" || keep) && !consent {
		return bad("Para guardar a foto facial é preciso registrar o consentimento do " + who + " (LGPD).")
	}
	return nil
}

func (a *App) employeePhoto(w http.ResponseWriter, r *http.Request, u User) error {
	var p, role string
	id := pathID(r)
	if err := a.pool().QueryRow(r.Context(), "SELECT coalesce(photo,''),role FROM employees WHERE id=$1", id).Scan(&p, &role); err != nil {
		return httpError{404, "Sem foto."}
	}
	roles, err := a.visibleRoles(r.Context(), u)
	if err != nil {
		return err
	}
	if id != u.ID && !slices.Contains(roles, role) {
		return httpError{403, "Seu perfil não permite ver a foto deste funcionário."}
	}
	writeJSON(w, 200, map[string]string{"photo": p})
	return nil
}

func (a *App) saveResident(w http.ResponseWriter, r *http.Request, u User) error {
	var m Resident
	if err := decode(r, &m); err != nil {
		return err
	}
	m.Name, m.Apartment, m.Block = strings.TrimSpace(m.Name), strings.TrimSpace(m.Apartment), strings.TrimSpace(m.Block)
	m.CPF = nonDigit.ReplaceAllString(m.CPF, "")
	if m.Name == "" || m.Apartment == "" {
		return bad("Informe o nome e o apartamento/casa.")
	}
	if m.CPF != "" && len(m.CPF) != 11 {
		return bad("O CPF deve ter 11 números.")
	}
	if err := checkReason(m.Active, &m.Reason); err != nil {
		return err
	}
	id := pathID(r)
	defer a.lockRecords("r", id)()
	isNew := id == 0
	keepPhoto := m.Photo == "keep"
	if keepPhoto {
		m.Photo = ""
	}
	if err := checkPhoto(m.Photo, keepPhoto, m.Consent, "morador"); err != nil {
		return err
	}
	args := []any{m.Name, m.CPF, m.RG, m.Phone, m.Email, m.Block, m.Apartment, m.Kind, m.Notes, m.Consent, m.Active, m.Photo}
	// cadastro e bloqueios são gravados juntos, antes de qualquer envio aos leitores
	tx, err := a.pool().Begin(r.Context())
	if err != nil {
		return err
	}
	defer tx.Rollback(r.Context())
	if id == 0 {
		err = tx.QueryRow(r.Context(), `INSERT INTO residents(name,cpf,rg,phone,email,block,apartment,kind,notes,consent,active,photo)
		  VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`, args...).Scan(&id)
	} else {
		photo := "$12"
		if keepPhoto {
			photo = "CASE WHEN $12='' THEN photo ELSE $12 END"
		}
		err = tx.QueryRow(r.Context(), `UPDATE residents SET name=$1,cpf=$2,rg=$3,phone=$4,email=$5,block=$6,apartment=$7,kind=$8,notes=$9,consent=$10,active=$11,photo=`+photo+`
		  WHERE id=$13 RETURNING id`, append(args, id)...).Scan(&id)
	}
	if err == pgx.ErrNoRows {
		return httpError{404, "Morador não encontrado."}
	}
	if err != nil {
		return err
	}
	if err := saveReason(r.Context(), tx, "residents", id, m.Reason, who(u)); err != nil {
		return err
	}
	if m.Blocked != nil {
		if _, err := tx.Exec(r.Context(), "DELETE FROM access_blocks WHERE resident_id=$1", id); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), "INSERT INTO access_blocks(resident_id,device_id) SELECT $1,id FROM devices WHERE id=ANY($2)", id, *m.Blocked); err != nil {
			return err
		}
	}
	if err := markResident(r.Context(), tx, id); err != nil {
		return err
	}
	if err := tx.Commit(r.Context()); err != nil {
		return err
	}
	r = r.WithContext(context.WithoutCancel(r.Context()))
	a.audit(r.Context(), who(u), created(isNew, "morador"), a.label(r.Context(), residentLabel, id))
	warnings := a.syncPerson(r.Context(), residentFaces, id)
	// bloquear ou reativar o morador vale também para os veículos nas antenas
	if vehicles, err := a.vehicleIDs(r.Context(), "SELECT id FROM vehicles WHERE resident_id=$1", id); err != nil {
		warnings = append(warnings, err.Error())
	} else {
		warnings = append(warnings, a.syncVehicles(r.Context(), vehicles...)...)
	}
	writeJSON(w, 200, map[string]any{"id": id, "warnings": warnings})
	return nil
}

func (a *App) deleteResident(w http.ResponseWriter, r *http.Request, u User) error {
	id := pathID(r)
	defer a.lockRecords("r", id)()
	removed := a.label(r.Context(), residentLabel, id)
	// desativa antes: nenhum reenvio em andamento pode gravar a pessoa de novo
	if tag, err := a.pool().Exec(r.Context(), "UPDATE residents SET active=FALSE,inactive_reason=coalesce(inactive_reason,'Exclusão pendente'),inactive_at=coalesce(inactive_at,now()) WHERE id=$1", id); err != nil {
		return err
	} else if tag.RowsAffected() == 0 {
		return httpError{404, "Morador não encontrado."}
	}
	if _, err := a.pool().Exec(r.Context(), "UPDATE sync_status SET ok=FALSE,message='pendente' WHERE resident_id=$1", id); err != nil {
		return err
	}
	if _, err := a.pool().Exec(r.Context(), "UPDATE vehicle_sync SET ok=FALSE,message='pendente' WHERE vehicle_id IN (SELECT id FROM vehicles WHERE resident_id=$1)", id); err != nil {
		return err
	}
	// Nada é apagado dos aparelhos. O cadastro só sai do sistema depois do acesso bloqueado neles.
	vehicles, err := a.vehicleIDs(r.Context(), "SELECT id FROM vehicles WHERE resident_id=$1", id)
	if err != nil {
		return err
	}
	failed := a.blockVehicles(r.Context(), vehicles...)
	if failed = append(failed, a.blockOnDevices(r.Context(), residentFaces, id)...); len(failed) > 0 {
		a.audit(r.Context(), who(u), "Desativou morador (exclusão pendente nos aparelhos)", removed)
		return httpError{409, "O morador foi DESATIVADO, mas não excluído, pois não foi possível bloquear o acesso em: " + strings.Join(failed, "; ") + ". Tente excluir novamente quando o equipamento estiver acessível. Se o aparelho foi retirado de vez, exclua-o em Equipamentos."}
	}
	if _, err := a.pool().Exec(r.Context(), "DELETE FROM residents WHERE id=$1", id); err != nil {
		return err
	}
	a.audit(r.Context(), who(u), "Excluiu morador", removed)
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

// ---- veículos ----

type Vehicle struct {
	ResidentID int64  `json:"resident_id"`
	Kind       string `json:"kind"` // "" (carro) ou "moto"
	Plate      string `json:"plate"`
	Model      string `json:"model"`
	Color      string `json:"color"`
	Tag        string `json:"tag"`
	Active     bool   `json:"active"`
	Reason     string `json:"inactive_reason"`
	Antenna    string `json:"antenna_code"` // leitura da própria antena (opcional)
}

func (a *App) listVehicles(w http.ResponseWriter, r *http.Request, _ User) error {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	return a.queryJSON(w, r.Context(), `SELECT v.id,v.resident_id,coalesce(v.kind,'') AS kind,v.plate,v.model,v.color,v.tag,v.active,coalesce(v.antenna_code,'') AS antenna_code,
	  coalesce(v.inactive_reason,'') AS inactive_reason,v.inactive_at,coalesce(v.inactive_by,'') AS inactive_by,
	  (SELECT string_agg(d.name||': '||s.message, '; ') FROM vehicle_sync s JOIN devices d ON d.id=s.device_id WHERE s.vehicle_id=v.id AND NOT s.ok) AS sync_error,r.name AS resident,r.block,r.apartment
	  FROM vehicles v JOIN residents r ON r.id=v.resident_id
	  WHERE $1='' OR v.plate ILIKE '%'||$2||'%' AND $2<>'' OR v.tag ILIKE '%'||$2||'%' AND $2<>'' OR v.model ILIKE '%'||$1||'%' OR r.name ILIKE '%'||$1||'%'
	  ORDER BY v.plate LIMIT 1000`, q, normPlate(q))
}

func (a *App) saveVehicle(w http.ResponseWriter, r *http.Request, u User) error {
	var v Vehicle
	if err := decode(r, &v); err != nil {
		return err
	}
	if v.Antenna = strings.TrimSpace(v.Antenna); v.Antenna == "" && areaCodeRe.MatchString(v.Tag) {
		v.Antenna = antennaCode(v.Tag) // tag informada como "área,código"
	}
	if v.Antenna != "" && !strings.HasPrefix(v.Antenna, "C:") && !strings.HasPrefix(v.Antenna, "U:") {
		return bad("Código da antena inválido.")
	}
	v.Plate, v.Tag, v.Model = normPlate(v.Plate), normTag(v.Tag), strings.TrimSpace(v.Model)
	if v.Kind != "" && v.Kind != "moto" {
		return bad("Tipo de veículo inválido.")
	}
	switch {
	case v.ResidentID == 0:
		return bad("Selecione o morador.")
	case !plateRe.MatchString(v.Plate):
		return bad("Placa inválida. Use ABC1234 ou ABC1D23.")
	case v.Model == "":
		return bad("Informe o modelo do veículo.")
	case v.Tag == "":
		return bad("Informe o número da tag.")
	}
	if err := checkReason(v.Active, &v.Reason); err != nil {
		return err
	}
	id := pathID(r)
	defer a.lockRecords("r", v.ResidentID, a.vehicleOwner(r.Context(), id))()
	isNew := id == 0
	tx, err := a.pool().Begin(r.Context())
	if err != nil {
		return err
	}
	defer tx.Rollback(r.Context())
	if id == 0 {
		err = tx.QueryRow(r.Context(), "INSERT INTO vehicles(resident_id,plate,model,color,tag,active,antenna_code,kind) VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id",
			v.ResidentID, v.Plate, v.Model, v.Color, v.Tag, v.Active, v.Antenna, v.Kind).Scan(&id)
	} else {
		// ao trocar a tag, o código lido da tag antiga não pode continuar liberando o portão
		var tag pgconn.CommandTag
		tag, err = tx.Exec(r.Context(), `UPDATE vehicles SET resident_id=$2,plate=$3,model=$4,color=$5,tag=$6,active=$7,
		  antenna_code=CASE WHEN tag<>$6 AND coalesce(antenna_code,'')=$8 THEN '' ELSE $8 END,kind=$9 WHERE id=$1`,
			id, v.ResidentID, v.Plate, v.Model, v.Color, v.Tag, v.Active, v.Antenna, v.Kind)
		if err == nil && tag.RowsAffected() == 0 {
			return httpError{404, "Veículo não encontrado."}
		}
	}
	if err != nil {
		return err
	}
	if err := saveReason(r.Context(), tx, "vehicles", id, v.Reason, who(u)); err != nil {
		return err
	}
	if err := markVehicles(r.Context(), tx, "v.id=$1", id); err != nil {
		return err
	}
	if err := tx.Commit(r.Context()); err != nil {
		return err
	}
	r = r.WithContext(context.WithoutCancel(r.Context()))
	a.audit(r.Context(), who(u), created(isNew, "veículo"), a.label(r.Context(), vehicleLabel, id))
	writeJSON(w, 200, map[string]any{"ok": true, "warnings": a.syncVehicles(r.Context(), id)})
	return nil
}

func (a *App) deleteVehicle(w http.ResponseWriter, r *http.Request, u User) error {
	id := pathID(r)
	defer a.lockRecords("r", a.vehicleOwner(r.Context(), id))()
	removed := a.label(r.Context(), vehicleLabel, id)
	if tag, err := a.pool().Exec(r.Context(), "UPDATE vehicles SET active=FALSE,inactive_reason=coalesce(inactive_reason,'Exclusão pendente'),inactive_at=coalesce(inactive_at,now()) WHERE id=$1", id); err != nil {
		return err
	} else if tag.RowsAffected() == 0 {
		return httpError{404, "Veículo não encontrado."}
	}
	if _, err := a.pool().Exec(r.Context(), "UPDATE vehicle_sync SET ok=FALSE,message='pendente' WHERE vehicle_id=$1", id); err != nil {
		return err
	}
	if failed := a.blockVehicles(r.Context(), id); len(failed) > 0 {
		a.audit(r.Context(), who(u), "Bloqueou veículo (exclusão pendente na antena)", removed)
		return httpError{409, "O veículo foi BLOQUEADO no sistema, mas não excluído, pois não foi possível bloqueá-lo em: " + strings.Join(failed, "; ") + ". Ele ainda pode abrir o portão. Tente novamente quando a antena estiver acessível. Se ela foi retirada de vez, exclua-a em Equipamentos."}
	}
	if _, err := a.pool().Exec(r.Context(), "DELETE FROM vehicles WHERE id=$1", id); err != nil {
		return err
	}
	a.audit(r.Context(), who(u), "Excluiu veículo", removed)
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

// ---- acessos ----

func (a *App) listEvents(w http.ResponseWriter, r *http.Request, u User) error {
	// sem a permissão de histórico, só as últimas leituras mostradas na portaria
	day, limit := r.URL.Query().Get("date"), 500
	if !u.can(permHistory) {
		day, limit = "", 20
	}
	if day != "" {
		if _, err := time.Parse("2006-01-02", day); err != nil {
			return bad("Data inválida.")
		}
	}
	// o vínculo com o morador (e a foto) só vai para quem pode consultar moradores
	return a.queryJSON(w, r.Context(), `SELECT id,at,source,credential,allowed,description,CASE WHEN $3 THEN resident_id END AS resident_id FROM events
	  WHERE $1='' OR (at >= $1::date AND at < $1::date + 1) ORDER BY at DESC,id DESC LIMIT $2`, day, limit, u.can(permResidents))
}

func (a *App) summary(w http.ResponseWriter, r *http.Request, u User) error {
	var res, veh, today, denied int
	err := a.pool().QueryRow(r.Context(), `SELECT (SELECT count(*) FROM residents WHERE active),(SELECT count(*) FROM vehicles WHERE active),
	  (SELECT count(*) FROM events WHERE at>=current_date),(SELECT count(*) FROM events WHERE at>=current_date AND NOT allowed)`).Scan(&res, &veh, &today, &denied)
	if err != nil {
		return err
	}
	spots, err := a.parking(r.Context())
	if err != nil {
		return err
	}
	// sem uma antena de cada sentido os quadros de vagas não mudam
	var directions int
	if err := a.pool().QueryRow(r.Context(), "SELECT count(DISTINCT direction) FROM devices WHERE active AND direction IN ('entrada','saida')").Scan(&directions); err != nil {
		return err
	}
	a.smu.Lock()
	unknown := append([]UnknownRead{}, a.unknown...)
	a.smu.Unlock()
	out := map[string]any{"residents": res, "vehicles": veh, "today": today, "denied": denied, "unknown": unknown,
		"spots": totalSpots, "occupied": spots.Occupied, "free": totalSpots - spots.Occupied, "parking_ready": directions == 2}
	// quais apartamentos estão com o carro dentro só vai para quem consulta moradores
	if u.can(permResidents) {
		out["map"], out["unrecognized"] = spots.Units, spots.Unrecognized
	}
	writeJSON(w, 200, out)
	return nil
}

func (a *App) registerAPI(mux *http.ServeMux) {
	const adm = adminRole // exclusões e configurações: somente o administrador
	mux.HandleFunc("GET /api/me", a.auth(func(w http.ResponseWriter, _ *http.Request, u User) error { writeJSON(w, 200, u); return nil }))
	mux.HandleFunc("POST /api/password", a.auth(a.changePassword))
	mux.HandleFunc("GET /api/summary", a.auth(a.summary))
	mux.HandleFunc("GET /api/profiles", a.auth(a.listProfiles, permEmployees))
	mux.HandleFunc("POST /api/profiles", a.auth(a.saveProfile, adm))
	mux.HandleFunc("PUT /api/profiles/{key}", a.auth(a.saveProfile, adm))
	mux.HandleFunc("DELETE /api/profiles/{key}", a.auth(a.deleteProfile, adm))
	mux.HandleFunc("GET /api/employees", a.auth(a.listEmployees, permEmployees))
	mux.HandleFunc("GET /api/employees/{id}/photo", a.auth(a.employeePhoto, permEmployees))
	mux.HandleFunc("POST /api/employees", a.auth(a.saveEmployee, permEmployees))
	mux.HandleFunc("PUT /api/employees/{id}", a.auth(a.saveEmployee, permEmployees))
	mux.HandleFunc("DELETE /api/employees/{id}", a.auth(a.deleteEmployee, adm))
	mux.HandleFunc("GET /api/residents", a.auth(a.listResidents, permResidents, permVehiclesEdit))
	mux.HandleFunc("GET /api/residents/{id}/photo", a.auth(a.residentPhoto, permResidents))
	mux.HandleFunc("POST /api/residents", a.auth(a.saveResident, permResidentsEdit))
	mux.HandleFunc("PUT /api/residents/{id}", a.auth(a.saveResident, permResidentsEdit))
	mux.HandleFunc("DELETE /api/residents/{id}", a.auth(a.deleteResident, adm))
	mux.HandleFunc("GET /api/vehicles", a.auth(a.listVehicles, permVehicles))
	mux.HandleFunc("POST /api/vehicles", a.auth(a.saveVehicle, permVehiclesEdit))
	mux.HandleFunc("PUT /api/vehicles/{id}", a.auth(a.saveVehicle, permVehiclesEdit))
	mux.HandleFunc("DELETE /api/vehicles/{id}", a.auth(a.deleteVehicle, adm))
	mux.HandleFunc("GET /api/events", a.auth(a.listEvents))
	mux.HandleFunc("GET /api/access-points", a.auth(a.accessPoints, permResidents, permEmployees))
	mux.HandleFunc("GET /api/devices", a.auth(a.listDevices, adm))
	mux.HandleFunc("POST /api/devices", a.auth(a.saveDevice, adm))
	mux.HandleFunc("PUT /api/devices/{id}", a.auth(a.saveDevice, adm))
	mux.HandleFunc("DELETE /api/devices/{id}", a.auth(a.deleteDevice, adm))
	mux.HandleFunc("POST /api/devices/{id}/test", a.auth(a.testDevice, adm))
	mux.HandleFunc("POST /api/devices/{id}/sync", a.auth(a.syncDevice, adm))
	mux.HandleFunc("GET /api/network", a.auth(a.network, adm))
	mux.HandleFunc("GET /api/integration", a.auth(a.integrationInfo, adm))
	mux.HandleFunc("GET /api/export/faces", a.auth(a.exportFaces, adm))
	mux.HandleFunc("GET /api/backup", a.auth(a.downloadBackup, adm))
	mux.HandleFunc("POST /api/backup/restore", a.auth(a.restoreBackup, adm))
	mux.HandleFunc("GET /api/backup/schedule", a.auth(a.backupSchedule, adm))
	mux.HandleFunc("PUT /api/backup/schedule", a.auth(a.setBackupSchedule, adm))
	mux.HandleFunc("GET /api/logs", a.auth(a.listLogs, adm))
	mux.HandleFunc("GET /api/folders", a.auth(a.listFolders, adm))
	mux.HandleFunc("POST /api/folders", a.auth(a.createFolder, adm))
}

// checkReason exige o motivo de quem está sendo desativado.
func checkReason(active bool, reason *string) error {
	*reason = strings.TrimSpace(*reason)
	if active {
		*reason = ""
	} else if *reason == "" || len([]rune(*reason)) > 500 {
		return bad("Informe o motivo da desativação (até 500 letras).")
	}
	return nil
}

// saveReason guarda o motivo, quando e quem desativou; reativar limpa (fica nos logs).
func saveReason(ctx context.Context, tx pgx.Tx, table string, id int64, reason, by string) error {
	_, err := tx.Exec(ctx, "UPDATE "+table+` SET inactive_reason=NULLIF($2,''),
	  inactive_at=CASE WHEN active THEN NULL ELSE coalesce(inactive_at,now()) END,
	  inactive_by=CASE WHEN active THEN NULL ELSE coalesce(inactive_by,$3) END WHERE id=$1`, id, reason, by)
	return err
}
