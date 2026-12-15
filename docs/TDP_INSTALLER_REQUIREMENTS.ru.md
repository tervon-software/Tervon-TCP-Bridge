# TDP — требования к единому установщику и проверка существующего кода

**Состояние:** анализ перед изменением установщика; не реализация, не PASS. Проверено по HEAD `d7317f9a25ad03bb48d2dce09ee37b2272f39043` и исходникам `install.sh`, `integrations/android-ingress/install-m6.py`, `install-pair.py`, `release-source/tdp-linux/cmd/bridge/main.go`, `tdp.go`.

## Обнаруженные несовместимости

1. Корневой `install.sh` предлагает Android M6 и Linux pair, **не** TDP. Оба сценария используют M6 binary SHA `15af985ec45811d55d0ffe9c1cbc9c5c496a888ccd58e83ec6ca711cb09187a6`; это не TDP binary.
2. `install-pair.py` формирует HTTP/2 `server/client` конфигурации с `remote_url` и строковым service. Для совмещённого TDP сервера нужен дополнительный `tdp_listen`, а для TDP клиента — `mode=tdp-client`, `remote_address`, `tdp_route_port` и `max_local_connections > 0`.
3. Действующий `install-pair.py` публикует только TCP порт. TDP требует отдельный **TCP и UDP** listener на одном выбранном TDP порту. Docker Compose и native unit нельзя объявить TDP-ready без этой проверки.
4. Установщик использует имена и пути `tervon-pair-*` и системные `systemctl enable --now`; тестировать такую процедуру на работающем сервере без разрешения нельзя.
5. Снимок TDP фиксирует Linux amd64 сборку Go 1.23.12 и SHA-256 `9460847a0243d8b5ec86455d454d43a88aeb9b479017aaffcb18b059a1b3b3e4`. Использование бинарника из другого релиза нельзя считать эквивалентным.
6. В текущем `runTDPClient` первая QUIC попытка обязательна. TCP fallback для существующей сессии не заменяет старт новой сессии без UDP.

## Требования к доработке (без смены существующих сценариев)

- Сохранить пункты M6/HTTP2 в `install.sh`; добавить отдельный явно обозначенный сценарий TDP без скрытого переключения существующих установок.
- Выделить независимые `--check`/preflight и install/activate; проверять ОС/архитектуру, зависимости, конфликты путей и TCP+UDP портов, сертификаты, fingerprint ACL, backend и JSON до изменений.
- Источник TDP бинарника должен быть проверен SHA-256 и закреплён за конкретным снимком; не подменять им M6 в уже работающих службах.
- Сервер: совмещённый HTTP/2/TDP с общей RuntimePolicy и числовым service key backend порта; клиент: TDP с явным `tdp_route_port`, адресом и server name.
- Обеспечить изоляцию имён файлов, конфигов и systemd unit от существующего M6, предсказуемую остановку/удаление, защиту ключей, повторный запуск и диагностику.
- До изменения системных служб протестировать конфигурацию и сценарий установки в одноразовой Linux amd64 среде; проверить успешную и ошибочную ветки, QUIC/TCP порты, mTLS отказ, echo byte integrity и очистку.
- Не изменять версионирование, подписи, существующие релизные артефакты, Registrar и работающие службы.

## Граница подтверждения

Это проверка совместимости и требований. **TDP installer пока отсутствует**, установка не запускалась, чистый сервер не проверен. Следующий шаг в этом же модуле — реализация изолированного TDP-сценария с тестами; закрытие возможно только после подтверждённого тестового PASS на конкретном commit.

## Реализация preflight (2026-12-15)
Добавлен `integrations/tdp/tdp-preflight.py`, commit `223d7e3dc8a40f3818cd1421b3d4cb975d3b7d62`. Интерфейс: `python3 integrations/tdp/tdp-preflight.py --config /secure/tdp-server.json --binary /path/to/tervon-bridge` (или клиентский JSON). Скрипт не устанавливает пакеты, не открывает порты, не создаёт unit и не запускает сервисы. Проверяет Linux x86_64, SHA-256 опубликованного бинарника, наличие файлов PKI, базовую структуру конфигурации, портовые service keys, ACL и обязательные поля TDP клиента. Это **не** проверка соответствия сертификатов, занятости портов, JSON schema целиком, фактического mTLS или чистой установки. Python 3.11+ требуется для `hashlib.file_digest`. Проверка синтаксиса и сценариев именно закоммиченного файла ещё не подтверждена; статус IMPLEMENTED / TEST_PENDING. `install.sh` не менялся.

## Тестовый пакет preflight
Добавлен `integrations/tdp/test_tdp_preflight.py` commit `f0717a6dcf9881cd0db80c6f9472679b33563b11`: восемь тестов корректного server/client, PKI-файлов, ACL, backend и портов. На локальной копии preflight выполнены `python -m py_compile` (PASS) и три выбранные проверки валидного server, недопустимых портов и backend (PASS); это не запуск всех тестов из GitHub commit. Полный запуск: `python3 -m unittest discover -s integrations/tdp -p 'test_*.py' -v`. Статус TESTS_ADDED / FULL_TEST_PENDING. Никаких системных изменений.

## Продолжение проверки preflight
`ab6d578780aabdbcb625ee241f9d067cc7e4d31d`: усилена проверка JSON object, типов `tdp_route_port` и `max_local_connections`, синтаксиса IPv4/DNS и bracketed IPv6 endpoint без DNS-запросов. `b501731b8d0bf3448ddcb2dd3d1fe58dfca130c7`: добавлены тесты некорректных типов и IPv6. `520d649f9bfa88c181e834109295011f84a20426`: добавлен отдельный GitHub Actions workflow для Python 3.11. Проверка GitHub Actions API на этой ветке вернула `total_count=0`; CI не запускался или недоступен. **TEST_PENDING**, не PASS. Установщик не завершён, чистая установка не проводилась. `prototype/`, M6 и работающие службы не изменены.
