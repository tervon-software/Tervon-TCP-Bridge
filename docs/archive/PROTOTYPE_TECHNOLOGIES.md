# История прототипов Bridge: технологии и инструменты

Документ сохраняет технический контекст ранних прототипов без необходимости держать их устаревшие инструкции в актуальном дереве. Оригинальные файлы и точные формулировки остаются в [Git-снимке TDP до очистки](https://github.com/tervon-software/Tervon-TCP-Bridge/tree/8913c8a0a3b53e49339c2b34818e6c7b8749f31c).

## Ранний HTTP/2 прототип

- Язык и инструменты: **Go**, `go build`, `go test`, `go test -race`, `go vet`; в ранних протоколах испытаний — Go 1.23.2 и 1.25.5 на Linux amd64.
- Транспорт: TCP-поток через **HTTP/2 поверх TLS 1.3**, взаимная аутентификация **mTLS**, авторизация по SHA-256 отпечатку сертификата.
- Конфигурация: JSON-файл, запуск `bridge -config <путь>`, отдельные режимы client/server, локальный TCP listener, удалённый HTTP/2 endpoint, ACL и backend routes.
- Тестовые средства: временные CA и leaf-сертификаты, локальный echo backend, параллельные TCP-сессии, отказ backend, полузакрытие соединения, проверка SHA-256 полезных данных и утечек ресурсов.
- Телеметрия: локальный read-only HTTP endpoint, счётчики сессий и полезных байтов, проверки конкурентности и отказов.
- Ограничения: первые тесты не являлись подтверждением production; часть сценариев была выполнена на отдельном Homeserver и первоначально существовала только в локальных скриптах.

## Развитие

Последующие этапы добавляли согласованное кадрирование, адаптивные Padding/Jitter, надёжность HTTP/2, серверную маршрутизацию и Registrar. TDP развивает транспорт за счёт QUIC/UDP с TCP fallback и возобновлением логической сессии, сохраняя проверяемость данных и серверную политику доступа.

## Где найти оригиналы

- [Ранний prototype README](https://github.com/tervon-software/Tervon-TCP-Bridge/blob/8913c8a0a3b53e49339c2b34818e6c7b8749f31c/prototype/README.md)
- [M0 verification](https://github.com/tervon-software/Tervon-TCP-Bridge/blob/8913c8a0a3b53e49339c2b34818e6c7b8749f31c/docs/Server/M0_VERIFICATION.md)
- [Homeserver integration](https://github.com/tervon-software/Tervon-TCP-Bridge/blob/8913c8a0a3b53e49339c2b34818e6c7b8749f31c/docs/Server/HOMESERVER_INTEGRATION_2026-11-15.md)
- [Laboratory server preparation](https://github.com/tervon-software/Tervon-TCP-Bridge/blob/8913c8a0a3b53e49339c2b34818e6c7b8749f31c/docs/Server/LAB_SERVER_PREPARATION.md)

Эти сведения описывают историю разработки, не текущую установку TDP. Текущие требования и ограничения: [TDP](../TDP.ru.md), [план](../DEVELOPMENT_PLAN.md), [журнал](../Server/TDP_DEVELOPMENT_LOG.md).
