# Spec Delta

## Purpose

Показывает человеку новый риск исполняемой записи в карточке плана на обоих языках интерфейса без
внешних ресурсов и без изменения машинных значений.

## ADDED Requirements

### Requirement: Карточка плана показывает executable_write

SHALL Карточка плана отображает тег риска `executable_write` и его human-readable подпись/`title`
на RU и EN через `i18n.js`; машинное значение тега в `Preview.RiskTags` и JSON остаётся
`executable_write`. Карточка по-прежнему показывает `stdin` пишущей команды и не обрезает его.

#### Scenario: Тег исполняемой записи

- **WHEN** задача ждёт одобрения плана с действием `install -m 755 /tmp/data /tmp/tool` и тегом `executable_write`
- **THEN** HTML карточки содержит тег, а i18n-словарь содержит подписи `risk.executable_write` для RU и EN

#### Scenario: stdin пишущей команды

- **WHEN** план содержит `command` `tee /tmp/config` с многострочным `stdin`
- **THEN** карточка показывает полный `stdin` и путь назначения рядом с действием
