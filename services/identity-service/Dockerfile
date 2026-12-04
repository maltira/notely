FROM golang:1.26-alpine AS builder

ARG GOPROXY=https://proxy.golang.org,direct
ARG GOSUMDB=sum.golang.org
ENV GOPROXY=${GOPROXY} GOSUMDB=${GOSUMDB}

WORKDIR /src

COPY pkg/go.mod pkg/go.sum ./pkg/
COPY proto/go.mod proto/go.sum ./proto/
COPY services/identity-service/go.mod services/identity-service/go.sum ./services/identity-service/

# изолированный go.work только с нужными модулями, чтобы изменения в других сервисах не ломали кэш слоёв
RUN go work init ./pkg ./proto ./services/identity-service

COPY pkg ./pkg
COPY proto ./proto
COPY services/identity-service ./services/identity-service

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    cd services/identity-service && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/identity ./cmd/main.go

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/identity ./identity

USER nobody:nobody
ENTRYPOINT ["./identity"]
