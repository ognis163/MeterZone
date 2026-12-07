# MeterZone в контейнере.
# Сборка идёт внутри образа, поэтому подойдёт любой NAS: arm64 и x86_64.

# ---------- сборка ----------
FROM --platform=$BUILDPLATFORM golang:1.27-alpine3.24@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build

WORKDIR /src

# Статический бинарник: без CGO, без внешних библиотек.
ENV CGO_ENABLED=0 \
    GOOS=linux \
    GOFLAGS=-trimpath

# Сначала зависимости — этот слой кэшируется и не пересобирается
# при изменении исходников. third_party нужен из-за replace в go.mod.
COPY go.mod go.sum ./
COPY third_party ./third_party
RUN go mod download

COPY . .
ARG TARGETARCH
RUN GOARCH=$TARGETARCH go build -ldflags "-s -w" -o /out/meterzone .

# ---------- запуск ----------
FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

# ca-certificates — для SMTP через SSL/STARTTLS.
# tzdata — на случай APP_TZ (в бинарник тоже вшит, но так надёжнее).
RUN apk --no-cache upgrade && apk add --no-cache ca-certificates tzdata poppler-utils

WORKDIR /app
COPY --from=build /out/meterzone /app/meterzone

# Данные: база и резервные копии — в одном томе /data.
ENV HOST=0.0.0.0 \
    PORT=8099 \
    APP_DB=/data/meterzone.db \
    APP_BACKUP_DIR=/data/backups \
    PORT_FIXED=1

VOLUME ["/data"]
EXPOSE 8099

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8099/healthz || exit 1

ENTRYPOINT ["/app/meterzone"]
