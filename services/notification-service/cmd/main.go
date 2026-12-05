package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/maltira/notely/pkg/grpcutil"
	pkgkafka "github.com/maltira/notely/pkg/kafka"
	"github.com/maltira/notely/pkg/logger"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	notificationv1 "github.com/maltira/notely/proto/gen/go/notification/v1"
	subscriptionv1 "github.com/maltira/notely/proto/gen/go/subscription/v1"
	"github.com/maltira/notely/services/notification-service/internal/config"
	"github.com/maltira/notely/services/notification-service/internal/repository"
	"github.com/maltira/notely/services/notification-service/internal/service"
	grpctransport "github.com/maltira/notely/services/notification-service/internal/transport/grpc"
	kafkatransport "github.com/maltira/notely/services/notification-service/internal/transport/kafka"
	"github.com/maltira/notely/services/notification-service/internal/ws"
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
		fmt.Fprintf(os.Stderr, "notification-service error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if !strings.EqualFold(cfg.Env, "development") && !strings.EqualFold(cfg.Env, "dev") && strings.TrimSpace(cfg.WSInternalSecret) == "" {
		return errors.New("WS_INTERNAL_SECRET must be set in non-development environment")
	}

	log := logger.New(cfg.Env, "notification-service")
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

	subConn, err := grpc.NewClient(
		cfg.SubscriptionAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(grpcutil.UnaryClientInterceptor()),
	)
	if err != nil {
		return fmt.Errorf("init subscription grpc client: %w", err)
	}
	defer func() { _ = subConn.Close() }()
	subInternalClient := subscriptionv1.NewSubscriptionInternalServiceClient(subConn)

	idConn, err := grpc.NewClient(
		cfg.IdentityAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(grpcutil.UnaryClientInterceptor()),
	)
	if err != nil {
		return fmt.Errorf("init identity grpc client: %w", err)
	}
	defer func() { _ = idConn.Close() }()
	idInternalClient := identityv1.NewIdentityInternalServiceClient(idConn)

	consumer, err := pkgkafka.NewConsumer(
		cfg.KafkaBrokers,
		cfg.KafkaConsumerGroup,
		[]string{
			pkgkafka.TopicSubscriptionCreated,
			pkgkafka.TopicPublicationPublished,
			pkgkafka.TopicPublicationFavorited,
			pkgkafka.TopicPublicationDeleted,
			pkgkafka.TopicUserDeleted,
		},
		log,
	)
	if err != nil {
		return fmt.Errorf("init kafka consumer: %w", err)
	}
	defer consumer.Close()

	repo := repository.NewPostgresRepo(pool)
	hub := ws.NewHub(log)
	svc := service.NewNotificationService(repo, subInternalClient, idInternalClient, hub, cfg.GRPCTimeout, log)

	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		if err := consumer.Run(ctx, kafkatransport.NewEventsHandler(svc, log)); err != nil {
			log.Error("kafka consumer stopped with error", slog.String("error", err.Error()))
		}
	}()

	grpcServer := grpc.NewServer(grpc.UnaryInterceptor(grpcutil.UnaryServerInterceptor(log)))
	notificationv1.RegisterNotificationServiceServer(grpcServer, grpctransport.NewServer(svc))

	healthSrv := &dynamicHealthServer{checkDeps: pool.Ping}
	healthpb.RegisterHealthServer(grpcServer, healthSrv)

	grpcLis, err := net.Listen("tcp", ":"+cfg.GRPCPort)
	if err != nil {
		cancel()
		<-consumerDone
		return fmt.Errorf("listen grpc port %s: %w", cfg.GRPCPort, err)
	}

	wsLis, err := net.Listen("tcp", ":"+cfg.WSPort)
	if err != nil {
		_ = grpcLis.Close()
		cancel()
		<-consumerDone
		return fmt.Errorf("listen ws port %s: %w", cfg.WSPort, err)
	}

	wsMux := http.NewServeMux()
	wsMux.HandleFunc("/ws", hub.ServeWS(svc, cfg.WSInternalSecret))
	wsSrv := &http.Server{
		Handler:           wsMux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 2)
	go func() {
		log.Info("notification-service gRPC started", slog.String("port", cfg.GRPCPort))
		errCh <- grpcServer.Serve(grpcLis)
	}()
	go func() {
		log.Info("notification-service WS started", slog.String("port", cfg.WSPort))
		if err := wsSrv.Serve(wsLis); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		log.Info("shutting down notification-service")
	case serveErr = <-errCh:
		cancel()
	}

	healthSrv.shuttingDown.Store(true)
	hub.Shutdown(5 * time.Second)

	wsCtx, wsCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = wsSrv.Shutdown(wsCtx)
	wsCancel()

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

	select {
	case <-consumerDone:
	case <-time.After(10 * time.Second):
		log.Warn("timed out waiting for kafka consumer shutdown")
	}
	return serveErr
}

func runHealthcheck() error {
	port := os.Getenv("GRPC_PORT")
	if port == "" {
		port = "8004"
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
