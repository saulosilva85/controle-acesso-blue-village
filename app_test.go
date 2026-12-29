package main

// Teste de ponta a ponta. Requer PostgreSQL:
//   BV_TEST_PG="localhost 5432 postgres senha" go test ./...

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNormalizacao(t *testing.T) {
	if normTag(" 000123-ab ") != "123AB" || normPlate("abc-1d23") != "ABC1D23" || !plateRe.MatchString("ABC1234") {
		t.Fatal("normalização incorreta")
	}
	if parseTagLine("\x02 0012345\x03") != "12345" || parseTagLine("lixo!!") != "" {
		t.Fatal("leitura de antena incorreta")
	}
}

func TestSistema(t *testing.T) {
	pg := strings.Fields(os.Getenv("BV_TEST_PG"))
	if len(pg) != 4 {
		t.Skip("defina BV_TEST_PG")
	}
	t.Setenv("BV_DATA", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg, _ := loadConfig()
	app := newApp(ctx, cfg)
	srv := httptest.NewServer(app.routes())
	defer srv.Close()

	// leitor facial simulado (confere as chamadas, não substitui teste no equipamento real)
	var mu sync.Mutex
	var calls []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="x", nonce="n", qop="auth"`)
			w.WriteHeader(401)
			return
		}
		mu.Lock()
		calls = append(calls, r.URL.Path+"?"+r.URL.Query().Get("action"))
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "load_objects.fcgi") {
			io.WriteString(w, `{}`)
			return
		}
		io.WriteString(w, `{"session":"s","success":true}`)
	}))
	defer fake.Close()

	jar, _ := cookiejar.New(nil)
	cli := &http.Client{Jar: jar}
	req := func(method, path string, body any, want int) []byte {
		t.Helper()
		var b []byte
		if raw, ok := body.([]byte); ok {
			b = raw
		} else if body != nil {
			b, _ = json.Marshal(body)
		}
		r, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(b))
		r.Header.Set("X-BV", "1")
		res, err := cli.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d (esperado %d) %s", method, path, res.StatusCode, want, out)
		}
		return out
	}

	db := "bv_test_" + randomHex(4)
	req("POST", "/api/setup", map[string]string{"host": pg[0], "port": pg[1], "user": pg[2], "password": pg[3], "database": db}, 200)
	defer app.pool().Close()
	req("GET", "/api/residents", nil, 401)
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "errada"}, 401)
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)
	if !strings.Contains(string(req("GET", "/api/me", nil, 200)), `"default_password":true`) {
		t.Fatal("deveria avisar sobre a senha padrão")
	}

	for _, typ := range []string{"intelbras", "controlid", "hikvision"} {
		req("POST", "/api/devices", map[string]any{"name": typ, "type": typ, "host": fake.URL, "username": "a", "password": "b", "active": true}, 200)
	}
	// senhas não podem ficar legíveis no disco nem no banco
	cfgFile, _ := os.ReadFile(configPath())
	if !strings.Contains(string(cfgFile), encPrefix) || strings.Contains(string(cfgFile), "postgres://") {
		t.Fatalf("senha do banco exposta: %s", cfgFile)
	}
	if c, err := loadConfig(); err != nil || c.DatabaseURL != app.config().DatabaseURL {
		t.Fatal("configuração não pôde ser relida", err)
	}
	var stored string
	app.pool().QueryRow(ctx, "SELECT password FROM devices WHERE id=1").Scan(&stored)
	if !strings.HasPrefix(stored, encPrefix) {
		t.Fatalf("senha do leitor exposta: %s", stored)
	}
	if d, _ := app.device(ctx, 1); d.Password != "b" {
		t.Fatal("senha do leitor não foi recuperada")
	}
	app.pool().Exec(ctx, "UPDATE devices SET password='b' WHERE id=2")
	if err := encryptDevicePasswords(ctx, app.pool()); err != nil {
		t.Fatal(err)
	}
	if d, _ := app.device(ctx, 2); d.Password != "b" {
		t.Fatal("migração da senha falhou")
	}
	var img bytes.Buffer
	jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 40, 40)), nil)
	resident := map[string]any{"name": "Maria Teste", "apartment": "101", "block": "A", "kind": "proprietario", "active": true, "consent": false,
		"photo": base64.StdEncoding.EncodeToString(img.Bytes())}
	req("POST", "/api/residents", resident, 400) // sem consentimento
	resident["consent"] = true
	out := req("POST", "/api/residents", resident, 200)
	if !strings.Contains(string(out), `"warnings":[]`) {
		t.Fatalf("sincronização: %s", out)
	}
	all := strings.Join(calls, " ")
	for _, want := range []string{"AccessFace.cgi?insertMulti", "user_set_image.fcgi", "FDSetUp"} {
		if !strings.Contains(all, want) {
			t.Fatalf("faltou chamada %s: %s", want, all)
		}
	}
	resident["photo"] = "keep"
	req("PUT", "/api/residents/1", resident, 200)
	if !strings.Contains(string(req("GET", "/api/residents/1/photo", nil, 200)), "/9j/") {
		t.Fatal("a foto deveria ser mantida")
	}

	vehicle := map[string]any{"resident_id": 1, "plate": "abc-1d23", "model": "Onix", "tag": "000123456", "active": true}
	req("POST", "/api/vehicles", vehicle, 200)
	req("POST", "/api/vehicles", vehicle, 409)

	// antena TCP simulada
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			io.WriteString(c, "0000123456\r\n99999\r\n")
			time.Sleep(time.Second)
			c.Close()
		}
	}()
	actx, stop := context.WithTimeout(ctx, 2*time.Second)
	go app.antennaLoop(actx, "Entrada", ln.Addr().String())
	time.Sleep(1500 * time.Millisecond)
	stop()
	ev := string(req("GET", "/api/events", nil, 200))
	if !strings.Contains(ev, "Maria Teste") || !strings.Contains(ev, "Tag não cadastrada") {
		t.Fatalf("eventos: %s", ev)
	}

	// filtro do histórico por data
	var today string
	app.pool().QueryRow(ctx, "SELECT current_date::text").Scan(&today)
	if !strings.Contains(string(req("GET", "/api/events?date="+today, nil, 200)), "Maria Teste") {
		t.Fatal("filtro por data não retornou os eventos de hoje")
	}
	if string(req("GET", "/api/events?date=2000-01-01", nil, 200)) != "[]" {
		t.Fatal("filtro por data deveria vir vazio")
	}

	// API de integração
	r, _ := http.NewRequest("POST", srv.URL+"/api/integracao/acesso", strings.NewReader(`{"tag":"123456"}`))
	r.Header.Set("Authorization", "Bearer "+app.config().IntegrationToken)
	res, _ := http.DefaultClient.Do(r)
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), `"liberado":true`) {
		t.Fatalf("integração: %s", body)
	}

	// backup, alteração e restauração
	backup := req("GET", "/api/backup", nil, 200)
	if _, err := zip.NewReader(bytes.NewReader(backup), int64(len(backup))); err != nil {
		t.Fatal(err)
	}
	req("DELETE", "/api/residents/1", nil, 200)
	if string(req("GET", "/api/vehicles", nil, 200)) != "[]" {
		t.Fatal("veículo deveria ter sido excluído junto")
	}
	req("POST", "/api/backup/restore", []byte("nao e zip"), 400)
	req("POST", "/api/backup/restore", backup, 200)
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)
	if !strings.Contains(string(req("GET", "/api/vehicles", nil, 200)), "ABC1D23") {
		t.Fatal("restauração não recuperou o veículo")
	}
	req("POST", "/api/vehicles", map[string]any{"resident_id": 1, "plate": "XYZ1234", "model": "Gol", "tag": "55", "active": true}, 200)

	// bloqueio por local: a academia remove a face, os outros leitores continuam recebendo
	var gymMu sync.Mutex
	gymCalls, gymOnline := []string{}, true
	gym := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gymMu.Lock()
		defer gymMu.Unlock()
		if !gymOnline {
			w.WriteHeader(500)
			return
		}
		gymCalls = append(gymCalls, r.URL.Path+"?"+r.URL.Query().Get("action"))
	}))
	defer gym.Close()
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)
	req("POST", "/api/devices", map[string]any{"name": "Academia", "type": "intelbras", "host": gym.URL, "active": true}, 200)
	var gymID int64
	app.pool().QueryRow(ctx, "SELECT id FROM devices WHERE name='Academia'").Scan(&gymID)
	gymSaw := func(what string) bool {
		gymMu.Lock()
		defer gymMu.Unlock()
		return strings.Contains(strings.Join(gymCalls, " "), what)
	}
	resident["photo"], resident["blocked"] = "keep", []int64{gymID}
	gymOnline = false // leitor desligado na hora do bloqueio
	out = req("PUT", "/api/residents/1", resident, 200)
	if !strings.Contains(string(out), "Academia") {
		t.Fatalf("deveria avisar a falha: %s", out)
	}
	gymOnline = true
	app.retryFailed(ctx)
	if !gymSaw("AccessUser.cgi?updateMulti") || gymSaw("removeMulti") || gymSaw("insertMulti") {
		t.Fatalf("academia deveria apenas bloquear, sem apagar: %v", gymCalls)
	}
	list := string(req("GET", "/api/residents", nil, 200))
	if !strings.Contains(list, `"blocked_names":"Academia"`) {
		t.Fatalf("lista: %s", list)
	}
	req("POST", fmt.Sprintf("/api/devices/%d/sync", gymID), nil, 200)
	if gymSaw("insertMulti") {
		t.Fatal("sincronizar não pode liberar quem está bloqueado")
	}
	delete(resident, "blocked") // sem o campo, o bloqueio é mantido
	req("PUT", "/api/residents/1", resident, 200)
	withBlock := req("GET", "/api/backup", nil, 200)
	resident["blocked"] = []int64{}
	req("PUT", "/api/residents/1", resident, 200)
	if !gymSaw("AccessFace.cgi?insertMulti") {
		t.Fatal("ao liberar, a face deveria ser enviada")
	}
	req("POST", "/api/backup/restore", withBlock, 200)
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)
	if !strings.Contains(string(req("GET", "/api/residents", nil, 200)), `"blocked_names":"Academia"`) {
		t.Fatal("o backup deveria guardar o bloqueio")
	}

	// antena Control iD: grava o veículo, importa leituras e remove ao bloquear
	ant := newFakeAntenna()
	defer ant.Close()
	ant.add("users", map[string]any{"id": 1.0, "name": "antigo"})
	ant.add("access_logs", map[string]any{"id": 1.0, "event": 7.0, "user_id": 1.0, "card_value": 5.0})
	req("POST", "/api/devices", map[string]any{"name": "Antena Entrada", "type": "controlid_uhf", "host": ant.URL, "username": "admin", "password": "x", "active": true}, 200)
	devs, _ := app.uhfDevices(ctx)
	if antennaCode("4000000") != "C:261993007360" || antennaCode("61,2304") != "C:261993007360" {
		t.Fatal("conversão da tag")
	}
	req("POST", fmt.Sprintf("/api/devices/%d/sync", devs[0].ID), nil, 200)
	vehicles := ant.count("cards")
	if vehicles < 2 || ant.count("users") != vehicles+1 || ant.count("user_access_rules") != vehicles || ant.count("portal_access_rules") != 1 {
		t.Fatalf("gravação na antena: %v", ant.objects)
	}
	if err := app.pollAntenna(ctx, devs[0]); err != nil { // ponto de partida: não importa o passado
		t.Fatal(err)
	}
	ant.add("access_logs", map[string]any{"id": 2.0, "event": 7.0, "user_id": float64(vehicleIDBase + 1), "card_value": 99.0})
	ant.add("access_logs", map[string]any{"id": 3.0, "event": 3.0, "user_id": 0.0, "card_value": 777.0})
	if err := app.pollAntenna(ctx, devs[0]); err != nil {
		t.Fatal(err)
	}
	history := string(req("GET", "/api/events", nil, 200))
	if !strings.Contains(history, "Antena Entrada") || !strings.Contains(history, "C:777") || strings.Contains(history, `"C:5"`) {
		t.Fatalf("leituras da antena: %s", history)
	}
	// a leitura de um veículo cadastrado traz o morador, para a foto aparecer na portaria
	if !strings.Contains(history, `"resident_id":1`) {
		t.Fatalf("leitura sem o morador: %s", history)
	}
	// leitura acumulada na antena entra com o horário em que aconteceu (relógio da antena: 100000)
	ant.add("access_logs", map[string]any{"id": 4.0, "event": 7.0, "user_id": 0.0, "card_value": 888.0, "time": 92800.0})
	if err := app.pollAntenna(ctx, devs[0]); err != nil {
		t.Fatal(err)
	}
	var age float64
	app.pool().QueryRow(ctx, "SELECT extract(epoch FROM now()-at) FROM events WHERE credential='C:888'").Scan(&age)
	if age < 7190 || age > 7260 {
		t.Fatalf("horário da leitura acumulada: %v s atrás", age)
	}
	// vagas: a antena de saída libera a da unidade e a de entrada ocupa de novo
	spots := func() (s struct {
		Spots, Occupied, Free int
		Ready                 bool `json:"parking_ready"`
	}) {
		json.Unmarshal(req("GET", "/api/summary", nil, 200), &s)
		return s
	}
	passage := func(logID int, direction string, secondsAgo float64) {
		app.pool().Exec(ctx, "UPDATE devices SET direction=$2 WHERE id=$1", devs[0].ID, direction)
		ant.add("access_logs", map[string]any{"id": float64(logID), "event": 7.0, "user_id": float64(vehicleIDBase + 1),
			"card_value": float64(1000 + logID), "time": 100000 - secondsAgo})
		if err := app.pollAntenna(ctx, devs[0]); err != nil {
			t.Fatal(err)
		}
	}
	// outro carro da mesma unidade dentro mantém a vaga ocupada; aqui ele já saiu
	app.pool().Exec(ctx, "UPDATE vehicles SET inside=FALSE WHERE id<>1")
	app.pool().Exec(ctx, "UPDATE residents SET block='Itacaré' WHERE id=1")
	start := spots()
	if start.Spots != 192 || start.Occupied < 1 || start.Free != 192-start.Occupied || start.Ready {
		t.Fatalf("vagas no início: %+v", start)
	}
	// a moto divide a vaga do apartamento
	app.pool().Exec(ctx, "UPDATE vehicles SET kind='moto' WHERE id=1")
	if now := spots(); now.Occupied != start.Occupied {
		t.Fatalf("a moto deveria ocupar a vaga: %+v", now)
	}
	passage(5, "saida", 0)
	if out := spots(); out.Occupied != start.Occupied-1 || out.Free != start.Free+1 {
		t.Fatalf("saída deveria liberar a vaga: %+v %+v", start, out)
	}
	passage(6, "entrada", 3600) // leitura antiga não desfaz a saída
	if out := spots(); out.Free != start.Free+1 {
		t.Fatalf("leitura atrasada mudou a vaga: %+v", out)
	}
	passage(7, "entrada", 0)
	if out := spots(); out.Occupied != start.Occupied {
		t.Fatalf("entrada deveria ocupar a vaga: %+v", out)
	}
	if !strings.Contains(string(req("GET", "/api/summary", nil, 200)), "C:777") {
		t.Fatal("tag desconhecida deveria aparecer na portaria")
	}
	// veículo desativado perde o acesso, mas a tag continua gravada na antena
	req("PUT", "/api/vehicles/1", map[string]any{"resident_id": 1, "plate": "ABC1D23", "model": "Onix", "tag": "123456", "active": false, "inactive_reason": "teste"}, 200)
	if ant.count("cards") != vehicles || ant.count("users") != vehicles+1 || ant.count("user_access_rules") != vehicles-1 {
		t.Fatalf("o bloqueio deveria tirar só o acesso: %v", ant.objects)
	}
	req("PUT", "/api/vehicles/1", map[string]any{"resident_id": 1, "plate": "ABC1D23", "model": "Onix", "tag": "123457", "active": false, "inactive_reason": "teste"}, 200)
	// a tag antiga não é apagada: fica guardada em um usuário sem acesso
	if ant.count("cards") != vehicles+1 || ant.count("user_access_rules") != vehicles-1 {
		t.Fatalf("troca da tag de veículo desativado: %v", ant.objects)
	}
	// desativar exige o motivo
	req("PUT", "/api/vehicles/1", map[string]any{"resident_id": 1, "plate": "ABC1D23", "model": "Onix", "tag": "123457", "active": false}, 400)
	if !strings.Contains(string(req("GET", "/api/vehicles", nil, 200)), `"inactive_reason":"teste"`) {
		t.Fatal("o motivo deveria aparecer na lista")
	}
	req("DELETE", "/api/residents/1", nil, 200)
	if ant.count("cards") != vehicles+1 || ant.count("users") != vehicles+2 || ant.count("user_access_rules") != 0 {
		t.Fatalf("exclusão não apaga da antena, só tira o acesso: %v", ant.objects)
	}
	// a tag de um veículo excluído pode ser cadastrada de novo
	out = req("POST", "/api/residents", map[string]any{"name": "Novo Dono", "apartment": "2", "active": true}, 200)
	var newOwner struct{ ID int64 }
	json.Unmarshal(out, &newOwner)
	out = req("POST", "/api/vehicles", map[string]any{"resident_id": newOwner.ID, "plate": "NEW1A23", "model": "Uno", "tag": "123457", "active": true}, 200)
	if !strings.Contains(string(out), `"warnings":[]`) || ant.count("cards") != vehicles+1 || ant.count("user_access_rules") != 1 {
		t.Fatalf("reaproveitar a tag: %s %v", out, ant.objects)
	}

	// exclusão com leitor desligado fica pendente e é concluída pelo reenvio
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)
	out = req("POST", "/api/residents", map[string]any{"name": "Offline", "apartment": "9", "active": true, "consent": true,
		"photo": base64.StdEncoding.EncodeToString(img.Bytes()), "blocked": []int64{}}, 200)
	var created struct{ ID int64 }
	json.Unmarshal(out, &created)
	gymMu.Lock()
	gymOnline, gymCalls = false, nil
	gymMu.Unlock()
	req("DELETE", fmt.Sprintf("/api/residents/%d", created.ID), nil, 409)
	var pending int
	app.pool().QueryRow(ctx, "SELECT count(*) FROM sync_status WHERE resident_id=$1 AND device_id=$2 AND NOT ok", created.ID, gymID).Scan(&pending)
	if pending != 1 {
		t.Fatal("a remoção deveria ficar pendente")
	}
	gymMu.Lock()
	gymOnline = true
	gymMu.Unlock()
	app.retryFailed(ctx)
	// o reenvio bloqueia; apagar do leitor só quando o administrador excluir de novo
	if !gymSaw("AccessUser.cgi?updateMulti") || gymSaw("removeMulti") || gymSaw("insertMulti") {
		t.Fatalf("o reenvio deveria bloquear: %v", gymCalls)
	}
	req("DELETE", fmt.Sprintf("/api/residents/%d", created.ID), nil, 200)
	if gymSaw("removeMulti") {
		t.Fatal("a exclusão não pode apagar do leitor")
	}

	// restaurar um backup remove dos aparelhos quem não existia nele
	old := req("GET", "/api/backup", nil, 200)
	req("POST", "/api/residents", map[string]any{"name": "Depois", "apartment": "8", "active": true, "consent": true,
		"photo": base64.StdEncoding.EncodeToString(img.Bytes())}, 200)
	gymMu.Lock()
	gymCalls = nil
	gymMu.Unlock()
	req("POST", "/api/backup/restore", old, 200)
	if !gymSaw("AccessUser.cgi?updateMulti") {
		t.Fatal("restauração deveria bloquear o morador novo no leitor")
	}
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)

	// ---- funcionários com reconhecimento facial ----
	setGym := func(online bool) {
		gymMu.Lock()
		defer gymMu.Unlock()
		gymOnline, gymCalls = online, nil
	}
	setGym(true)
	worker := map[string]any{"name": "Jardineiro", "username": "jardim", "password": "segredo1", "role": "porteiro", "active": true,
		"photo": base64.StdEncoding.EncodeToString(img.Bytes()), "consent": false, "blocked": []int64{}}
	req("POST", "/api/employees", worker, 400) // sem consentimento
	worker["consent"] = true
	out = req("POST", "/api/employees", worker, 200)
	var emp struct{ ID int64 }
	json.Unmarshal(out, &emp)
	path := fmt.Sprintf("/api/employees/%d", emp.ID)
	if !gymSaw("AccessFace.cgi?insertMulti") {
		t.Fatalf("a foto do funcionário deveria ir para o leitor: %s %v", out, gymCalls)
	}
	if !strings.Contains(string(req("GET", path+"/photo", nil, 200)), `"photo":"/9j/`) {
		t.Fatal("foto do funcionário")
	}
	setGym(true)
	worker["photo"], worker["active"], worker["password"] = "keep", false, ""
	req("PUT", path, worker, 400) // sem motivo
	worker["inactive_reason"] = "Fim do contrato"
	req("PUT", path, worker, 200)
	if !gymSaw("AccessUser.cgi?updateMulti") || gymSaw("removeMulti") {
		t.Fatalf("desativar só bloqueia: %v", gymCalls)
	}
	if !strings.Contains(string(req("GET", "/api/employees", nil, 200)), `"inactive_reason":"Fim do contrato"`) {
		t.Fatal("motivo do funcionário")
	}
	setGym(false)
	req("DELETE", path, nil, 409)
	setGym(true)
	req("DELETE", path, nil, 200)
	if !gymSaw("AccessUser.cgi?updateMulti") || gymSaw("removeMulti") {
		t.Fatalf("excluir só bloqueia: %v", gymCalls)
	}

	// LGPD: quem não cadastra um perfil não vê CPF, telefone nem foto dele
	req("POST", "/api/employees", map[string]any{"name": "Chefe LGPD", "username": "chefe.lgpd", "password": "segredo1", "role": "supervisor", "active": true}, 200)
	out = req("POST", "/api/employees", map[string]any{"name": "Gerente", "username": "gerente", "password": "segredo1", "role": "admin", "active": true,
		"cpf": "123.456.789-01", "photo": base64.StdEncoding.EncodeToString(img.Bytes()), "consent": true}, 200)
	var boss struct{ ID int64 }
	json.Unmarshal(out, &boss)
	req("POST", "/api/employees", map[string]any{"name": "X", "username": "x1", "password": "segredo1", "role": "porteiro", "cpf": "12", "active": true}, 400)
	bossPhoto := fmt.Sprintf("/api/employees/%d/photo", boss.ID)
	req("POST", "/api/login", map[string]string{"username": "chefe.lgpd", "password": "segredo1"}, 200)
	if strings.Contains(string(req("GET", "/api/employees", nil, 200)), "12345678901") {
		t.Fatal("o supervisor não deveria ver o CPF do administrador")
	}
	req("GET", bossPhoto, nil, 403)
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)
	req("GET", bossPhoto, nil, 200)

	// excluir bloqueia mesmo sem registro de envio (leitor cadastrado de novo)
	out = req("POST", "/api/residents", map[string]any{"name": "Sem Envio", "apartment": "3", "active": true}, 200)
	var lone struct{ ID int64 }
	json.Unmarshal(out, &lone)
	setGym(true)
	req("DELETE", fmt.Sprintf("/api/residents/%d", lone.ID), nil, 200)
	if !gymSaw("AccessUser.cgi?updateMulti") {
		t.Fatal("a exclusão deveria bloquear em todos os leitores")
	}

	// restaurar não reaproveita números já usados nos aparelhos
	snapshot := req("GET", "/api/backup", nil, 200)
	out = req("POST", "/api/residents", map[string]any{"name": "Depois do Backup", "apartment": "4", "active": true}, 200)
	var before, after struct{ ID int64 }
	json.Unmarshal(out, &before)
	req("POST", "/api/backup/restore", snapshot, 200)
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)
	out = req("POST", "/api/residents", map[string]any{"name": "Outro", "apartment": "4", "active": true}, 200)
	json.Unmarshal(out, &after)
	if after.ID <= before.ID {
		t.Fatalf("número reaproveitado: %d depois de %d", after.ID, before.ID)
	}

	// perfis padrão não mudam de nome
	req("PUT", "/api/profiles/porteiro", map[string]any{"name": "Vigia", "permissions": []string{"moradores", "veiculos"}}, 200)
	if strings.Contains(string(req("GET", "/api/profiles", nil, 200)), "Vigia") {
		t.Fatal("o nome do perfil padrão não pode mudar")
	}

	// tag nova que não pode ser gravada: a anterior deixa de abrir o portão
	setGym(true)
	out = req("POST", "/api/vehicles", map[string]any{"resident_id": after.ID, "plate": "TRC1A23", "model": "Gol", "tag": "999", "active": true}, 200)
	rules := ant.count("user_access_rules")
	var trc int64
	app.pool().QueryRow(ctx, "SELECT id FROM vehicles WHERE plate='TRC1A23'").Scan(&trc)
	out = req("PUT", fmt.Sprintf("/api/vehicles/%d", trc), map[string]any{"resident_id": after.ID, "plate": "TRC1A23", "model": "Gol", "tag": "ABCXYZ", "active": true}, 200)
	if strings.Contains(string(out), `"warnings":[]`) || ant.count("user_access_rules") != rules-1 {
		t.Fatalf("a tag antiga deveria perder o acesso: %s %v", out, ant.objects)
	}
	if ant.called("destroy_objects cards") || ant.called("destroy_objects uhf_tags") || ant.called("destroy_objects users") {
		t.Fatal("nada pode ser apagado da antena")
	}

	// trocar a tag descarta o código lido da tag antiga
	var owner int64
	if err := app.pool().QueryRow(ctx, "INSERT INTO residents(name,apartment) VALUES('Dono','1') RETURNING id").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	v := map[string]any{"resident_id": owner, "plate": "QWE1234", "model": "Uno", "tag": "111", "antenna_code": "C:555", "active": true}
	req("POST", "/api/vehicles", v, 200)
	var vid int64
	app.pool().QueryRow(ctx, "SELECT id FROM vehicles WHERE plate='QWE1234'").Scan(&vid)
	v["tag"] = "222"
	req("PUT", fmt.Sprintf("/api/vehicles/%d", vid), v, 200)
	var antennaStored string
	app.pool().QueryRow(ctx, "SELECT antenna_code FROM vehicles WHERE id=$1", vid).Scan(&antennaStored)
	if antennaStored != "" {
		t.Fatal("código antigo da antena mantido: " + antennaStored)
	}

	// proteções de rede
	remote := func(host, body string) int {
		r := httptest.NewRequest("POST", "https://"+host+"/api/login", strings.NewReader(body))
		r.Host, r.RemoteAddr = host, "192.168.0.9:1000"
		r.Header.Set("X-BV", "1")
		w := httptest.NewRecorder()
		app.routes().ServeHTTP(w, r)
		return w.Code
	}
	if remote("192.168.0.10:8443", `{"username":"admin","password":"blue@blue"}`) != 403 {
		t.Fatal("senha padrão não pode valer pela rede")
	}
	if remote("site-malicioso.com", `{}`) != 403 {
		t.Fatal("nome estranho deveria ser recusado")
	}
	for i := 0; i < 10; i++ {
		remote("192.168.0.10:8443", `{"username":"x","password":"y"}`)
	}
	if remote("192.168.0.10:8443", `{"username":"x","password":"y"}`) != 429 {
		t.Fatal("limite de tentativas não aplicado")
	}
	req("POST", "/api/employees", map[string]any{"name": "Z", "username": "z", "password": "blue@blue", "role": "porteiro", "active": true}, 400)

	// backup agendado
	folder := t.TempDir()
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)
	req("PUT", "/api/backup/schedule", map[string]string{"folder": folder, "time": "99:00"}, 400)
	req("POST", "/api/folders", map[string]string{"path": folder, "name": "../fora"}, 400)
	at := time.Now().Add(time.Hour)
	req("PUT", "/api/backup/schedule", map[string]string{"folder": folder, "time": at.Format("15:04")}, 200)
	count := func() int {
		files, _ := filepath.Glob(filepath.Join(folder, "auto-bluevillage-*.zip"))
		return len(files)
	}
	app.backupTick(ctx, time.Now())
	if count() != 0 {
		t.Fatal("não deveria gravar antes do horário")
	}
	app.backupTick(ctx, at)
	app.backupTick(ctx, at.Add(time.Hour))
	if count() != 1 {
		t.Fatal("deveria gravar uma única vez no dia", count())
	}
	req("PUT", "/api/backup/schedule", map[string]string{"folder": "", "time": ""}, 200)

	// itens que não existem (ex.: excluídos por outra pessoa)
	for _, path := range []string{"/api/residents/9999", "/api/vehicles/9999", "/api/devices/9999", "/api/employees/9999"} {
		req("DELETE", path, nil, 404)
	}
	req("PUT", "/api/employees/9999", map[string]any{"name": "Z", "username": "z", "password": "segredo1", "role": "porteiro", "active": true}, 404)
	req("PUT", "/api/employees/1", map[string]any{"name": "Administrador", "username": "outro", "role": "admin", "active": true}, 400)

	// perfis: consulta, edição e exclusão
	morador := map[string]any{"name": "Perfil Teste", "apartment": "1", "active": true}
	req("POST", "/api/employees", map[string]any{"name": "Vigia", "username": "vigia", "password": "segredo1", "role": "porteiro", "active": true}, 200)
	req("POST", "/api/employees", map[string]any{"name": "Chefe", "username": "chefe", "password": "segredo1", "role": "supervisor", "active": true}, 200)
	req("POST", "/api/profiles", map[string]any{"name": "Zelador", "permissions": []string{"veiculos_editar", "invalida"}}, 200)
	req("POST", "/api/profiles", map[string]any{"name": "zelador"}, 400)
	req("PUT", "/api/profiles/admin", map[string]any{"name": "A"}, 400)
	req("DELETE", "/api/profiles/porteiro", nil, 400)
	var lista struct {
		Profiles []struct {
			Key, Name   string
			Permissions []string
		}
	}
	if err := json.Unmarshal(req("GET", "/api/profiles", nil, 200), &lista); err != nil {
		t.Fatal(err)
	}
	zelador := lista.Profiles[len(lista.Profiles)-1]
	if zelador.Name != "Zelador" || len(zelador.Permissions) != 2 {
		t.Fatalf("perfil novo: %+v", zelador)
	}
	req("POST", "/api/employees", map[string]any{"name": "Ze", "username": "ze", "password": "segredo1", "role": zelador.Key, "active": true}, 200)
	req("DELETE", "/api/profiles/"+zelador.Key, nil, 400) // em uso

	req("POST", "/api/login", map[string]string{"username": "vigia", "password": "segredo1"}, 200)
	req("GET", "/api/residents", nil, 200)
	req("GET", "/api/vehicles", nil, 200)
	req("POST", "/api/residents", morador, 403)
	req("PUT", "/api/residents/1", morador, 403)
	req("DELETE", "/api/residents/1", nil, 403)
	req("POST", "/api/vehicles", map[string]any{}, 403)
	req("DELETE", "/api/vehicles/1", nil, 403)
	req("GET", "/api/employees", nil, 403)
	req("GET", "/api/profiles", nil, 403)

	req("POST", "/api/login", map[string]string{"username": "chefe", "password": "segredo1"}, 200)
	req("POST", "/api/residents", morador, 200)
	req("DELETE", "/api/residents/1", nil, 403)
	req("DELETE", "/api/vehicles/1", nil, 403)
	req("POST", "/api/profiles", map[string]any{"name": "Outro"}, 403)
	req("POST", "/api/employees", map[string]any{"name": "N", "username": "n1", "password": "segredo1", "role": "supervisor", "active": true}, 403)
	req("POST", "/api/employees", map[string]any{"name": "N", "username": "n2", "password": "segredo1", "role": "porteiro", "active": true}, 200)

	req("POST", "/api/login", map[string]string{"username": "ze", "password": "segredo1"}, 200)
	req("GET", "/api/vehicles", nil, 200)
	// precisa escolher o morador do veículo, mas não vê os dados pessoais
	if s := string(req("GET", "/api/residents", nil, 200)); !strings.Contains(s, "Perfil Teste") || strings.Contains(s, `"cpf"`) {
		t.Fatalf("moradores para perfil só de veículos: %s", s)
	}
	req("POST", "/api/residents", morador, 403)
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)

	if !strings.Contains(string(req("GET", "/api/logs", nil, 200)), "perfil Zelador") {
		t.Fatal("o registro deveria mostrar o nome do perfil")
	}

	// backup de versão anterior, sem perfis: os perfis atuais são mantidos
	full := req("GET", "/api/backup", nil, 200)
	zr, err := zip.NewReader(bytes.NewReader(full), int64(len(full)))
	if err != nil {
		t.Fatal(err)
	}
	var previous bytes.Buffer
	zw := zip.NewWriter(&previous)
	for _, f := range zr.File {
		if f.Name != "profiles.json" {
			if err := zw.Copy(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	zw.Close()
	req("POST", "/api/backup/restore", previous.Bytes(), 200)
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)
	if !strings.Contains(string(req("GET", "/api/profiles", nil, 200)), "Zelador") {
		t.Fatal("os perfis atuais deveriam ser mantidos")
	}

	// registro de atividades
	req("GET", "/api/logs?date=", nil, 200)
	req("GET", "/api/logs?date="+time.Now().Format("2006-01-02"), nil, 200)
	req("GET", "/api/logs?date=ontem", nil, 400)
	logs := string(req("GET", "/api/logs", nil, 200))
	for _, want := range []string{"Entrou no sistema", "Cadastrou morador", "Excluiu morador", "Cadastrou veículo", "Restaurou um backup", "Agendou o backup", "Backup agendado realizado", "Desativou o backup agendado"} {
		if !strings.Contains(logs, want) {
			t.Fatalf("registro ausente: %s", want)
		}
	}

	// perfis
	req("POST", "/api/employees", map[string]any{"name": "Porteiro", "username": "porteiro", "password": "segredo1", "role": "porteiro", "active": true}, 200)
	req("POST", "/api/login", map[string]string{"username": "porteiro", "password": "segredo1"}, 200)
	req("GET", "/api/employees", nil, 403)
	req("GET", "/api/logs", nil, 403)
	req("DELETE", "/api/employees/1", nil, 403) // porteiro não exclui
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)
	req("POST", "/api/employees", map[string]any{"name": "Super", "username": "super", "password": "segredo1", "role": "supervisor", "active": true}, 200)
	req("POST", "/api/login", map[string]string{"username": "super", "password": "segredo1"}, 200)
	req("DELETE", "/api/employees/2", nil, 403) // supervisor não exclui
	for _, path := range []string{"/api/devices", "/api/backup", "/api/export/faces", "/api/integration", "/api/logs"} {
		req("GET", path, nil, 403) // somente administrador
	}
	req("GET", "/api/employees", nil, 200)
	req("POST", "/api/employees", map[string]any{"name": "X", "username": "x", "password": "segredo1", "role": "porteiro", "active": true}, 200)
	req("POST", "/api/employees", map[string]any{"name": "Y", "username": "y", "password": "segredo1", "role": "admin", "active": true}, 403)
	for _, path := range []string{"/api/summary", "/api/residents", "/api/vehicles", "/api/events"} {
		req("GET", path, nil, 200)
	}
	req("POST", "/api/login", map[string]string{"username": "admin", "password": "blue@blue"}, 200)
	req("DELETE", "/api/employees/1", nil, 400) // o próprio usuário
	req("DELETE", "/api/employees/3", nil, 200)
	req("DELETE", "/api/employees/3", nil, 404)
	req("POST", "/api/login", map[string]string{"username": "porteiro", "password": "segredo1"}, 200)
	req("GET", "/api/backup", nil, 403)
	req("GET", "/api/residents", nil, 200)
}

func TestRede(t *testing.T) {
	t.Setenv("BV_DATA", t.TempDir())
	app := newApp(context.Background(), Config{})
	srv := app.startHTTPS("127.0.0.1:0", app.routes())
	if srv == nil {
		t.Fatal("HTTPS não iniciou")
	}
	defer srv.Close()

	// cliente que confia apenas no certificado instalado
	pemData, err := os.ReadFile(caPath())
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(pemData)
	cli := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}}
	res, err := cli.Get("https://127.0.0.1:" + app.httpsPort() + "/api/status")
	if err != nil {
		t.Fatal("certificado não confiável:", err)
	}
	res.Body.Close()

	// o certificado vale para o IP da rede e a autoridade é reaproveitada ao reiniciar
	ca, key, _ := loadCA([]string{"localhost"})
	leaf, err := issueCert(ca, key, []string{"localhost"}, []net.IP{net.ParseIP("192.168.0.10")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "192.168.0.10"}); err != nil {
		t.Fatal(err)
	}
	// ...e não vale para endereços de fora da rede interna
	outside, _ := issueCert(ca, key, []string{"exemplo.com"}, nil)
	if _, err := outside.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "exemplo.com"}); err == nil {
		t.Fatal("a autoridade não deveria valer para sites externos")
	}

	get := func(path, from string) int {
		r := httptest.NewRequest("GET", "http://192.168.0.10:8080"+path, nil)
		r.RemoteAddr = from
		w := httptest.NewRecorder()
		app.routes().ServeHTTP(w, r)
		return w.Code
	}
	if get("/", "192.168.0.20:5000") != 307 || get("/", "127.0.0.1:5000") != 200 || get("/certificado", "192.168.0.20:5000") != 200 {
		t.Fatal("redirecionamento para HTTPS incorreto")
	}
}

func TestUnidades(t *testing.T) {
	for _, c := range []struct {
		block, apartment string
		want             string
	}{{"Itacaré", "01", "Itacaré 1"}, {"bloco itacare", "001", "Itacaré 1"}, {"JURERÊ", "708", "Jurerê 708"}, {"Gunga", "101", "Gunga 101"},
		{"Gunga", "709", ""}, {"Gunga", "801", ""}, {"Gunga", "09", ""}, {"A", "101", ""}, {"Gunga", "1A", ""}} {
		got := ""
		if name, n, ok := unitOf(c.block, c.apartment); ok {
			got = name + " " + strconv.Itoa(n)
		}
		if got != c.want {
			t.Errorf("%s %s: %q", c.block, c.apartment, got)
		}
	}
}
