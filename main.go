package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"time"
)

var version = "dev"

// startHTTPS atende os computadores da rede. Uma falha aqui não impede o uso local.
func (a *App) startHTTPS(addr string, handler http.Handler) *http.Server {
	conf, err := tlsConfig()
	if err != nil {
		log.Println("HTTPS indisponível:", err)
		return nil
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Println("HTTPS indisponível:", err)
		return nil
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	a.mu.Lock()
	a.tlsPort = port
	a.mu.Unlock()
	srv := &http.Server{Handler: handler, TLSConfig: conf, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		if err := srv.ServeTLS(ln, "", ""); !errors.Is(err, http.ErrServerClosed) {
			log.Println("HTTPS:", err)
		}
	}()
	return srv
}

// run inicia o servidor até o contexto ser cancelado.
func run(ctx context.Context) error {
	cfg, err := loadConfig()
	if err != nil {
		return fmt.Errorf("configuração: %w", err)
	}
	app := newApp(ctx, cfg)
	if cfg.DatabaseURL != "" {
		if err := app.connect(); err != nil {
			log.Println("aguardando o banco de dados:", err)
			go func() { // o PostgreSQL pode demorar a subir após reiniciar o Windows
				for app.pool() == nil {
					select {
					case <-ctx.Done():
						return
					case <-time.After(5 * time.Second):
						_ = app.connect()
					}
				}
			}()
		}
	}
	go app.scheduledBackups(ctx)
	go app.runAntennas(ctx)
	go app.runRetries(ctx)
	go app.runAntennaLogs(ctx)
	srv := &http.Server{Addr: cfg.Listen, Handler: app.routes(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	secure := app.startHTTPS(cfg.ListenTLS, srv.Handler)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
		if secure != nil {
			_ = secure.Shutdown(c)
		}
	}()
	log.Printf("Blue Village %s em http://localhost%s", version, cfg.Listen)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-stopped // espera os envios em andamento terminarem
	return nil
}

func main() {
	showVersion := flag.Bool("version", false, "mostra a versão")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	_ = os.MkdirAll(dataDir(), 0o700)
	if isService() {
		if f, err := openLog(); err == nil {
			log.SetOutput(f)
			_ = debug.SetCrashOutput(f, debug.CrashOptions{})
		}
	}
	if isService() {
		if err := runService(); err != nil {
			log.Fatal(err)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
