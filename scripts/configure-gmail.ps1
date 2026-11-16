param([string]$EnvFile = (Join-Path $PSScriptRoot '../.env'))
$ErrorActionPreference = 'Stop'
Write-Host 'Настройка отправки писем через Gmail.'
Write-Host '1. Откройте https://myaccount.google.com/apppasswords'
Write-Host '2. Создайте пароль приложения с названием Zently.'
Write-Host '   Если раздел недоступен, включите двухэтапную аутентификацию Google.'
Write-Host '3. Скопируйте выданные Google 16 символов. Обычный пароль Gmail не подходит.'
Write-Host 'Для отмены нажмите Ctrl+C. Пароль при вводе скрыт.'
do {
 $sender = (Read-Host 'Введите адрес Gmail целиком').Trim().ToLowerInvariant()
 $senderValid = $sender -match '^[a-z0-9._%+\-]+@gmail\.com$'
 if (-not $senderValid) { Write-Host 'Нужен адрес вида name@gmail.com. Попробуйте ещё раз.' -ForegroundColor Yellow }
} until ($senderValid)
do {
 $securePassword = Read-Host 'Вставьте 16 символов пароля приложения Google и нажмите Enter' -AsSecureString
 $pointer = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($securePassword)
 try { $appPassword = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($pointer) -replace '\s', '' }
 finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($pointer); $securePassword.Dispose() }
 $passwordValid = $appPassword -match '^[a-zA-Z0-9]{16}$'
 if (-not $passwordValid) {
  Write-Host ('Получено символов без пробелов: {0}. Нужно 16 символов со страницы паролей приложений Google. Попробуйте ещё раз.' -f $appPassword.Length) -ForegroundColor Yellow
  $appPassword = $null
 }
} until ($passwordValid)
$settings = [ordered]@{
 SMTP_HOST = 'smtp.gmail.com'
 SMTP_PORT = '587'
 SMTP_FROM = $sender
 SMTP_USERNAME = $sender
 SMTP_PASSWORD = $appPassword
 SMTP_ALLOW_INSECURE = 'false'
}
$resolvedPath = [IO.Path]::GetFullPath($EnvFile)
$lines = if (Test-Path -LiteralPath $resolvedPath) { @(Get-Content -LiteralPath $resolvedPath) } else { @() }
foreach ($key in $settings.Keys) {
 $pattern = '^\s*' + [regex]::Escape($key) + '\s*='
 $lines = @($lines | Where-Object { $_ -notmatch $pattern })
 $lines += $key + '=' + $settings[$key]
}
[IO.File]::WriteAllLines($resolvedPath, [string[]]$lines, [Text.UTF8Encoding]::new($false))
$settings['SMTP_PASSWORD'] = $null; $appPassword = $null
Write-Host 'Готово: настройки Gmail сохранены локально. Пароль не выведен на экран.'
Write-Host 'Вернитесь в чат и напишите: готово. Затем проверим, принимает ли Google эти настройки.'
