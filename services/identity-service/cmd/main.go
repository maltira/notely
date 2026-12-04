package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/maltira/notely/pkg/grpcutil"
	pkgjwt "github.com/maltira/notely/pkg/jwt"
	"github.com/maltira/notely/pkg/kafka"
	"github.com/maltira/notely/pkg/logger"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	"github.com/maltira/notely/services/identity-service/internal/config"
	"github.com/maltira/notely/services/identity-service/internal/crypto"
	"github.com/maltira/notely/services/identity-service/internal/mailer"
	"github.com/maltira/notely/services/identity-service/internal/repository"
	"github.com/maltira/notely/services/identity-service/internal/service"
	grpctransport "github.com/maltira/notely/services/identity-service/internal/transport/grpc"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// dynamicHealthServer проверяет реальную готовность Postgres и Redis при каждом gRPC Health Check.
type dynamicHealthServer struct {
	healthpb.UnimplementedHealthServer
	shuttingDown atomic.Bool
	checkDeps    func(ctx context.Context) error
}

func (h *dynamicHealthServer) Check(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	if h.shuttingDown.Load() {
		return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_NOT_SERVING}, nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := h.checkDeps(checkCtx); err != nil {
		return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_NOT_SERVING}, nil
	}
	return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := runHealthcheck(); err != nil {
			fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "identity-service error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	log := logger.New(cfg.Env, "identity-service")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect postgres: %w", err)
	}
	defer pool.Close()

	pgPingCtx, pgPingCancel := context.WithTimeout(ctx, 5*time.Second)
	err = pool.Ping(pgPingCtx)
	pgPingCancel()
	if err != nil {
		return fmt.Errorf("ping postgres: %w", err)
	}

	redisOpt, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return fmt.Errorf("parse redis url: %w", err)
	}
	redisOpt.DialTimeout = 500 * time.Millisecond
	redisOpt.ReadTimeout = 500 * time.Millisecond
	redisOpt.WriteTimeout = 500 * time.Millisecond
	redisOpt.MaxRetries = 1
	rdb := redis.NewClient(redisOpt)
	defer func() { _ = rdb.Close() }()

	rdsPingCtx, rdsPingCancel := context.WithTimeout(ctx, 5*time.Second)
	err = rdb.Ping(rdsPingCtx).Err()
	rdsPingCancel()
	if err != nil {
		return fmt.Errorf("ping redis: %w", err)
	}

	producer, err := kafka.NewProducer(cfg.KafkaBrokers)
	if err != nil {
		return fmt.Errorf("init kafka producer: %w", err)
	}
	defer producer.Close()

	pingCtx, pingCancel := context.WithTimeout(ctx, 5*time.Second)
	if err := producer.Ping(pingCtx); err != nil {
		pingCancel()
		return fmt.Errorf("ping kafka: %w", err)
	}
	pingCancel()

	jwtMgr, err := pkgjwt.NewManager(cfg.JWTSecret, cfg.AccessTokenDuration)
	if err != nil {
		return fmt.Errorf("init jwt manager: %w", err)
	}

	totpCipher, err := crypto.NewCipher(cfg.TOTPEncryptionKey, cfg.JWTSecret, cfg.Env)
	if err != nil {
		return fmt.Errorf("init totp cipher: %w", err)
	}

	repo := repository.NewPostgresRepo(pool)
	store := repository.NewRedisStore(rdb)
	mailSender := mailer.NewSMTPSender(cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUser, cfg.SMTPPass)

	svc := service.NewIdentityService(repo, store, jwtMgr, totpCipher, mailSender, producer, log, service.Options{
		AccessTTL:       cfg.AccessTokenDuration,
		RefreshTTL:      cfg.RefreshTokenDuration,
		VerificationTTL: cfg.VerificationTTL,
		FrontendURL:     cfg.FrontendURL,
	})

	grpcServer := grpc.NewServer(grpc.UnaryInterceptor(grpcutil.UnaryServerInterceptor(log)))
	identityv1.RegisterIdentityServiceServer(grpcServer, grpctransport.NewServer(svc))
	identityv1.RegisterIdentityInternalServiceServer(grpcServer, grpctransport.NewInternalServer(svc))

	healthSrv := &dynamicHealthServer{
		checkDeps: func(c context.Context) error {
			if err := pool.Ping(c); err != nil {
				return err
			}
			return rdb.Ping(c).Err()
		},
	}
	healthpb.RegisterHealthServer(grpcServer, healthSrv)

	lis, err := net.Listen("tcp", ":"+cfg.Port)
	if err != nil {
		return fmt.Errorf("listen port %s: %w", cfg.Port, err)
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("identity-service started", slog.String("port", cfg.Port))
		errCh <- grpcServer.Serve(lis)
	}()

	select {
	case <-ctx.Done():
		log.Info("shutting down identity-service")
		healthSrv.shuttingDown.Store(true)
		stopped := make(chan struct{})
		go func() {
			grpcServer.GracefulStop()
			close(stopped)
		}()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			grpcServer.Stop()
		}
		return nil
	case err := <-errCh:
		return err
	}
}

func runHealthcheck() error {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8001"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	conn, err := grpc.NewClient("127.0.0.1:"+port, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	resp, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		return err
	}
	if resp.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		return fmt.Errorf("unexpected health status: %s", resp.GetStatus())
	}
	return nil
}
