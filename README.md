# Chrome Gemini Unlocker

[![Go](https://img.shields.io/badge/Go-1.22+-00ADD8?style=flat&logo=go&logoColor=white)](https://go.dev/)
[![Platform](https://img.shields.io/badge/Platform-Windows-0078D6?style=flat&logo=windows&logoColor=white)](#быстрый-старт)
[![Release](https://img.shields.io/github/v/release/altusss/chrome-gemini-unlocker?style=flat)](https://github.com/altusss/chrome-gemini-unlocker/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg?style=flat)](LICENSE)

Консольная утилита для Windows на чистом Go (один автономный `.exe` без внешних зависимостей), которая автоматизирует разблокировку боковой панели **Gemini в Chrome** и умеет выполнять полный чистый откат всех изменений.

### Зачем нужна версия v2.0.0?

В свежих сборках **Chrome 155+** простой правки `variations_country` в файле `Local State` уже недостаточно: при запуске браузер перезаписывает конфиг из кэша V2-сидов и дополнительно проверяет допуск через движок **Glic** (`is_glic_eligible`, фильтры региона/локали и UDP-трафик QUIC). Утилита автоматизирует все необходимые шаги обхода и защищает конфиг от отката со стороны Chrome.

## Возможности

- **Безопасное завершение Chrome** — мягко закрывает процессы `chrome.exe` (с резервным принудительным завершением) и дожидается освобождения файла `Local State`.
- **Сохранный бэкап** — создаёт `Local State.gemini.bak` один раз и никогда не перезаписывает его при повторных запусках.
- **Полный патч `Local State`** — атомарно обновляет `variations_country`, `variations_permanent_consistency_country` (с сохранением версии Chrome), `intl.app_locale`, а также рекурсивно выставляет `is_glic_eligible: true` во всех профилях (`profile.info_cache`).
- **Защита «Только чтение» (Read-Only)** — выставляет `FILE_ATTRIBUTE_READONLY` через Win32 API, чтобы Chrome не сбрасывал настройки при запуске, и умеет снимать блокировку отдельной командой.
- **Флаги запуска и ярлык** — запускает Chrome с `--variations-override-country=us`, `--disable-features=GlicCountryFiltering,GlicLocaleFiltering`, `--disable-quic` и создаёт отдельный ярлык **`Chrome (Gemini).lnk`** на Рабочем столе (оригинальный ярлык Chrome не затрагивается).
- **Агрессивный режим (`--nuclear`)** — дополнительно передаёт флаг `--glic-automation` для обхода локальных проверок допуска Glic.
- **Неблокирующие проверки окружения** — проверяет внешний IP (таймаут 3 с) и системный регион Windows в реестре, предупреждая о несоответствии.
- **Чистый откат** — снимает Read-Only, восстанавливает оригинальный `Local State`, удаляет бэкап и ярлык `Chrome (Gemini).lnk`, после чего запускает обычный Chrome.

## Быстрый старт

1. Скачайте `chrome-gemini-unlocker.exe` со страницы [Releases](https://github.com/altusss/chrome-gemini-unlocker/releases/latest) (сборка выполняется автоматически через GitHub Actions, контрольная сумма указана в `SHA256SUMS.txt`).
2. Включите **системный VPN на США в TUN-режиме** (браузерного расширения недостаточно — Chrome проверяет регион на уровне нативного сетевого стека).
3. Запустите `chrome-gemini-unlocker.exe` и выберите нужный пункт в интерактивном меню:
   - `1` — Применить патч (стандартный режим)
   - `2` — Применить патч (агрессивный режим с `--glic-automation`)
   - `3` — Снять только блокировку «Только чтение» с `Local State`
   - `4` — Полный откат изменений
4. В дальнейшем запускайте браузер через созданный ярлык **`Chrome (Gemini)`** на Рабочем столе.

## CLI-флаги

Утилиту можно запускать без меню напрямую из командной строки или скриптов:

| Флаг | Описание |
| :--- | :--- |
| `--apply` | Применить патч в стандартном режиме, создать ярлык и запустить Chrome |
| `--nuclear` | Применить патч в агрессивном режиме (добавляет `--glic-automation`) |
| `--unlock-file` | Снять только атрибут «Только чтение» с `Local State` (без отката) |
| `--rollback` | Выполнить полный откат изменений, удалить бэкап и ярлык `Chrome (Gemini).lnk` |
| `--version` | Показать текущую версию утилиты |

Пример:

```powershell
.\chrome-gemini-unlocker.exe --apply
.\chrome-gemini-unlocker.exe --rollback
```

## Сборка из исходников

Требуется [Go 1.22+](https://go.dev/dl/). Сторонних зависимостей нет.

```powershell
git clone https://github.com/altusss/chrome-gemini-unlocker.git
cd chrome-gemini-unlocker
go test -v ./...
go build -ldflags="-s -w" -o chrome-gemini-unlocker.exe .
```

## Частые вопросы / Если не помогло

- **Нужно поменять настройки в `chrome://flags`, но они не сохраняются**
  Из-за атрибута «Только чтение» Chrome не может записать изменения в `Local State`. Запустите утилиту с флагом `--unlock-file` (или пункт `3` в меню), внесите нужные правки в `chrome://flags`, перезапустите Chrome и при необходимости снова примените патч.
- **Панель Gemini всё равно не появляется после стандартного режима**
  Попробуйте агрессивный режим (`--nuclear` / пункт `2`), который добавляет флаг `--glic-automation`.
- **Регион Windows не США**
  Если утилита показала предупреждение о регионе Windows, переключите страну на **США**: *Параметры Windows → Время и язык → Язык и регион → Страна или регион*.
- **Регион привязки Google-аккаунта**
  Даже при активном VPN на США Google может ограничивать Gemini по стране, привязанной к самому аккаунту. Проверить и запросить смену страны привязки можно на официальной странице [Google Country Association Form](https://policies.google.com/country-association-form).

## Дисклеймер

Утилита модифицирует исключительно локальный конфигурационный файл Google Chrome (`%LOCALAPPDATA%\Google\Chrome\User Data\Local State`) и создаёт отдельный ярлык на Рабочем столе. Перед первым изменением сохраняется оригинальная резервная копия, а режим `--rollback` полностью возвращает систему в исходное состояние.
