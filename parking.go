package main

// Vagas de garagem: uma por unidade. A vaga fica ocupada enquanto algum veículo da unidade
// que a usa está dentro (moto em vaga de moto não conta); a leitura na antena de saída libera e a da antena de entrada ocupa.

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// totalSpots é o número de vagas do condomínio (uma para cada uma das 192 unidades).
const totalSpots = 192

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// movePassage registra a passagem liberada de um veículo. age são os segundos desde a
// leitura: uma leitura antiga, importada depois, não desfaz uma mais recente.
func movePassage(ctx context.Context, db execer, vehicle int64, where string, device any, age float64) error {
	_, err := db.Exec(ctx, `UPDATE vehicles v SET inside=(d.direction='entrada'), moved_at=now()-make_interval(secs=>$3)
	  FROM devices d WHERE v.id=$1 AND d.`+pgx.Identifier{where}.Sanitize()+`=$2 AND d.direction IN ('entrada','saida')
	  AND (v.moved_at IS NULL OR v.moved_at<=now()-make_interval(secs=>$3))`, vehicle, device, age)
	return err
}

func (a *App) parking(ctx context.Context) (occupied, free int, err error) {
	err = a.pool().QueryRow(ctx, `SELECT count(DISTINCT (lower(trim(r.block)),lower(trim(r.apartment))))
	  FROM vehicles v JOIN residents r ON r.id=v.resident_id WHERE v.active AND r.active AND coalesce(v.inside,TRUE) AND coalesce(v.kind,'')<>'moto_vaga'`).Scan(&occupied)
	occupied = min(occupied, totalSpots)
	return occupied, totalSpots - occupied, err
}
