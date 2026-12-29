package main

// Registro de atividades (menu Logs): quem entrou e o que foi feito no sistema.

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const systemUser = "Sistema"

func who(u User) string { return u.Name + " (" + u.Username + ")" }

// audit registra uma atividade. Uma falha aqui não desfaz a operação já realizada.
func (a *App) audit(ctx context.Context, user, action, detail string) {
	db := a.pool()
	if db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, "INSERT INTO audit_log(username,action,detail) VALUES($1,$2,$3)", user, action, detail); err != nil {
		log.Println("registro de atividade:", err)
	}
}

// label monta o texto que identifica um cadastro nos registros.
func (a *App) label(ctx context.Context, sql string, id int64) string {
	var s string
	if err := a.pool().QueryRow(ctx, sql, id).Scan(&s); err != nil {
		return "nº " + strings.TrimSpace(itoa(id))
	}
	return s
}

const (
	residentLabel = `SELECT r.name||', apto '||r.apartment||CASE WHEN r.block<>'' THEN ' bloco '||r.block ELSE '' END
	  ||CASE WHEN r.consent AND r.photo<>'' THEN ', foto facial com consentimento' ELSE '' END||
	  CASE WHEN r.active THEN '' ELSE ', cadastro INATIVO'||coalesce(' (motivo: '||r.inactive_reason||')','') END
	  ||coalesce(', bloqueado em: '||(SELECT string_agg(d.name, ', ' ORDER BY d.name) FROM access_blocks b JOIN devices d ON d.id=b.device_id WHERE b.resident_id=r.id),'')
	  FROM residents r WHERE r.id=$1`
	vehicleLabel  = `SELECT plate||' '||model||', tag '||tag||CASE WHEN active THEN '' ELSE ', INATIVO'||coalesce(' (motivo: '||inactive_reason||')','') END FROM vehicles WHERE id=$1`
	employeeLabel = `SELECT e.name||' ('||e.username||'), perfil '||coalesce(p.name,e.role)||CASE WHEN e.consent AND e.photo<>'' THEN ', foto facial com consentimento' ELSE '' END||CASE WHEN e.active THEN '' ELSE ', INATIVO'||coalesce(' (motivo: '||e.inactive_reason||')','') END
	  FROM employees e LEFT JOIN profiles p ON p.key=e.role WHERE e.id=$1`
	deviceLabel = `SELECT name||' ('||host||')'||CASE WHEN active THEN '' ELSE ', desativado' END FROM devices WHERE id=$1`
)

func created(isNew bool, what string) string {
	if isNew {
		return "Cadastrou " + what
	}
	return "Alterou " + what
}

func (a *App) listLogs(w http.ResponseWriter, r *http.Request, _ User) error {
	day := r.URL.Query().Get("date")
	if day != "" {
		if _, err := time.Parse("2006-01-02", day); err != nil {
			return bad("Data inválida.")
		}
	}
	return a.queryJSON(w, r.Context(), `SELECT at,username,action,detail FROM audit_log
	  WHERE $1='' OR (at >= NULLIF($1,'')::date AND at < NULLIF($1,'')::date + 1) ORDER BY at DESC,id DESC LIMIT 2000`, day)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
