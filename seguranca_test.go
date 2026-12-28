package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLimiteDeTentativas(t *testing.T) {
	a := newApp(t.Context(), Config{})
	now := time.Now()
	for i := range 10 {
		if !a.countAttempt("ip", "ip|admin", now) {
			t.Fatalf("bloqueou cedo: %d", i)
		}
	}
	if a.countAttempt("ip", "ip|admin", now) {
		t.Fatal("deveria bloquear a 11ª tentativa no mesmo usuário")
	}
	for i := range 20 {
		if !a.countAttempt("ip", "ip|u"+strconv.Itoa(i), now) {
			t.Fatalf("bloqueou outro usuário cedo: %d", i)
		}
	}
	if a.countAttempt("ip", "ip|novo", now) {
		t.Fatal("deveria bloquear o computador após 30 tentativas")
	}
	if !a.countAttempt("ip", "ip|admin", now.Add(6*time.Minute)) {
		t.Fatal("deveria liberar depois de 5 minutos")
	}
}

func TestEnderecosAceitos(t *testing.T) {
	name, err := os.Hostname()
	name = strings.ToLower(name)
	if err != nil || strings.Contains(name, ".") {
		t.Skip("sem nome de computador")
	}
	for host, want := range map[string]bool{
		"localhost:8080": true, "192.168.0.10:8443": true, name + ":8443": true, name + ".local": true,
		name + ".exemplo.com": false, "exemplo.com": false,
	} {
		if allowedHost(host) != want {
			t.Errorf("allowedHost(%q) = %v", host, !want)
		}
	}
}
