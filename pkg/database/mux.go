package database

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/trace"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/akuity/kargo/pkg/telemetry"
)

const (
	// muxMaxBatch caps the queries one connection writes at once.
	muxMaxBatch = 128
	// muxMaxInFlight caps the queries written to one connection and not yet
	// answered.
	muxMaxInFlight = 1024
	// muxMaxStatements caps the statements kept prepared. It is below
	// muxMaxInFlight because opening a connection describes them all at once.
	muxMaxStatements = 256
	// muxMaxResult caps the bytes of one result, which is held in memory whole.
	muxMaxResult = 64 << 20
	// muxTimeout bounds a connect, a write, and the time one query runs. It
	// is a last resort against a dead peer: the statement and lock timeouts
	// end slow queries on the server well before it.
	muxTimeout = 30 * time.Second
	// muxOpenLockTimeout is the lock_timeout while a connection prepares its
	// statements. It is short because each statement on a locked table waits
	// for it in turn.
	muxOpenLockTimeout = 50 * time.Millisecond
	// muxStalled is how long a query may run before pick avoids its connection.
	muxStalled = 100 * time.Millisecond
	// muxIdlePing is how long a connection may go without a write before the
	// writer pings it, so a half-open connection is found while idle.
	muxIdlePing = 15 * time.Second
	// muxPingTimeout bounds the wait for a ping's reply.
	muxPingTimeout = 5 * time.Second
	// muxCloseTimeout bounds how long Close waits for queries in flight.
	muxCloseTimeout = 10 * time.Second
	// muxMinBackoff and muxMaxBackoff bound the wait between failed
	// reconnects.
	muxMinBackoff = 100 * time.Millisecond
	muxMaxBackoff = 10 * time.Second
)

// ErrMuxUnavailable is returned for a query that was not sent because no
// connection is open.
var ErrMuxUnavailable = errors.New("database mux connection is reconnecting")

// ErrMuxClosed is returned for a query that was not sent because the Mux is
// closed.
var ErrMuxClosed = errors.New("database mux is closed")

// ErrMuxResultUnknown is returned for a write that was sent and may have
// committed: its caller's context ended, or its connection broke, before the
// result arrived.
var ErrMuxResultUnknown = errors.New("database mux sent the write, but its result is unknown")

// ErrMuxResultTooLarge is returned for a query whose result is over
// muxMaxResult.
var ErrMuxResultTooLarge = errors.New("result is too large for the database mux: use the pool")

// Mux is a DBTX that shares a few connections among all callers. Each
// connection writes queries as they arrive, without waiting for earlier
// results, and each query runs in its own implicit transaction.
// It has no transactions; callers that need one use a pool. It needs a direct
// connection: a transaction pooler such as PgBouncer breaks its prepared
// statements.
type Mux struct {
	conns   []*muxConn
	next    atomic.Uint64
	tracer  *pgxTracer
	metrics *muxMetrics
	stmts   muxStmts

	statementTimeout time.Duration
	lockTimeout      time.Duration
	maxLifetime      time.Duration
	maxResult        int
	closeTimeout     time.Duration

	closeOnce sync.Once
	closing   context.Context // ends when Close starts
	stop      context.CancelFunc
	expired   context.Context // ends when Close stops waiting
	expire    context.CancelFunc
	running   sync.WaitGroup // every goroutine of the Mux
	stopped   chan struct{}  // closed once running is done
}

// MuxOption configures a Mux.
type MuxOption func(*Mux)

// WithMuxTimeouts sets statement_timeout and lock_timeout on every mux
// connection. A slow query delays every query written after it on its
// connection, so the server should end it long before muxTimeout. Zero
// leaves the server's setting.
func WithMuxTimeouts(statement, lock time.Duration) MuxOption {
	return func(m *Mux) {
		m.statementTimeout = statement
		m.lockTimeout = lock
	}
}

// WithMuxMaxLifetime replaces each connection after about d, give or take
// 10%, once a new one is open. The old one answers its queries in flight.
// Zero keeps connections until they break.
func WithMuxMaxLifetime(d time.Duration) MuxOption {
	return func(m *Mux) { m.maxLifetime = d }
}

// NewMux opens size connections to the database at connString.
func NewMux(
	ctx context.Context,
	connString string,
	applicationName string,
	size int,
	opts ...MuxOption,
) (*Mux, error) {
	if size < 1 {
		return nil, fmt.Errorf("mux size must be at least 1, got %d", size)
	}
	poolCfg, err := newPoolConfig(connString, applicationName)
	if err != nil {
		return nil, err
	}
	m := &Mux{
		conns:        make([]*muxConn, 0, size),
		metrics:      newMuxMetrics(applicationName, size),
		maxResult:    muxMaxResult,
		closeTimeout: muxCloseTimeout,
		stopped:      make(chan struct{}),
	}
	m.closing, m.stop = context.WithCancel(context.Background())
	m.expired, m.expire = context.WithCancel(context.Background())
	for _, opt := range opts {
		opt(m)
	}
	for param, d := range map[string]time.Duration{
		"statement_timeout": m.statementTimeout,
		"lock_timeout":      m.lockTimeout,
	} {
		if d <= 0 {
			continue
		}
		if d >= muxTimeout {
			return nil, fmt.Errorf("mux %s must be under %s, got %s", param, muxTimeout, d)
		}
		poolCfg.ConnConfig.RuntimeParams[param] = strconv.FormatInt(d.Milliseconds(), 10)
	}
	if telemetry.CategoryEnabled(telemetry.CategoryDatabase) {
		t := newPgxTracer(poolCfg.ConnConfig)
		m.tracer = &t
	}
	for i := range size {
		c := &muxConn{
			mux:      m,
			id:       strconv.Itoa(i),
			cfg:      poolCfg.ConnConfig,
			typeMap:  pgtype.NewMap(),
			reqs:     make(chan *muxReq, muxMaxBatch),
			inFlight: m.metrics.connInFlight.WithLabelValues(strconv.Itoa(i)),
		}
		l, err := c.open(ctx)
		if err != nil {
			m.Close()
			return nil, err
		}
		c.link.Store(l)
		m.conns = append(m.conns, c)
		m.running.Go(c.run)
	}
	return m, nil
}

// Close stops new queries and fails those not yet sent. It waits up to
// muxCloseTimeout for the queries in flight, ends each session, and returns
// once every goroutine has.
func (m *Mux) Close() {
	m.closeOnce.Do(func() {
		m.stop()
		timer := time.AfterFunc(m.closeTimeout, m.expire)
		m.running.Wait()
		timer.Stop()
		m.expire()
		close(m.stopped)
	})
}

// Exec implements DBTX.
func (m *Mux) Exec(
	ctx context.Context,
	sql string,
	args ...any,
) (pgconn.CommandTag, error) {
	rows := m.do(ctx, sql, args)
	rows.Close()
	return rows.tag, rows.err
}

// Query implements DBTX.
func (m *Mux) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	rows := m.do(ctx, sql, args)
	return rows, rows.err
}

// QueryRow implements DBTX.
func (m *Mux) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return muxRow{rows: m.do(ctx, sql, args)}
}

func (m *Mux) do(ctx context.Context, sql string, args []any) *muxRows {
	if m.tracer != nil {
		ctx = m.tracer.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: sql})
	}
	rows := m.wait(ctx, m.pick().enqueue(ctx, sql, args))
	if m.tracer != nil {
		m.tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{CommandTag: rows.tag, Err: rows.err})
	}
	return rows
}

// SendBatch queues the batch's queries on one connection together. Unlike a
// pgx batch, each query runs in its own implicit transaction, so only reads
// are taken: a batch of writes would lose its atomicity.
func (m *Mux) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	if m.tracer != nil {
		ctx = m.tracer.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{Batch: b})
	}
	reqs := make([]*muxReq, len(b.QueuedQueries))
	br := &muxBatchResults{ctx: ctx, mux: m, batch: b, reqs: reqs, tracer: m.tracer}
	if i := slices.IndexFunc(b.QueuedQueries, func(qq *pgx.QueuedQuery) bool {
		return !isReadOnly(qq.SQL)
	}); i >= 0 {
		err := fmt.Errorf("database mux batches take reads only; query %d writes: use the pool", i)
		for j := range reqs {
			reqs[j] = &muxReq{res: make(chan *muxRows, 1)}
			reqs[j].reply(&muxRows{err: err})
		}
		return br
	}
	c := m.pick()
	for i, qq := range b.QueuedQueries {
		reqs[i] = c.enqueue(ctx, qq.SQL, qq.Arguments)
	}
	return br
}

// wait returns req's result, or why there is none.
func (m *Mux) wait(ctx context.Context, req *muxReq) *muxRows {
	var rows *muxRows
	select {
	case rows = <-req.res:
	case <-ctx.Done():
		if !req.claimed.Swap(true) {
			rows = &muxRows{err: ctx.Err()} // the writer will not send it
			break
		}
		select {
		case rows = <-req.res:
		default:
			rows = &muxRows{err: unanswered(req, ctx.Err())}
		}
	case <-m.stopped:
		select {
		case rows = <-req.res:
		default:
			rows = &muxRows{err: ErrMuxClosed}
		}
	}
	if rows.err != nil {
		m.metrics.errors.WithLabelValues(muxErrorClass(rows.err)).Inc()
	}
	return rows
}

// unanswered returns the error of a query that was sent and got no result
// because of err.
func unanswered(req *muxReq, err error) error {
	if req.describe != nil || isReadOnly(req.sql) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrMuxResultUnknown, err)
}

// muxClassConnection is the metric label of a broken connection's errors.
const muxClassConnection = "connection"

// muxErrorClass returns the metric label of a query's error.
func muxErrorClass(err error) string {
	var pgErr *pgconn.PgError
	var netErr net.Error
	switch {
	case errors.Is(err, ErrMuxUnavailable):
		return "unavailable"
	case errors.Is(err, ErrMuxClosed):
		return "closed"
	case errors.Is(err, ErrMuxResultTooLarge):
		return "too_large"
	case errors.As(err, &pgErr):
		switch {
		case isFatal(pgErr):
			return muxClassConnection
		case pgErr.Code == "57014", pgErr.Code == "55P03":
			return "timeout"
		}
		return "server"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "canceled"
	case errors.As(err, &netErr), errors.Is(err, net.ErrClosed),
		errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return muxClassConnection
	}
	return "other"
}

// isFatal reports whether the server closes the connection after err.
func isFatal(err *pgconn.PgError) bool {
	sev := cmp.Or(err.SeverityUnlocalized, err.Severity)
	return sev == "FATAL" || sev == "PANIC"
}

// pick returns the connection for a new query: an open one before a broken
// one, one whose running query is quick before a stalled one, then the one
// with the fewest queries waiting. It starts from a rotating offset so ties
// spread evenly.
func (m *Mux) pick() *muxConn {
	n := uint64(len(m.conns))
	start := m.next.Add(1)
	now := time.Now().UnixNano()
	var best *muxConn
	var bestRank int
	var bestPending int64
	for i := range n {
		c := m.conns[(start+i)%n]
		l, pending := c.link.Load(), c.pending.Load()
		rank := 2
		if l != nil && l.alive() {
			rank = 0
			if since := l.headSince.Load(); since != 0 && now-since > int64(muxStalled) {
				rank = 1
			}
		}
		if best == nil || rank < bestRank || (rank == bestRank && pending < bestPending) {
			best, bestRank, bestPending = c, rank, pending
		}
	}
	return best
}

// isReadOnly reports whether sql is a plain SELECT, after any leading
// comments. A WITH query may write, so it is not, nor is a SELECT that locks
// rows or creates a table. A function that writes is not detected.
func isReadOnly(sql string) bool {
	for {
		sql = strings.TrimLeft(sql, " \t\r\n")
		switch {
		case strings.HasPrefix(sql, "--"):
			i := strings.IndexByte(sql, '\n')
			if i < 0 {
				return false
			}
			sql = sql[i+1:]
		case strings.HasPrefix(sql, "/*"):
			i := strings.Index(sql, "*/")
			if i < 0 {
				return false
			}
			sql = sql[i+2:]
		default:
			if len(sql) < 6 || !strings.EqualFold(sql[:6], "select") ||
				len(sql) > 6 && isIdent(rune(sql[6])) {
				return false
			}
			prev := ""
			for word := range strings.FieldsFuncSeq(sql, func(r rune) bool {
				return r < utf8.RuneSelf && !isIdent(r)
			}) {
				switch strings.ToLower(word) {
				case "into":
					return false
				case "update", "share", "no", "key":
					if strings.EqualFold(prev, "for") {
						return false
					}
				}
				prev = word
			}
			return true
		}
	}
}

func isIdent(r rune) bool {
	return r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

// muxStmt is a statement's name, the same on every connection, and its
// description, nil until one connection has described it.
type muxStmt struct {
	name string
	sd   *pgconn.StatementDescription
}

// muxStmts holds a Mux's statements by SQL, at most muxMaxStatements. A new
// one beyond that takes over the name of the oldest.
type muxStmts struct {
	mu    sync.Mutex
	bySQL map[string]*muxStmt
	sqls  []string // by number in the name
	next  int      // the oldest, once sqls is full
}

// get returns sql's statement, naming it on first use.
func (s *muxStmts) get(sql string) muxStmt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *s.getLocked(sql)
}

func (s *muxStmts) getLocked(sql string) *muxStmt {
	if st, ok := s.bySQL[sql]; ok {
		return st
	}
	if s.bySQL == nil {
		s.bySQL = map[string]*muxStmt{}
	}
	n := len(s.sqls)
	if n < muxMaxStatements {
		s.sqls = append(s.sqls, sql)
	} else {
		n = s.next
		s.next = (n + 1) % muxMaxStatements
		delete(s.bySQL, s.sqls[n])
		s.sqls[n] = sql
	}
	st := &muxStmt{name: "kargo_mux_" + strconv.Itoa(n)}
	s.bySQL[sql] = st
	return st
}

// invalidate forgets sql's description, so the next use describes it again.
func (s *muxStmts) invalidate(sql string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.bySQL[sql]; ok {
		st.sd = nil
	}
}

func (s *muxStmts) set(sql string, sd *pgconn.StatementDescription) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getLocked(sql).sd = sd
}

// all returns the SQL of sqls and of the other statements held.
func (s *muxStmts) all(sqls []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sql := range sqls {
		s.getLocked(sql)
	}
	return slices.Clone(s.sqls)
}

type muxReq struct {
	ctx      context.Context
	name     string // the statement's, once written
	sql      string
	args     []any
	fields   []pgconn.FieldDescription
	describe *pgconn.StatementDescription // set for a describe
	res      chan *muxRows
	enqueued time.Time
	sent     time.Time
	parse    bool          // its Parse is in the same write
	ping     bool          // a bare Sync, to check the connection
	timeout  time.Duration // how long it may run; muxTimeout if zero
	conn     *muxConn      // set when the query counts toward conn.pending

	// claimed is set by the writer to send the query, or by the caller to
	// give it up; whoever is first decides whether it is sent.
	claimed atomic.Bool
}

// reply hands rows to the query's waiter and stops counting it as pending.
func (r *muxReq) reply(rows *muxRows) {
	if r.conn != nil {
		r.conn.pending.Add(-1)
		r.conn = nil
	}
	r.res <- rows
}

// muxConn is one connection. Its writer goroutine sends each query as it
// arrives; a reader goroutine per link matches results to queries in order.
type muxConn struct {
	mux     *Mux
	id      string // its metric label
	cfg     *pgx.ConnConfig
	typeMap *pgtype.Map
	eqb     pgx.ExtendedQueryBuilder
	buf     []byte
	reqs    chan *muxReq

	// pending counts callers' queries enqueued and not yet answered; pick
	// reads it.
	pending atomic.Int64
	// link takes new queries; nil while there is none. Only the writer sets
	// it; pick reads it.
	link     atomic.Pointer[muxLink]
	inFlight prometheus.Gauge

	// Writer only.
	opening  chan muxOpened // the next link, while one is being opened
	held     []*muxReq      // queries waiting for opening, with no link
	state    string
	failures int       // reconnects failed in a row
	retryAt  time.Time // no reconnect before this
	lastErr  error     // the last reconnect's error
}

// muxOpened is the outcome of opening a link.
type muxOpened struct {
	link *muxLink
	err  error
}

// muxLink is one open connection; a reconnect opens another.
type muxLink struct {
	nc       net.Conn
	fe       *pgproto3.Frontend
	inflight chan *muxReq // written queries in order; the writer sends and closes
	dead     chan struct{}
	deadOnce sync.Once
	unhook   func() bool // stops waiting for the Mux's expired

	parsedMu sync.Mutex
	parsed   map[string]string // the SQL parsed on this link, by statement name

	mu       sync.Mutex
	waiting  int  // queries pushed and not yet answered
	finished bool // no more are pushed

	// headSince is when the query being answered reached the head of the
	// queue, in Unix nanoseconds; 0 while idle. pick reads it.
	headSince atomic.Int64

	// Writer only.
	retireAt  time.Time // when to replace the link; zero for never
	lastWrite time.Time
}

func (l *muxLink) kill() {
	l.deadOnce.Do(func() {
		close(l.dead)
		_ = l.nc.Close()
	})
}

func (l *muxLink) alive() bool {
	select {
	case <-l.dead:
		return false
	default:
		return true
	}
}

// push hands req to the reader.
func (l *muxLink) push(req *muxReq) {
	l.mu.Lock()
	l.waiting++
	if l.waiting == 1 {
		l.startHead(req)
	}
	l.mu.Unlock()
	l.inflight <- req
}

// startHead starts the clock of the query at the head of the queue. The time
// it spent behind others does not count.
func (l *muxLink) startHead(req *muxReq) {
	now := time.Now()
	l.headSince.Store(now.UnixNano())
	_ = l.nc.SetReadDeadline(now.Add(cmp.Or(req.timeout, muxTimeout)))
}

// first returns the query that a message on an idle link answers, or nil if
// none was sent. Reader only.
func (l *muxLink) first() *muxReq {
	l.mu.Lock()
	idle := l.waiting == 0
	l.mu.Unlock()
	if idle {
		return nil
	}
	return <-l.inflight
}

// advance moves past an answered query to the next, nil if there is none
// yet. ok is false once the link is finished and has none left. Reader only.
func (l *muxLink) advance() (req *muxReq, ok bool) {
	l.mu.Lock()
	l.waiting--
	if l.waiting == 0 {
		l.headSince.Store(0)
		_ = l.nc.SetReadDeadline(time.Time{})
		ok = !l.finished
		l.mu.Unlock()
		return nil, ok
	}
	l.mu.Unlock()
	req = <-l.inflight
	l.startHead(req)
	return req, true
}

// finish ends writing to l and its session. The reader answers the queries
// in flight, then closes it.
func (l *muxLink) finish() {
	l.mu.Lock()
	if l.finished {
		l.mu.Unlock()
		return
	}
	l.finished = true
	idle := l.waiting == 0
	l.mu.Unlock()
	if buf, err := (&pgproto3.Terminate{}).Encode(nil); err == nil && l.alive() {
		_ = l.nc.SetWriteDeadline(time.Now().Add(muxPingTimeout))
		_, _ = l.nc.Write(buf)
	}
	close(l.inflight)
	if idle {
		l.kill()
	}
}

func (l *muxLink) isParsed(name, sql string) bool {
	l.parsedMu.Lock()
	defer l.parsedMu.Unlock()
	return l.parsed[name] == sql
}

func (l *muxLink) setParsed(name, sql string) {
	l.parsedMu.Lock()
	defer l.parsedMu.Unlock()
	l.parsed[name] = sql
}

// unsetParsed marks sql as not parsed, unless name has another statement now.
func (l *muxLink) unsetParsed(name, sql string) {
	l.parsedMu.Lock()
	defer l.parsedMu.Unlock()
	if l.parsed[name] == sql {
		delete(l.parsed, name)
	}
}

// open connects, then prepares every known statement before live traffic. One
// on a locked table is left for its first use.
func (c *muxConn) open(ctx context.Context) (*muxLink, error) {
	conn, err := pgx.ConnectConfig(ctx, c.cfg.Copy())
	if err != nil {
		return nil, fmt.Errorf("error connecting to database: %w", err)
	}
	if err = checkDirect(ctx, conn.PgConn()); err != nil {
		_ = conn.Close(ctx)
		return nil, err
	}
	setTimeout := fmt.Sprintf("SET lock_timeout = %d", muxOpenLockTimeout.Milliseconds())
	if _, err = conn.PgConn().Exec(ctx, setTimeout).ReadAll(); err != nil {
		_ = conn.Close(ctx)
		return nil, fmt.Errorf("error setting lock_timeout: %w", err)
	}
	if err = conn.PgConn().SyncConn(ctx); err != nil {
		_ = conn.Close(ctx)
		return nil, err
	}
	hc, err := conn.PgConn().Hijack()
	if err != nil {
		_ = conn.Close(ctx)
		return nil, err
	}
	l := &muxLink{
		nc:       hc.Conn,
		fe:       pgproto3.NewFrontend(hc.Conn, io.Discard),
		parsed:   map[string]string{},
		inflight: make(chan *muxReq, muxMaxInFlight),
		dead:     make(chan struct{}),
	}
	l.unhook = context.AfterFunc(c.mux.expired, l.kill)
	c.mux.running.Go(func() { c.read(l) })
	abort := context.AfterFunc(ctx, l.kill)
	defer abort()
	if c.mux.maxLifetime > 0 {
		jitter := 0.9 + 0.2*rand.Float64() // nolint: gosec
		l.retireAt = time.Now().Add(time.Duration(float64(c.mux.maxLifetime) * jitter))
	}
	sqls := c.mux.stmts.all(muxStatements)
	reqs := make([]*muxReq, len(sqls))
	buf := []byte{}
	for i, sql := range sqls {
		reqs[i] = c.describeReq(sql)
		if buf, err = appendDescribe(buf, reqs[i].name, sql); err != nil {
			c.drop(l)
			return nil, err
		}
	}
	if buf, err = (&pgproto3.Query{String: "RESET lock_timeout"}).Encode(buf); err != nil {
		c.drop(l)
		return nil, err
	}
	reset := &muxReq{
		ctx:      context.Background(),
		describe: &pgconn.StatementDescription{},
		res:      make(chan *muxRows, 1),
	}
	if err = c.write(l, buf, append(reqs, reset)); err != nil {
		return nil, err
	}
	c.mux.metrics.describes.WithLabelValues("open").Add(float64(len(reqs)))
	for _, req := range reqs {
		rows := <-req.res
		if rows.err != nil {
			if !l.alive() {
				c.drop(l)
				return nil, cmp.Or(ctx.Err(), rows.err)
			}
			c.mux.metrics.describes.WithLabelValues("failed").Inc()
			continue
		}
		c.mux.stmts.set(req.sql, req.describe)
		l.setParsed(req.name, req.sql)
	}
	if rows := <-reset.res; rows.err != nil {
		c.drop(l)
		return nil, cmp.Or(ctx.Err(), fmt.Errorf("error resetting lock_timeout: %w", rows.err))
	}
	if !abort() {
		c.drop(l)
		return nil, ctx.Err()
	}
	return l, nil
}

// checkDirect fails if a pooler sits between conn and the server: the
// process ID a pooler hands out is not the server's.
func checkDirect(ctx context.Context, conn *pgconn.PgConn) error {
	res, err := conn.Exec(ctx, "SELECT pg_backend_pid()").ReadAll()
	if err != nil {
		return fmt.Errorf("error reading the server's process ID: %w", err)
	}
	if len(res) == 1 && len(res[0].Rows) == 1 &&
		string(res[0].Rows[0][0]) == strconv.FormatUint(uint64(conn.PID()), 10) {
		return nil
	}
	return errors.New("the database mux needs a direct connection to Postgres, " +
		"but a pooler such as PgBouncer or RDS Proxy is in between: " +
		"unset DATABASE_MUX_CONNS or connect to Postgres directly")
}

// drop closes l and stops using it.
func (c *muxConn) drop(l *muxLink) {
	l.kill()
	l.finish()
	c.link.CompareAndSwap(l, nil)
}

func (c *muxConn) describeReq(sql string) *muxReq {
	name := c.mux.stmts.get(sql).name
	return &muxReq{
		ctx:      context.Background(),
		name:     name,
		sql:      sql,
		describe: &pgconn.StatementDescription{Name: name, SQL: sql},
		res:      make(chan *muxRows, 1),
	}
}

func (c *muxConn) enqueue(ctx context.Context, sql string, args []any) *muxReq {
	req := &muxReq{
		ctx:      ctx,
		sql:      sql,
		args:     args,
		res:      make(chan *muxRows, 1),
		enqueued: time.Now(),
		conn:     c,
	}
	c.pending.Add(1)
	if c.mux.closing.Err() != nil {
		req.reply(&muxRows{err: ErrMuxClosed})
		return req
	}
	select {
	case c.reqs <- req:
	case <-ctx.Done():
		req.reply(&muxRows{err: ctx.Err()})
	case <-c.mux.closing.Done():
		req.reply(&muxRows{err: ErrMuxClosed})
	}
	return req
}

func (c *muxConn) run() {
	defer c.shutdown()
	batch := make([]*muxReq, 0, muxMaxBatch)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		reqs := c.reqs
		var dead chan struct{}
		if l := c.refresh(); l != nil {
			dead = l.dead
		} else if len(c.held) >= muxMaxBatch {
			reqs = nil
		}
		select {
		case <-c.mux.closing.Done():
			return
		case <-dead:
		case o := <-c.opening:
			c.opened(o)
		case <-tick.C:
			c.ping()
		case req := <-reqs:
			batch = append(batch[:0], req)
		fill:
			for len(batch) < muxMaxBatch {
				select {
				case req := <-c.reqs:
					batch = append(batch, req)
				default:
					break fill
				}
			}
			c.send(batch)
		}
	}
}

// shutdown fails the queries not sent and ends the connection's session. The
// Mux then waits for the readers.
func (c *muxConn) shutdown() {
	for {
		select {
		case req := <-c.reqs:
			c.held = append(c.held, req)
			continue
		default:
		}
		break
	}
	failAll(c.held, ErrMuxClosed)
	if l := c.link.Swap(nil); l != nil {
		l.finish()
	}
	if c.opening != nil {
		if o := <-c.opening; o.link != nil {
			o.link.finish()
		}
	}
	c.setState("closed")
}

// refresh returns the live link, nil if there is none, and starts opening
// another if it is broken or old. The old one serves until the new one is
// open. After a failure it waits, with jittered exponential backoff.
func (c *muxConn) refresh() *muxLink {
	l := c.link.Load()
	if l != nil && !l.alive() {
		c.drop(l)
		l = nil
	}
	now := time.Now()
	old := l == nil || !l.retireAt.IsZero() && now.After(l.retireAt)
	if old && c.opening == nil && !now.Before(c.retryAt) {
		opening := make(chan muxOpened, 1)
		c.opening = opening
		c.mux.running.Go(func() {
			ctx, cancel := context.WithTimeout(c.mux.closing, muxTimeout)
			defer cancel()
			next, err := c.open(ctx)
			opening <- muxOpened{link: next, err: err}
		})
	}
	switch {
	case l == nil:
		c.setState("reconnecting")
	case c.opening != nil:
		c.setState("replacing")
	default:
		c.setState("open")
	}
	return l
}

// opened takes the outcome of opening a link.
func (c *muxConn) opened(o muxOpened) {
	c.opening = nil
	if o.err != nil {
		c.failures++
		backoff := min(muxMinBackoff<<min(c.failures-1, 16), muxMaxBackoff)
		backoff = time.Duration(float64(backoff) * (0.5 + rand.Float64())) // nolint: gosec
		c.retryAt = time.Now().Add(backoff)
		c.lastErr = o.err
		c.mux.metrics.reconnects.WithLabelValues("failed").Inc()
	} else {
		c.failures, c.retryAt, c.lastErr = 0, time.Time{}, nil
		reason := "broken"
		if old := c.link.Swap(o.link); old != nil {
			if old.alive() {
				reason = "replaced"
			}
			old.finish()
		}
		c.mux.metrics.reconnects.WithLabelValues(reason).Inc()
	}
	held := c.held
	c.held = nil
	c.send(held)
}

func (c *muxConn) setState(state string) {
	if state == c.state {
		return
	}
	if c.state != "" {
		c.mux.metrics.connState.WithLabelValues(c.id, c.state).Set(0)
	}
	c.state = state
	c.mux.metrics.connState.WithLabelValues(c.id, state).Set(1)
}

// place finds another way for a query that was not sent: an open connection,
// or this one's next link. With neither, the query fails.
func (c *muxConn) place(req *muxReq) {
	if other := c.mux.pick(); other != c {
		if l := other.link.Load(); l != nil && l.alive() {
			req.conn = other
			other.pending.Add(1)
			select {
			case other.reqs <- req:
				c.pending.Add(-1)
				return
			default:
				other.pending.Add(-1)
				req.conn = c
			}
		}
	}
	if c.opening != nil {
		c.held = append(c.held, req)
		return
	}
	req.reply(&muxRows{err: fmt.Errorf("%w: %v", ErrMuxUnavailable, c.lastErr)})
}

// send writes batch in one write, each query with its own Sync so a failed
// query fails alone.
func (c *muxConn) send(batch []*muxReq) {
	l := c.refresh()
	if l == nil {
		for _, req := range batch {
			c.place(req)
		}
		return
	}
	c.buf = c.buf[:0]
	sent := make([]*muxReq, 0, len(batch))
	for i, req := range batch {
		if err := req.ctx.Err(); err != nil || req.claimed.Swap(true) {
			req.reply(&muxRows{err: err}) // nobody waits; this stops counting it
			continue
		}
		var err error
		st := c.mux.stmts.get(req.sql)
		if st.sd == nil {
			// Written first: the describe may take over a name that a query in
			// buf uses.
			if err = c.flush(l, sent); err == nil {
				st, err = c.describe(l, req.sql)
			}
			sent = sent[:0]
		}
		if err != nil && !l.alive() {
			c.refresh()
			req.claimed.Store(false)
			for _, req := range batch[i:] {
				c.place(req)
			}
			return
		}
		if err == nil {
			err = c.appendQuery(l, st, req)
		}
		if err != nil {
			req.reply(&muxRows{err: err})
			continue
		}
		sent = append(sent, req)
	}
	_ = c.flush(l, sent)
}

// flush writes the queries in buf, which are reqs.
func (c *muxConn) flush(l *muxLink, reqs []*muxReq) error {
	if len(reqs) == 0 {
		return nil
	}
	err := c.write(l, c.buf, reqs)
	c.buf = c.buf[:0]
	if err != nil {
		return err
	}
	c.mux.metrics.batchSize.Observe(float64(len(reqs)))
	c.mux.metrics.inFlight.Observe(float64(len(l.inflight)))
	return nil
}

// ping checks an idle link, so a half-open one is found before a query waits
// on it.
func (c *muxConn) ping() {
	l := c.link.Load()
	if l == nil || time.Since(l.lastWrite) < muxIdlePing {
		return
	}
	buf, err := (&pgproto3.Sync{}).Encode(nil)
	if err != nil {
		return
	}
	ping := &muxReq{ctx: context.Background(), ping: true, timeout: muxPingTimeout, res: make(chan *muxRows, 1)}
	_ = c.write(l, buf, []*muxReq{ping})
}

// describe prepares sql on l and returns its statement, at the cost of a
// round trip.
func (c *muxConn) describe(l *muxLink, sql string) (muxStmt, error) {
	c.mux.metrics.describes.WithLabelValues("hot").Inc()
	req := c.describeReq(sql)
	buf, err := appendDescribe(nil, req.name, sql)
	if err != nil {
		return muxStmt{}, err
	}
	if err = c.write(l, buf, []*muxReq{req}); err != nil {
		return muxStmt{}, err
	}
	if rows := <-req.res; rows.err != nil {
		return muxStmt{}, rows.err
	}
	c.mux.stmts.set(sql, req.describe)
	l.setParsed(req.name, sql)
	return muxStmt{name: req.name, sd: req.describe}, nil
}

// appendQuery encodes req into c.buf: a Parse if l lacks the statement, then
// Bind, Execute and Sync.
func (c *muxConn) appendQuery(l *muxLink, st muxStmt, req *muxReq) error {
	if err := c.eqb.Build(c.typeMap, st.sd, req.args); err != nil {
		return err
	}
	start := len(c.buf)
	buf := c.buf
	var err error
	parse := !l.isParsed(st.name, req.sql)
	if parse {
		// Closing a statement that doesn't exist is not an error, and one left
		// from before a schema change or a failed Parse must go first.
		buf, err = (&pgproto3.Close{ObjectType: 'S', Name: st.name}).Encode(buf)
		if err == nil {
			buf, err = (&pgproto3.Parse{Name: st.name, Query: req.sql, ParameterOIDs: st.sd.ParamOIDs}).Encode(buf)
		}
	}
	if err == nil {
		buf, err = (&pgproto3.Bind{
			PreparedStatement:    st.name,
			ParameterFormatCodes: c.eqb.ParamFormats,
			Parameters:           c.eqb.ParamValues,
			ResultFormatCodes:    c.eqb.ResultFormats,
		}).Encode(buf)
	}
	if err == nil {
		buf, err = (&pgproto3.Execute{}).Encode(buf)
	}
	if err == nil {
		buf, err = (&pgproto3.Sync{}).Encode(buf)
	}
	if err != nil {
		c.buf = buf[:start]
		return err
	}
	c.buf = buf
	req.name = st.name
	req.fields = resultFields(st.sd.Fields, c.eqb.ResultFormats)
	req.parse = parse
	// Marked now so later queries in this write skip the Parse; the reader
	// unmarks it if the Parse fails.
	l.setParsed(st.name, req.sql)
	return nil
}

// write hands reqs to l's reader, then sends buf, which holds them in the
// same order. The reader must read results while the write is still going:
// otherwise a large write can block on a server that has stopped reading
// because nobody reads its results.
func (c *muxConn) write(l *muxLink, buf []byte, reqs []*muxReq) error {
	now := time.Now()
	c.inFlight.Add(float64(len(reqs)))
	for _, req := range reqs {
		req.sent = now
		if req.describe == nil && !req.ping {
			c.mux.metrics.queueSeconds.Observe(now.Sub(req.enqueued).Seconds())
			trace.SpanFromContext(req.ctx).AddEvent("sent")
		}
		l.push(req)
	}
	l.lastWrite = now
	_ = l.nc.SetWriteDeadline(now.Add(muxTimeout))
	if _, err := l.nc.Write(buf); err != nil {
		// The reader fails every query in flight once the link is closed.
		c.drop(l)
		return err
	}
	return nil
}

// read answers l's queries in the order they were written, until l is
// finished or breaks. It also reads while l is idle, to notice the server
// closing it.
func (c *muxConn) read(l *muxLink) {
	defer l.unhook()
	defer l.kill()
	var req *muxReq // the query at the head of the queue; nil while idle
	for ok := true; ok; req, ok = l.advance() {
		var rows *muxRows
		var parsed bool
		var fatal error
		req, rows, parsed, fatal = c.readResult(l, req)
		if fatal != nil {
			l.kill() // before the replies, so the callers' next queries avoid l
			if req != nil {
				c.inFlight.Dec()
				req.reply(&muxRows{err: unanswered(req, fatal)})
			}
			for req := range l.inflight {
				c.inFlight.Dec()
				req.reply(&muxRows{err: unanswered(req, fatal)})
			}
			return
		}
		if req.describe == nil && !req.ping {
			c.mux.metrics.roundTripSeconds.Observe(time.Since(req.sent).Seconds())
		}
		if req.parse && !parsed {
			l.unsetParsed(req.name, req.sql)
		}
		var pgErr *pgconn.PgError
		if errors.As(rows.err, &pgErr) && (pgErr.Code == "0A000" || pgErr.Code == "26000") {
			// A schema change made the statement's plan or description stale,
			// or the statement is gone: describe and parse it again.
			l.unsetParsed(req.name, req.sql)
			c.mux.stmts.invalidate(req.sql)
		}
		c.inFlight.Dec()
		req.reply(rows)
	}
}

// readResult reads messages up to the ReadyForQuery of req or, if req is nil,
// of the next query, which it returns. parsed reports a ParseComplete. fatal
// is set when the connection can no longer be used.
func (c *muxConn) readResult(l *muxLink, req *muxReq) (_ *muxReq, rows *muxRows, parsed bool, fatal error) {
	rows = &muxRows{}
	size := 0
	for {
		msg, err := l.fe.Receive()
		if err != nil {
			return req, rows, parsed, err
		}
		switch msg.(type) {
		case *pgproto3.NoticeResponse, *pgproto3.ParameterStatus, *pgproto3.NotificationResponse:
			continue
		}
		if req == nil {
			req = l.first()
		}
		if msg, ok := msg.(*pgproto3.ErrorResponse); ok {
			pgErr := pgconn.ErrorResponseToPgError(msg)
			if req == nil || isFatal(pgErr) {
				return req, rows, parsed, pgErr
			}
			rows.err = pgErr
			continue
		}
		if req == nil {
			return req, rows, parsed, fmt.Errorf("unexpected message %T on an idle connection", msg)
		}
		switch msg := msg.(type) {
		case *pgproto3.ReadyForQuery:
			rows.fields = req.fields
			if size > c.mux.maxResult && rows.err == nil {
				rows.err = fmt.Errorf("%w: %d bytes, over %d", ErrMuxResultTooLarge, size, c.mux.maxResult)
			}
			return req, rows, parsed, nil
		case *pgproto3.ParseComplete:
			parsed = true
		case *pgproto3.DataRow:
			for _, v := range msg.Values {
				size += len(v)
			}
			if size > c.mux.maxResult {
				rows.rows = nil
				continue
			}
			row := make([][]byte, len(msg.Values))
			for i, v := range msg.Values {
				row[i] = bytes.Clone(v)
			}
			rows.rows = append(rows.rows, row)
		case *pgproto3.CommandComplete:
			rows.tag = pgconn.NewCommandTag(string(msg.CommandTag))
		case *pgproto3.ParameterDescription:
			req.describe.ParamOIDs = slices.Clone(msg.ParameterOIDs)
		case *pgproto3.RowDescription:
			req.describe.Fields = fieldDescriptions(msg)
		case *pgproto3.BindComplete, *pgproto3.CloseComplete, *pgproto3.NoData,
			*pgproto3.EmptyQueryResponse:
		default:
			return req, rows, parsed, fmt.Errorf("unexpected message %T", msg)
		}
	}
}

func appendDescribe(buf []byte, name, sql string) ([]byte, error) {
	buf, err := (&pgproto3.Close{ObjectType: 'S', Name: name}).Encode(buf)
	if err == nil {
		buf, err = (&pgproto3.Parse{Name: name, Query: sql}).Encode(buf)
	}
	if err == nil {
		buf, err = (&pgproto3.Describe{ObjectType: 'S', Name: name}).Encode(buf)
	}
	if err == nil {
		buf, err = (&pgproto3.Sync{}).Encode(buf)
	}
	return buf, err
}

func fieldDescriptions(msg *pgproto3.RowDescription) []pgconn.FieldDescription {
	fields := make([]pgconn.FieldDescription, len(msg.Fields))
	for i, f := range msg.Fields {
		fields[i] = pgconn.FieldDescription{
			Name:                 string(f.Name),
			TableOID:             f.TableOID,
			TableAttributeNumber: f.TableAttributeNumber,
			DataTypeOID:          f.DataTypeOID,
			DataTypeSize:         f.DataTypeSize,
			TypeModifier:         f.TypeModifier,
			Format:               f.Format,
		}
	}
	return fields
}

// resultFields returns fields with the formats results are requested in:
// one per field, one for all, or none for text.
func resultFields(fields []pgconn.FieldDescription, formats []int16) []pgconn.FieldDescription {
	out := slices.Clone(fields)
	for i := range out {
		switch len(formats) {
		case 0:
			out[i].Format = pgtype.TextFormatCode
		case 1:
			out[i].Format = formats[0]
		default:
			out[i].Format = formats[i]
		}
	}
	return out
}

func failAll(reqs []*muxReq, err error) {
	for _, req := range reqs {
		req.reply(&muxRows{err: err})
	}
}

// typeMaps holds the maps callers decode rows with; a pgtype.Map is not safe
// for concurrent use.
var typeMaps = sync.Pool{New: func() any { return pgtype.NewMap() }}

// muxRows is a fully read result, implementing pgx.Rows.
type muxRows struct {
	typeMap *pgtype.Map
	fields  []pgconn.FieldDescription
	rows    [][][]byte
	tag     pgconn.CommandTag
	err     error
	i       int
	closed  bool
}

func (r *muxRows) Close() {
	if r.closed {
		return
	}
	r.closed = true
	if r.typeMap != nil {
		typeMaps.Put(r.typeMap)
		r.typeMap = nil
	}
}

func (r *muxRows) Err() error { return r.err }

func (r *muxRows) CommandTag() pgconn.CommandTag { return r.tag }

func (r *muxRows) FieldDescriptions() []pgconn.FieldDescription { return r.fields }

func (r *muxRows) Next() bool {
	if r.closed || r.err != nil || r.i >= len(r.rows) {
		r.Close()
		return false
	}
	r.i++
	return true
}

func (r *muxRows) Scan(dest ...any) error {
	if r.i == 0 || r.closed {
		return errors.New("scan called without a current row")
	}
	if err := pgx.ScanRow(r.TypeMap(), r.fields, r.rows[r.i-1], dest...); err != nil {
		r.err = err
		r.Close()
		return err
	}
	return nil
}

func (r *muxRows) Values() ([]any, error) {
	if r.i == 0 || r.closed {
		return nil, errors.New("values called without a current row")
	}
	typeMap := r.TypeMap()
	raw := r.rows[r.i-1]
	vals := make([]any, len(r.fields))
	for i, fd := range r.fields {
		if raw[i] == nil {
			continue
		}
		dt, ok := typeMap.TypeForOID(fd.DataTypeOID)
		if !ok {
			if fd.Format == pgtype.TextFormatCode {
				vals[i] = string(raw[i])
			} else {
				vals[i] = raw[i]
			}
			continue
		}
		v, err := dt.Codec.DecodeValue(typeMap, fd.DataTypeOID, fd.Format, raw[i])
		if err != nil {
			return nil, err
		}
		vals[i] = v
	}
	return vals, nil
}

func (r *muxRows) RawValues() [][]byte {
	if r.i == 0 || r.i > len(r.rows) {
		return nil
	}
	return r.rows[r.i-1]
}

func (r *muxRows) Conn() *pgx.Conn { return nil }

func (r *muxRows) TypeMap() *pgtype.Map {
	if r.typeMap == nil {
		r.typeMap, _ = typeMaps.Get().(*pgtype.Map)
	}
	return r.typeMap
}

// muxRow is the pgx.Row of QueryRow.
type muxRow struct {
	rows *muxRows
}

func (r muxRow) Scan(dest ...any) error {
	defer r.rows.Close()
	if r.rows.err != nil {
		return r.rows.err
	}
	if !r.rows.Next() {
		if r.rows.err != nil {
			return r.rows.err
		}
		return pgx.ErrNoRows
	}
	return r.rows.Scan(dest...)
}

// muxBatchResults is the pgx.BatchResults of SendBatch.
type muxBatchResults struct {
	ctx    context.Context
	mux    *Mux
	batch  *pgx.Batch
	reqs   []*muxReq
	i      int
	closed bool
	err    error
	tracer *pgxTracer
}

func (br *muxBatchResults) next() *muxRows {
	if br.i >= len(br.reqs) {
		return &muxRows{err: errors.New("no more results in batch")}
	}
	rows := br.mux.wait(br.ctx, br.reqs[br.i])
	br.i++
	return rows
}

func (br *muxBatchResults) Exec() (pgconn.CommandTag, error) {
	rows := br.next()
	rows.Close()
	return rows.tag, rows.err
}

func (br *muxBatchResults) Query() (pgx.Rows, error) {
	rows := br.next()
	return rows, rows.err
}

func (br *muxBatchResults) QueryRow() pgx.Row {
	return muxRow{rows: br.next()}
}

// Close runs the callbacks of the queries not yet read and returns the first
// error.
func (br *muxBatchResults) Close() error {
	if br.closed {
		return br.err
	}
	br.closed = true
	for br.i < len(br.reqs) {
		qq := br.batch.QueuedQueries[br.i]
		at := br.i
		var err error
		if qq.Fn != nil {
			err = qq.Fn(br)
		}
		if br.i == at {
			_, execErr := br.Exec()
			if err == nil {
				err = execErr
			}
		}
		if err != nil && br.err == nil {
			br.err = err
		}
	}
	if br.tracer != nil {
		br.tracer.TraceBatchEnd(br.ctx, nil, pgx.TraceBatchEndData{Err: br.err})
	}
	return br.err
}

func (br *muxBatchResults) Tx() pgx.Tx { return nil }

// muxMetrics are the Mux's Prometheus metrics, labeled by application.
type muxMetrics struct {
	queueSeconds     prometheus.Observer
	batchSize        prometheus.Observer
	inFlight         prometheus.Observer
	roundTripSeconds prometheus.Observer
	reconnects       *prometheus.CounterVec
	describes        *prometheus.CounterVec
	errors           *prometheus.CounterVec
	connInFlight     *prometheus.GaugeVec
	connState        *prometheus.GaugeVec
}

func newMuxMetrics(application string, size int) *muxMetrics {
	labels := prometheus.Labels{"application": application}
	seconds := prometheus.ExponentialBucketsRange(0.0005, 30, 48)
	m := &muxMetrics{
		queueSeconds: registered(prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:        "kargo_db_mux_queue_seconds",
			Help:        "Time a query waits before it is written.",
			ConstLabels: labels,
			Buckets:     seconds,
		})),
		batchSize: registered(prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:        "kargo_db_mux_batch_size",
			Help:        "Queries written to a connection at once.",
			ConstLabels: labels,
			Buckets:     prometheus.ExponentialBuckets(1, 2, 8),
		})),
		inFlight: registered(prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:        "kargo_db_mux_in_flight",
			Help:        "Queries written to a connection and not yet answered, after a write.",
			ConstLabels: labels,
			Buckets:     prometheus.ExponentialBuckets(1, 2, 11),
		})),
		roundTripSeconds: registered(prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:        "kargo_db_mux_round_trip_seconds",
			Help:        "Time from writing a query to reading its result.",
			ConstLabels: labels,
			Buckets:     seconds,
		})),
		reconnects: registered(prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kargo_db_mux_reconnects_total",
			Help: "Connections opened again, by reason: broken, or replaced at its lifetime. " +
				"Reason failed counts attempts that opened none.",
			ConstLabels: labels,
		}, []string{"reason"})),
		describes: registered(prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "kargo_db_mux_describes_total",
			Help:        "Statements described: path open when a connection opens, hot on a query's path.",
			ConstLabels: labels,
		}, []string{"path"})),
		errors: registered(prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "kargo_db_mux_errors_total",
			Help:        "Queries that failed, by class.",
			ConstLabels: labels,
		}, []string{"class"})),
		connInFlight: registered(prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "kargo_db_mux_conn_in_flight",
			Help:        "Queries written to each connection and not yet answered.",
			ConstLabels: labels,
		}, []string{"conn"})),
		connState: registered(prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "kargo_db_mux_conn_state",
			Help:        "1 for each connection's state: open, replacing, reconnecting or closed.",
			ConstLabels: labels,
		}, []string{"conn", "state"})),
	}
	registered(prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "kargo_db_mux_conns",
		Help:        "Connections the mux shares.",
		ConstLabels: labels,
	})).Set(float64(size))
	return m
}

// registered registers c, or returns the collector already registered under
// its name and labels.
func registered[C prometheus.Collector](c C) C {
	if err := ctrlmetrics.Registry.Register(c); err != nil {
		var are prometheus.AlreadyRegisteredError
		if errors.As(err, &are) {
			if existing, ok := are.ExistingCollector.(C); ok {
				return existing
			}
		}
	}
	return c
}
