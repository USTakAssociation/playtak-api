package games

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/dbtest"
)

func TestInsertAndFinish(t *testing.T) {
	ctx := t.Context()
	conn := dbtest.NewGamesDB(t)
	s := NewStore(conn)
	date := time.UnixMilli(1_800_000_000_123)
	id, err := s.Insert(ctx, Row{
		Date: date, Size: 6, White: "alice", Black: "bobby", Time: 600, Increment: 30,
		RatingWhite: 1612, RatingBlack: 0, Tournament: true, Komi: 4, Pieces: 30, Capstones: 1,
		ExtraTimeAmount: 300, ExtraTimeTrigger: 20, IncrementScales: true, Opening: "double black stack",
	})
	if err != nil {
		t.Fatal(err)
	}
	if id != 1 {
		t.Errorf("id %d", id)
	}

	type row struct {
		date                                      int64
		size                                      int
		white, black, notation, result, opening   string
		time, inc, rw, rb, unrated, tour, komi    int
		pieces, caps, rcw, rcb, amount, trig, inS int
	}
	read := func() row {
		var r row
		err := conn.QueryRow(`SELECT date, size, player_white, player_black, notation, result, opening,
			timertime, timerinc, rating_white, rating_black, unrated, tournament, komi,
			pieces, capstones, rating_change_white, rating_change_black, extra_time_amount, extra_time_trigger, increment_scales
			FROM games WHERE id = ?`, id).Scan(&r.date, &r.size, &r.white, &r.black, &r.notation, &r.result, &r.opening,
			&r.time, &r.inc, &r.rw, &r.rb, &r.unrated, &r.tour, &r.komi,
			&r.pieces, &r.caps, &r.rcw, &r.rcb, &r.amount, &r.trig, &r.inS)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	got := read()
	want := row{
		date: 1_800_000_000_123, size: 6, white: "alice", black: "bobby", notation: "", result: "0-0",
		opening: "double black stack", time: 600, inc: 30, rw: 1612, rb: 0, unrated: 0, tour: 1, komi: 4,
		pieces: 30, caps: 1, rcw: -1000, rcb: -1000, amount: 300, trig: 20, inS: 1,
	}
	if got != want {
		t.Errorf("inserted row\n got %+v\nwant %+v", got, want)
	}

	if err := s.Finish(ctx, id, "P A1,P F6,M A1 A2 1", "R-0"); err != nil {
		t.Fatal(err)
	}
	got = read()
	if got.notation != "P A1,P F6,M A1 A2 1" || got.result != "R-0" {
		t.Errorf("after finish: %q %q", got.notation, got.result)
	}
}

// fakeFinisher records results and can be made to fail.
type fakeFinisher struct {
	mu    sync.Mutex
	fail  bool
	saved []Result
	calls chan struct{}
}

func (f *fakeFinisher) Finish(_ context.Context, id int, notation, result string) error {
	defer func() {
		select {
		case f.calls <- struct{}{}:
		default:
		}
	}()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("database is locked")
	}
	f.saved = append(f.saved, Result{id, notation, result})
	return nil
}

func (f *fakeFinisher) setFail(v bool) { f.mu.Lock(); f.fail = v; f.mu.Unlock() }
func (f *fakeFinisher) count() int     { f.mu.Lock(); defer f.mu.Unlock(); return len(f.saved) }

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestResultsSavedAndFileRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.jsonl")
	store := &fakeFinisher{calls: make(chan struct{}, 10)}
	r := NewResults(store, path, quiet)
	ctx := t.Context()
	go r.Run(ctx)

	if err := r.Save(Result{ID: 7, Notation: "P A1", Result: "0-1"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return store.count() == 1 })
	waitFor(t, func() bool { _, err := os.Stat(path); return errors.Is(err, os.ErrNotExist) })
	if store.saved[0] != (Result{7, "P A1", "0-1"}) {
		t.Errorf("saved %+v", store.saved[0])
	}
}

func TestResultsSurviveFailureAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.jsonl")
	store := &fakeFinisher{fail: true, calls: make(chan struct{}, 10)}
	r := NewResults(store, path, quiet)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()

	r.Save(Result{ID: 1, Notation: "P A1", Result: "R-0"})
	r.Save(Result{ID: 2, Notation: "P B1", Result: "0-R"})
	<-store.calls // at least one failed attempt
	cancel()
	<-done

	// The server "restarts" with a working database.
	store.setFail(false)
	r2 := NewResults(store, path, quiet)
	ctx2 := t.Context()
	go r2.Run(ctx2)
	waitFor(t, func() bool { return store.count() == 2 })
	waitFor(t, func() bool { _, err := os.Stat(path); return errors.Is(err, os.ErrNotExist) })
}

func TestResultsKeepFailedOnlyAndSkipTornLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.jsonl")
	// A crash mid-append can leave a partial last line.
	os.WriteFile(path, []byte(`{"id":1,"notation":"P A1","result":"R-0"}`+"\n"+`{"id":2,"nota`), 0o644)
	store := &fakeFinisher{calls: make(chan struct{}, 10)}
	r := NewResults(store, path, quiet)
	if left := r.flush(t.Context()); left != 0 {
		t.Errorf("left %d", left)
	}
	if store.count() != 1 || store.saved[0].ID != 1 {
		t.Errorf("saved %+v", store.saved)
	}
}

func TestSaveAfterTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.jsonl")
	// A crash mid-append left a fragment with no newline.
	os.WriteFile(path, []byte(`{"id":1,"notation":"P A1","result":"R-0"}`+"\n"+`{"id":2`), 0o644)
	// The server restarts and saves another result.
	store := &fakeFinisher{calls: make(chan struct{}, 10)}
	r := NewResults(store, path, quiet)
	if err := r.Save(Result{ID: 3, Notation: "P C1", Result: "0-1"}); err != nil {
		t.Fatal(err)
	}
	if left := r.flush(t.Context()); left != 0 {
		t.Errorf("left %d", left)
	}
	// The acknowledged result must not be lost behind the fragment.
	if store.count() != 2 || store.saved[0].ID != 1 || store.saved[1] != (Result{3, "P C1", "0-1"}) {
		t.Errorf("saved %+v", store.saved)
	}
}

func TestResultsLookupPending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.jsonl")
	r := NewResults(&fakeFinisher{calls: make(chan struct{}, 10)}, path, quiet)
	r.Save(Result{ID: 3, Notation: "P A1", Result: "1-0"})
	if got, ok := r.Lookup(3); !ok || got.Result != "1-0" {
		t.Errorf("Lookup(3) = %+v, %v", got, ok)
	}
	if _, ok := r.Lookup(4); ok {
		t.Error("Lookup(4) found a result never saved")
	}
	if _, ok := (*Results)(nil).Lookup(3); ok {
		t.Error("nil Results found a result")
	}
}

// blockingFinisher holds each Finish until release is closed.
type blockingFinisher struct {
	fakeFinisher
	started chan struct{}
	release chan struct{}
}

func (b *blockingFinisher) Finish(ctx context.Context, id int, notation, result string) error {
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-b.release
	return b.fakeFinisher.Finish(ctx, id, notation, result)
}

func TestResultsSlowDatabaseDoesNotBlockSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.jsonl")
	store := &blockingFinisher{fakeFinisher: fakeFinisher{calls: make(chan struct{}, 10)}, started: make(chan struct{}, 1), release: make(chan struct{})}
	r := NewResults(store, path, quiet)
	go r.Run(t.Context())

	r.Save(Result{ID: 1, Notation: "P A1", Result: "R-0"})
	<-store.started // the database write of game 1 is stuck

	done := make(chan struct{})
	go func() {
		r.Save(Result{ID: 2, Notation: "P B1", Result: "0-R"})
		if _, ok := r.Lookup(1); !ok {
			t.Error("game 1 left the file before the database had it")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Save or Lookup waited for the database")
	}
	close(store.release)
	waitFor(t, func() bool { return store.count() == 2 })
	waitFor(t, func() bool { _, err := os.Stat(path); return errors.Is(err, os.ErrNotExist) })
}
