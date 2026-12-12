$ErrorActionPreference = "Stop"

$env:CGO_ENABLED = "0"
go mod tidy
go build -trimpath -ldflags="-s -w" -o llama-p2p.exe ./cmd/llama-p2p

Write-Host "`nBuilt llama-p2p.exe successfully!" -ForegroundColor Green
.\llama-p2p.exe help