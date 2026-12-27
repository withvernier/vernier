package desktest

import (
	"context"
	"crypto/rand"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func (c *Cluster) Prewarm() { c.workers.Do(c.startBackgroundWorkers) }

func (c *Cluster) startBackgroundWorkers() {
	c.bgWG.Add(1 + DropWorkers)
	go func() {
		defer c.bgWG.Done()
		for {
			if c.bgCtx.Err() != nil {
				return
			}
			// Finish an in-flight CREATE so Close can account for the clone.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			dbName, err := c.cloneFromTemplate(ctx, Project)
			cancel()
			if err != nil {
				return
			}
			select {
			case c.readyProjDBs <- dbName:
			case <-c.bgCtx.Done():
				return
			}
		}
	}()
	for range DropWorkers {
		go func() {
			defer c.bgWG.Done()
			for {
				select {
				case <-c.bgCtx.Done():
					return
				case dbName := <-c.dropCh:
					dropCtx, cancel := context.WithTimeout(c.bgCtx, 5*time.Second)
					_ = c.drop(dropCtx, dbName)
					cancel()
				}
			}
		}()
	}
}

func (c *Cluster) ConnectAdmin(ctx context.Context) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig("user=ctx_local dbname=postgres sslmode=disable port=5432")
	if err != nil {
		return nil, err
	}
	cfg.Host, cfg.Fallbacks, cfg.ConnectTimeout = c.dir, nil, 5*time.Second
	return pgx.ConnectConfig(ctx, cfg)
}

func (c *Cluster) getAdminPool(ctx context.Context) (*pgxpool.Pool, error) {
	c.adminMu.Lock()
	defer c.adminMu.Unlock()
	if c.adminClosed {
		return nil, fmt.Errorf("test cluster %s is closed", filepath.Base(c.dir))
	}
	if c.adminPool != nil {
		return c.adminPool, nil
	}
	cfg, err := pgxpool.ParseConfig("user=ctx_local dbname=postgres sslmode=disable port=5432")
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.Host = c.dir
	cfg.ConnConfig.Fallbacks = nil
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	cfg.MaxConns = 4
	cfg.MinConns = 0
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	c.adminPool = pool
	return pool, nil
}

func (c *Cluster) closeAdminPool() {
	c.adminMu.Lock()
	c.adminClosed = true
	pool := c.adminPool
	c.adminPool = nil
	c.adminMu.Unlock()
	if pool != nil {
		pool.Close()
	}
}

func (c *Cluster) execAdmin(ctx context.Context, query string) error {
	pool, err := c.getAdminPool(ctx)
	if err != nil {
		return err
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	// Revalidate the actual connection before any DDL on a borrowed socket.
	if c.owner == nil {
		var name string
		if err := conn.QueryRow(ctx, "SHOW cluster_name").Scan(&name); err != nil {
			return err
		}
		if name != filepath.Base(c.dir) {
			return fmt.Errorf("wrong test cluster %q", name)
		}
	}
	_, err = conn.Exec(ctx, query)
	return err
}

func OpenPool(ctx context.Context, socket, dbName string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig("user=ctx_local dbname=postgres sslmode=disable port=5432")
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.Host, cfg.ConnConfig.Fallbacks, cfg.MaxConns = socket, nil, 5
	cfg.ConnConfig.Database = dbName
	cfg.ConnConfig.RuntimeParams = map[string]string{"search_path": "ctx_next,pg_catalog", "statement_timeout": "6000", "jit": "off"}
	return pgxpool.NewWithConfig(ctx, cfg)
}

func (c *Cluster) cloneFromTemplate(ctx context.Context, templateName string) (string, error) {
	// Shared across package processes, even when the OS recycles PIDs.
	dbName := "vrn_t_" + strings.ToLower(rand.Text())
	stmt := "CREATE DATABASE " + dbName
	if templateName != "" {
		if templateName != Project && templateName != Demo {
			return "", fmt.Errorf("unknown template %q", templateName)
		}
		stmt += " TEMPLATE " + templateName + " STRATEGY FILE_COPY"
	}
	c.tplMu.Lock()
	err := c.execAdmin(ctx, stmt)
	c.tplMu.Unlock()
	if err != nil {
		return "", fmt.Errorf("%s: %w", stmt, err)
	}
	c.clones.Store(dbName, true)
	return dbName, nil
}

func (c *Cluster) drop(ctx context.Context, name string) error {
	if _, created := c.clones.Load(name); !created {
		return fmt.Errorf("unknown test database %q", name)
	}
	if err := c.execAdmin(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
		return err
	}
	c.clones.Delete(name)
	return nil
}

func (c *Cluster) Database(t testing.TB, templateName string) (string, *pgxpool.Pool) {
	t.Helper()
	dbName, err := c.cloneFromTemplate(t.Context(), templateName)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := OpenPool(t.Context(), c.dir, dbName)
	if err != nil {
		dropCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = c.drop(dropCtx, dbName)
		cancel()
		t.Fatalf("open pool for %s: %v", dbName, err)
	}
	t.Cleanup(func() {
		pool.Close()
		dropCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := c.drop(dropCtx, dbName); err != nil {
			t.Errorf("drop %s: %v", dbName, err)
		}
	})
	return dbName, pool
}

func (c *Cluster) PrewarmedProject(t testing.TB) (string, *pgxpool.Pool) {
	t.Helper()
	var dbName string
	select {
	case dbName = <-c.readyProjDBs:
	default:
		var err error
		dbName, err = c.cloneFromTemplate(t.Context(), Project)
		if err != nil {
			t.Fatal(err)
		}
	}
	pool, err := OpenPool(t.Context(), c.dir, dbName)
	if err != nil {
		select {
		case c.dropCh <- dbName:
		default:
		}
		t.Fatalf("open pool for %s: %v", dbName, err)
	}
	t.Cleanup(func() {
		pool.Close()
		select {
		case c.dropCh <- dbName:
		default:
			dropCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = c.drop(dropCtx, dbName)
			cancel()
		}
	})
	return dbName, pool
}
