package database

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestIsReadOnly(t *testing.T) {
	for sql, want := range map[string]bool{
		"SELECT 1":                         true,
		"  select * from freight":          true,
		"-- name: GetFreight :one\nSELECT": true,
		"/* x */ SELECT 1":                 true,
		"-- name: AddFreightCurrentStage :execrows\n\nWITH add_current AS (INSERT INTO t VALUES (1)) SELECT 1": false,
		"INSERT INTO t VALUES (1)":                        false,
		"selector":                                        false,
		"UPDATE t SET a = 1":                              false,
		"-- only a comment":                               false,
		"SELECT\tid FROM freight":                         true,
		"/* unterminated SELECT 1":                        false,
		"DELETE FROM t WHERE select":                      false,
		"SELECT id FROM t FOR UPDATE":                     false,
		"SELECT id FROM t\nfor  no key update OF t":       false,
		"SELECT id FROM t FOR SHARE SKIP LOCKED":          false,
		"SELECT id FROM t FOR KEY SHARE":                  false,
		"SELECT * INTO copied FROM t":                     false,
		"WITH x AS (SELECT 1) SELECT * FROM x":            false,
		"SELECT substring(name FOR 3), updated_at FROM t": true,
	} {
		require.Equal(t, want, isReadOnly(sql), "%q", sql)
	}
	// A read that calls such a function could lock or write on the mux.
	unsafe := regexp.MustCompile(`(?i)\b(pg_\w+|nextval|setval|set_config|lo_\w+|dblink\w*)\s*\(`)
	writes := regexp.MustCompile(`\b(INSERT INTO|UPDATE|DELETE FROM)\b|\bFOR (NO KEY |KEY )?(UPDATE|SHARE)\b`)
	for _, sql := range muxStatements {
		if writes.MatchString(sql) {
			require.False(t, isReadOnly(sql), "%q", sql)
		}
		if isReadOnly(sql) {
			require.NotRegexp(t, unsafe, sql)
		}
	}
}

func TestConfigMuxWritesOnPool(t *testing.T) {
	require.True(t, ConfigFromEnv().MuxWritesOnPool)
}

func TestMuxPick(t *testing.T) {
	conns := []*muxConn{{}, {}, {}}
	for _, c := range conns {
		c.link.Store(&muxLink{dead: make(chan struct{})})
	}
	m := &Mux{conns: conns}
	conns[0].pending.Store(5)
	conns[1].pending.Store(1)
	conns[2].pending.Store(3)
	for range 6 {
		require.Same(t, conns[1], m.pick(), "fewest pending")
	}
	close(conns[1].link.Load().dead)
	for range 6 {
		require.Same(t, conns[2], m.pick(), "a broken connection is skipped")
	}
	conns[0].link.Store(nil)
	conns[2].link.Store(nil)
	require.Same(t, conns[1], m.pick(), "with none open, fewest pending")
}

func TestMuxPickAvoidsStalled(t *testing.T) {
	conns := []*muxConn{{}, {}}
	for i, since := range []time.Duration{2 * muxStalled, 0} {
		l := &muxLink{dead: make(chan struct{})}
		l.headSince.Store(time.Now().Add(-since).UnixNano())
		conns[i].link.Store(l)
	}
	conns[0].pending.Store(1)
	conns[1].pending.Store(50)
	m := &Mux{conns: conns}
	require.Same(t, conns[1], m.pick(), "a stalled connection comes after a busy one")
	conns[1].link.Store(nil)
	require.Same(t, conns[0], m.pick(), "and before a broken one")
}

func TestMuxPendingCount(t *testing.T) {
	c := &muxConn{reqs: make(chan *muxReq, 1)}
	newTestMux(t, c)
	req := c.enqueue(context.Background(), "SELECT 1", nil)
	require.EqualValues(t, 1, c.pending.Load())
	req.reply(&muxRows{})
	require.EqualValues(t, 0, c.pending.Load())
}

func TestMuxSendBatchTakesReadsOnly(t *testing.T) {
	m := newTestMux(t, &muxConn{})
	b := &pgx.Batch{}
	b.Queue("SELECT 1")
	b.Queue("INSERT INTO t VALUES (1)")
	err := m.SendBatch(context.Background(), b).Close()
	require.ErrorContains(t, err, "reads only")
}

type fakeBatcher struct{ got []string }

func (f *fakeBatcher) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	f.got = append(f.got, sql)
	return pgconn.CommandTag{}, nil
}

func (f *fakeBatcher) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	f.got = append(f.got, sql)
	return nil, nil
}

func (f *fakeBatcher) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	f.got = append(f.got, sql)
	return nil
}

func (f *fakeBatcher) SendBatch(_ context.Context, b *pgx.Batch) pgx.BatchResults {
	for _, qq := range b.QueuedQueries {
		f.got = append(f.got, qq.SQL)
	}
	return nil
}

func TestReadSplit(t *testing.T) {
	reads, writes := &fakeBatcher{}, &fakeBatcher{}
	s := NewReadSplit(reads, writes)
	ctx := context.Background()
	_, _ = s.Query(ctx, "SELECT 1")
	_ = s.QueryRow(ctx, "-- name: X :one\nSELECT 2")
	_, _ = s.Exec(ctx, "UPDATE t SET a = 1")
	_ = s.QueryRow(ctx, "WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x")
	_, _ = s.Query(ctx, "SELECT id FROM t FOR UPDATE")
	readBatch := &pgx.Batch{}
	readBatch.Queue("SELECT 3")
	_ = s.SendBatch(ctx, readBatch)
	mixed := &pgx.Batch{}
	mixed.Queue("SELECT 4")
	mixed.Queue("INSERT INTO t VALUES (1)")
	_ = s.SendBatch(ctx, mixed)
	require.Equal(t, []string{"SELECT 1", "-- name: X :one\nSELECT 2", "SELECT 3"}, reads.got)
	require.Equal(t, []string{
		"UPDATE t SET a = 1",
		"WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x",
		"SELECT id FROM t FOR UPDATE",
		"SELECT 4", "INSERT INTO t VALUES (1)",
	}, writes.got)
}

func TestMuxStatementInvalidatedWhileDescribed(t *testing.T) {
	m, query := newFakeMux(t, newFakePG(t), 1)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	// The reader of another connection, seeing the statement go stale.
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				m.stmts.invalidate("SELECT 7")
			}
		}
	})
	defer wg.Wait()
	defer close(stop)
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
		n, err := query("SELECT 7")
		require.NoError(t, err)
		require.Equal(t, 7, n)
	}
}

func TestMuxReplacedLinkBreaks(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	defer close(f.release)
	_, query := newFakeMux(t, f, 2, WithMuxMaxLifetime(3*time.Second))
	blockedErr := make(chan error, 1)
	go func() {
		_, err := query("SELECT block")
		blockedErr <- err
	}()
	require.Eventually(t, func() bool { return f.opened() == 4 }, 6*time.Second, 10*time.Millisecond,
		"both connections are replaced")
	time.Sleep(100 * time.Millisecond)
	f.kill(1)
	f.kill(2)
	require.Error(t, <-blockedErr)
	time.Sleep(100 * time.Millisecond)
	served := map[int]int{}
	for range 20 {
		pid, err := query("SELECT pid")
		require.NoError(t, err)
		served[pid]++
	}
	require.Equal(t, map[int]int{3: 10, 4: 10}, served, "the new connections share the queries")
}

func TestMuxReplaceFails(t *testing.T) {
	t.Parallel()
	for name, fault := range map[string]func(*fakePG) *atomic.Bool{
		"new connections are refused": func(f *fakePG) *atomic.Bool { return &f.refuse },
		"new connections hang":        func(f *fakePG) *atomic.Bool { return &f.stall },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakePG(t)
			_, query := newFakeMux(t, f, 1, WithMuxMaxLifetime(300*time.Millisecond))
			_, err := query("SELECT pid")
			require.NoError(t, err)
			fault(f).Store(true)
			for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				start := time.Now()
				pid, err := query("SELECT pid")
				require.NoError(t, err)
				require.Equal(t, 1, pid, "the old connection still serves")
				require.Less(t, time.Since(start), time.Second, "no query waits for the replacement")
			}
			fault(f).Store(false)
			require.Eventually(t, func() bool {
				pid, err := query("SELECT pid")
				require.NoError(t, err)
				return pid > 1
			}, 10*time.Second, 10*time.Millisecond, "a later attempt replaces it")
		})
	}
}

func TestMuxReplaceKeepsQueriesInFlight(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	m, query := newFakeMux(t, f, 1, WithMuxMaxLifetime(20*time.Millisecond))
	first := m.conns[0].link.Load()
	blocked := make(chan string, 1)
	go func() {
		pid, err := query("SELECT block pid")
		blocked <- fmt.Sprint(pid, err)
	}()
	require.Eventually(t, func() bool { return m.conns[0].link.Load() != first }, 5*time.Second, time.Millisecond)
	errs := make(chan error, 16)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			for end := time.Now().Add(time.Second); time.Now().Before(end); {
				if n, err := query("SELECT " + strconv.Itoa(i)); err != nil || n != i {
					errs <- fmt.Errorf("asked for %d, got %d: %w", i, n, err)
					return
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.Greater(t, f.opened(), 5, "the connection was replaced under load")
	close(f.release)
	require.Equal(t, "1 <nil>", <-blocked, "the first connection answered its query")
	require.Zero(t, m.conns[0].pending.Load())
}

func TestMuxDeadlineStartsAtHead(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	c, l := newFakeLink(t, f)
	buf, slow := fakeQuery(t, "SELECT block 1", 10*time.Second)
	next, quick := fakeQuery(t, "SELECT 2", 300*time.Millisecond)
	require.NoError(t, c.write(l, append(buf, next...), []*muxReq{slow, quick}))
	syncMsg, err := (&pgproto3.Sync{}).Encode(nil)
	require.NoError(t, err)
	ping := &muxReq{ctx: context.Background(), ping: true, timeout: 300 * time.Millisecond, res: make(chan *muxRows, 1)}
	require.NoError(t, c.write(l, syncMsg, []*muxReq{ping}))
	time.Sleep(600 * time.Millisecond)
	close(f.release)
	for name, req := range map[string]*muxReq{"slow": slow, "quick": quick, "ping": ping} {
		require.NoError(t, (<-req.res).err, name)
	}
}

func TestMuxDeadPeer(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	defer close(f.release)
	c, l := newFakeLink(t, f)
	buf, head := fakeQuery(t, "SELECT block 1", 200*time.Millisecond)
	next, behind := fakeQuery(t, "SELECT 2", 0)
	start := time.Now()
	require.NoError(t, c.write(l, append(buf, next...), []*muxReq{head, behind}))
	require.Error(t, (<-head.res).err)
	go c.drop(l) // as the writer does
	require.Error(t, (<-behind.res).err)
	require.Less(t, time.Since(start), 5*time.Second)
}

func TestMuxLargeWrite(t *testing.T) {
	t.Parallel()
	c, l := newFakeLink(t, newFakePG(t))
	// The server stops reading the second query until its answer to the first
	// is read.
	buf, first := fakeQuery(t, "SELECT big 1", 0)
	next, second := fakeQuery(t, "SELECT /*"+strings.Repeat("x", fakeBig)+"*/ 2", 0)
	written := make(chan error, 1)
	go func() { written <- c.write(l, append(buf, next...), []*muxReq{first, second}) }()
	select {
	case err := <-written:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		l.kill()
		require.Fail(t, "the write is blocked")
	}
	require.NoError(t, (<-first.res).err)
	require.NoError(t, (<-second.res).err)
}

func TestMuxGivenUpWrite(t *testing.T) {
	c := &muxConn{reqs: make(chan *muxReq, 1)}
	m := newTestMux(t, c)
	ctx, cancel := context.WithCancel(context.Background())
	testCases := []struct {
		name    string
		sql     string
		sent    bool
		unknown bool
	}{
		{name: "a write not sent", sql: "INSERT INTO t VALUES (1)"},
		{name: "a write sent", sql: "INSERT INTO t VALUES (1)", sent: true, unknown: true},
		{name: "a read sent", sql: "SELECT 1", sent: true},
	}
	reqs := make([]*muxReq, len(testCases))
	for i, testCase := range testCases {
		reqs[i] = c.enqueue(ctx, testCase.sql, nil)
		require.Same(t, reqs[i], <-c.reqs)
		reqs[i].claimed.Store(testCase.sent)
	}
	cancel()
	for i, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			err := m.wait(ctx, reqs[i]).err
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, testCase.unknown, errors.Is(err, ErrMuxResultUnknown))
			require.True(t, reqs[i].claimed.Load(), "the writer will not send it")
		})
	}
}

func TestMuxClose(t *testing.T) {
	t.Parallel()
	run := func(m *Mux, sql string) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := m.Exec(context.Background(), sql)
			done <- err
		}()
		return done
	}
	t.Run("waits for queries in flight and ends the sessions", func(t *testing.T) {
		t.Parallel()
		f := newFakePG(t)
		m, query := newFakeMux(t, f, 2)
		inFlight := run(m, "INSERT block 1")
		require.Eventually(t, func() bool { return f.ran("INSERT block 1") == 1 }, 5*time.Second, time.Millisecond)
		closed := make(chan struct{})
		go func() { m.Close(); close(closed) }()
		require.Eventually(t, func() bool {
			_, err := query("SELECT 1")
			return errors.Is(err, ErrMuxClosed)
		}, 5*time.Second, time.Millisecond)
		select {
		case <-closed:
			require.Fail(t, "closed with a query in flight")
		case <-time.After(200 * time.Millisecond):
		}
		close(f.release)
		require.NoError(t, <-inFlight)
		<-closed
		require.Eventually(
			t,
			func() bool { return f.get(func() int { return f.live }) == 0 },
			5*time.Second,
			time.Millisecond,
		)
		require.Equal(t, 2, f.get(func() int { return f.terminated }))
	})
	t.Run("gives up at its deadline", func(t *testing.T) {
		t.Parallel()
		f := newFakePG(t)
		defer close(f.release)
		m, _ := newFakeMux(t, f, 1, func(m *Mux) { m.closeTimeout = 200 * time.Millisecond })
		inFlight := run(m, "INSERT block 1")
		require.Eventually(t, func() bool { return f.ran("INSERT block 1") == 1 }, 5*time.Second, time.Millisecond)
		start := time.Now()
		m.Close()
		require.Less(t, time.Since(start), 3*time.Second)
		require.ErrorIs(t, <-inFlight, ErrMuxResultUnknown)
	})
}

func TestMuxClosedKeepsResults(t *testing.T) {
	c := &muxConn{reqs: make(chan *muxReq, 50)}
	m := newTestMux(t, c)
	reqs := make([]*muxReq, cap(c.reqs))
	for i := range reqs {
		reqs[i] = c.enqueue(context.Background(), "INSERT INTO t VALUES (1)", nil)
		reqs[i].reply(&muxRows{err: ErrMuxResultUnknown})
	}
	m.Close()
	for _, req := range reqs {
		require.ErrorIs(t, m.wait(context.Background(), req).err, ErrMuxResultUnknown)
	}
}

func TestMuxCloseTellsSentFromUnsent(t *testing.T) {
	t.Parallel()
	for i := range 20 {
		f := newFakePG(t)
		m, _ := newFakeMux(t, f, 2)
		errs := make([]error, 200)
		var wg sync.WaitGroup
		for n := range errs {
			wg.Go(func() { _, errs[n] = m.Exec(context.Background(), "INSERT "+strconv.Itoa(n)) })
		}
		time.Sleep(time.Duration(i) * 200 * time.Microsecond)
		m.Close()
		wg.Wait()
		for n, err := range errs {
			ran := f.ran("INSERT " + strconv.Itoa(n))
			if err == nil {
				require.Equal(t, 1, ran)
				continue
			}
			require.ErrorIs(t, err, ErrMuxClosed)
			require.Zero(t, ran, "a write that ran is not reported as unsent")
		}
	}
}

func TestMuxIdleConnectionCloses(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	m, query := newFakeMux(t, f, 4)
	links := make([]*muxLink, 4)
	for i, c := range m.conns {
		links[i] = c.link.Load()
		f.kill(i + 1)
	}
	for _, l := range links {
		select {
		case <-l.dead:
		case <-time.After(5 * time.Second):
			require.Fail(t, "an idle link that the server closed is still in use")
		}
	}
	for range 12 {
		_, err := query("SELECT pid")
		require.NoError(t, err)
	}
	require.Equal(t, 12, f.ran("SELECT pid"), "each query ran once")
}

func TestMuxUnsentQueryMoves(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	m, query := newFakeMux(t, f, 2)
	f.refuse.Store(true)
	broken := m.conns[0]
	f.kill(1)
	require.Eventually(t, func() bool { return broken.link.Load() == nil }, 5*time.Second, time.Millisecond)
	req := broken.enqueue(context.Background(), "SELECT pid", nil)
	rows := m.wait(context.Background(), req)
	require.NoError(t, rows.err)
	var pid int
	require.NoError(t, muxRow{rows: rows}.Scan(&pid))
	require.Equal(t, 2, pid)
	require.Zero(t, broken.pending.Load()+m.conns[1].pending.Load())

	f.kill(2)
	require.Eventually(t, func() bool {
		_, err := query("SELECT pid")
		return errors.Is(err, ErrMuxUnavailable)
	}, 5*time.Second, time.Millisecond, "with no connection left, a query fails")
}

func TestMuxSentWriteIsNotRetried(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	m, query := newFakeMux(t, f, 1)
	done := make(chan error, 1)
	go func() {
		_, err := m.Exec(context.Background(), "INSERT block 1")
		done <- err
	}()
	inFlight := func() float64 { return testutil.ToFloat64(m.conns[0].inFlight) }
	require.Eventually(t, func() bool { return f.ran("INSERT block 1") == 1 }, 5*time.Second, time.Millisecond)
	require.Equal(t, 1.0, inFlight())
	f.kill(1)
	close(f.release)
	require.ErrorIs(t, <-done, ErrMuxResultUnknown)
	pid, err := query("SELECT pid")
	require.NoError(t, err)
	require.Equal(t, 2, pid)
	require.Equal(t, 1, f.ran("INSERT block 1"))
	require.Eventually(t, func() bool { return inFlight() == 0 }, 5*time.Second, time.Millisecond)
}

func TestMuxOpenBreaks(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	c, _ := newFakeLink(t, f)
	f.stall.Store(true)
	time.AfterFunc(100*time.Millisecond, func() { f.kill(2) })
	_, err := c.open(context.Background())
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrMuxResultUnknown, "no write was sent")
	f.stall.Store(false)
}

func TestMuxShutdownWhileOpening(t *testing.T) {
	t.Parallel()
	c, l := newFakeLink(t, newFakePG(t))
	c.opening = make(chan muxOpened, 1)
	c.opening <- muxOpened{link: l}
	c.shutdown()
	require.False(t, l.alive(), "the link that nobody took is closed")
}

func TestMuxStatementCap(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	m, query := newFakeMux(t, f, 2)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for w := range 8 {
		wg.Go(func() {
			for i := range 3 * muxMaxStatements {
				want := (i*(w+1) + w) % (2 * muxMaxStatements)
				if n, err := query("SELECT " + strconv.Itoa(want)); err != nil || n != want {
					errs <- fmt.Errorf("asked for %d, got %d: %w", want, n, err)
					return
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.Len(t, m.stmts.bySQL, muxMaxStatements)
	require.Len(t, m.stmts.sqls, muxMaxStatements)
	require.Less(t, muxMaxStatements, muxMaxInFlight)
	f.kill(1)
	require.Eventually(t, func() bool { return f.opened() == 3 }, 5*time.Second, time.Millisecond)
	for i := range 20 {
		n, err := query("SELECT " + strconv.Itoa(i))
		require.NoError(t, err)
		require.Equal(t, i, n)
	}
}

func TestMuxStatementNameReusedInOneWrite(t *testing.T) {
	t.Parallel()
	c, l := newFakeLink(t, newFakePG(t))
	c.link.Store(l)
	send := func(ns ...int) {
		reqs := make([]*muxReq, len(ns))
		for i, n := range ns {
			_, reqs[i] = fakeQuery(t, "SELECT "+strconv.Itoa(n), 0)
			reqs[i].enqueued = time.Now()
		}
		c.send(reqs)
		for i, n := range ns {
			var got int
			require.NoError(t, muxRow{rows: <-reqs[i].res}.Scan(&got))
			require.Equal(t, n, got)
		}
	}
	for n := range muxMaxStatements {
		send(n)
	}
	const added = 2 * muxMaxStatements
	name := c.mux.stmts.get("SELECT 0").name
	send(0, added)
	require.Equal(t, name, c.mux.stmts.get("SELECT "+strconv.Itoa(added)).name, "the new statement took the name")
}

func TestMuxReconnectReasons(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	m, _ := newFakeMux(t, f, 1, WithMuxMaxLifetime(2*time.Second))
	count := func(reason string) func() bool {
		start := testutil.ToFloat64(m.metrics.reconnects.WithLabelValues(reason))
		return func() bool { return testutil.ToFloat64(m.metrics.reconnects.WithLabelValues(reason)) > start }
	}
	failed, broken, replaced := count("failed"), count("broken"), count("replaced")
	f.refuse.Store(true)
	f.kill(1)
	require.Eventually(t, failed, 5*time.Second, time.Millisecond)
	require.False(t, broken())
	require.Equal(t, 1.0, testutil.ToFloat64(m.metrics.connState.WithLabelValues("0", "reconnecting")))
	f.refuse.Store(false)
	require.Eventually(t, broken, 10*time.Second, time.Millisecond)
	require.False(t, replaced())
	require.Eventually(t, func() bool {
		return testutil.ToFloat64(m.metrics.connState.WithLabelValues("0", "open")) == 1
	}, 5*time.Second, time.Millisecond)
	require.Zero(t, testutil.ToFloat64(m.metrics.connState.WithLabelValues("0", "reconnecting")))
	require.Eventually(t, replaced, 5*time.Second, time.Millisecond)
}

func TestMuxResultTooLarge(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	m, query := newFakeMux(t, f, 1, func(m *Mux) { m.maxResult = 1 << 20 })
	_, err := m.Query(context.Background(), "SELECT big 1")
	require.ErrorIs(t, err, ErrMuxResultTooLarge)
	pid, err := query("SELECT pid")
	require.NoError(t, err)
	require.Equal(t, 1, pid, "the connection still serves")
	writes := &fakeBatcher{}
	_, err = NewReadSplit(m, writes).Query(context.Background(), "SELECT big 1")
	require.NoError(t, err)
	require.Equal(t, []string{"SELECT big 1"}, writes.got, "the read runs again on the pool")
}

func TestReadSplitLockTimeout(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	reads, writes := newFakePG(t), newFakePG(t)
	mux, _ := newFakeMux(t, reads, 1)
	pool, _ := newFakeMux(t, writes, 1)
	s := NewReadSplit(mux, pool)
	query := func(sql string) (int, error) {
		rows, err := s.Query(ctx, sql)
		if err != nil {
			return 0, err
		}
		return pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	}
	queryRow := func(sql string) (n int, err error) {
		err = s.QueryRow(ctx, sql).Scan(&n)
		return n, err
	}
	for i, run := range []func(string) (int, error){query, queryRow} {
		requireCode := func(sql, code string) {
			t.Helper()
			_, err := run(sql)
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			require.Equal(t, code, pgErr.Code)
		}
		read, slow := fmt.Sprintf("SELECT %d", 10+i), fmt.Sprintf("SELECT %d", 20+i)
		locked, write := fmt.Sprintf("SELECT %d", 30+i), fmt.Sprintf("UPDATE %d", 40+i)

		reads.errCode.Store("55P03")
		n, err := run(read)
		require.NoError(t, err)
		require.Equal(t, 10+i, n)
		require.Equal(t, 1, reads.ran(read))
		require.Equal(t, 1, writes.ran(read), "the read runs again on the pool")

		reads.errCode.Store("57014")
		requireCode(slow, "57014")
		require.Zero(t, writes.ran(slow), "a statement timeout does not run a read again")

		for j, code := range []string{"26000", "0A000"} {
			stale := fmt.Sprintf("SELECT %d", 50+10*j+i)
			reads.errCode.Store(code)
			n, err = run(stale)
			require.NoError(t, err, code)
			require.Equal(t, 50+10*j+i, n)
			require.Equal(t, 1, writes.ran(stale), "a read of a stale statement runs again on the pool")
		}

		reads.errCode.Store("55P03")
		writes.errCode.Store("55P03")
		requireCode(locked, "55P03")
		require.Equal(t, 1, writes.ran(locked), "a read runs again once")
		requireCode(write, "55P03")
		require.Equal(t, 1, writes.ran(write), "a write does not run again")
		require.Zero(t, reads.ran(write))
		writes.errCode.Store("")
	}
}

func TestReadSplitFailedParse(t *testing.T) {
	t.Parallel()
	reads, writes := newFakePG(t), newFakePG(t)
	mux, query := newFakeMux(t, reads, 1, WithMuxTimeouts(0, 200*time.Millisecond))
	pool, _ := newFakeMux(t, writes, 1)
	const sql = "SELECT 5"
	_, err := query(sql)
	require.NoError(t, err)
	mux.conns[0].link.Load().unsetParsed(mux.stmts.get(sql).name, sql)
	reads.locked.Store(sql)
	s := NewReadSplit(mux, pool)
	errs := make([]error, 20)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			var n int
			errs[i] = s.QueryRow(context.Background(), sql).Scan(&n)
		})
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	require.Equal(t, len(errs), writes.ran(sql))
}

func TestReadSplitReconnecting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	reads, writes := newFakePG(t), newFakePG(t)
	defer close(reads.release)
	close(writes.release)
	mux, query := newFakeMux(t, reads, 1)
	pool, _ := newFakeMux(t, writes, 1)
	s := NewReadSplit(mux, pool)
	const inFlight = "SELECT block 1"
	done := make(chan error, 2)
	go func() {
		rows, err := s.Query(ctx, inFlight)
		if err == nil {
			rows.Close()
		}
		done <- err
	}()
	go func() {
		var n int
		done <- s.QueryRow(ctx, inFlight).Scan(&n)
	}()
	require.Eventually(t, func() bool {
		return mux.conns[0].pending.Load() == 2 && reads.ran(inFlight) == 1
	}, 5*time.Second, time.Millisecond)
	reads.refuse.Store(true)
	reads.kill(1)
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	require.Equal(t, 2, writes.ran(inFlight), "reads in flight run again on the pool")

	require.Eventually(t, func() bool {
		_, err := query("SELECT 2")
		return errors.Is(err, ErrMuxUnavailable)
	}, 5*time.Second, time.Millisecond)
	for range 20 {
		var n int
		require.NoError(t, s.QueryRow(ctx, "SELECT 3").Scan(&n))
		require.Equal(t, 3, n)
	}
	require.Equal(t, 20, writes.ran("SELECT 3"), "reads use the pool while the mux has no connection")
}

func TestMuxOpenWhileTableLocked(t *testing.T) {
	t.Parallel()
	f := newFakePG(t)
	f.locked.Store("promotion_rollouts")
	start := time.Now()
	_, query := newFakeMux(t, f, 1, WithMuxTimeouts(0, time.Second))
	require.Less(t, time.Since(start), 5*time.Second, "opening does not wait out lock_timeout for each statement")
	n, err := query("SELECT 4")
	require.NoError(t, err)
	require.Equal(t, 4, n)

	start = time.Now()
	_, err = query("SELECT 1 FROM promotion_rollouts")
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "55P03", pgErr.Code)
	require.GreaterOrEqual(t, time.Since(start), time.Second, "queries keep the configured lock_timeout")
}

func TestMuxErrorClass(t *testing.T) {
	for class, errs := range map[string][]error{
		"unavailable": {fmt.Errorf("%w: %w", ErrMuxUnavailable, context.DeadlineExceeded)},
		"closed":      {ErrMuxClosed},
		"too_large":   {fmt.Errorf("%w: 2 bytes", ErrMuxResultTooLarge)},
		"timeout":     {&pgconn.PgError{Code: "57014"}, &pgconn.PgError{Code: "55P03"}},
		"server":      {&pgconn.PgError{Code: "23505", Severity: "ERROR"}},
		"connection": {
			io.EOF, io.ErrUnexpectedEOF, &pgconn.PgError{Code: "57P01", Severity: "FATAL"},
			fmt.Errorf("%w: %w", ErrMuxResultUnknown, io.ErrUnexpectedEOF),
		},
		"canceled": {context.Canceled, fmt.Errorf("%w: %w", ErrMuxResultUnknown, context.DeadlineExceeded)},
		"other":    {errors.New("cannot encode")},
	} {
		for _, err := range errs {
			require.Equal(t, class, muxErrorClass(err), "%v", err)
		}
	}
	m, query := newFakeMux(t, newFakePG(t), 1)
	closed := m.metrics.errors.WithLabelValues("closed")
	before := testutil.ToFloat64(closed)
	m.Close()
	_, err := query("SELECT 1")
	require.ErrorIs(t, err, ErrMuxClosed)
	require.Equal(t, before+1, testutil.ToFloat64(closed))
}

func TestMuxLeaksNoConnection(t *testing.T) {
	t.Parallel()
	for name, fault := range map[string]func(*fakePG){
		"while replacing": func(*fakePG) {},
		"while a replacement hangs": func(f *fakePG) {
			f.stall.Store(true)
			time.Sleep(30 * time.Millisecond)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakePG(t)
			for i := range 30 {
				f.stall.Store(false)
				m, query := newFakeMux(t, f, 2, WithMuxMaxLifetime(5*time.Millisecond))
				for end := time.Now().Add(time.Duration(i) * time.Millisecond); time.Now().Before(end); {
					_, err := query("SELECT 1")
					require.NoError(t, err)
				}
				fault(f)
				start := time.Now()
				m.Close()
				require.Less(t, time.Since(start), 2*time.Second)
			}
			f.stall.Store(false)
			require.Greater(t, f.opened(), 60, "connections were replaced")
			require.Eventually(t, func() bool { return f.get(func() int { return f.live }) == 0 },
				5*time.Second, 10*time.Millisecond, "every session has ended")
		})
	}
}

func TestMuxRefusesPooler(t *testing.T) {
	f := newFakePG(t)
	f.pooled.Store(true)
	_, err := NewMux(context.Background(), f.dsn(), t.Name(), 2)
	require.ErrorContains(t, err, "direct connection")
	require.Eventually(
		t,
		func() bool { return f.get(func() int { return f.live }) == 0 },
		5*time.Second,
		time.Millisecond,
	)
}
