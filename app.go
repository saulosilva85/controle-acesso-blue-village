package main

import (
	"context"
	"embed"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/saulosilva85/controle-acesso-blue-village/internal/pareamento"
	"golang.org/x/crypto/bcrypt"
)

//go:embed web
var webFS embed.FS

type User struct {
	ID              int64    `json:"id"`
	Name            string   `json:"name"`
	Username        string   `json:"username"`
	Role            string   `json:"role"`
	DefaultPassword bool     `json:"default_password"`
	RoleName        string   `json:"role_name"`
	Permissions     []string `json:"permissions"`
}

type session struct {
	userID  int64
	expires time.Time
}

type App struct {
	mu          sync.RWMutex // protege cfg e db
	restore     sync.RWMutex // bloqueia requisições durante a restauração
	cfg         Config
	db          *pgxpool.Pool
	ctx         context.Context
	records     sync.Map // uma trava por pessoa: gravação não pode cruzar com exclusão
	smu         sync.Mutex
	sessions    map[string]session
	fails       map[string][]time.Time
	unknown     []UnknownRead
	lastRead    map[string]time.Time
	tlsPort     string   // preenchido quando o HTTPS está no ar
	locks       sync.Map // um envio por vez em cada aparelho
	exitMu      sync.Mutex
	backupTried time.Time
}

func newApp(ctx context.Context, cfg Config) *App {
	return &App{ctx: ctx, cfg: cfg, sessions: map[string]session{}, fails: map[string][]time.Time{}, lastRead: map[string]time.Time{}}
}

func (a *App) pool() *pgxpool.Pool { a.mu.RLock(); defer a.mu.RUnlock(); return a.db }
func (a *App) config() Config      { a.mu.RLock(); defer a.mu.RUnlock(); return a.cfg }

func (a *App) connect() error {
	pool, err := openDB(a.ctx, a.config().DatabaseURL)
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.db = pool
	a.mu.Unlock()
	return nil
}

// ---- respostas ----

type httpError struct {
	code int
	msg  string
}

func (e httpError) Error() string { return e.msg }
func bad(msg string) error        { return httpError{http.StatusBadRequest, msg} }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	var he httpError
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &he):
		writeJSON(w, he.code, map[string]string{"error": he.msg})
	case errors.As(err, &pg) && pg.Code == "23503":
		writeJSON(w, 409, map[string]string{"error": "O cadastro vinculado não existe mais. Atualize a tela e tente novamente."})
	case errors.As(err, &pg) && pg.Code == "23505":
		writeJSON(w, 409, map[string]string{"error": "Já existe um cadastro com este valor (usuário, CPF, placa ou tag)."})
	default:
		log.Println("erro:", err)
		writeJSON(w, 500, map[string]string{"error": "Erro interno. Consulte o arquivo de log."})
	}
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20)).Decode(v); err != nil {
		return bad("Dados inválidos.")
	}
	return nil
}

// ---- autenticação ----

type handler func(w http.ResponseWriter, r *http.Request, u User) error

// auth exige sessão válida e uma das permissões informadas (vazio = qualquer perfil;
// adminRole = somente o administrador).
func (a *App) auth(h handler, need ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/backup/restore" {
			a.restore.RLock()
			defer a.restore.RUnlock()
		}
		u, err := a.currentUser(r)
		if err != nil {
			writeErr(w, err)
			return
		}
		if len(need) > 0 && !u.can(need...) {
			writeErr(w, httpError{403, "Seu perfil não tem permissão para esta operação."})
			return
		}
		if err := h(w, r, u); err != nil {
			writeErr(w, err)
		}
	}
}

func (a *App) currentUser(r *http.Request) (u User, err error) {
	denied := httpError{401, "Faça o login."}
	c, err := r.Cookie("bv_session")
	if err != nil || a.pool() == nil {
		return u, denied
	}
	a.smu.Lock()
	s, ok := a.sessions[c.Value]
	if ok && time.Now().Before(s.expires) {
		s.expires = time.Now().Add(12 * time.Hour)
		a.sessions[c.Value] = s
	} else {
		ok = false
	}
	a.smu.Unlock()
	if !ok {
		return u, denied
	}
	var hash string
	err = a.pool().QueryRow(r.Context(), "SELECT id,name,username,role,password_hash FROM employees WHERE id=$1 AND active", s.userID).
		Scan(&u.ID, &u.Name, &u.Username, &u.Role, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, denied
	}
	if err != nil { // banco reiniciando: não desconecta o usuário
		log.Println("banco:", err)
		return u, httpError{503, "Banco de dados indisponível. Tente novamente em instantes."}
	}
	u.DefaultPassword = u.Username == "admin" && hash == defaultAdminHash
	u.RoleName, u.Permissions, err = a.profile(r.Context(), u.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		u.RoleName, u.Permissions, err = u.Role, []string{}, nil // perfil ausente: só a portaria
	}
	if err != nil {
		log.Println("banco:", err)
		return u, httpError{503, "Banco de dados indisponível. Tente novamente em instantes."}
	}
	return u, nil
}

func clientIP(r *http.Request) string {
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return h
}

func (a *App) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Password string }
	if err := decode(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	db := a.pool()
	if db == nil {
		writeErr(w, httpError{503, "Banco de dados indisponível."})
		return
	}
	ip, now := clientIP(r), time.Now()
	typed := []rune(strings.ToLower(strings.TrimSpace(in.Username)))
	if len(typed) > 40 {
		typed = typed[:40]
	}
	account := ip + "|" + string(typed)
	if !a.countAttempt(ip, account, now) {
		writeErr(w, httpError{429, "Muitas tentativas. Aguarde 5 minutos."})
		return
	}
	var id int64
	var hash, name string
	err := db.QueryRow(r.Context(), "SELECT id,password_hash,name FROM employees WHERE username=lower($1) AND active", strings.TrimSpace(in.Username)).Scan(&id, &hash, &name)
	from := "no servidor"
	if !isLocal(r) {
		from = "pela rede, computador " + ip
	}
	if err != nil {
		hash = defaultAdminHash // mesmo tempo de resposta para usuário inexistente
	}
	if wrong := bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil; wrong || err != nil {
		account := string(typed)
		if err != nil {
			account = "(usuário não cadastrado)"
		}
		a.audit(r.Context(), account, "Tentativa de entrada sem sucesso", from)
		writeErr(w, httpError{401, "Usuário ou senha inválidos."})
		return
	}
	if in.Password == "blue@blue" && !isLocal(r) {
		writeErr(w, httpError{403, "A senha padrão só vale no próprio servidor. Entre por lá e altere a senha."})
		return
	}
	token := randomHex(32)
	a.smu.Lock()
	a.sessions[token] = session{id, now.Add(12 * time.Hour)}
	delete(a.fails, account)
	if n := len(a.fails[ip]); n > 0 {
		a.fails[ip] = a.fails[ip][:n-1] // entrada correta não conta como erro
	}
	for t, old := range a.sessions { // descarta sessões vencidas
		if now.After(old.expires) {
			delete(a.sessions, t)
		}
	}
	a.smu.Unlock()
	a.audit(r.Context(), who(User{Name: name, Username: strings.ToLower(strings.TrimSpace(in.Username))}), "Entrou no sistema", from)
	http.SetCookie(w, &http.Cookie{Name: "bv_session", Value: token, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// countAttempt limita as tentativas de senha: 10 por usuário e 30 no total por computador,
// a cada 5 minutos. A tentativa é contada antes da conferência, para pedidos simultâneos
// não passarem do limite.
func (a *App) countAttempt(ip, account string, now time.Time) bool {
	a.smu.Lock()
	defer a.smu.Unlock()
	for key, times := range a.fails {
		recent := times[:0]
		for _, t := range times {
			if now.Sub(t) < 5*time.Minute {
				recent = append(recent, t)
			}
		}
		if len(recent) == 0 {
			delete(a.fails, key)
		} else {
			a.fails[key] = recent
		}
	}
	if len(a.fails[account]) >= 10 || len(a.fails[ip]) >= 30 {
		return false
	}
	a.fails[account] = append(a.fails[account], now)
	a.fails[ip] = append(a.fails[ip], now)
	return true
}

// dropSessions encerra as sessões de um funcionário, exceto a de quem fez a alteração.
func (a *App) dropSessions(r *http.Request, userID int64) {
	keep := ""
	if c, err := r.Cookie("bv_session"); err == nil {
		keep = c.Value
	}
	a.smu.Lock()
	defer a.smu.Unlock()
	for token, s := range a.sessions {
		if s.userID == userID && token != keep {
			delete(a.sessions, token)
		}
	}
}

func (a *App) logout(w http.ResponseWriter, r *http.Request) {
	if u, err := a.currentUser(r); err == nil {
		a.audit(r.Context(), who(u), "Saiu do sistema", "")
	}
	if c, err := r.Cookie("bv_session"); err == nil {
		a.smu.Lock()
		delete(a.sessions, c.Value)
		a.smu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "bv_session", Path: "/", MaxAge: -1})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- configuração inicial do banco (somente no próprio servidor) ----

func isLocal(r *http.Request) bool {
	ip := net.ParseIP(clientIP(r))
	return ip != nil && ip.IsLoopback()
}

func (a *App) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]bool{"configured": a.pool() != nil, "local": isLocal(r), "has_config": a.config().DatabaseURL != ""})
}

func (a *App) setup(w http.ResponseWriter, r *http.Request) {
	if a.pool() != nil || a.config().DatabaseURL != "" || !isLocal(r) {
		writeErr(w, httpError{403, "A configuração só pode ser feita no próprio servidor, antes do primeiro uso."})
		return
	}
	var in struct{ Host, Port, User, Password, Database string }
	if err := decode(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if err := createDatabase(r.Context(), in.Host, in.Port, in.User, in.Password, in.Database); err != nil {
		writeErr(w, bad("Não foi possível conectar ao PostgreSQL: "+err.Error()))
		return
	}
	cfg := a.config()
	previous := cfg
	cfg.DatabaseURL = buildDSN(in.Host, in.Port, in.User, in.Password, in.Database)
	a.mu.Lock()
	a.cfg = cfg
	a.mu.Unlock()
	if err := a.connect(); err != nil {
		a.mu.Lock()
		a.cfg = previous
		a.mu.Unlock()
		writeErr(w, bad(err.Error()))
		return
	}
	if err := saveConfig(cfg); err != nil {
		writeErr(w, err)
		return
	}
	a.audit(r.Context(), systemUser, "Configurou o banco de dados", "")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) httpsPort() string { a.mu.RLock(); defer a.mu.RUnlock(); return a.tlsPort }

// virtualAdapter reconhece placas de máquinas virtuais, que os outros computadores não alcançam.
func virtualAdapter(name string, mac net.HardwareAddr) bool {
	n := strings.ToLower(name)
	for _, w := range []string{"virtualbox", "vmware", "vethernet", "docker"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	// placa "host-only" do VirtualBox, que o Windows costuma chamar apenas de "Ethernet 2"
	return strings.HasPrefix(mac.String(), "0a:00:27")
}

// lanAddresses lista os IPs deste computador na rede local.
func lanAddresses() []string {
	all, real := []string{}, []string{}
	interfaces, _ := net.Interfaces()
	for _, i := range interfaces {
		if i.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				all = append(all, n.IP.String())
				if !virtualAdapter(i.Name, i.HardwareAddr) {
					real = append(real, n.IP.String())
				}
			}
		}
	}
	if len(real) == 0 {
		return all
	}
	return real
}

// network informa o IP e o código que os computadores clientes precisam.
func (a *App) network(w http.ResponseWriter, _ *http.Request, _ User) error {
	ips := []string{}
	if a.httpsPort() != "" {
		ips = lanAddresses()
	}
	code := ""
	if data, err := os.ReadFile(caPath()); err == nil {
		if block, _ := pem.Decode(data); block != nil {
			code = pareamento.Code(block.Bytes)
		}
	}
	writeJSON(w, 200, map[string]any{"ips": ips, "code": code})
	return nil
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFS, "web")
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/status", a.status)
	mux.HandleFunc("POST /api/setup", a.setup)
	mux.HandleFunc("POST /api/login", a.login)
	mux.HandleFunc("POST /api/logout", a.logout)
	a.registerAPI(mux)
	mux.HandleFunc("POST /api/integracao/acesso", a.integrationAccess)
	mux.HandleFunc("GET /certificado", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-x509-ca-cert")
		w.Header().Set("Content-Disposition", `attachment; filename="certificado-bluevillage.crt"`)
		http.ServeFile(w, r, caPath())
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowedHost(r.Host) {
			writeErr(w, httpError{403, "Endereço não reconhecido. Acesse pelo IP do servidor."})
			return
		}
		// Na rede, a interface só funciona em HTTPS. No próprio servidor o HTTP continua valendo,
		// assim como para o certificado e a integração de equipamentos.
		if r.TLS == nil && !isLocal(r) && r.URL.Path != "/certificado" && !strings.HasPrefix(r.URL.Path, "/api/integracao/") {
			port := a.httpsPort()
			if port == "" { // nunca trafega senha sem proteção pela rede
				writeErr(w, httpError{503, "HTTPS indisponível no servidor. Consulte o arquivo de log."})
				return
			}
			host, _, err := net.SplitHostPort(r.Host)
			if err != nil {
				host = r.Host
			}
			http.Redirect(w, r, "https://"+net.JoinHostPort(strings.Trim(host, "[]"), port)+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:")
		h.Set("Cache-Control", "no-store")
		// Proteção contra CSRF: a interface sempre envia este cabeçalho.
		if r.Method != http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/integracao/") && r.Header.Get("X-BV") != "1" {
			writeErr(w, httpError{403, "Requisição recusada."})
			return
		}
		mux.ServeHTTP(w, r)
	})
}
