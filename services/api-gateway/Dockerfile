FROM golang:1.26-alpine AS builder

ARG GOPROXY=https://proxy.golang.org,direct
ARG GOSUMDB=sum.golang.org
ENV GOPROXY=${GOPROXY} GOSUMDB=${GOSUMDB}

WORKDIR /src

COPY pkg/go.mod pkg/go.sum ./pkg/
COPY proto/go.mod proto/go.sum ./proto/
COPY services/api-gateway/go.mod services/api-gateway/go.sum ./services/api-gateway/

# изолированный go.work только с нужными модулями, чтобы изменения в других сервисах не ломали кэш слоёв
RUN go work init ./pkg ./proto ./services/api-gateway

COPY pkg ./pkg
COPY proto ./proto
COPY services/api-gateway ./services/api-gateway

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    cd services/api-gateway && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/gateway ./cmd/main.go

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/gateway ./gateway

USER nobody:nobody
ENTRYPOINT ["./gateway"]
