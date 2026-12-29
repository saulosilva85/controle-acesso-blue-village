package main

// Vagas de garagem: uma por unidade. A vaga fica ocupada enquanto algum veículo da unidade,
// carro ou moto, está dentro; a leitura na antena de saída libera e a da antena de entrada ocupa.

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Cada bloco tem o térreo (01 a 08) e sete andares (101 a 708): 64 apartamentos, uma vaga por apartamento.
var blockNames = []string{"Itacaré", "Jurerê", "Gunga"}

const (
	floors, perFloor = 8, 8
	totalSpots       = 3 * floors * perFloor // 192
)

var plain = strings.NewReplacer("á", "a", "é", "e", "ê", "e")

// unitOf reconhece o bloco e o apartamento digitados no cadastro ("itacare" e "001" valem).
func unitOf(block, apartment string) (name string, number int, ok bool) {
	b := strings.TrimSpace(strings.TrimPrefix(plain.Replace(strings.ToLower(strings.TrimSpace(block))), "bloco "))
	n, err := strconv.Atoi(strings.TrimSpace(apartment))
	if err != nil || n < 0 || n/100 >= floors || n%100 < 1 || n%100 > perFloor {
		return "", 0, false
	}
	for _, name := range blockNames {
		if plain.Replace(strings.ToLower(name)) == b {
			return name, n, true
		}
	}
	return "", 0, false
}

type parkingState struct {
	Occupied     int
	Units        map[string][]int // apartamentos com a vaga ocupada, por bloco
	Unrecognized []string         // cadastros com veículo cujo bloco/apartamento não está no mapa
}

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

func (a *App) parking(ctx context.Context) (p parkingState, err error) {
	p.Units, p.Unrecognized = map[string][]int{}, []string{}
	for _, name := range blockNames {
		p.Units[name] = []int{}
	}
	rows, err := a.pool().Query(ctx, `SELECT r.block,r.apartment,bool_or(coalesce(v.inside,TRUE))
	  FROM vehicles v JOIN residents r ON r.id=v.resident_id WHERE v.active AND r.active GROUP BY 1,2 ORDER BY 1,2`)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	taken := map[string]bool{}
	for rows.Next() {
		var block, apartment string
		var inside bool
		if err := rows.Scan(&block, &apartment, &inside); err != nil {
			return p, err
		}
		name, n, ok := unitOf(block, apartment)
		if !ok {
			p.Unrecognized = append(p.Unrecognized, strings.TrimSpace(block+" "+apartment))
		} else if key := name + strconv.Itoa(n); inside && !taken[key] {
			taken[key] = true
			p.Units[name] = append(p.Units[name], n)
			p.Occupied++
		}
	}
	return p, rows.Err()
}
