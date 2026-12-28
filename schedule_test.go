package main

import (
	"testing"
	"time"
)

func TestHorarioAgendado(t *testing.T) {
	now := time.Date(2026, 1, 1, 8, 0, 0, 0, time.Local)
	for hhmm, want := range map[string]time.Time{
		"07:30": time.Date(2026, 1, 1, 7, 30, 0, 0, time.Local),
		"08:00": now,
		"23:00": time.Date(2025, 12, 31, 23, 0, 0, 0, time.Local), // perdido ontem
	} {
		if got, ok := lastSchedule(now, hhmm); !ok || !got.Equal(want) {
			t.Fatal(hhmm, got)
		}
	}
	if _, ok := lastSchedule(now, "25:00"); ok {
		t.Fatal("horário inválido aceito")
	}
}
