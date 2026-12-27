package sqlite3mc

/*
#cgo CFLAGS: -DSQLITE_THREADSAFE=1 -DSQLITE_ENABLE_FTS5 -DSQLITE_ENABLE_JSON1 -DSQLITE_MAX_VARIABLE_NUMBER=32766 -DHAVE_USLEEP=1 -DCODEC_TYPE=CODEC_TYPE_CHACHA20 -DSQLITE_OMIT_LOAD_EXTENSION -Wno-deprecated-declarations
#cgo darwin LDFLAGS: -lm
#cgo linux,!android LDFLAGS: -lm -ldl -lpthread
#cgo android LDFLAGS: -lm
#cgo windows LDFLAGS: -lm

#include <stdlib.h>
#include <string.h>
#include "sqlite3mc_amalgamation.h"

static int mc_exec_simple(sqlite3 *db, const char *sql, char **errmsg) {
	return sqlite3_exec(db, sql, NULL, NULL, errmsg);
}

static int mc_bind_text(sqlite3_stmt *stmt, int idx, const char *val, int n) {
	if (val == NULL) {
		return sqlite3_bind_text(stmt, idx, "", 0, SQLITE_TRANSIENT);
	}
	return sqlite3_bind_text(stmt, idx, val, n, SQLITE_TRANSIENT);
}

static int mc_bind_blob(sqlite3_stmt *stmt, int idx, const void *val, int n) {
	if (val == NULL) {
		return sqlite3_bind_blob(stmt, idx, "", 0, SQLITE_TRANSIENT);
	}
	return sqlite3_bind_blob(stmt, idx, val, n, SQLITE_TRANSIENT);
}

static const char* mc_prepare_v2(sqlite3 *db, const char *zSql, int nByte, sqlite3_stmt **ppStmt, const char **pzTail) {
	int rc = sqlite3_prepare_v2(db, zSql, nByte, ppStmt, pzTail);
	if (rc != SQLITE_OK) {
		return sqlite3_errmsg(db);
	}
	return NULL;
}
*/
import "C"

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// ErrWrongKeyOrNotADB indicates SQLite returned SQLITE_NOTADB (wrong encryption key or corrupted header).
var ErrWrongKeyOrNotADB = errors.New("file is not a database or wrong encryption key")

func init() {
	d := &Driver{}
	sql.Register("sqlite3mc", d)
	sql.Register("sqlite", d)
}

// Driver implements database/sql/driver.Driver and DriverContext for sqlite3mc.
type Driver struct{}

// ConnectConfig holds per-connection encryption and pragma settings.
type ConnectConfig struct {
	Path      string
	ReadOnly  bool
	Cipher    string   // e.g. "chacha20"
	KeyHex    string   // 64-char hex raw 256-bit key (optional; empty = unencrypted)
	Pragmas   []string // raw pragma expressions like "busy_timeout(5000)"
	Hook      func(dbExec func(string) error) error
}

// Open opens a connection from a DSN string.
func (d *Driver) Open(dsn string) (driver.Conn, error) {
	c, err := d.OpenConnector(dsn)
	if err != nil {
		return nil, err
	}
	return c.Connect(context.Background())
}

// OpenConnector parses the DSN and returns a Connector that applies encryption pragmas on every connection.
func (d *Driver) OpenConnector(dsn string) (driver.Connector, error) {
	cfg, err := parseDSN(dsn)
	if err != nil {
		return nil, err
	}
	return &Connector{driver: d, cfg: cfg}, nil
}

// NewConnector creates a Connector with explicit encryption config (keeping raw key out of DSN strings).
func NewConnector(dsn string, cipher string, keyHex string, hook func(exec func(string) error) error) (*Connector, error) {
	cfg, err := parseDSN(dsn)
	if err != nil {
		return nil, err
	}
	if cipher != "" {
		cfg.Cipher = cipher
	}
	if keyHex != "" {
		cfg.KeyHex = keyHex
	}
	cfg.Hook = hook
	return &Connector{driver: &Driver{}, cfg: cfg}, nil
}

// Connector implements driver.Connector.
type Connector struct {
	driver *Driver
	cfg    ConnectConfig
}

// Driver returns the parent Driver.
func (c *Connector) Driver() driver.Driver {
	return c.driver
}

// Connect opens a physical SQLite connection and applies cipher, key, verification, and pragmas.
func (c *Connector) Connect(ctx context.Context) (driver.Conn, error) {
	flags := C.SQLITE_OPEN_READWRITE | C.SQLITE_OPEN_CREATE | C.SQLITE_OPEN_URI | C.SQLITE_OPEN_FULLMUTEX
	if c.cfg.ReadOnly {
		flags = C.SQLITE_OPEN_READONLY | C.SQLITE_OPEN_URI | C.SQLITE_OPEN_FULLMUTEX
	}

	cPath := C.CString(c.cfg.Path)
	defer C.free(unsafe.Pointer(cPath))

	var db *C.sqlite3
	rc := C.sqlite3_open_v2(cPath, &db, C.int(flags), nil)
	if rc != C.SQLITE_OK {
		errMsg := "sqlite3_open_v2 failed"
		if db != nil {
			errMsg = C.GoString(C.sqlite3_errmsg(db))
			C.sqlite3_close_v2(db)
		}
		return nil, fmt.Errorf("sqlite3mc open %s: %s (rc=%d)", c.cfg.Path, errMsg, int(rc))
	}

	conn := &Conn{db: db}

	// Apply cipher and key before any database page is read.
	if c.cfg.KeyHex != "" {
		cipher := c.cfg.Cipher
		if cipher == "" {
			cipher = "chacha20"
		}
		if err := conn.execSimple(fmt.Sprintf("PRAGMA cipher = '%s';", strings.ReplaceAll(cipher, "'", ""))); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("sqlite3mc set cipher: %w", err)
		}
		if err := conn.execSimple(fmt.Sprintf("PRAGMA key = \"x'%s'\";", strings.ReplaceAll(c.cfg.KeyHex, "'", ""))); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("sqlite3mc set key: %w", err)
		}
		// Force immediate header/page decryption check so wrong keys fail fast on Connect.
		if err := conn.execSimple("SELECT count(*) FROM sqlite_master;"); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}

	for _, p := range c.cfg.Pragmas {
		if c.cfg.ReadOnly && strings.HasPrefix(strings.ToLower(p), "journal_mode") {
			continue
		}
		if err := conn.execSimple("PRAGMA " + p + ";"); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("sqlite3mc pragma %s: %w", p, err)
		}
	}

	if c.cfg.Hook != nil {
		if err := c.cfg.Hook(conn.execSimple); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}

	return conn, nil
}

func parseDSN(dsn string) (ConnectConfig, error) {
	var cfg ConnectConfig
	pathPart := dsn
	queryPart := ""
	if idx := strings.IndexByte(dsn, '?'); idx >= 0 {
		pathPart = dsn[:idx]
		queryPart = dsn[idx+1:]
	}
	if strings.HasPrefix(pathPart, "file:") {
		// Keep file: URI intact when query params use URI semantics, or strip if simple path.
		u, err := url.Parse(dsn)
		if err == nil && u.Path != "" {
			pathPart = u.Path
		} else {
			pathPart = strings.TrimPrefix(pathPart, "file:")
		}
	}
	cfg.Path = pathPart

	if queryPart != "" {
		vals, err := url.ParseQuery(queryPart)
		if err == nil {
			if vals.Get("mode") == "ro" {
				cfg.ReadOnly = true
			}
			if c := vals.Get("_cipher"); c != "" {
				cfg.Cipher = c
			}
			if k := vals.Get("_key_hex"); k != "" {
				cfg.KeyHex = k
			}
			for _, p := range vals["_pragma"] {
				if p != "" {
					cfg.Pragmas = append(cfg.Pragmas, p)
				}
			}
		}
	}
	return cfg, nil
}

// Conn implements driver.Conn and context-aware execution interfaces.
type Conn struct {
	mu     sync.Mutex
	intMu  sync.Mutex
	db     *C.sqlite3
	closed bool
}

func (c *Conn) execSimple(query string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.db == nil {
		return driver.ErrBadConn
	}
	cSQL := C.CString(query)
	defer C.free(unsafe.Pointer(cSQL))
	var cErr *C.char
	rc := C.mc_exec_simple(c.db, cSQL, &cErr)
	if rc != C.SQLITE_OK {
		msg := ""
		if cErr != nil {
			msg = C.GoString(cErr)
			C.sqlite3_free(unsafe.Pointer(cErr))
		} else {
			msg = C.GoString(C.sqlite3_errmsg(c.db))
		}
		if rc == C.SQLITE_NOTADB || strings.Contains(strings.ToLower(msg), "not a database") {
			return fmt.Errorf("%w: %s", ErrWrongKeyOrNotADB, msg)
		}
		return fmt.Errorf("sqlite3mc error (%d): %s", int(rc), msg)
	}
	return nil
}

func (c *Conn) Ping(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	return c.execSimple("SELECT 1;")
}

func (c *Conn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *Conn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.db == nil {
		return nil, driver.ErrBadConn
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	cSQL := C.CString(query)
	defer C.free(unsafe.Pointer(cSQL))

	var stmt *C.sqlite3_stmt
	var tail *C.char
	errMsg := C.mc_prepare_v2(c.db, cSQL, C.int(len(query)), &stmt, &tail)
	if errMsg != nil {
		msg := C.GoString(errMsg)
		rc := C.sqlite3_errcode(c.db)
		if rc == C.SQLITE_NOTADB || strings.Contains(strings.ToLower(msg), "not a database") {
			return nil, fmt.Errorf("%w: %s", ErrWrongKeyOrNotADB, msg)
		}
		return nil, fmt.Errorf("sqlite3mc prepare (%d): %s", int(rc), msg)
	}
	if stmt == nil {
		// Empty/comment-only SQL statement; create no-op stmt.
		return &Stmt{conn: c, stmt: nil}, nil
	}
	var tailStr string
	if tail != nil {
		tailStr = strings.TrimSpace(C.GoString(tail))
	}
	return &Stmt{conn: c, stmt: stmt, tail: tailStr}, nil
}

func (c *Conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.intMu.Lock()
	defer c.intMu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.db != nil {
		C.sqlite3_close_v2(c.db)
		c.db = nil
	}
	return nil
}

func (c *Conn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *Conn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if opts.ReadOnly {
		if err := c.execSimple("BEGIN DEFERRED;"); err != nil {
			return nil, err
		}
	} else {
		if err := c.execSimple("BEGIN IMMEDIATE;"); err != nil {
			return nil, err
		}
	}
	return &Tx{conn: c}, nil
}

func (c *Conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if len(args) == 0 && !strings.ContainsAny(query, "?$:@") {
		if err := c.execSimple(query); err != nil {
			return nil, err
		}
		c.mu.Lock()
		changes := int64(0)
		lastID := int64(0)
		if c.db != nil {
			changes = int64(C.sqlite3_changes64(c.db))
			lastID = int64(C.sqlite3_last_insert_rowid(c.db))
		}
		c.mu.Unlock()
		return &Result{lastID: lastID, rowsAffected: changes}, nil
	}
	st, err := c.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	return st.(*Stmt).ExecContext(ctx, args)
}

func (c *Conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	st, err := c.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	rows, err := st.(*Stmt).QueryContext(ctx, args)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	rows.(*Rows).ownStmt = st.(*Stmt)
	return rows, nil
}

func (c *Conn) CheckNamedValue(nv *driver.NamedValue) error {
	return checkNamedValue(nv)
}

func checkNamedValue(nv *driver.NamedValue) error {
	switch v := nv.Value.(type) {
	case nil, int64, float64, bool, []byte, string, time.Time:
		return nil
	case int:
		nv.Value = int64(v)
		return nil
	case int32:
		nv.Value = int64(v)
		return nil
	case uint:
		nv.Value = int64(v)
		return nil
	case uint32:
		nv.Value = int64(v)
		return nil
	case uint64:
		nv.Value = int64(v)
		return nil
	case float32:
		nv.Value = float64(v)
		return nil
	default:
		rv := reflect.ValueOf(v)
		if rv.Kind() == reflect.Ptr && rv.IsNil() {
			nv.Value = nil
			return nil
		}
		return driver.ErrSkip
	}
}

// Tx implements driver.Tx.
type Tx struct {
	conn *Conn
}

func (t *Tx) Commit() error {
	return t.conn.execSimple("COMMIT;")
}

func (t *Tx) Rollback() error {
	return t.conn.execSimple("ROLLBACK;")
}

// Result implements driver.Result.
type Result struct {
	lastID       int64
	rowsAffected int64
}

func (r *Result) LastInsertId() (int64, error) { return r.lastID, nil }
func (r *Result) RowsAffected() (int64, error) { return r.rowsAffected, nil }

// Stmt implements driver.Stmt, StmtExecContext, StmtQueryContext.
type Stmt struct {
	conn *Conn
	stmt *C.sqlite3_stmt
	tail string
}

func (s *Stmt) Close() error {
	if s.stmt != nil {
		C.sqlite3_finalize(s.stmt)
		s.stmt = nil
	}
	return nil
}

func (s *Stmt) NumInput() int {
	if s.stmt == nil {
		return 0
	}
	return int(C.sqlite3_bind_parameter_count(s.stmt))
}

func (s *Stmt) Exec(args []driver.Value) (driver.Result, error) {
	nvs := make([]driver.NamedValue, len(args))
	for i, a := range args {
		nvs[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return s.ExecContext(context.Background(), nvs)
}

func (s *Stmt) Query(args []driver.Value) (driver.Rows, error) {
	nvs := make([]driver.NamedValue, len(args))
	for i, a := range args {
		nvs[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return s.QueryContext(context.Background(), nvs)
}

func (s *Stmt) bind(args []driver.NamedValue) error {
	if s.stmt == nil {
		return nil
	}
	C.sqlite3_reset(s.stmt)
	C.sqlite3_clear_bindings(s.stmt)
	for _, nv := range args {
		idx := C.int(nv.Ordinal)
		if nv.Name != "" {
			cname := C.CString(":" + nv.Name)
			pIdx := C.sqlite3_bind_parameter_index(s.stmt, cname)
			C.free(unsafe.Pointer(cname))
			if pIdx == 0 {
				cname = C.CString("@" + nv.Name)
				pIdx = C.sqlite3_bind_parameter_index(s.stmt, cname)
				C.free(unsafe.Pointer(cname))
			}
			if pIdx > 0 {
				idx = pIdx
			}
		}
		var rc C.int
		switch v := nv.Value.(type) {
		case nil:
			rc = C.sqlite3_bind_null(s.stmt, idx)
		case int64:
			rc = C.sqlite3_bind_int64(s.stmt, idx, C.sqlite3_int64(v))
		case float64:
			rc = C.sqlite3_bind_double(s.stmt, idx, C.double(v))
		case bool:
			if v {
				rc = C.sqlite3_bind_int64(s.stmt, idx, 1)
			} else {
				rc = C.sqlite3_bind_int64(s.stmt, idx, 0)
			}
		case string:
			if len(v) == 0 {
				rc = C.mc_bind_text(s.stmt, idx, nil, 0)
			} else {
				cs := C.CString(v)
				rc = C.mc_bind_text(s.stmt, idx, cs, C.int(len(v)))
				C.free(unsafe.Pointer(cs))
			}
		case []byte:
			if len(v) == 0 {
				rc = C.mc_bind_blob(s.stmt, idx, nil, 0)
			} else {
				rc = C.mc_bind_blob(s.stmt, idx, unsafe.Pointer(&v[0]), C.int(len(v)))
			}
		case time.Time:
			ts := v.UTC().Format(time.RFC3339Nano)
			cs := C.CString(ts)
			rc = C.mc_bind_text(s.stmt, idx, cs, C.int(len(ts)))
			C.free(unsafe.Pointer(cs))
		default:
			return fmt.Errorf("sqlite3mc unsupported bind type %T", nv.Value)
		}
		if rc != C.SQLITE_OK {
			return fmt.Errorf("sqlite3mc bind error (%d)", int(rc))
		}
	}
	return nil
}

func (s *Stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if s.stmt == nil {
		return &Result{}, nil
	}
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	if s.conn.closed || s.conn.db == nil {
		return nil, driver.ErrBadConn
	}
	if err := s.bind(args); err != nil {
		return nil, err
	}

	done := make(chan struct{})
	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				s.conn.intMu.Lock()
				if !s.conn.closed && s.conn.db != nil {
					C.sqlite3_interrupt(s.conn.db)
				}
				s.conn.intMu.Unlock()
			case <-done:
			}
		}()
	}
	defer close(done)

	for {
		rc := C.sqlite3_step(s.stmt)
		if rc == C.SQLITE_ROW {
			continue
		}
		if rc == C.SQLITE_DONE {
			break
		}
		msg := C.GoString(C.sqlite3_errmsg(s.conn.db))
		if rc == C.SQLITE_NOTADB || strings.Contains(strings.ToLower(msg), "not a database") {
			return nil, fmt.Errorf("%w: %s", ErrWrongKeyOrNotADB, msg)
		}
		return nil, fmt.Errorf("sqlite3mc step (%d): %s", int(rc), msg)
	}

	// Execute any trailing statements in multi-statement SQL strings (e.g. schema init).
	if s.tail != "" {
		cTail := C.CString(s.tail)
		defer C.free(unsafe.Pointer(cTail))
		var cErr *C.char
		rc := C.mc_exec_simple(s.conn.db, cTail, &cErr)
		if rc != C.SQLITE_OK {
			msg := ""
			if cErr != nil {
				msg = C.GoString(cErr)
				C.sqlite3_free(unsafe.Pointer(cErr))
			} else {
				msg = C.GoString(C.sqlite3_errmsg(s.conn.db))
			}
			return nil, fmt.Errorf("sqlite3mc tail exec (%d): %s", int(rc), msg)
		}
	}

	changes := int64(C.sqlite3_changes64(s.conn.db))
	lastID := int64(C.sqlite3_last_insert_rowid(s.conn.db))
	return &Result{lastID: lastID, rowsAffected: changes}, nil
}

func (s *Stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if s.stmt == nil {
		return &Rows{}, nil
	}
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	if s.conn.closed || s.conn.db == nil {
		return nil, driver.ErrBadConn
	}
	if err := s.bind(args); err != nil {
		return nil, err
	}

	nCols := int(C.sqlite3_column_count(s.stmt))
	cols := make([]string, nCols)
	for i := 0; i < nCols; i++ {
		cols[i] = C.GoString(C.sqlite3_column_name(s.stmt, C.int(i)))
	}
	return &Rows{conn: s.conn, stmt: s.stmt, cols: cols, ctx: ctx}, nil
}

// Rows implements driver.Rows.
type Rows struct {
	conn    *Conn
	stmt    *C.sqlite3_stmt
	ownStmt *Stmt
	cols    []string
	ctx     context.Context
	closed  bool
}

func (r *Rows) Columns() []string { return r.cols }

func (r *Rows) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	if r.stmt != nil {
		C.sqlite3_reset(r.stmt)
	}
	if r.ownStmt != nil {
		_ = r.ownStmt.Close()
		r.ownStmt = nil
	}
	return nil
}

func (r *Rows) Next(dest []driver.Value) error {
	if r.closed || r.stmt == nil {
		return io.EOF
	}
	r.conn.mu.Lock()
	defer r.conn.mu.Unlock()
	if r.conn.closed || r.conn.db == nil {
		return driver.ErrBadConn
	}
	select {
	case <-r.ctx.Done():
		return r.ctx.Err()
	default:
	}

	rc := C.sqlite3_step(r.stmt)
	if rc == C.SQLITE_DONE {
		return io.EOF
	}
	if rc != C.SQLITE_ROW {
		msg := C.GoString(C.sqlite3_errmsg(r.conn.db))
		if rc == C.SQLITE_NOTADB || strings.Contains(strings.ToLower(msg), "not a database") {
			return fmt.Errorf("%w: %s", ErrWrongKeyOrNotADB, msg)
		}
		return fmt.Errorf("sqlite3mc next (%d): %s", int(rc), msg)
	}

	for i := range r.cols {
		ci := C.int(i)
		switch C.sqlite3_column_type(r.stmt, ci) {
		case C.SQLITE_NULL:
			dest[i] = nil
		case C.SQLITE_INTEGER:
			dest[i] = int64(C.sqlite3_column_int64(r.stmt, ci))
		case C.SQLITE_FLOAT:
			dest[i] = float64(C.sqlite3_column_double(r.stmt, ci))
		case C.SQLITE_TEXT:
			p := C.sqlite3_column_text(r.stmt, ci)
			n := C.sqlite3_column_bytes(r.stmt, ci)
			if p == nil || n == 0 {
				dest[i] = ""
			} else {
				dest[i] = C.GoStringN((*C.char)(unsafe.Pointer(p)), n)
			}
		case C.SQLITE_BLOB:
			p := C.sqlite3_column_blob(r.stmt, ci)
			n := C.sqlite3_column_bytes(r.stmt, ci)
			if p == nil || n == 0 {
				dest[i] = []byte{}
			} else {
				dest[i] = C.GoBytes(p, n)
			}
		default:
			dest[i] = nil
		}
	}
	return nil
}
