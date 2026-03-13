@echo off
chcp 65001 > nul
set GOOS=windows
set GOARCH=amd64
go build -o api-comparison.exe cmd/api-comp/main.go
echo 已构建Windows版本: api-comparison.exe
