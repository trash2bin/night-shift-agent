# Spec Delta

## ADDED Requirements

### Requirement: Политика чувствительных чтений

SHALL Политика гейта содержит раздел `sensitive_reads` со списком правил: имя `rule`, шаблоны
`exact`/`prefixes`/`suffixes`/`basenames` и режим `mode` (`plan` или `forbid`). Встроенная политика
задаёт правила для `.env*`, `*.env`, `/etc/shadow`, `/etc/gshadow`, `/etc/sudoers*`,
`/etc/passwd`, `/etc/group`, `/root/**`, `/var/backups/**` и приватных ключей; внешний
`gate_policy` меняет список и режимы с горячей перезагрузкой. Некорректное правило останавливает
загрузку.

#### Scenario: Встроенный список секретов

- **WHEN** загружена встроенная политика
- **THEN** правила покрывают `.env`, `.env.local`, `/etc/shadow`, `/etc/passwd`, `/etc/sudoers`, `/root/...`, `/var/backups/...` и приватные SSH-ключи, а режим по умолчанию — `plan`

#### Scenario: Внешняя политика меняет режим

- **WHEN** во внешнем `gate_policy` правило для `.env` переведено в `mode: "forbid"`
- **THEN** после горячей перезагрузки чтение `.env` классифицируется как `forbidden`, а не `mutate`

#### Scenario: Битое правило

- **WHEN** внешняя политика содержит правило без шаблонов или с неизвестным `mode`
- **THEN** загрузка политики возвращает ошибку, прошлый движок не заменяется

### Requirement: Чтение чувствительных путей классифицируется

SHALL Путь чтения по правилу `plan` даёт `mutate`, по `forbid` — `forbidden`; проверяются операнды
читающих команд, входные редиректы и источники ссылок после снятия обёрток. Недоказуемый
динамический путь и относительный путь с `..` без известного cwd дают
`mutate`/`sensitive-read-dynamic`; в плане cwd резолвится через `pwd`.

#### Scenario: Прямое чтение .env

- **WHEN** модель прислала `cat .env` в read-only инструменте
- **THEN** результат — `mutate` с правилом из `sensitive_reads` и причиной `.env`

#### Scenario: Sudo и системный файл

- **WHEN** модель прислала `sudo -n cat /etc/shadow` или `sudo -n cat /etc/store-app/store-app.env`
- **THEN** обёртка снята, результат — `mutate` с правилом чувствительного чтения и путём в причине

#### Scenario: Режим forbid

- **WHEN** правило с `mode: "forbid"` совпало с чтением
- **THEN** результат — `forbidden` с именем правила, команда не исполняется даже в плане

#### Scenario: Редирект и динамический путь

- **WHEN** модель прислала `cat < .env`, `cat "$SECRET_PATH"` или `sudo -n cat ../../etc/shadow`
- **THEN** первый вариант получает правило чувствительного чтения, остальные без известного cwd — `mutate`/`sensitive-read-dynamic`

### Requirement: Цели ссылок в анализе command

SHALL Анализ `command` для `ln` и link-форм `cp`/`install` из политики возвращает создаваемый путь и
исходные цели ссылок с признаком symlink/hardlink. Источники ссылок проверяются как пути политики:
защищённый путь даёт `forbidden_action`, путь из `exec_dirs` или известный путь черновика —
`script_action_required`; обычная ссылка в разрешённый путь остаётся `mutate`.

#### Scenario: Ссылка на защищённый файл

- **WHEN** модель добавляет `command` `["sudo","-n","ln","-s","-f","-T","/etc/sudoers","/tmp/link"]`
- **THEN** пачка отклоняется до одобрения с `forbidden_action:` по правилу защищённого пути, черновик не меняется

#### Scenario: Hardlink на защищённый файл

- **WHEN** модель добавляет `command` `["sudo","-n","ln","/etc/sudoers","/tmp/link"]`
- **THEN** анализ видит hardlink-цель `/etc/sudoers`, пачка отклоняется до одобрения

#### Scenario: Обычная ссылка

- **WHEN** модель добавляет `command` `["ln","-s","/etc/nginx/nginx.conf","/tmp/current.conf"]`
- **THEN** анализ возвращает создаваемый `/tmp/current.conf`, источник `/etc/nginx/nginx.conf` и признак symlink, план может быть предложен человеку
