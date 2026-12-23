package database

import (
	"context"
	"encoding/binary"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// fakePG is a server that answers each query with one int: "SELECT pid" with
// the connection's number, counted from 1, and any other with the number the
// query ends in. A query holding "block" waits for release first; one holding
// "big" answers fakeBig bytes instead.
type fakePG struct {
	net.Listener
	refuse  atomic.Bool  // close new connections at once
	stall   atomic.Bool  // answer no Describe
	pooled  atomic.Bool  // report another process ID than the session's, as a pooler does
	errCode atomic.Value // a string: fail every query with this code
	release chan struct{}

	mu         sync.Mutex
	conns      []net.Conn
	live       int
	terminated int
	executed   map[string]int
}

const fakeBig = 16 << 20

func newFakePG(t *testing.T) *fakePG {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	f := &fakePG{Listener: ln, release: make(chan struct{}), executed: map[string]int{}}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if f.refuse.Load() {
				_ = c.Close()
				continue
			}
			f.mu.Lock()
			f.conns = append(f.conns, c)
			f.live++
			pid := len(f.conns)
			f.mu.Unlock()
			go func() {
				f.serve(c, pid)
				_ = c.Close()
				f.mu.Lock()
				f.live--
				f.mu.Unlock()
			}()
		}
	}()
	return f
}

// get returns read's result under f's lock.
func (f *fakePG) get(read func() int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return read()
}

// ran returns how often sql has started.
func (f *fakePG) ran(sql string) int { return f.get(func() int { return f.executed[sql] }) }

func (f *fakePG) opened() int { return f.get(func() int { return len(f.conns) }) }

func (f *fakePG) kill(pid int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.conns[pid-1].Close()
}

func (f *fakePG) serve(c net.Conn, pid int) {
	be := pgproto3.NewBackend(c, c)
	startup, err := be.ReceiveStartupMessage()
	if _, ok := startup.(*pgproto3.StartupMessage); err != nil || !ok { // or a CancelRequest
		return
	}
	be.Send(&pgproto3.AuthenticationOk{})
	be.Send(&pgproto3.BackendKeyData{ProcessID: uint32(pid), SecretKey: []byte{0, 0, 0, 1}})
	be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	stmts := map[string]string{}
	var sql string
	ping := true // no message since the last Sync
	for be.Flush() == nil {
		msg, err := be.Receive()
		if err != nil {
			return
		}
		_, isSync := msg.(*pgproto3.Sync)
		switch msg := msg.(type) {
		case *pgproto3.Query: // only for the process ID
			backend := pid
			if f.pooled.Load() {
				backend += 1000
			}
			be.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
				{Name: []byte("pg_backend_pid"), DataTypeOID: 23, DataTypeSize: 4, TypeModifier: -1},
			}})
			be.Send(&pgproto3.DataRow{Values: [][]byte{[]byte(strconv.Itoa(backend))}})
			be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
			be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		case *pgproto3.Close:
			delete(stmts, msg.Name)
			be.Send(&pgproto3.CloseComplete{})
		case *pgproto3.Parse:
			stmts[msg.Name] = msg.Query
			be.Send(&pgproto3.ParseComplete{})
		case *pgproto3.Describe:
			for f.stall.Load() {
				time.Sleep(10 * time.Millisecond)
				if !f.stall.Load() {
					return
				}
			}
			be.Send(&pgproto3.ParameterDescription{})
			be.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
				{Name: []byte("n"), DataTypeOID: 23, DataTypeSize: 4, TypeModifier: -1},
			}})
		case *pgproto3.Bind:
			sql = stmts[msg.PreparedStatement]
			be.Send(&pgproto3.BindComplete{})
		case *pgproto3.Execute:
			f.mu.Lock()
			f.executed[sql]++
			f.mu.Unlock()
			if strings.Contains(sql, "block") {
				<-f.release
			}
			if code, _ := f.errCode.Load().(string); code != "" {
				be.Send(&pgproto3.ErrorResponse{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code})
				break
			}
			n := pid
			if last := sql[strings.LastIndexByte(sql, ' ')+1:]; last != "pid" {
				n, _ = strconv.Atoi(last)
			}
			row := binary.BigEndian.AppendUint32(nil, uint32(n))
			if strings.Contains(sql, "big") {
				row = make([]byte, fakeBig)
			}
			be.Send(&pgproto3.DataRow{Values: [][]byte{row}})
			be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
		case *pgproto3.Sync:
			if ping {
				time.Sleep(20 * time.Millisecond) // its reply comes in its own packet
			}
			be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		case *pgproto3.Terminate:
			f.mu.Lock()
			f.terminated++
			f.mu.Unlock()
			return
		}
		ping = isSync
	}
}

func (f *fakePG) dsn() string {
	return "postgres://u:p@" + f.Addr().String() + "/db?sslmode=disable"
}

// newFakeMux returns a Mux of size connections to f, and a func that runs a
// query on it.
func newFakeMux(t *testing.T, f *fakePG, size int, opts ...MuxOption) (*Mux, func(sql string) (int, error)) {
	t.Helper()
	m, err := NewMux(context.Background(), f.dsn(), t.Name(), size, opts...)
	require.NoError(t, err)
	t.Cleanup(m.Close)
	return m, func(sql string) (int, error) {
		var n int
		err := m.QueryRow(context.Background(), sql).Scan(&n)
		return n, err
	}
}

// newTestMux returns a Mux of conns without goroutines.
func newTestMux(t *testing.T, conns ...*muxConn) *Mux {
	t.Helper()
	m := &Mux{
		conns: conns, metrics: newMuxMetrics(t.Name(), len(conns)), maxResult: muxMaxResult, stopped: make(chan struct{}),
	}
	m.closing, m.stop = context.WithCancel(context.Background())
	m.expired, m.expire = context.WithCancel(context.Background())
	t.Cleanup(m.Close)
	for _, c := range conns {
		c.mux = m
	}
	return m
}

// newFakeLink returns a connection to f with an open link and no writer: the
// test writes.
func newFakeLink(t *testing.T, f *fakePG) (*muxConn, *muxLink) {
	t.Helper()
	cfg, err := newPoolConfig(f.dsn(), t.Name())
	require.NoError(t, err)
	c := &muxConn{cfg: cfg.ConnConfig, typeMap: pgtype.NewMap()}
	m := newTestMux(t, c)
	c.inFlight = m.metrics.connInFlight.WithLabelValues("0")
	l, err := c.open(context.Background())
	require.NoError(t, err)
	t.Cleanup(l.finish)
	return c, l
}

// fakeQuery encodes sql and its request, which may run for timeout.
func fakeQuery(t *testing.T, sql string, timeout time.Duration) ([]byte, *muxReq) {
	t.Helper()
	var buf []byte
	var err error
	for _, msg := range []pgproto3.FrontendMessage{
		&pgproto3.Parse{Query: sql}, &pgproto3.Bind{}, &pgproto3.Execute{}, &pgproto3.Sync{},
	} {
		buf, err = msg.Encode(buf)
		require.NoError(t, err)
	}
	return buf, &muxReq{ctx: context.Background(), sql: sql, res: make(chan *muxRows, 1), timeout: timeout}
}
