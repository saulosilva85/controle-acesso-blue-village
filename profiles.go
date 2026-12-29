package main

// Perfis de acesso. O Administrador pode tudo. Os demais perfis têm as permissões
// marcadas pelo administrador; excluir, equipamentos, backup e logs são só dele.

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

const adminRole = "admin"

var builtinNames = map[string]string{adminRole: "Administrador", "supervisor": "Supervisor", "porteiro": "Porteiro"}

// permissões que podem ser dadas a um perfil
const (
	permResidents     = "moradores"
	permResidentsEdit = "moradores_editar"
	permVehicles      = "veiculos"
	permVehiclesEdit  = "veiculos_editar"
	permHistory       = "historico"
	permEmployees     = "funcionarios"
)

var permissions = []struct{ key, label string }{
	{permResidents, "Consultar moradores"}, {permResidentsEdit, "Cadastrar e editar moradores"},
	{permVehicles, "Consultar veículos"}, {permVehiclesEdit, "Cadastrar e editar veículos"},
	{permHistory, "Ver histórico de acessos"}, {permEmployees, "Cadastrar e editar funcionários"},
}

func allPermissions() (all []string) {
	for _, p := range permissions {
		all = append(all, p.key)
	}
	return all
}

// cleanPermissions descarta valores desconhecidos; quem edita também consulta.
func cleanPermissions(list []string) []string {
	if slices.Contains(list, permResidentsEdit) {
		list = append(list, permResidents)
	}
	if slices.Contains(list, permVehiclesEdit) {
		list = append(list, permVehicles)
	}
	out := []string{}
	for _, p := range permissions {
		if slices.Contains(list, p.key) {
			out = append(out, p.key)
		}
	}
	return out
}

func permissionNames(list []string) string {
	var names []string
	for _, p := range permissions {
		if slices.Contains(list, p.key) {
			names = append(names, p.label)
		}
	}
	if len(names) == 0 {
		return "somente a portaria"
	}
	return strings.Join(names, ", ")
}

// can informa se o usuário tem pelo menos uma das permissões.
func (u User) can(any ...string) bool {
	return u.Role == adminRole || slices.ContainsFunc(any, func(p string) bool { return slices.Contains(u.Permissions, p) })
}

// manages: fora o administrador, só se cadastra quem tem menos permissões que você.
func (u User) manages(role string, perms []string) bool {
	if u.Role == adminRole {
		return true
	}
	if role == adminRole || slices.ContainsFunc(perms, func(p string) bool { return !slices.Contains(u.Permissions, p) }) {
		return false
	}
	return len(cleanPermissions(perms)) < len(cleanPermissions(u.Permissions))
}

// profile devolve o nome e as permissões de um perfil.
func (a *App) profile(ctx context.Context, key string) (name string, perms []string, err error) {
	var stored string
	err = a.pool().QueryRow(ctx, "SELECT name,permissions FROM profiles WHERE key=$1", key).Scan(&name, &stored)
	if key == adminRole {
		return "Administrador", allPermissions(), nil
	}
	return name, cleanPermissions(strings.Split(stored, ",")), err
}

func (a *App) listProfiles(w http.ResponseWriter, r *http.Request, u User) error {
	rows, err := a.pool().Query(r.Context(), "SELECT key,name,permissions FROM profiles ORDER BY (key<>'admin'), (key<>'supervisor'), (key<>'porteiro'), name")
	if err != nil {
		return err
	}
	type profile struct {
		Key         string   `json:"key"`
		Name        string   `json:"name"`
		Permissions []string `json:"permissions"`
		Builtin     bool     `json:"builtin"`
		Assignable  bool     `json:"assignable"` // o usuário atual pode cadastrar alguém neste perfil
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p profile, err error) {
		var stored string
		if err = row.Scan(&p.Key, &p.Name, &stored); err != nil {
			return p, err
		}
		p.Permissions = cleanPermissions(strings.Split(stored, ","))
		if p.Key == adminRole {
			p.Permissions = allPermissions()
		}
		p.Builtin = p.Key == adminRole || p.Key == "supervisor" || p.Key == "porteiro"
		p.Assignable = u.manages(p.Key, p.Permissions)
		return p, nil
	})
	if err != nil {
		return err
	}
	options := []map[string]string{}
	for _, p := range permissions {
		options = append(options, map[string]string{"key": p.key, "label": p.label})
	}
	writeJSON(w, 200, map[string]any{"profiles": list, "permissions": options})
	return nil
}

func (a *App) saveProfile(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Name        string
		Permissions []string
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	name := strings.TrimSpace(in.Name)
	key := r.PathValue("key")
	if fixed := builtinNames[key]; fixed != "" {
		name = fixed // perfis padrão: só as permissões podem mudar
	}
	if name == "" || len([]rune(name)) > 40 {
		return bad("Informe o nome do perfil (até 40 letras).")
	}
	if key == adminRole {
		return bad("O perfil Administrador tem sempre acesso total.")
	}
	var taken bool
	if err := a.pool().QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM profiles WHERE lower(name)=lower($1) AND key<>$2)", name, key).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return bad("Já existe um perfil com este nome.")
	}
	perms := cleanPermissions(in.Permissions)
	isNew := key == ""
	if isNew {
		key = "p" + randomHex(6)
		if _, err := a.pool().Exec(r.Context(), "INSERT INTO profiles(key,name,permissions) VALUES($1,$2,$3)", key, name, strings.Join(perms, ",")); err != nil {
			return err
		}
	} else if tag, err := a.pool().Exec(r.Context(), "UPDATE profiles SET name=$2,permissions=$3 WHERE key=$1", key, name, strings.Join(perms, ",")); err != nil {
		return err
	} else if tag.RowsAffected() == 0 {
		return httpError{404, "Perfil não encontrado."}
	}
	a.audit(r.Context(), who(u), created(isNew, "perfil de acesso"), name+": "+permissionNames(perms))
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

func (a *App) deleteProfile(w http.ResponseWriter, r *http.Request, u User) error {
	key := r.PathValue("key")
	if key == adminRole || key == "supervisor" || key == "porteiro" {
		return bad("Este perfil é padrão do sistema e não pode ser excluído.")
	}
	var name string
	err := a.pool().QueryRow(r.Context(), "DELETE FROM profiles p WHERE key=$1 AND NOT EXISTS(SELECT 1 FROM employees WHERE role=p.key) RETURNING name", key).Scan(&name)
	if err == pgx.ErrNoRows {
		return bad("Há funcionários com este perfil (ou ele já foi excluído). Mude o perfil deles antes.")
	}
	if err != nil {
		return err
	}
	a.audit(r.Context(), who(u), "Excluiu perfil de acesso", name)
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}
