// Command catalog-api is the trusted catalog-api-v1 reference application.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/duc256/infraforge/internal/reference"
	"github.com/duc256/infraforge/internal/reference/catalog"
)

func main() { reference.Main(serve) }

func serve(ctx context.Context) error {
	poolSize, err := positiveEnv("DB_POOL_SIZE")
	if err != nil {
		return err
	}
	productCount, err := positiveEnv("PRODUCT_COUNT")
	if err != nil {
		return err
	}
	cfg, err := pgxpool.ParseConfig("") // connection settings come from PG* variables
	if err != nil {
		return err
	}
	// A fixed-size, long-lived pool: capacity is exact and connections do not
	// churn during a measurement.
	cfg.MaxConns, cfg.MinConns = int32(poolSize), int32(poolSize)
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime = 24*time.Hour, 24*time.Hour
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	// This is the pool's default rule, stated here so that pings can be counted.
	s := &store{}
	cfg.ShouldPing = func(_ context.Context, p pgxpool.ShouldPingParams) bool {
		ping := p.IdleDuration > time.Second
		if ping {
			s.pings.Add(1)
		}
		return ping
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	s.pool = pool
	return reference.ListenAndServe(ctx, catalog.Handler(s, productCount))
}

type store struct {
	pool  *pgxpool.Pool
	pings atomic.Uint64
}

// Product does what pool.QueryRow does, in separate steps so that waiting for a
// connection and running the query can be timed apart.
func (s *store) Product(ctx context.Context, id int) (catalog.Product, catalog.Timing, error) {
	var p catalog.Product
	timing := catalog.Timing{Acquire: -1, Query: -1}
	began := time.Now()
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return p, timing, err
	}
	defer conn.Release()
	acquired := time.Now()
	timing.Acquire = acquired.Sub(began)
	err = conn.QueryRow(ctx, "SELECT id, name, price_cents FROM products WHERE id = $1", id).
		Scan(&p.ID, &p.Name, &p.PriceCents)
	if errors.Is(err, pgx.ErrNoRows) {
		err = catalog.ErrNotFound
	} else if err != nil {
		return p, timing, err
	}
	timing.Query = time.Since(acquired)
	return p, timing, err
}

func (s *store) PoolStats() (emptyAcquires, pings uint64) {
	return uint64(s.pool.Stat().EmptyAcquireCount()), s.pings.Load()
}

func positiveEnv(name string) (int, error) {
	n, err := strconv.ParseInt(os.Getenv(name), 10, 32)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return int(n), nil
}
