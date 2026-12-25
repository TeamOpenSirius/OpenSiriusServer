package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/handler"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/realtime"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/config"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/db"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/masterdata"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// Deps exposes core runtime dependencies to route mounters and downstream extensions.
type Deps struct {
	Config     config.Config
	Logger     *zap.Logger
	DB         *gorm.DB
	MasterData *masterdata.Store
	Services   *service.Container
}

// RouteMounter registers additional HTTP routes on the shared Gin engine.
type RouteMounter func(r *gin.Engine, deps *Deps)

// Worker represents a background goroutine managed by App.Run.
type Worker func(ctx context.Context, deps *Deps) error

// App is the composable OpenSiriusServer runtime (HTTP + MagicGonion Realtime).
// Downstream deployments can attach custom middleware, routes, hub filters, and workers
// without forking core game logic.
type App struct {
	deps *Deps

	httpMiddlewares []gin.HandlerFunc
	routeMounters   []RouteMounter
	hubFilters      []magicgonion.StreamingHubFilter
	hubs            []*magicgonion.HubBuilder
	workers         []Worker
}

// NewApp initializes the core OpenSiriusServer App from cfg.
func NewApp(cfg config.Config) (*App, error) {
	logger, err := core.NewLogger(cfg.Log)
	if err != nil {
		return nil, fmt.Errorf("init logger: %w", err)
	}

	var gdb *gorm.DB
	if cfg.Database.DSN != "" {
		logLevel := gormlogger.Warn
		if cfg.Server.Mode == "debug" {
			logLevel = gormlogger.Info
		}
		gdb, err = db.Open(cfg.Database.DSN, logLevel)
		if err != nil {
			return nil, err
		}
	}

	mdStore := masterdata.NewStore()
	if cfg.MasterData.FilePath != "" {
		if _, err := mdStore.LoadFile(cfg.MasterData.FilePath); err != nil {
			return nil, fmt.Errorf("load masterdata %q: %w", cfg.MasterData.FilePath, err)
		}
	}

	app := &App{
		deps: &Deps{
			Config:     cfg,
			Logger:     logger,
			DB:         gdb,
			MasterData: mdStore,
			Services:   service.NewContainer(cfg, logger, gdb, mdStore),
		},
	}
	realtime.RegisterAllHubs(app.deps.Services, func(hub *magicgonion.HubBuilder) {
		app.RegisterHub(hub)
	})
	return app, nil
}

// Deps returns the core dependencies for downstream inspection or wiring.
func (a *App) Deps() *Deps { return a.deps }

// UseHTTPMiddleware appends Gin middleware executed before all HTTP routes.
func (a *App) UseHTTPMiddleware(mw ...gin.HandlerFunc) *App {
	a.httpMiddlewares = append(a.httpMiddlewares, mw...)
	return a
}

// MountHTTPRoutes registers a callback that mounts additional HTTP routes (e.g. proprietary admin/internal APIs).
func (a *App) MountHTTPRoutes(fn RouteMounter) *App {
	a.routeMounters = append(a.routeMounters, fn)
	return a
}

// UseHubFilters appends global MagicGonion StreamingHub filters (e.g. request gates, revocation checks).
func (a *App) UseHubFilters(filters ...magicgonion.StreamingHubFilter) *App {
	a.hubFilters = append(a.hubFilters, filters...)
	return a
}

// RegisterHub registers a MagicGonion StreamingHub on the realtime gRPC server.
func (a *App) RegisterHub(hub *magicgonion.HubBuilder) *App {
	a.hubs = append(a.hubs, hub)
	return a
}

// RegisterWorker registers a background worker started alongside the servers.
func (a *App) RegisterWorker(w Worker) *App {
	a.workers = append(a.workers, w)
	return a
}

// BuildRouter builds the Gin HTTP engine with core routes and all mounted extensions.
func (a *App) BuildRouter() *gin.Engine {
	if a.deps.Config.Server.Mode == "release" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.Use(gin.Recovery())
	for _, mw := range a.httpMiddlewares {
		r.Use(mw)
	}

	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	handler.RegisterAllRoutes(r, a.deps.Services)

	for _, mount := range a.routeMounters {
		mount(r, a.deps)
	}
	return r
}

// BuildRealtimeServer builds the MagicGonion gRPC server with recovery and all filters/hubs.
func (a *App) BuildRealtimeServer() *magicgonion.Server {
	filters := append([]magicgonion.StreamingHubFilter{
		magicgonion.RecoveryHubFilter(func(ctx *magicgonion.HubContext, r any, stack []byte) {
			a.deps.Logger.Error("streaming hub panic",
				zap.String("method", ctx.MethodName),
				zap.Any("panic", r),
				zap.ByteString("stack", stack))
		}),
	}, a.hubFilters...)

	srv := magicgonion.NewServer(magicgonion.WithGlobalHubFilters(filters...))
	for _, hub := range a.hubs {
		srv.RegisterHub(hub)
	}
	return srv
}

// Run starts the HTTP server, optional MagicGonion gRPC server, and background workers,
// blocking until ctx is cancelled or a server returns a fatal error.
func (a *App) Run(ctx context.Context) error {
	defer func() { _ = a.deps.Logger.Sync() }()

	router := a.BuildRouter()
	httpSrv := &http.Server{
		Addr:    a.deps.Config.Server.HTTPAddr,
		Handler: router,
	}

	errCh := make(chan error, 2+len(a.workers))

	go func() {
		a.deps.Logger.Info("HTTP server listening", zap.String("addr", httpSrv.Addr))
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("http server: %w", err)
		}
	}()

	var rtSrv *magicgonion.Server
	if a.deps.Config.Server.GRPCAddr != "" && len(a.hubs) > 0 {
		lis, err := net.Listen("tcp", a.deps.Config.Server.GRPCAddr)
		if err != nil {
			return fmt.Errorf("listen grpc %q: %w", a.deps.Config.Server.GRPCAddr, err)
		}
		rtSrv = a.BuildRealtimeServer()
		go func() {
			a.deps.Logger.Info("Realtime MagicGonion server listening", zap.String("addr", a.deps.Config.Server.GRPCAddr))
			if err := rtSrv.Serve(lis); err != nil {
				errCh <- fmt.Errorf("realtime server: %w", err)
			}
		}()
	}

	workerCtx, cancelWorkers := context.WithCancel(ctx)
	defer cancelWorkers()
	for _, w := range a.workers {
		worker := w
		go func() {
			if err := worker(workerCtx, a.deps); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
			}
		}()
	}

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errCh:
	}

	cancelWorkers()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	if rtSrv != nil {
		rtSrv.GracefulStop()
	}
	return runErr
}
