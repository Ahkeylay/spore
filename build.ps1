$ErrorActionPreference = "Stop"

$env:CGO_ENABLED = "0"
go mod tidy
go build -trimpath -ldflags="-s -w" -o spore.exe ./cmd/spore

Write-Host "`nBuilt spore.exe successfully!" -ForegroundColor Green
.\spore.exe help
