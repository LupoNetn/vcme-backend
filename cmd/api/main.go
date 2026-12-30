package main

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luponetn/vcme/internal/auth"
	call "github.com/luponetn/vcme/internal/calls"
	"github.com/luponetn/vcme/internal/config"
	"github.com/luponetn/vcme/internal/db"
	"github.com/luponetn/vcme/internal/turn"
	"github.com/luponetn/vcme/internal/ws"
)

type app struct {
	config *config.Config
	db     *pgxpool.Pool
}

// create db connection
func ConnectDb(cfg *config.Config) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		log.Println("an error occurred here")
		return nil, err
	}

	config.MaxConns = 10
	config.MinConns = 2
	config.MaxConnIdleTime = time.Hour

	ctx, cancel := context.WithTimeout(context.Background(), time.Second*10)
	defer cancel()

	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		log.Println("could not create db connection")
		return nil, err
	}

	if err := db.Ping(ctx); err != nil {
		log.Println("Unable to ping db")
		return nil, err
	}

	return db, nil
}

func main() {
	//configure app
	cfg, err := config.LoadConfig()
	if err != nil {
		log.Fatal("error configuring app")
	}

	//connect with the db
	dbConn, err := ConnectDb(cfg)
	if err != nil {
		log.Fatal("error starting up the db", err)
	}

	app := app{
		config: cfg,
		db:     dbConn,
	}

	queries := db.New(app.db)

	//setting up the services
	authsvc := auth.NewSvc(queries, app.config)
	authHandler := auth.NewHandler(authsvc, app.config)

	callsvc := call.NewSvc(queries)
	callHandler := call.NewHandler(callsvc)

	router := NewRouter(app.config)

	//websocket manager
	m := ws.NewManager(router, queries, app.config)
	ws.RegisterWSRoutes(router, m, app.config)

	//registering the routes
	auth.RegisterAuthRoutes(router, authHandler)
	call.RegisterCallRoutes(router, callHandler, cfg)
	turn.RegisterTurnRoutes(router, turn.NewHandler(cfg), cfg)

	server := &http.Server{
		Addr:         ":" + app.config.Port,
		Handler:      router,
		WriteTimeout: time.Second * 30,
		ReadTimeout:  time.Second * 30,
		IdleTimeout:  time.Second * 30,
	}

	log.Printf("starting up server on port: %s", app.config.Port)

	log.Fatal(server.ListenAndServe())
}
