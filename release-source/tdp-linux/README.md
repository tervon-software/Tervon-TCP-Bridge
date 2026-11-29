# Linux TDP deployment source snapshot

This snapshot reproduces the Linux amd64 server binary deployed with the combined HTTP/2 and TDP listeners and shared Registrar policy. Build with Go 1.23.12:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath \
  -ldflags '-X main.buildVersion=1.0.2-TDP' -o tervon-bridge ./cmd/bridge
sha256sum tervon-bridge
```

Expected SHA-256: `9460847a0243d8b5ec86455d454d43a88aeb9b479017aaffcb18b059a1b3b3e4`.

The rebuilt file was compared byte-for-byte with the operator export. The Registrar is tracked separately at `1f30cfa8d075948463575871a985337f2b960673`. Refer to [the TDP guide](https://github.com/tervon-software/Tervon-TCP-Bridge/blob/main/docs/TDP.ru.md) for configuration.
