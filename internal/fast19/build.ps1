$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
    foreach ($script in 'tests/card.cjs','tests/pages.cjs') {
        node $script
        if ($LASTEXITCODE) { throw "Fast19 failed: $script" }
    }
    node --test ../../tests/fast19.test.cjs
    if ($LASTEXITCODE) { throw "Fast19 UI tests failed" }
} finally { Pop-Location }

