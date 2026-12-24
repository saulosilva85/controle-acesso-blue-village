#!/bin/sh
# Gera dist/bluevillage.exe e o instalador dist/BlueVillage-Setup.exe
set -e
VERSION="${VERSION:-1.11.0}"
mkdir -p dist
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o dist/bluevillage.exe .
makensis -V2 -INPUTCHARSET UTF8 "-DVERSION=$VERSION" installer/installer.nsi
