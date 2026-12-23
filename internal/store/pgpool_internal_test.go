package store

import (
	"context"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/testdb"
	"github.com/jackc/pgx/v5/stdlib"
)

// holdingLink forwards TCP to target; while hold is set it accepts new connections and never
// answers them, as a saturated router does.
type holdingLink struct {
	hold  atomic.Bool
	mu    sync.Mutex
	conns []net.Conn
}

func newHoldingLink(t *testing.T, target string) (*holdingLink, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &holdingLink{}
	t.Cleanup(func() {
		_ = ln.Close()
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, c := range l.conns {
			_ = c.Close()
		}
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			l.mu.Lock()
			l.conns = append(l.conns, c)
			l.mu.Unlock()
			if l.hold.Load() {
				continue // accepted, never answered
			}
			s, err := net.Dial("tcp", target)
			if err != nil {
				_ = c.Close()
				continue
			}
			l.mu.Lock()
			l.conns = append(l.conns, s)
			l.mu.Unlock()
			go copyAndClose(s, c)
			go copyAndClose(c, s)
		}
	}()
	return l, ln.Addr().String()
}

func copyAndClose(dst, src net.Conn) {
	defer dst.Close()
	defer src.Close()
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// A connection the pool opens for waiting callers must not hang for good on a server that
// accepts and never answers: database/sql dials those in one background goroutine with no
// deadline of its own, so the dial's own limit is all that frees the slot. Callers then get an
// answer soon after the connect timeout, and the pool recovers once the server answers again.
func TestPostgresPoolDialIsBounded(t *testing.T) {
	t.Parallel()
	cfg := testdb.Config(t)
	if cfg.Driver != "postgres" {
		t.Skip("PostgreSQL only")
	}
	u, err := url.Parse(cfg.DSN)
	if err != nil {
		t.Fatal(err)
	}
	link, addr := newHoldingLink(t, u.Host)
	u.Host = addr
	db, err := openPGPool(u.String())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	held, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := held.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	// Two callers wait for the only connection.
	const patience = 20 * time.Second
	type answer struct {
		err   error
		after time.Duration
	}
	answers := make(chan answer, 2)
	start := time.Now()
	for range 2 {
		go func() {
			qctx, cancel := context.WithTimeout(ctx, patience)
			defer cancel()
			var one int
			err := db.QueryRowContext(qctx, `SELECT 1`).Scan(&one)
			answers <- answer{err, time.Since(start)}
		}()
	}
	for db.Stats().WaitCount < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	// The held connection dies while new dials are held: the pool replaces it from its opener.
	link.hold.Store(true)
	if err := held.Raw(func(dc any) error { return dc.(*stdlib.Conn).Conn().Close(ctx) }); err != nil {
		t.Fatal(err)
	}
	_ = held.Close()
	time.Sleep(time.Second)
	link.hold.Store(false)

	ok := 0
	for range 2 {
		a := <-answers
		if a.after > pgConnectTimeout+3*time.Second {
			t.Fatalf("a caller waited %s for a connection: %v", a.after, a.err)
		}
		if a.err == nil {
			ok++
		}
	}
	if ok == 0 {
		t.Fatal("no caller got a connection once the server answered again")
	}
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("pool did not recover: %v", err)
	}
}

// A DSN's own non-zero connect_timeout wins; without one, dials get pgConnectTimeout.
func TestPGConfigConnectTimeout(t *testing.T) {
	for dsn, want := range map[string]time.Duration{
		"postgres://u@127.0.0.1:5432/db":                    pgConnectTimeout,
		"postgres://u@127.0.0.1:5432/db?connect_timeout=0":  pgConnectTimeout,
		"postgres://u@127.0.0.1:5432/db?connect_timeout=12": 12 * time.Second,
		"host=127.0.0.1 user=u dbname=db connect_timeout=2": 2 * time.Second,
	} {
		cfg, err := pgConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ConnectTimeout != want {
			t.Errorf("%s: connect timeout %s, want %s", dsn, cfg.ConnectTimeout, want)
		}
	}
	// libpq's environment variable counts as the DSN's own setting; the DSN still wins over it.
	t.Setenv("PGCONNECT_TIMEOUT", "9")
	for dsn, want := range map[string]time.Duration{
		"postgres://u@127.0.0.1:5432/db":                   9 * time.Second,
		"postgres://u@127.0.0.1:5432/db?connect_timeout=3": 3 * time.Second,
	} {
		if cfg, err := pgConfig(dsn); err != nil || cfg.ConnectTimeout != want {
			t.Errorf("PGCONNECT_TIMEOUT=9, %s: connect timeout %v (%v), want %s", dsn, cfg.ConnectTimeout, err, want)
		}
	}
}
