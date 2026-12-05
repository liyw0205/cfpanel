$ErrorActionPreference = "Stop"
$tokens = $null
$errors = $null
$installer = Join-Path $PSScriptRoot "../install.ps1"
$ast = [System.Management.Automation.Language.Parser]::ParseFile($installer, [ref]$tokens, [ref]$errors)
if ($errors.Count) { throw ($errors | Out-String) }
# Load only the pure PATH functions, never network, installation or registry actions.
foreach ($name in @("Add-CommandPath", "Remove-CommandPath")) {
    $definition = $ast.Find({
        param($node)
        $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $name
    }, $true)
    if (-not $definition) { throw "Missing $name function." }
    . ([scriptblock]::Create($definition.Extent.Text))
}
$directory = 'C:\Apps\CFPanel\bin'
$cases = @(
    @{ value = ''; want = $directory },
    @{ value = 'C:\Windows'; want = 'C:\Windows;' + $directory },
    @{ value = 'C:\Windows;'; want = 'C:\Windows;' + $directory },
    @{ value = $directory; want = $directory },
    @{ value = 'c:\apps\cfpanel\BIN\'; want = 'c:\apps\cfpanel\BIN\' },
    @{ value = 'C:\Windows;"C:\Apps\CFPanel\bin"'; want = 'C:\Windows;"C:\Apps\CFPanel\bin"' }
)
foreach ($case in $cases) {
    $actual = Add-CommandPath $case.value $directory
    if ($actual -cne $case.want) { throw "PATH mismatch: $actual" }
    if ((Add-CommandPath $actual $directory) -cne $actual) { throw "Repeated install duplicated PATH." }
}
$removalCases = @(
    @{ value = ''; want = '' },
    @{ value = 'C:\Windows'; want = 'C:\Windows' },
    @{ value = $directory; want = '' },
    @{ value = 'C:\Windows;"c:\apps\cfpanel\BIN\";C:\Tools'; want = 'C:\Windows;C:\Tools' },
    @{ value = 'C:\Apps\CFPanel\bin-extra;' + $directory; want = 'C:\Apps\CFPanel\bin-extra' }
)
foreach ($case in $removalCases) {
    $actual = Remove-CommandPath $case.value $directory
    if ($actual -cne $case.want) { throw "PATH removal mismatch: $actual" }
    if ((Remove-CommandPath $actual $directory) -cne $actual) { throw "Repeated uninstall changed unrelated PATH." }
}
$old = $env:CFPANEL_PATH_TEST_ROOT
try {
    $env:CFPANEL_PATH_TEST_ROOT = 'C:\Apps'
    $value = '%CFPANEL_PATH_TEST_ROOT%\CFPanel\bin'
    if ((Add-CommandPath $value $directory) -cne $value) { throw "Expanded PATH entry duplicated." }
    if ((Remove-CommandPath $value $directory) -cne '') { throw "Expanded PATH entry not removed." }
} finally {
    $env:CFPANEL_PATH_TEST_ROOT = $old
}
Write-Output "PASS: installer parser and thirteen PATH scenarios; no installation or registry writes."
