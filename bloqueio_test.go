package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Bloquear nunca pode apagar a pessoa nem a foto do leitor.
func TestBloqueioNaoApaga(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, r.URL.Path+" "+string(b))
		if r.URL.Path == "/login.fcgi" {
			w.Write([]byte(`{"session":"s"}`))
		}
		if strings.Contains(string(b), `"900000002"`) {
			w.WriteHeader(400)
			w.Write([]byte(`{"subStatusCode":"employeeNoNotExist"}`))
		}
	}))
	defer srv.Close()
	for kind, want := range map[string]string{"hikvision": "UserInfo/Modify", "controlid": "user_groups"} {
		calls = nil
		drv, err := driverFor(Device{Type: kind, Host: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if err := drv.Block(t.Context(), 900000001, "Ana"); err != nil {
			t.Fatal(kind, err)
		}
		all := strings.Join(calls, "\n")
		if !strings.Contains(all, want) || strings.Contains(all, "UserInfo/Delete") || strings.Contains(all, `"object":"users"`) {
			t.Fatalf("%s: %s", kind, all)
		}
		if kind == "hikvision" {
			if !strings.Contains(all, `"endTime":"2000-01-02T00:00:00"`) || !strings.Contains(all, `"enable":true`) {
				t.Fatal("a validade deveria estar no passado: " + all)
			}
			if err := drv.Block(t.Context(), 900000002, "Bia"); err != nil {
				t.Fatal("quem não está no leitor não é erro: ", err)
			}
		}
	}
}
