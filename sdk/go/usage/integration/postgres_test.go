//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/luminyra/till/sdk/go/usage"
)

var schemas atomic.Int64

// open returns a database of the test's own: a schema of the server's.
func open(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("TILL_TEST_DATABASE_URL")
	if dsn == "" {
		t.Fatal("set TILL_TEST_DATABASE_URL or run scripts/integration.sh")
	}
	name := fmt.Sprintf("usage_%d_%d", os.Getpid(), schemas.Add(1))
	db, err := sql.Open("pgx", dsn+"&search_path="+name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+name+" CASCADE")
		_ = db.Close()
	})
	// Twice: the schema may be created again.
	for _, stmt := range []string{"CREATE SCHEMA " + name, usage.Schema, usage.Schema} {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func sameCharge(t *testing.T, got, want usage.Charge) {
	t.Helper()
	for _, c := range []*usage.Charge{&got, &want} {
		for _, at := range []*time.Time{&c.CreatedAt, &c.EndsAt, &c.AbsentAt, &c.UnknownAt, &c.DueAt} {
			if !at.IsZero() {
				*at = at.UTC().Round(time.Microsecond)
			}
		}
	}
	if got != want {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestPostgres(t *testing.T) {
	t.Parallel()
	s, ctx, now := usage.NewPostgres(open(t)), t.Context(), time.Now().Truncate(time.Microsecond)
	c := usage.Charge{ID: "u:1", Customer: "u", Currency: "MCU", Ref: "trace", Note: "a note", State: usage.Open, Max: 100,
		CreatedAt: now, EndsAt: now.Add(time.Minute), DueAt: now.Add(time.Minute)}
	if _, err := s.Get(ctx, c.ID); !errors.Is(err, usage.ErrNotFound) {
		t.Fatalf("get of none: %v", err)
	}
	if err := s.Save(ctx, c); !errors.Is(err, usage.ErrStale) {
		t.Fatalf("save of none: %v", err)
	}
	if err := s.Add(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(ctx, c); !errors.Is(err, usage.ErrExists) {
		t.Fatalf("add again: %v", err)
	}
	other := c
	other.ID = "u:2"
	if err := s.Add(ctx, other); !errors.Is(err, usage.ErrExists) {
		t.Fatalf("add with the same ref: %v", err)
	}
	other.State, other.DueAt = usage.Refused, time.Time{}
	if err := s.Add(ctx, other); err != nil {
		t.Fatal(err)
	}
	other.State = usage.Open
	if err := s.Save(ctx, other); !errors.Is(err, usage.ErrExists) {
		t.Fatalf("save with the same ref: %v", err)
	}
	got, err := s.Get(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	sameCharge(t, got, c)

	// Not due yet; then claimed once.
	if due, err := s.Claim(ctx, now, now.Add(time.Hour), 10); err != nil || len(due) != 0 {
		t.Fatalf("claimed early: %+v, %v", due, err)
	}
	due, err := s.Claim(ctx, c.DueAt, now.Add(time.Hour), 10)
	if err != nil || len(due) != 1 {
		t.Fatalf("claimed %+v, %v", due, err)
	}
	stale := c
	c.DueAt, c.Version = now.Add(time.Hour), 1
	sameCharge(t, due[0], c)
	if due, err := s.Claim(ctx, now.Add(time.Minute), now.Add(time.Hour), 10); err != nil || len(due) != 0 {
		t.Fatalf("claimed twice: %+v, %v", due, err)
	}
	if err := s.Save(ctx, stale); !errors.Is(err, usage.ErrStale) {
		t.Fatalf("save of a stale charge: %v", err)
	}

	// Every field that changes, and an end.
	c.State, c.Cost, c.Paid, c.AbsentAt, c.UnknownAt, c.Attempts, c.Error = usage.Short, 130, 100, now, now.Add(time.Second), 3, "it's down"
	c.DueAt = time.Time{}
	if err := s.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	c.Version = 2
	if got, err = s.Get(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	sameCharge(t, got, c)
	if due, err := s.Claim(ctx, now.Add(1000*time.Hour), now, 10); err != nil || len(due) != 0 {
		t.Fatalf("claimed what is done: %+v, %v", due, err)
	}
}

// The longest due go first, and concurrent claims share them out.
func TestPostgresClaims(t *testing.T) {
	t.Parallel()
	db := open(t)
	s, ctx, now := usage.NewPostgres(db), t.Context(), time.Now()
	for i := range 200 {
		if err := s.Add(ctx, usage.Charge{ID: fmt.Sprint(i), State: usage.Open, CreatedAt: now, EndsAt: now, DueAt: now.Add(-time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.Claim(ctx, now, now.Add(time.Hour), 2)
	if err != nil || len(first) != 2 || min(first[0].ID, first[1].ID) != "198" || max(first[0].ID, first[1].ID) != "199" {
		t.Fatalf("the longest due: %+v, %v", first, err)
	}
	var mu sync.Mutex
	seen := map[string]int{}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for {
				due, err := s.Claim(ctx, now, now.Add(time.Hour), 7)
				if err != nil {
					t.Error(err)
				}
				if len(due) == 0 {
					return
				}
				mu.Lock()
				for _, c := range due {
					seen[c.ID]++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	// What another claim had locked at the time is left for the next look.
	for due := first; len(due) > 0; {
		if due, err = s.Claim(ctx, now, now.Add(time.Hour), 50); err != nil {
			t.Fatal(err)
		}
		for _, c := range due {
			seen[c.ID]++
		}
	}
	if len(seen) != 198 {
		t.Errorf("%d charges claimed, want 198", len(seen))
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("%s was claimed %d times", id, n)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(ctx, now, now, 1); err == nil {
		t.Error("a claim without a database")
	}
	if err := s.Add(ctx, first[0]); err == nil || errors.Is(err, usage.ErrExists) {
		t.Errorf("an add without a database: %v", err)
	}
}
