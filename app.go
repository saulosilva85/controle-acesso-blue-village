package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

//go:embed web
var webFS embed.FS

type User struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	Username        string `json:"username"`
	Role            string `json:"role"`
	DefaultPassword bool   `json:"default_password"`
}

type session struct {
	userID  int64
	expires time.Time
}

type App struct {
	mu       sync.RWMutex // protege cfg e db
	restore  sync.RWMutex // bloqueia requisições durante a restauração
	cfg      Config
	db       *pgxpool.Pool
	ctx      context.Context
	smu      sync.Mutex
	sessions map[string]session
	fails    map[string][]time.Time
	unknown  []UnknownRead
	lastRead map[string]time.Time
	tlsPort  string     // preenchido quando o HTTPS está no ar
	syncMu   sync.Mutex // um envio por vez, para um reenvio antigo não desfazer um bloqueio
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

// auth exige sessão válida e um dos perfis informados (vazio = qualquer perfil).
func (a *App) auth(h handler, roles ...string) http.HandlerFunc {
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
		if len(roles) > 0 && !strings.Contains(" "+strings.Join(roles, " ")+" ", " "+u.Role+" ") {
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
	if err != nil {
		return u, denied
	}
	u.DefaultPassword = u.Username == "admin" && hash == defaultAdminHash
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
	a.smu.Lock()
	recent := a.fails[ip][:0]
	for _, t := range a.fails[ip] {
		if now.Sub(t) < 5*time.Minute {
			recent = append(recent, t)
		}
	}
	a.fails[ip] = recent
	blocked := len(recent) >= 10
	a.smu.Unlock()
	if blocked {
		writeErr(w, httpError{429, "Muitas tentativas. Aguarde 5 minutos."})
		return
	}
	var id int64
	var hash string
	err := db.QueryRow(r.Context(), "SELECT id,password_hash FROM employees WHERE username=lower($1) AND active", strings.TrimSpace(in.Username)).Scan(&id, &hash)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		a.smu.Lock()
		a.fails[ip] = append(a.fails[ip], now)
		a.smu.Unlock()
		writeErr(w, httpError{401, "Usuário ou senha inválidos."})
		return
	}
	token := randomHex(32)
	a.smu.Lock()
	a.sessions[token] = session{id, now.Add(12 * time.Hour)}
	delete(a.fails, ip)
	a.smu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "bv_session", Value: token, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) logout(w http.ResponseWriter, r *http.Request) {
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
	if a.pool() != nil || !isLocal(r) {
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
	cfg.DatabaseURL = buildDSN(in.Host, in.Port, in.User, in.Password, in.Database)
	a.mu.Lock()
	a.cfg = cfg
	a.mu.Unlock()
	if err := a.connect(); err != nil {
		writeErr(w, bad(err.Error()))
		return
	}
	if err := saveConfig(cfg); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) httpsPort() string { a.mu.RLock(); defer a.mu.RUnlock(); return a.tlsPort }

// network informa os endereços que os computadores clientes podem usar.
func (a *App) network(w http.ResponseWriter, _ *http.Request, _ User) error {
	urls := []string{}
	if port := a.httpsPort(); port != "" {
		names, ips := localNames()
		for _, ip := range ips {
			if !ip.IsLoopback() {
				urls = append(urls, "https://"+net.JoinHostPort(ip.String(), port))
			}
		}
		for _, n := range names {
			if n != "localhost" {
				urls = append(urls, "https://"+net.JoinHostPort(n, port))
			}
		}
	}
	writeJSON(w, 200, map[string]any{"urls": urls})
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
		// Na rede, a interface só funciona em HTTPS. No próprio servidor o HTTP continua valendo,
		// assim como para o certificado e a integração de equipamentos.
		if port := a.httpsPort(); port != "" && r.TLS == nil && !isLocal(r) && r.URL.Path != "/certificado" && !strings.HasPrefix(r.URL.Path, "/api/integracao/") {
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
