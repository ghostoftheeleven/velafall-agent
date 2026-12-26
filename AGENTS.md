# Velafall Agent

Отдельный репозиторий агента мониторинга и управления для [Velafall Panel](https://github.com/ghostoftheeleven/velafall-panel).

## Версионирование и выпуск

- Единственный источник версии — файл `VERSION` (`X.Y.Z` без префикса `v`).
- Значение `const version` в `main.go` должно совпадать с `VERSION`.
- Первый раздел `CHANGELOG.md` должен начинаться с `## vX.Y.Z — ГГГГ-ММ-ДД` и содержать описание изменений.
- Согласованность проверяется тестом `TestVersionSync` (`go test ./...`).
- После push в `main` и зелёного CI workflow `.github/workflows/release.yml` (скрипт `scripts/release.sh`) автоматически собирает бинарные файлы для Linux и Windows (`amd64`/`arm64`), создаёт тег `vX.Y.Z` и публикует релиз GitHub с 6 ассетами: 4 бинарника + `install.sh` + `install.ps1`.

## Правила

- Все скрипты `.sh`, исходники `.go` и `.mjs` хранятся с окончаниями строк LF.
- Скрипты PowerShell (`.ps1`) должны быть сохранены в UTF-8 с BOM (`EF BB BF`) для совместимости с Windows PowerShell 5.1; встроенные блоки `shell: powershell` в GitHub Actions — только ASCII.
- Агент принимает обновления строго из официального репозитория `ghostoftheeleven/velafall-agent` с проверкой SHA-256 и только в сторону повышения версии.
- Публикация в `main` без force-push.
- Версия Go в `go.mod` указывается полностью, с номером исправления: CI и релиз собираются ровно на ней. CI проверяет код через `govulncheck` для Linux и Windows. При найденной уязвимости стандартной библиотеки поднимите версию Go до исправленной.
