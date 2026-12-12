package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	pkgconfig "github.com/maltira/notely/pkg/config"
	"github.com/maltira/notely/pkg/grpcutil"
	"github.com/maltira/notely/pkg/health"
	pkgjwt "github.com/maltira/notely/pkg/jwt"
	"github.com/maltira/notely/pkg/logger"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	mediav1 "github.com/maltira/notely/proto/gen/go/media/v1"
	notificationv1 "github.com/maltira/notely/proto/gen/go/notification/v1"
	publicationv1 "github.com/maltira/notely/proto/gen/go/publication/v1"
	subscriptionv1 "github.com/maltira/notely/proto/gen/go/subscription/v1"
	"github.com/maltira/notely/services/api-gateway/internal/cache"
	"github.com/maltira/notely/services/api-gateway/internal/config"
	"github.com/maltira/notely/services/api-gateway/internal/handler"
	"github.com/maltira/notely/services/api-gateway/internal/middleware"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := runHealthcheck(); err != nil {
			fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "api-gateway error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	log := logger.New(cfg.Env, "api-gateway")
	if !strings.EqualFold(cfg.Env, "development") && !strings.EqualFold(cfg.Env, "dev") {
		gin.SetMode(gin.ReleaseMode)
		if strings.TrimSpace(cfg.WSInternalSecret) == "" {
			return errors.New("WS_INTERNAL_SECRET must be set in non-development environment")
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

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
	rdsCache := cache.NewRedisCache(rdb)

	identityConn, err := grpc.NewClient(
		cfg.IdentityAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(grpcutil.UnaryClientInterceptor()),
	)
	if err != nil {
		return fmt.Errorf("init identity grpc client: %w", err)
	}
	defer func() { _ = identityConn.Close() }()

	identityClient := identityv1.NewIdentityServiceClient(identityConn)
	identityInternalClient := identityv1.NewIdentityInternalServiceClient(identityConn)
	identityHealthClient := healthpb.NewHealthClient(identityConn)

	pubConn, err := grpc.NewClient(
		cfg.PublicationAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(grpcutil.UnaryClientInterceptor()),
	)
	if err != nil {
		return fmt.Errorf("init publication grpc client: %w", err)
	}
	defer func() { _ = pubConn.Close() }()
	pubClient := publicationv1.NewPublicationServiceClient(pubConn)
	pubHealthClient := healthpb.NewHealthClient(pubConn)

	subConn, err := grpc.NewClient(
		cfg.SubscriptionAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(grpcutil.UnaryClientInterceptor()),
	)
	if err != nil {
		return fmt.Errorf("init subscription grpc client: %w", err)
	}
	defer func() { _ = subConn.Close() }()
	subClient := subscriptionv1.NewSubscriptionServiceClient(subConn)
	subInternalClient := subscriptionv1.NewSubscriptionInternalServiceClient(subConn)
	subHealthClient := healthpb.NewHealthClient(subConn)

	mediaConn, err := grpc.NewClient(
		cfg.MediaAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(grpcutil.UnaryClientInterceptor()),
		grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(12*1024*1024)),
	)
	if err != nil {
		return fmt.Errorf("init media grpc client: %w", err)
	}
	defer func() { _ = mediaConn.Close() }()
	mediaClient := mediav1.NewMediaServiceClient(mediaConn)
	mediaInternalClient := mediav1.NewMediaInternalServiceClient(mediaConn)
	mediaHealthClient := healthpb.NewHealthClient(mediaConn)

	notifConn, err := grpc.NewClient(
		cfg.NotificationGRPCAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(grpcutil.UnaryClientInterceptor()),
	)
	if err != nil {
		return fmt.Errorf("init notification grpc client: %w", err)
	}
	defer func() { _ = notifConn.Close() }()
	notifClient := notificationv1.NewNotificationServiceClient(notifConn)
	notifHealthClient := healthpb.NewHealthClient(notifConn)

	jwtMgr, err := pkgjwt.NewManager(cfg.JWTSecret, 15*time.Minute)
	if err != nil {
		return fmt.Errorf("init jwt manager: %w", err)
	}

	apiLimit, apiWindow, err := pkgconfig.ParseRateLimit(cfg.RateLimitAPI)
	if err != nil {
		return fmt.Errorf("invalid RATE_LIMIT_API: %w", err)
	}
	writeLimit, writeWindow, err := pkgconfig.ParseRateLimit(cfg.RateLimitWrite)
	if err != nil {
		return fmt.Errorf("invalid RATE_LIMIT_WRITE: %w", err)
	}
	uploadLimit, uploadWindow, err := pkgconfig.ParseRateLimit(cfg.RateLimitUpload)
	if err != nil {
		return fmt.Errorf("invalid RATE_LIMIT_UPLOAD: %w", err)
	}

	router := gin.New()
	proxies := trimList(cfg.TrustedProxies)
	if len(proxies) > 0 {
		if err := router.SetTrustedProxies(proxies); err != nil {
			return fmt.Errorf("set trusted proxies: %w", err)
		}
	} else {
		_ = router.SetTrustedProxies(nil)
	}

	origins := trimList(cfg.CORSAllowedOrigins)
	router.Use(
		middleware.RequestID(),
		middleware.LoggerAndRecovery(log),
		middleware.CORS(origins),
	)

	var shuttingDown atomic.Bool
	checker := health.NewChecker(2 * time.Second)
	checker.Add("shutdown", func(context.Context) error {
		if shuttingDown.Load() {
			return errors.New("shutting down")
		}
		return nil
	})
	checker.Add("redis", rdsCache.Ping)
	checker.Add("identity-service", grpcHealthCheck(identityHealthClient))
	checker.Add("publication-service", grpcHealthCheck(pubHealthClient))
	checker.Add("subscription-service", grpcHealthCheck(subHealthClient))
	checker.Add("media-service", grpcHealthCheck(mediaHealthClient))
	checker.Add("notification-service", grpcHealthCheck(notifHealthClient))
	router.GET("/healthz", gin.WrapF(checker.HealthzHandler()))
	router.GET("/readyz", gin.WrapF(checker.ReadyzHandler()))
	if strings.EqualFold(cfg.Env, "development") || strings.EqualFold(cfg.Env, "dev") {
		handler.RegisterSwaggerRoutes(router)
	}

	authH := handler.NewAuthHandler(identityClient, cfg.GRPCTimeout, cfg.Env)
	settingsH := handler.NewSettingsHandler(identityClient, mediaInternalClient, notifClient, cfg.GRPCTimeout, cfg.Env, log)
	usersH := handler.NewUsersHandler(identityClient, subClient, cfg.GRPCTimeout, log)
	pubsH := handler.NewPublicationsHandler(pubClient, subInternalClient, identityInternalClient, mediaInternalClient, cfg.GRPCTimeout, log)
	subsH := handler.NewSubscriptionsHandler(subClient, identityInternalClient, cfg.GRPCTimeout, log)
	mediaH := handler.NewMediaHandler(mediaClient, cfg.GRPCTimeout)
	notifH, err := handler.NewNotificationsHandler(notifClient, identityInternalClient, rdsCache, rdsCache, cfg.NotificationWSURL, cfg.WSInternalSecret, cfg.GRPCTimeout, log)
	if err != nil {
		return fmt.Errorf("init notifications handler: %w", err)
	}

	optAuthMW := middleware.OptionalAuth(jwtMgr)
	optActiveMW := middleware.OptionalActiveUser(rdsCache, identityInternalClient, cfg.GRPCTimeout, log)
	authMW := middleware.AuthRequired(jwtMgr)
	activeMW := middleware.RequireActiveUser(rdsCache, identityInternalClient, cfg.GRPCTimeout, log)
	originMW := middleware.CheckOrigin(origins)
	apiRateMW := middleware.UserRateLimit(rdsCache, "api", apiLimit, apiWindow, log)
	writeRateMW := middleware.UserRateLimit(rdsCache, "write", writeLimit, writeWindow, log)
	uploadRateMW := middleware.UserRateLimit(rdsCache, "upload", uploadLimit, uploadWindow, log)

	// OptionalAuth стоит до apiRateMW, чтобы авторизованные пользователи получали персональный bucket по user_id
	v1 := router.Group("/api/v1", optAuthMW, apiRateMW)
	{
		auth := v1.Group("/auth")
		{
			auth.POST("/register", authH.Register)
			auth.POST("/login", authH.Login)
			auth.POST("/verify-2fa", authH.VerifyTwoFactor)
			auth.POST("/refresh", originMW, authH.Refresh)
			auth.POST("/password-reset/request", authH.RequestPasswordReset)
			auth.POST("/password-reset/confirm", authH.ConfirmPasswordReset)

			auth.POST("/logout", authMW, authH.Logout)
			auth.GET("/status", authMW, activeMW, authH.Status)
		}

		settings := v1.Group("/settings", authMW, activeMW)
		{
			settings.GET("", settingsH.GetAll)
			settings.PATCH("/profile", writeRateMW, settingsH.UpdateProfile)
			settings.PATCH("/email", writeRateMW, settingsH.ChangeEmail)
			settings.PATCH("/password", writeRateMW, settingsH.ChangePassword)
			settings.PATCH("/notifications", writeRateMW, notifH.UpdatePreferences)
			settings.POST("/2fa/totp/setup", writeRateMW, settingsH.SetupTOTP)
			settings.POST("/2fa/enable", writeRateMW, settingsH.EnableTwoFactor)
			settings.POST("/2fa/disable", writeRateMW, settingsH.DisableTwoFactor)
			settings.GET("/sessions", settingsH.ListSessions)
			settings.DELETE("/sessions", writeRateMW, settingsH.RevokeAllSessions)
			settings.DELETE("/sessions/others", writeRateMW, settingsH.RevokeOtherSessions)
			settings.DELETE("/sessions/:id", writeRateMW, settingsH.RevokeSession)
			settings.DELETE("/account", writeRateMW, settingsH.DeleteAccount)
		}

		v1.GET("/authors", usersH.ListAuthors)
		v1.GET("/authors/:id", usersH.GetAuthorByID)
		v1.GET("/authors/:id/publications", pubsH.ListAuthorPublications)

		v1.GET("/categories", pubsH.ListCategories)

		pubs := v1.Group("/publications")
		{
			pubs.GET("", pubsH.ListPublications)
			pubs.GET("/following", authMW, activeMW, pubsH.GetFollowingFeed)
			pubs.GET("/my", authMW, activeMW, pubsH.ListMyPublications)
			pubs.GET("/drafts", authMW, activeMW, pubsH.ListMyDrafts)
			pubs.GET("/favorites", authMW, activeMW, pubsH.ListFavorites)
			pubs.GET("/:id", optActiveMW, pubsH.GetPublication)

			pubs.POST("", authMW, activeMW, writeRateMW, pubsH.CreatePublication)
			pubs.PATCH("/:id", authMW, activeMW, writeRateMW, pubsH.UpdatePublication)
			pubs.DELETE("/:id", authMW, activeMW, writeRateMW, pubsH.DeletePublication)
			pubs.POST("/:id/favorite", authMW, activeMW, writeRateMW, pubsH.AddFavorite)
			pubs.DELETE("/:id/favorite", authMW, activeMW, writeRateMW, pubsH.RemoveFavorite)
		}

		subs := v1.Group("/subscriptions", authMW, activeMW)
		{
			subs.GET("", subsH.ListMySubscriptions)
			subs.POST("/:target_id", writeRateMW, subsH.Subscribe)
			subs.DELETE("/:target_id", writeRateMW, subsH.Unsubscribe)
		}
		v1.GET("/subscribers", authMW, activeMW, subsH.ListMySubscribers)
		v1.POST("/media/upload", authMW, activeMW, uploadRateMW, mediaH.Upload)
		v1.POST("/ws/ticket", authMW, activeMW, writeRateMW, notifH.IssueWSTicket)

		notifs := v1.Group("/notifications", authMW, activeMW)
		{
			notifs.GET("", notifH.ListNotifications)
			notifs.GET("/unread-count", notifH.GetUnreadCount)
			notifs.PATCH("/:id/read", writeRateMW, notifH.MarkAsRead)
			notifs.POST("/read-all", writeRateMW, notifH.MarkAllAsRead)
		}

		admin := v1.Group("/admin", authMW, activeMW, middleware.AdminOnly())
		{
			admin.GET("/users", usersH.AdminListUsers)
			admin.POST("/users", writeRateMW, usersH.AdminCreateUser)
			admin.PUT("/users/:id", writeRateMW, usersH.AdminUpdateUser)
			admin.PATCH("/users/:id/block", writeRateMW, usersH.AdminSetUserBlock)
			admin.DELETE("/users/:id", writeRateMW, usersH.AdminDeleteUser)
		}
	}

	router.GET("/ws", originMW, notifH.ProxyWS)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("api-gateway started", slog.String("port", cfg.Port))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		log.Info("shutting down api-gateway")
		shuttingDown.Store(true)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

func grpcHealthCheck(client healthpb.HealthClient) func(context.Context) error {
	return func(c context.Context) error {
		resp, err := client.Check(c, &healthpb.HealthCheckRequest{})
		if err != nil {
			return err
		}
		if resp.GetStatus() != healthpb.HealthCheckResponse_SERVING {
			return fmt.Errorf("status=%s", resp.GetStatus())
		}
		return nil
	}
}

func trimList(items []string) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		if s := strings.TrimSpace(it); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func runHealthcheck() error {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8000"
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/readyz")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}
	return nil
}
