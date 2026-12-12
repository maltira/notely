FROM golang:1.26-alpine AS builder

ARG GOPROXY=https://proxy.golang.org,direct
ARG GOSUMDB=sum.golang.org
ENV GOPROXY=${GOPROXY} GOSUMDB=${GOSUMDB}

WORKDIR /src

COPY pkg/go.mod pkg/go.sum ./pkg/
COPY proto/go.mod proto/go.sum ./proto/
COPY services/notification-service/go.mod services/notification-service/go.sum ./services/notification-service/

# изолированный go.work только с нужными модулями, чтобы изменения в других сервисах не ломали кэш слоёв
RUN go work init ./pkg ./proto ./services/notification-service

COPY pkg ./pkg
COPY proto ./proto
COPY services/notification-service ./services/notification-service

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    cd services/notification-service && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/notification ./cmd/main.go

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/notification ./notification

USER nobody:nobody
ENTRYPOINT ["./notification"]
