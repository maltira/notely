FROM golang:1.26-alpine AS builder

ARG GOPROXY=https://proxy.golang.org,direct
ARG GOSUMDB=sum.golang.org
ENV GOPROXY=${GOPROXY} GOSUMDB=${GOSUMDB}

RUN apk add --no-cache gcc musl-dev

WORKDIR /src

COPY pkg/go.mod pkg/go.sum ./pkg/
COPY proto/go.mod proto/go.sum ./proto/
COPY services/media-service/go.mod services/media-service/go.sum ./services/media-service/

# изолированный go.work только с нужными модулями, чтобы изменения в других сервисах не ломали кэш слоёв
RUN go work init ./pkg ./proto ./services/media-service

COPY pkg ./pkg
COPY proto ./proto
COPY services/media-service ./services/media-service

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    cd services/media-service && CGO_ENABLED=1 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/media ./cmd/main.go

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/media ./media

USER nobody:nobody
ENTRYPOINT ["./media"]
