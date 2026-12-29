package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Hash bcrypt da senha inicial do admin (ver README). Troque-a no primeiro acesso.
const defaultAdminHash = "$2a$12$uaFdETZR4nYg8J1IZr0vJe3pG3lGFjYET3JwPl.wfldPW0yR/L5Ia"

const schema = `
CREATE TABLE IF NOT EXISTS employees (
  id BIGSERIAL PRIMARY KEY,
  name TEXT NOT NULL,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  role TEXT NOT NULL,
  cpf TEXT NOT NULL DEFAULT '',
  phone TEXT NOT NULL DEFAULT '',
  active BOOLEAN NOT NULL DEFAULT TRUE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE employees DROP CONSTRAINT IF EXISTS employees_role_check;
CREATE TABLE IF NOT EXISTS profiles (
  key TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  permissions TEXT NOT NULL DEFAULT ''
);
INSERT INTO profiles(key,name,permissions) VALUES
  ('admin','Administrador',''),
  ('supervisor','Supervisor','moradores,moradores_editar,veiculos,veiculos_editar,funcionarios'),
  ('porteiro','Porteiro','moradores,veiculos')
  ON CONFLICT (key) DO NOTHING;
CREATE TABLE IF NOT EXISTS residents (
  id BIGSERIAL PRIMARY KEY,
  name TEXT NOT NULL,
  cpf TEXT NOT NULL DEFAULT '',
  rg TEXT NOT NULL DEFAULT '',
  phone TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL DEFAULT '',
  block TEXT NOT NULL DEFAULT '',
  apartment TEXT NOT NULL,
  kind TEXT NOT NULL DEFAULT 'proprietario',
  notes TEXT NOT NULL DEFAULT '',
  photo TEXT NOT NULL DEFAULT '',
  consent BOOLEAN NOT NULL DEFAULT FALSE,
  active BOOLEAN NOT NULL DEFAULT TRUE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS residents_cpf ON residents (cpf) WHERE cpf <> '';
CREATE TABLE IF NOT EXISTS vehicles (
  id BIGSERIAL PRIMARY KEY,
  resident_id BIGINT NOT NULL REFERENCES residents(id) ON DELETE CASCADE,
  plate TEXT NOT NULL UNIQUE,
  model TEXT NOT NULL,
  color TEXT NOT NULL DEFAULT '',
  tag TEXT NOT NULL UNIQUE,
  active BOOLEAN NOT NULL DEFAULT TRUE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS devices (
  id BIGSERIAL PRIMARY KEY,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  host TEXT NOT NULL DEFAULT '',
  username TEXT NOT NULL DEFAULT '',
  password TEXT NOT NULL DEFAULT '',
  active BOOLEAN NOT NULL DEFAULT TRUE
);
CREATE TABLE IF NOT EXISTS access_blocks (
  resident_id BIGINT NOT NULL REFERENCES residents(id) ON DELETE CASCADE,
  device_id BIGINT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  PRIMARY KEY (resident_id, device_id)
);
CREATE TABLE IF NOT EXISTS sync_status (
  resident_id BIGINT NOT NULL REFERENCES residents(id) ON DELETE CASCADE,
  device_id BIGINT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  ok BOOLEAN NOT NULL,
  message TEXT NOT NULL DEFAULT '',
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (resident_id, device_id)
);
-- colunas novas aceitam NULL para restaurar backups antigos
ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS antenna_code TEXT;
ALTER TABLE devices ADD COLUMN IF NOT EXISTS last_log BIGINT;
ALTER TABLE residents ADD COLUMN IF NOT EXISTS inactive_reason TEXT;
ALTER TABLE residents ADD COLUMN IF NOT EXISTS inactive_at TIMESTAMPTZ;
ALTER TABLE residents ADD COLUMN IF NOT EXISTS inactive_by TEXT;
ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS inactive_reason TEXT;
ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS inactive_at TIMESTAMPTZ;
ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS inactive_by TEXT;
ALTER TABLE employees ADD COLUMN IF NOT EXISTS photo TEXT;
ALTER TABLE employees ADD COLUMN IF NOT EXISTS consent BOOLEAN;
ALTER TABLE employees ADD COLUMN IF NOT EXISTS inactive_reason TEXT;
ALTER TABLE employees ADD COLUMN IF NOT EXISTS inactive_at TIMESTAMPTZ;
ALTER TABLE employees ADD COLUMN IF NOT EXISTS inactive_by TEXT;
CREATE TABLE IF NOT EXISTS employee_blocks (
  employee_id BIGINT NOT NULL REFERENCES employees(id) ON DELETE CASCADE,
  device_id BIGINT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  PRIMARY KEY (employee_id, device_id)
);
CREATE TABLE IF NOT EXISTS employee_sync (
  employee_id BIGINT NOT NULL REFERENCES employees(id) ON DELETE CASCADE,
  device_id BIGINT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  ok BOOLEAN NOT NULL,
  message TEXT NOT NULL DEFAULT '',
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (employee_id, device_id)
);
-- os nomes dos perfis padrão são fixos
UPDATE profiles SET name='Supervisor' WHERE key='supervisor' AND name<>'Supervisor';
UPDATE profiles SET name='Porteiro' WHERE key='porteiro' AND name<>'Porteiro';
-- vagas de garagem: o sentido de cada antena diz se o carro entrou ou saiu
ALTER TABLE devices ADD COLUMN IF NOT EXISTS direction TEXT;
ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS inside BOOLEAN; -- vazio = na garagem
ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS moved_at TIMESTAMPTZ;
-- antenas já cadastradas: o sentido vem do nome (só enquanto nunca foi informado)
UPDATE devices SET direction=CASE WHEN name ILIKE '%entrada%' THEN 'entrada' WHEN name ILIKE '%saida%' OR name ILIKE '%saída%' THEN 'saida' ELSE '' END
  WHERE direction IS NULL AND type IN ('antena','controlid_uhf');
-- vazio = carro; 'moto' divide a vaga do apartamento
ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS kind TEXT;
UPDATE vehicles SET kind='moto' WHERE kind='moto_vaga';
CREATE TABLE IF NOT EXISTS vehicle_sync (
  vehicle_id BIGINT NOT NULL REFERENCES vehicles(id) ON DELETE CASCADE,
  device_id BIGINT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  ok BOOLEAN NOT NULL,
  message TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (vehicle_id, device_id)
);
CREATE TABLE IF NOT EXISTS events (
  id BIGSERIAL PRIMARY KEY,
  at TIMESTAMPTZ NOT NULL DEFAULT now(),
  source TEXT NOT NULL,
  credential TEXT NOT NULL,
  allowed BOOLEAN NOT NULL,
  description TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS events_at ON events (at DESC);
-- morador do veículo lido, para a portaria mostrar a foto dele
ALTER TABLE events ADD COLUMN IF NOT EXISTS resident_id BIGINT REFERENCES residents(id) ON DELETE SET NULL;
CREATE TABLE IF NOT EXISTS audit_log (
  id BIGSERIAL PRIMARY KEY,
  at TIMESTAMPTZ NOT NULL DEFAULT now(),
  username TEXT NOT NULL,
  action TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS audit_log_at ON audit_log (at DESC);
`

// Ordem respeita as chaves estrangeiras (usada no backup/restauração).
var tables = []string{"profiles", "employees", "residents", "vehicles", "devices", "access_blocks", "sync_status", "vehicle_sync", "employee_blocks", "employee_sync", "events"}

func buildDSN(host, port, user, pass, db string) string {
	u := url.URL{Scheme: "postgres", User: url.UserPassword(user, pass), Host: net.JoinHostPort(host, port), Path: "/" + db, RawQuery: "sslmode=prefer"}
	return u.String()
}

// createDatabase cria o banco caso ainda não exista.
func createDatabase(ctx context.Context, host, port, user, pass, name string) error {
	conn, err := pgx.Connect(ctx, buildDSN(host, port, user, pass, "postgres"))
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname=$1)", name).Scan(&exists); err != nil || exists {
		return err
	}
	_, err = conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" ENCODING 'UTF8' TEMPLATE template0")
	return err
}

func openDB(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	if dsn == "" {
		return nil, errors.New("banco de dados não configurado")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if _, err := pool.Exec(ctx, schema); err != nil {
		pool.Close()
		return nil, fmt.Errorf("criando tabelas: %w", err)
	}
	if err := ensureAdmin(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	if err := encryptDevicePasswords(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// encryptDevicePasswords converte senhas de leitores ainda em texto puro (versão 1.0 ou backup antigo).
func encryptDevicePasswords(ctx context.Context, pool *pgxpool.Pool) error {
	rows, err := pool.Query(ctx, "SELECT id,password FROM devices WHERE password<>'' AND NOT starts_with(password,$1)", encPrefix)
	if err != nil {
		return err
	}
	plain := map[int64]string{}
	for rows.Next() {
		var id int64
		var p string
		if err := rows.Scan(&id, &p); err != nil {
			rows.Close()
			return err
		}
		plain[id] = p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for id, p := range plain {
		enc, err := encrypt(p)
		if err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, "UPDATE devices SET password=$2 WHERE id=$1", id, enc); err != nil {
			return err
		}
	}
	return nil
}

func ensureAdmin(ctx context.Context, pool *pgxpool.Pool) error {
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM employees WHERE role='admin' AND active").Scan(&n); err != nil || n > 0 {
		return err
	}
	_, err := pool.Exec(ctx, `INSERT INTO employees(name,username,password_hash,role) VALUES('Administrador','admin',$1,'admin')
	  ON CONFLICT (username) DO UPDATE SET password_hash=$1, role='admin', active=TRUE, inactive_reason=NULL, inactive_at=NULL, inactive_by=NULL`, defaultAdminHash)
	return err
}
