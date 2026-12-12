param(
    [switch]$StrictHttpErrors
)

$ErrorActionPreference = "Stop"

Write-Host "=== [1/3] Running go vet ./... ===" -ForegroundColor Cyan
go vet ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
Write-Host "  PASS: go vet clean." -ForegroundColor Green

Write-Host "=== [2/3] Running go test -count=1 -race ./... ===" -ForegroundColor Cyan
go test -count=1 -race ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
Write-Host "  PASS: All Go unit & race tests passed." -ForegroundColor Green

Write-Host "=== [3/3] Running mock-site E2E suite ===" -ForegroundColor Cyan
if ($StrictHttpErrors) {
    python scripts/run_e2e_mock.py --strict-http-errors
} else {
    python scripts/run_e2e_mock.py
}
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "`nALL LOCAL CI CHECKS PASSED." -ForegroundColor Green
