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
	pkgkafka "github.com/maltira/notely/pkg/kafka"
	"github.com/maltira/notely/pkg/logger"
	subscriptionv1 "github.com/maltira/notely/proto/gen/go/subscription/v1"
	"github.com/maltira/notely/services/subscription-service/internal/config"
	"github.com/maltira/notely/services/subscription-service/internal/repository"
	"github.com/maltira/notely/services/subscription-service/internal/service"
	grpctransport "github.com/maltira/notely/services/subscription-service/internal/transport/grpc"
	kafkatransport "github.com/maltira/notely/services/subscription-service/internal/transport/kafka"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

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
		fmt.Fprintf(os.Stderr, "subscription-service error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	log := logger.New(cfg.Env, "subscription-service")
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

	producer, err := pkgkafka.NewProducer(cfg.KafkaBrokers)
	if err != nil {
		return fmt.Errorf("init kafka producer: %w", err)
	}
	defer producer.Close()

	kCtx, kCancel := context.WithTimeout(ctx, 5*time.Second)
	err = producer.Ping(kCtx)
	kCancel()
	if err != nil {
		return fmt.Errorf("ping kafka: %w", err)
	}

	consumer, err := pkgkafka.NewConsumer(cfg.KafkaBrokers, cfg.KafkaConsumerGroup, []string{pkgkafka.TopicUserDeleted}, log)
	if err != nil {
		return fmt.Errorf("init kafka consumer: %w", err)
	}
	defer consumer.Close()

	repo := repository.NewPostgresRepo(pool)
	svc := service.NewSubscriptionService(repo, producer, log)

	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		if err := consumer.Run(ctx, kafkatransport.NewUserDeletedHandler(svc, log)); err != nil {
			log.Error("kafka consumer stopped with error", slog.String("error", err.Error()))
		}
	}()

	grpcServer := grpc.NewServer(grpc.UnaryInterceptor(grpcutil.UnaryServerInterceptor(log)))
	subscriptionv1.RegisterSubscriptionServiceServer(grpcServer, grpctransport.NewServer(svc))
	subscriptionv1.RegisterSubscriptionInternalServiceServer(grpcServer, grpctransport.NewInternalServer(svc))

	healthSrv := &dynamicHealthServer{checkDeps: pool.Ping}
	healthpb.RegisterHealthServer(grpcServer, healthSrv)

	lis, err := net.Listen("tcp", ":"+cfg.Port)
	if err != nil {
		cancel()
		<-consumerDone
		return fmt.Errorf("listen port %s: %w", cfg.Port, err)
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("subscription-service started", slog.String("port", cfg.Port))
		errCh <- grpcServer.Serve(lis)
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		log.Info("shutting down subscription-service")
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

	// дожидаемся остановки consumer-горутины перед закрытием consumer/producer/pool в defer
	select {
	case <-consumerDone:
	case <-time.After(5 * time.Second):
		log.Warn("timed out waiting for kafka consumer shutdown")
	}
	return serveErr
}

func runHealthcheck() error {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8003"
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
