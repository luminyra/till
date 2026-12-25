module github.com/luminyra/till

go 1.27.0

require (
	github.com/luminyra/book v0.3.0
	github.com/luminyra/cask v0.8.1-0.20261225174731-037a36354a58
	github.com/luminyra/cask/casktest v0.1.0
	github.com/luminyra/cask/postgres v0.0.0-20261225174731-037a36354a58
	github.com/luminyra/codec v0.7.1-0.20261225164310-46bae9676e8c
	github.com/luminyra/conf v0.6.1-0.20261225175247-f4a19684f57d
	github.com/luminyra/disc/consul v0.6.0
	github.com/luminyra/dove v0.6.0
	github.com/luminyra/dove/nats v0.9.1-0.20261225185523-5da568e7dfa9
	github.com/luminyra/dove/outbox v0.6.0
	github.com/luminyra/errs v0.2.0
	github.com/luminyra/hail v0.10.0
	github.com/luminyra/mark v0.1.0
	github.com/luminyra/moor v0.4.1
	github.com/luminyra/moor/nats v0.3.0
	github.com/luminyra/obs/otelcask v0.1.5
	github.com/luminyra/obs/otelhail v0.1.3
	github.com/luminyra/obs/otelresil v0.3.1
	github.com/luminyra/obs/oteltick v0.1.2
	github.com/luminyra/obs/oteltrans v0.5.0
	github.com/luminyra/obs/telemetry v0.10.1-0.20261225174152-d5a84b641bb4
	github.com/luminyra/pier/api v0.1.1
	github.com/luminyra/pier/sdk v0.2.2
	github.com/luminyra/resil v0.8.1
	github.com/luminyra/seal v0.10.1-0.20261225173755-002b87ca99f0
	github.com/luminyra/sl v0.7.1
	github.com/luminyra/srv v0.10.0
	github.com/luminyra/tick v0.4.0
	github.com/luminyra/till/api v0.6.1-0.20261224054338-f0337be58a26
	github.com/luminyra/till/event v0.2.1-0.20261225134310-cfda83dbfc69
	github.com/luminyra/trans v0.8.0
	github.com/luminyra/trans/rest v0.7.1
	github.com/luminyra/trans/rpc v0.8.1
	github.com/luminyra/veto v0.4.0
	github.com/luminyra/wake v0.3.0
	github.com/luminyra/ward/event v0.4.1-0.20261225145814-eff957b56131
	github.com/luminyra/ward/sdk v0.10.1-0.20261225173944-f47818477753
	github.com/luminyra/writ v0.5.0
	github.com/luminyra/writ/otelwrit v0.3.0
	github.com/luminyra/writ/writsql v0.7.0
	github.com/nats-io/nats-server/v2 v2.15.4
	github.com/nats-io/nats.go v1.56.0
	go.opentelemetry.io/otel v1.48.0
	go.opentelemetry.io/otel/metric v1.48.0
	golang.org/x/crypto v0.61.0
	golang.org/x/text v0.45.0
	google.golang.org/grpc v1.86.0
	google.golang.org/protobuf v1.36.12
)

require (
	github.com/antithesishq/antithesis-sdk-go v0.9.0-default-no-op // indirect
	github.com/cenkalti/backoff/v7 v7.0.3 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/felixge/httpsnoop v1.1.0 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/google/go-tpm v0.9.8 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/grpc-ecosystem/grpc-gateway/v2 v2.34.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.13.0 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/klauspost/compress v1.21.0 // indirect
	github.com/luminyra/coll v0.1.2 // indirect
	github.com/luminyra/conc v0.6.0 // indirect
	github.com/luminyra/disc v0.6.0 // indirect
	github.com/luminyra/dove/envelope v0.1.1-0.20261225145438-6a4a9a5d2136 // indirect
	github.com/luminyra/fp v0.3.0 // indirect
	github.com/luminyra/memo v0.9.1 // indirect
	github.com/luminyra/mint v0.2.0 // indirect
	github.com/luminyra/obs v0.1.3 // indirect
	github.com/luminyra/rx v0.3.2 // indirect
	github.com/luminyra/trans/proto v0.3.4 // indirect
	github.com/luminyra/trans/ws v0.5.1 // indirect
	github.com/luminyra/ward/api v0.8.0 // indirect
	github.com/minio/highwayhash v1.0.4 // indirect
	github.com/nats-io/jwt/v2 v2.9.1 // indirect
	github.com/nats-io/nkeys v0.5.1 // indirect
	github.com/nats-io/nuid v1.0.1 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc v0.72.0 // indirect
	go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp v0.72.0 // indirect
	go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc v0.24.0 // indirect
	go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc v1.48.0 // indirect
	go.opentelemetry.io/otel/exporters/otlp/otlptrace v1.48.0 // indirect
	go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc v1.48.0 // indirect
	go.opentelemetry.io/otel/log v1.48.0 // indirect
	go.opentelemetry.io/otel/sdk v1.48.0 // indirect
	go.opentelemetry.io/otel/sdk/log v1.48.0 // indirect
	go.opentelemetry.io/otel/sdk/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	go.opentelemetry.io/proto/otlp v1.11.0 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/time v0.16.0 // indirect
	google.golang.org/genproto/googleapis/api v0.0.0-20261214173527-5f09e1c32006 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261208174415-ec42e8b014cb // indirect
)
