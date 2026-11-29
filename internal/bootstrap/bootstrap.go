package bootstrap

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/gin-gonic/gin"

	"mtgnissa/internal/appdata"
	"mtgnissa/internal/carddata"
	"mtgnissa/internal/cardimage"
	"mtgnissa/internal/cards"
	"mtgnissa/internal/collection"
	"mtgnissa/internal/config"
	"mtgnissa/internal/database"
	"mtgnissa/internal/decks"
	"mtgnissa/internal/health"
	"mtgnissa/internal/httpapi"
	"mtgnissa/internal/idempotency"
	"mtgnissa/internal/initialization"
	"mtgnissa/internal/operationlogs"
	"mtgnissa/internal/search"
	"mtgnissa/internal/sets"
	"mtgnissa/internal/store"
	"mtgnissa/internal/tokens"
	"mtgnissa/internal/ui"
	"mtgnissa/internal/wishlist"
)

// Application contains the initialized server dependencies and runtime configuration.
type Application struct {
	Router    *gin.Engine
	Databases *database.Databases
	CardData  *carddata.Manager
	Config    config.Config
	Logger    *slog.Logger
}

// Build initializes the application using defaults, CONFIG_FILE, and environment overrides.
func Build(ctx context.Context) (*Application, error) {
	return BuildWithConfig(ctx, "")
}

// BuildWithConfig loads configuration, prepares databases, and assembles the HTTP application.
// An empty configPath falls back to CONFIG_FILE.
func BuildWithConfig(ctx context.Context, configPath string) (*Application, error) {
	var cfg config.Config
	var err error
	if configPath == "" {
		cfg, err = config.Load()
	} else {
		cfg, err = config.LoadFile(configPath)
	}
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	level := slog.LevelInfo
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	dbs, err := database.Open(ctx, cfg.CardDB, cfg.AppDB)
	if err != nil {
		return nil, err
	}
	if err := appdata.Migrate(ctx, dbs.App.DB); err != nil {
		dbs.Close()
		return nil, err
	}
	imageBuilder := cardimage.New(cfg.CardImages)
	cardStore := store.NewCardStore(dbs.Card, imageBuilder)
	if err := initialization.Run(ctx, log,
		initialization.PrintingRefs(store.NewPrintingRefStore(dbs.App, cardStore), cfg.LogDir, log),
	); err != nil {
		dbs.Close()
		return nil, err
	}
	manager := carddata.NewManager(ctx, dbs.Card.DB, cfg.CardDB.Name, cfg.CardDataDir, log)
	setService := sets.NewService(store.NewSetStore(dbs.Card), cfg.CursorPageSize)
	appTransactions := store.NewAppTransactions(dbs.App)
	intents := idempotency.New(4096)
	location, err := time.LoadLocation(cfg.TimeZone)
	if err != nil {
		dbs.Close()
		return nil, fmt.Errorf("load application timezone: %w", err)
	}
	router := httpapi.New(httpapi.Dependencies{
		Logger:      log,
		UI:          ui.Handler(),
		Health:      health.Handler{Card: dbs.Card.DB, App: dbs.App.DB},
		Loader:      manager,
		LoadEnabled: cfg.LoadEnabled,
		App: httpapi.AppConfig{
			DisplayName: cfg.DisplayName,
			TimeZone:    cfg.TimeZone,
		},
		Sets:          setService,
		Tokens:        tokens.NewService(store.NewTokenStore(dbs.Card), imageBuilder),
		Cards:         cards.NewService(cardStore, appTransactions, intents),
		Decks:         decks.NewService(cardStore, appTransactions, intents, cfg.CursorPageSize),
		Search:        search.NewService(cardStore, cfg.CursorPageSize),
		OperationLogs: operationlogs.NewService(store.NewOperationLogStore(dbs.App), location),
		Collection:    collection.NewService(store.NewCollectionStore(dbs.App, cardStore), cfg.CursorPageSize),
		Wishlist:      wishlist.NewService(store.NewWishlistStore(dbs.App, cardStore), cfg.CursorPageSize),
	})
	return &Application{Router: router, Databases: dbs, CardData: manager, Config: cfg, Logger: log}, nil
}
