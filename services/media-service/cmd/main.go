package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/maltira/notely/pkg/grpcutil"
	pkgkafka "github.com/maltira/notely/pkg/kafka"
	"github.com/maltira/notely/pkg/logger"
	mediav1 "github.com/maltira/notely/proto/gen/go/media/v1"
	"github.com/maltira/notely/services/media-service/internal/config"
	"github.com/maltira/notely/services/media-service/internal/repository"
	"github.com/maltira/notely/services/media-service/internal/service"
	"github.com/maltira/notely/services/media-service/internal/storage"
	grpctransport "github.com/maltira/notely/services/media-service/internal/transport/grpc"
	kafkatransport "github.com/maltira/notely/services/media-service/internal/transport/kafka"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const maxGRPCRecvBytes = 12 * 1024 * 1024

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
		fmt.Fprintf(os.Stderr, "media-service error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	log := logger.New(cfg.Env, "media-service")
	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(sigCtx)
	defer cancel()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect postgres: %w", err)
	}
	defer pool.Close()

	pgCtx, pgCancel := context.WithTimeout(ctx, 5*time.Second)
	err = pool.Ping(pgCtx)
	pgCancel()
	if err != nil {
		return fmt.Errorf("ping postgres: %w", err)
	}

	minioStore, err := storage.NewMinioStorage(cfg.MinioEndpoint, cfg.MinioAccessKey, cfg.MinioSecretKey, cfg.MinioUseSSL)
	if err != nil {
		return fmt.Errorf("init minio: %w", err)
	}
	mCtx, mCancel := context.WithTimeout(ctx, 5*time.Second)
	err = minioStore.Ping(mCtx, cfg.MinioAvatarsBucket, cfg.MinioPubsBucket)
	mCancel()
	if err != nil {
		return fmt.Errorf("ping minio: %w", err)
	}

	consumer, err := pkgkafka.NewConsumer(
		cfg.KafkaBrokers,
		cfg.KafkaConsumerGroup,
		[]string{pkgkafka.TopicUserDeleted, pkgkafka.TopicPublicationDeleted},
		log,
	)
	if err != nil {
		return fmt.Errorf("init kafka consumer: %w", err)
	}
	defer consumer.Close()

	repo := repository.NewPostgresRepo(pool)
	svc := service.NewMediaService(repo, minioStore, cfg.MinioAvatarsBucket, cfg.MinioPubsBucket, cfg.PublicMediaPrefix, log)

	var bgWG sync.WaitGroup
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		if err := consumer.Run(ctx, kafkatransport.NewEventsHandler(svc, log)); err != nil {
			log.Error("kafka consumer stopped with error", slog.String("error", err.Error()))
		}
	}()

	if cfg.CleanupInterval > 0 && cfg.PendingTTL > 0 {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			ticker := time.NewTicker(cfg.CleanupInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					cleanCtx, cleanCancel := context.WithTimeout(ctx, 2*time.Minute)
					removed, err := svc.CleanupExpiredPending(cleanCtx, cfg.PendingTTL)
					cleanCancel()
					if err != nil && ctx.Err() == nil {
						log.Warn("pending media cleanup failed", slog.String("error", err.Error()))
					} else if removed > 0 {
						log.Info("cleaned up expired pending media", slog.Int("removed", removed))
					}
				}
			}
		}()
	}

	grpcServer := grpc.NewServer(
		grpc.MaxRecvMsgSize(maxGRPCRecvBytes),
		grpc.UnaryInterceptor(grpcutil.UnaryServerInterceptor(log)),
	)
	mediav1.RegisterMediaServiceServer(grpcServer, grpctransport.NewServer(svc))
	mediav1.RegisterMediaInternalServiceServer(grpcServer, grpctransport.NewInternalServer(svc))

	healthSrv := &dynamicHealthServer{
		checkDeps: func(hCtx context.Context) error {
			if err := pool.Ping(hCtx); err != nil {
				return err
			}
			return minioStore.Ping(hCtx, cfg.MinioAvatarsBucket, cfg.MinioPubsBucket)
		},
	}
	healthpb.RegisterHealthServer(grpcServer, healthSrv)

	lis, err := net.Listen("tcp", ":"+cfg.Port)
	if err != nil {
		cancel()
		bgWG.Wait()
		return fmt.Errorf("listen port %s: %w", cfg.Port, err)
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("media-service started", slog.String("port", cfg.Port))
		errCh <- grpcServer.Serve(lis)
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		log.Info("shutting down media-service")
	case serveErr = <-errCh:
		cancel()
	}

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

	// дожидаемся завершения consumer и фонового сборщика перед закрытием consumer/pool в defer
	bgDone := make(chan struct{})
	go func() {
		bgWG.Wait()
		close(bgDone)
	}()
	select {
	case <-bgDone:
	case <-time.After(10 * time.Second):
		log.Warn("timed out waiting for background workers shutdown")
	}
	return serveErr
}

func runHealthcheck() error {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8005"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	conn, err := grpc.NewClient("127.0.0.1:"+port, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()

	resp, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		return err
	}
	if resp.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		return fmt.Errorf("status is %s", resp.GetStatus())
	}
	return nil
}
