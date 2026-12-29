package main

// Drivers de leitores faciais. Para suportar um novo fabricante, implemente
// FaceDriver e registre-o em driverFor.

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Device struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Host      string `json:"host"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	Active    bool   `json:"active"`
	Direction string `json:"direction"` // antena de "entrada" ou "saida"
}

// openPassword descriptografa a senha lida do banco. Se o backup veio de outro
// servidor, a senha fica vazia e precisa ser digitada novamente.
func (d *Device) openPassword() {
	p, err := decrypt(d.Password)
	if err != nil {
		log.Printf("equipamento %s: digite a senha novamente (%v)", d.Name, err)
	}
	d.Password = p
}

type FaceDriver interface {
	Test(ctx context.Context) error
	// Upsert cria/atualiza a pessoa e sua foto (JPEG) no leitor.
	// O sistema nunca apaga pessoas dos leitores: quem perde o acesso é bloqueado.
	Upsert(ctx context.Context, id int64, name string, photo []byte) error
	// Block impede o acesso sem apagar a pessoa nem a foto; não falha se ela não existir.
	Block(ctx context.Context, id int64, name string) error
}

var faceTypes = map[string]bool{"intelbras": true, "controlid": true, "hikvision": true}

func driverFor(d Device) (FaceDriver, error) {
	base := strings.TrimRight(d.Host, "/")
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	c := &client{base: base, user: d.Username, pass: d.Password, http: &http.Client{Timeout: 8 * time.Second}}
	switch d.Type {
	case "intelbras":
		return intelbras{c}, nil
	case "controlid", uhfType:
		return &controlID{client: c}, nil
	case "hikvision":
		return hikvision{c}, nil
	}
	return nil, errors.New("tipo de equipamento sem integração direta")
}

// ---- HTTP com autenticação Digest ----

type client struct {
	base, user, pass string
	http             *http.Client
}

var digestParam = regexp.MustCompile(`(\w+)=(?:"([^"]*)"|([^,\s]+))`)

func md5hex(s string) string { h := md5.Sum([]byte(s)); return hex.EncodeToString(h[:]) }

func (c *client) do(ctx context.Context, method, path, ctype string, body []byte) (int, []byte, error) {
	send := func(auth string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		return c.http.Do(req)
	}
	res, err := send("")
	if err != nil {
		return 0, nil, fmt.Errorf("sem comunicação com o equipamento: %w", err)
	}
	if ch := res.Header.Get("WWW-Authenticate"); res.StatusCode == 401 && strings.HasPrefix(ch, "Digest ") {
		res.Body.Close()
		p := map[string]string{}
		for _, m := range digestParam.FindAllStringSubmatch(ch, -1) {
			p[m[1]] = m[2] + m[3]
		}
		u, _ := url.Parse(c.base + path)
		uri := u.RequestURI()
		cnonce, nc := randomHex(8), "00000001"
		ha1, ha2 := md5hex(c.user+":"+p["realm"]+":"+c.pass), md5hex(method+":"+uri)
		response := md5hex(ha1 + ":" + p["nonce"] + ":" + ha2)
		auth := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s"`, c.user, p["realm"], p["nonce"], uri)
		if p["qop"] != "" {
			response = md5hex(strings.Join([]string{ha1, p["nonce"], nc, cnonce, "auth", ha2}, ":"))
			auth += fmt.Sprintf(`, qop=auth, nc=%s, cnonce="%s"`, nc, cnonce)
		}
		auth += fmt.Sprintf(`, response="%s"`, response)
		if p["opaque"] != "" {
			auth += fmt.Sprintf(`, opaque="%s"`, p["opaque"])
		}
		if res, err = send(auth); err != nil {
			return 0, nil, err
		}
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return res.StatusCode, b, err
}

func (c *client) call(ctx context.Context, method, path, ctype string, body []byte) ([]byte, error) {
	code, b, err := c.do(ctx, method, path, ctype, body)
	if err != nil {
		return nil, err
	}
	if code >= 300 {
		return b, fmt.Errorf("equipamento respondeu %d: %.200s", code, strings.TrimSpace(string(b)))
	}
	return b, nil
}

func (c *client) json(ctx context.Context, method, path string, v any) ([]byte, error) {
	b, _ := json.Marshal(v)
	return c.call(ctx, method, path, "application/json", b)
}

// ---- Intelbras (linha Bio-T, API CGI) ----

type intelbras struct{ c *client }

func (d intelbras) Test(ctx context.Context) error {
	_, err := d.c.call(ctx, "GET", "/cgi-bin/magicBox.cgi?action=getSystemInfo", "", nil)
	return err
}

// Block encerra a validade do cadastro no passado.
func (d intelbras) Block(ctx context.Context, id int64, name string) error {
	uid := strconv.FormatInt(id, 10)
	user := map[string]any{"UserID": uid, "UserName": name, "UserType": 0, "Authority": 2, "Doors": []int{0}, "TimeSections": []int{255},
		"ValidFrom": "2000-01-01 00:00:00", "ValidTo": "2000-01-02 00:00:00"}
	_, err := d.c.json(ctx, "POST", "/cgi-bin/AccessUser.cgi?action=updateMulti", map[string]any{"UserList": []any{user}})
	if err != nil { // quem não está no leitor não precisa ser bloqueado
		if b, e := d.c.call(ctx, "GET", "/cgi-bin/AccessUser.cgi?action=list&UserIDList%5B0%5D="+uid, "", nil); e == nil && !bytes.Contains(b, []byte(uid)) {
			return nil
		}
	}
	return err
}

func (d intelbras) Upsert(ctx context.Context, id int64, name string, photo []byte) error {
	if err := d.Test(ctx); err != nil {
		return err
	}
	uid := strconv.FormatInt(id, 10)
	user := map[string]any{"UserID": uid, "UserName": name, "UserType": 0, "Authority": 2, "Doors": []int{0}, "TimeSections": []int{255},
		"ValidFrom": "2020-01-01 00:00:00", "ValidTo": "2037-12-31 23:59:59"}
	if err := d.save(ctx, "AccessUser", map[string]any{"UserList": []any{user}}); err != nil {
		return err
	}
	face := map[string]any{"UserID": uid, "PhotoData": []string{base64.StdEncoding.EncodeToString(photo)}}
	return d.save(ctx, "AccessFace", map[string]any{"FaceList": []any{face}})
}

// save inclui; se já existir, atualiza por cima (nada é apagado do leitor).
func (d intelbras) save(ctx context.Context, service string, body any) error {
	_, err := d.c.json(ctx, "POST", "/cgi-bin/"+service+".cgi?action=insertMulti", body)
	if err != nil {
		if _, e := d.c.json(ctx, "POST", "/cgi-bin/"+service+".cgi?action=updateMulti", body); e == nil {
			return nil
		}
	}
	return err
}

// ---- Control iD (Access API) ----

type controlID struct {
	*client
	session string
}

func (d *controlID) Test(ctx context.Context) error {
	b, err := d.json(ctx, "POST", "/login.fcgi", map[string]string{"login": d.user, "password": d.pass})
	if err != nil {
		return err
	}
	var out struct{ Session string }
	if json.Unmarshal(b, &out) != nil || out.Session == "" {
		return errors.New("login recusado pelo equipamento")
	}
	d.session = url.QueryEscape(out.Session)
	return nil
}

// Block tira a pessoa dos grupos e regras de acesso; o cadastro e a foto ficam.
func (d *controlID) Block(ctx context.Context, id int64, _ string) error {
	if err := d.Test(ctx); err != nil {
		return err
	}
	return d.revoke(ctx, id)
}

func (d *controlID) revoke(ctx context.Context, uid int64) error {
	for _, object := range []string{"user_groups", "user_access_rules"} {
		if _, err := d.json(ctx, "POST", "/destroy_objects.fcgi?session="+d.session,
			map[string]any{"object": object, "where": map[string]any{object: map[string]any{"user_id": uid}}}); err != nil {
			return err
		}
	}
	return nil
}

func (d *controlID) Upsert(ctx context.Context, id int64, name string, photo []byte) error {
	if err := d.Test(ctx); err != nil {
		return err
	}
	// atualiza o cadastro existente; a foto nova substitui a anterior sem apagar a pessoa
	user, err := d.findUser(ctx, id)
	if err != nil {
		return err
	}
	if user == nil {
		err = d.create(ctx, "users", map[string]any{"id": id, "name": name, "registration": strconv.FormatInt(id, 10), "password": ""})
	} else {
		err = d.api(ctx, "modify_objects", map[string]any{"object": "users", "values": map[string]any{"name": name},
			"where": map[string]any{"users": map[string]any{"id": id}}}, nil)
	}
	if err != nil {
		return err
	}
	groups, err := d.load(ctx, "user_groups", map[string]any{"where": map[string]any{"user_groups": map[string]any{"user_id": id}}})
	if err != nil {
		return err
	}
	if len(groups) == 0 {
		if err := d.create(ctx, "user_groups", map[string]any{"user_id": id, "group_id": 1}); err != nil {
			return err
		}
	}
	b, err := d.call(ctx, "POST", fmt.Sprintf("/user_set_image.fcgi?user_id=%d&timestamp=%d&match=0&session=%s", id, time.Now().Unix(), d.session), "application/octet-stream", photo)
	if err != nil {
		return err
	}
	var out struct {
		Success *bool `json:"success"`
	}
	if json.Unmarshal(b, &out) == nil && out.Success != nil && !*out.Success {
		return fmt.Errorf("foto recusada: %.200s", b)
	}
	return nil
}

// ---- Hikvision (ISAPI) ----

type hikvision struct{ c *client }

func (d hikvision) Test(ctx context.Context) error {
	_, err := d.c.call(ctx, "GET", "/ISAPI/System/deviceInfo", "", nil)
	return err
}

// Block encerra a validade no passado. (Valid.enable=false significaria "sem prazo".)
func (d hikvision) Block(ctx context.Context, id int64, name string) error {
	_, err := d.c.json(ctx, "PUT", "/ISAPI/AccessControl/UserInfo/Modify?format=json", map[string]any{"UserInfo": map[string]any{
		"employeeNo": strconv.FormatInt(id, 10), "name": name, "userType": "normal", "doorRight": "1",
		"RightPlan": []any{map[string]any{"doorNo": 1, "planTemplateNo": "1"}},
		"Valid":     map[string]any{"enable": true, "beginTime": "2000-01-01T00:00:00", "endTime": "2000-01-02T00:00:00"},
	}})
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "notexist") {
		return nil // não está no leitor
	}
	return err
}

func (d hikvision) Upsert(ctx context.Context, id int64, name string, photo []byte) error {
	uid := strconv.FormatInt(id, 10)
	_, err := d.c.json(ctx, "PUT", "/ISAPI/AccessControl/UserInfo/SetUp?format=json", map[string]any{"UserInfo": map[string]any{
		"employeeNo": uid, "name": name, "userType": "normal", "doorRight": "1",
		"RightPlan": []any{map[string]any{"doorNo": 1, "planTemplateNo": "1"}},
		"Valid":     map[string]any{"enable": true, "beginTime": "2020-01-01T00:00:00", "endTime": "2037-12-31T23:59:59"},
	}})
	if err != nil {
		return err
	}
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	meta, _ := json.Marshal(map[string]string{"faceLibType": "blackFD", "FDID": "1", "FPID": uid})
	_ = m.WriteField("FaceDataRecord", string(meta))
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="img"; filename="face.jpg"`)
	h.Set("Content-Type", "image/jpeg")
	part, _ := m.CreatePart(h)
	_, _ = part.Write(photo)
	m.Close()
	_, err = d.c.call(ctx, "PUT", "/ISAPI/Intelligent/FDLib/FDSetUp?format=json", m.FormDataContentType(), body.Bytes())
	return err
}

// ---- sincronização ----

// faceKind descreve quem tem reconhecimento facial: moradores e funcionários.
type faceKind struct {
	table, sync, blocks, column string
	base                        int64 // número do cadastro no leitor = base + id
	label                       string
}

var (
	residentFaces = faceKind{"residents", "sync_status", "access_blocks", "resident_id", faceIDBase, "morador"}
	employeeFaces = faceKind{"employees", "employee_sync", "employee_blocks", "employee_id", employeeIDBase, "funcionário"}
	faceKinds     = []faceKind{residentFaces, employeeFaces}
)

func (a *App) faceDevices(ctx context.Context) ([]Device, error) {
	// desativados entram só se houver bloqueio pendente para eles
	query := "SELECT id,name,type,host,username,password,active FROM devices d WHERE active"
	for _, k := range faceKinds {
		query += ` OR EXISTS(SELECT 1 FROM ` + k.sync + ` s JOIN ` + k.table + ` p ON p.id=s.` + k.column + ` WHERE s.device_id=d.id AND NOT s.ok
		  AND (NOT p.active OR EXISTS(SELECT 1 FROM ` + k.blocks + ` b WHERE b.` + k.column + `=p.id AND b.device_id=d.id)))`
	}
	rows, err := a.pool().Query(ctx, query+" ORDER BY id")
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
		if faceTypes[d.Type] {
			out = append(out, d)
		}
	}
	return out, rows.Err()
}

// syncOne atualiza uma pessoa em um leitor e registra o resultado. Desativado, bloqueado
// ou sem foto perde o acesso, mas nada é apagado do leitor.
func (a *App) syncOne(ctx context.Context, d Device, k faceKind, id int64) error {
	ctx = context.WithoutCancel(ctx) // fechar o navegador não interrompe um bloqueio
	lock := a.deviceLock(d.ID)
	lock.Lock()
	defer lock.Unlock()
	var name, photo string
	var active, blocked bool
	if err := a.pool().QueryRow(ctx, "SELECT name,coalesce(photo,''),active,EXISTS(SELECT 1 FROM "+k.blocks+" WHERE "+k.column+"=$1 AND device_id=$2) FROM "+k.table+" WHERE id=$1",
		id, d.ID).Scan(&name, &photo, &active, &blocked); err != nil {
		return err
	}
	drv, err := driverFor(d)
	if err != nil {
		return err
	}
	allowed := active && !blocked
	if allowed && !d.Active {
		return nil // aparelho desativado só recebe bloqueios
	}
	var had bool
	if err := a.pool().QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM "+k.sync+" WHERE "+k.column+"=$1 AND device_id=$2)", id, d.ID).Scan(&had); err != nil {
		return err
	}
	msg := "sincronizado"
	switch {
	case allowed && photo != "":
		var raw []byte
		if raw, err = base64.StdEncoding.DecodeString(photo); err == nil {
			err = drv.Upsert(ctx, k.base+id, name, raw)
		}
	default:
		if !had && active && !blocked {
			return nil
		}
		msg = "bloqueado"
		err = drv.Block(ctx, k.base+id, name)
	}
	if err != nil {
		msg = err.Error()
	}
	if _, e := a.pool().Exec(ctx, "INSERT INTO "+k.sync+"("+k.column+",device_id,ok,message) VALUES($1,$2,$3,$4) ON CONFLICT ("+k.column+",device_id) DO UPDATE SET ok=$3,message=$4,updated_at=now()", id, d.ID, err == nil, msg); e != nil {
		return e
	}
	return err
}

// inParallel fala com todos os aparelhos ao mesmo tempo: um desligado não atrasa os demais.
func inParallel(devs []Device, fn func(Device) []string) []string {
	results := make([][]string, len(devs))
	var wg sync.WaitGroup
	for i, d := range devs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			guard("envio para "+d.Name, func() { results[i] = fn(d) })
		}()
	}
	wg.Wait()
	warnings := []string{}
	for _, r := range results {
		warnings = append(warnings, r...)
	}
	return warnings
}

func (a *App) syncPerson(ctx context.Context, k faceKind, id int64) []string {
	devs, err := a.faceDevices(context.WithoutCancel(ctx))
	if err != nil {
		return []string{err.Error()}
	}
	return inParallel(devs, func(d Device) []string {
		if err := a.syncOne(ctx, d, k, id); err != nil {
			return []string{d.Name + ": " + err.Error()}
		}
		return nil
	})
}

// blockOnDevices bloqueia a pessoa antes da exclusão: em todos os leitores ativos, mesmo sem
// registro de envio (leitor recadastrado), e nos desativados onde ele foi gravado.
func (a *App) blockOnDevices(ctx context.Context, k faceKind, id int64) []string {
	ctx = context.WithoutCancel(ctx)
	var name string
	if err := a.pool().QueryRow(ctx, "SELECT name FROM "+k.table+" WHERE id=$1", id).Scan(&name); err != nil {
		return []string{err.Error()}
	}
	rows, err := a.pool().Query(ctx, `SELECT d.id,d.name,d.type,d.host,d.username,d.password FROM devices d
	  WHERE d.type IN ('intelbras','controlid','hikvision') AND (d.active OR EXISTS(SELECT 1 FROM `+k.sync+` s WHERE s.`+k.column+`=$1 AND s.device_id=d.id))`, id)
	if err != nil {
		return []string{err.Error()}
	}
	var devs []Device
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.ID, &d.Name, &d.Type, &d.Host, &d.Username, &d.Password); err != nil {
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
	var failed []string
	for _, d := range devs {
		lock := a.deviceLock(d.ID)
		lock.Lock()
		drv, err := driverFor(d)
		if err == nil {
			err = drv.Block(ctx, k.base+id, name)
		}
		lock.Unlock()
		if err != nil {
			failed = append(failed, d.Name+" ("+err.Error()+")")
		}
	}
	return failed
}

// retryFailed reenvia o que falhou (ex.: leitor desligado no momento de um bloqueio).
func (a *App) retryFailed(ctx context.Context) {
	a.restore.RLock()
	defer a.restore.RUnlock()
	if a.pool() == nil {
		return
	}
	a.retryVehicles(ctx)
	devs, err := a.faceDevices(ctx)
	if err != nil {
		return
	}
	for _, d := range devs {
		for _, k := range faceKinds {
			rows, err := a.pool().Query(ctx, "SELECT "+k.column+" FROM "+k.sync+" WHERE device_id=$1 AND NOT ok", d.ID)
			if err != nil {
				return
			}
			var ids []int64
			for rows.Next() {
				var id int64
				if rows.Scan(&id) == nil {
					ids = append(ids, id)
				}
			}
			rows.Close()
			if len(ids) == 0 {
				continue
			}
			if drv, err := driverFor(d); err != nil || drv.Test(ctx) != nil {
				continue // ainda sem comunicação
			}
			for _, id := range ids {
				if err := a.syncOne(ctx, d, k, id); err != nil {
					log.Println("reenvio para", d.Name, err)
				}
			}
		}
	}
}

func (a *App) runRetries(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
			guard("reenvio", func() { a.retryFailed(ctx) })
		}
	}
}

// exportFaces gera fotos + planilha para importar em leitores sem integração direta.
func (a *App) exportFaces(w http.ResponseWriter, r *http.Request, u User) error {
	a.audit(r.Context(), who(u), "Exportou fotos e planilha", "")
	rows, err := a.pool().Query(r.Context(), `SELECT r.id,'morador',r.name,r.cpf,r.block,r.apartment,r.photo,
	  coalesce((SELECT string_agg(d.name, ', ' ORDER BY d.name) FROM access_blocks b JOIN devices d ON d.id=b.device_id WHERE b.resident_id=r.id),'')
	  FROM residents r WHERE r.active AND r.photo<>''
	  UNION ALL SELECT e.id+$1,'funcionário',e.name,e.cpf,'','',e.photo,
	  coalesce((SELECT string_agg(d.name, ', ' ORDER BY d.name) FROM employee_blocks b JOIN devices d ON d.id=b.device_id WHERE b.employee_id=e.id),'')
	  FROM employees e WHERE e.active AND coalesce(e.photo,'')<>''
	  ORDER BY 1`, employeeIDBase)
	if err != nil {
		return err
	}
	defer rows.Close()
	var buf, sheet bytes.Buffer
	z := zip.NewWriter(&buf)
	sheet.WriteString("\ufeff")
	cw := csv.NewWriter(&sheet)
	cw.Comma = ';'
	_ = cw.Write([]string{"id", "tipo", "nome", "cpf", "bloco", "apartamento", "foto", "bloqueado_em"})
	safe := func(s string) string { // evita fórmulas ao abrir no Excel
		if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
			return "'" + s
		}
		return s
	}
	for rows.Next() {
		var id int64
		var kind, name, cpf, block, apt, photo, blocked string
		if err := rows.Scan(&id, &kind, &name, &cpf, &block, &apt, &photo, &blocked); err != nil {
			return err
		}
		raw, err := base64.StdEncoding.DecodeString(photo)
		if err != nil {
			continue
		}
		file := fmt.Sprintf("fotos/%d.jpg", id)
		f, err := z.Create(file)
		if err != nil {
			return err
		}
		_, _ = f.Write(raw)
		_ = cw.Write([]string{strconv.FormatInt(id, 10), kind, safe(name), safe(cpf), safe(block), safe(apt), file, safe(blocked)})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	cw.Flush()
	f, err := z.Create("cadastros.csv")
	if err != nil {
		return err
	}
	_, _ = f.Write(sheet.Bytes())
	if err := z.Close(); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="faces-bluevillage.zip"`)
	_, err = w.Write(buf.Bytes())
	return err
}
