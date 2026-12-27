module github.com/saulosilva85/controle-acesso-blue-village

go 1.27.5

replace golang.org/x/crypto => github.com/golang/crypto v0.62.0

replace golang.org/x/sys => github.com/golang/sys v0.51.0

replace golang.org/x/text => github.com/golang/text v0.45.0

replace golang.org/x/sync => github.com/golang/sync v0.25.0

replace gopkg.in/yaml.v3 => github.com/go-yaml/yaml v0.0.0-20220527083530-f6f7691b1fde

replace gopkg.in/check.v1 => github.com/go-check/check v0.0.0-20201130134442-10cb98267c6c

require (
	github.com/jackc/pgx/v5 v5.13.0
	github.com/jchv/go-webview2 v0.0.0-20260205173254-56598839c808
	golang.org/x/crypto v0.0.0-00010101000000-000000000000
	golang.org/x/sys v0.51.0
)

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/jchv/go-winloader v0.0.0-20250406163304-c1995be93bd1 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)
