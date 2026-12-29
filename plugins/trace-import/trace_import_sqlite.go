package traceimport

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/vfs"
)

const (
	traceImportSQLiteSnapshot    traceImportSkip = "sqlite_snapshot_unavailable"
	traceImportSQLiteUnsupported traceImportSkip = "sqlite_schema_unsupported"

	maxTraceSQLiteFileBytes = 256 << 20
	maxTraceSQLiteReadBytes = 512 << 20
	maxTraceSQLiteValue     = 4 << 20
	traceSQLiteTimeout      = 10 * time.Second
)

var traceSQLiteVFSID atomic.Uint64

type traceSQLiteQuery func(string, []any, func(*sqlite3.Stmt) error) error

// withTraceSQLite borrows a single locked snapshot for both ownership and
// payload queries. Adapters supply fixed SQL with bound values.
func withTraceSQLite(ctx context.Context, sourceRoot, name string, read func(context.Context, traceSQLiteQuery) error) error {
	if !filepath.IsAbs(sourceRoot) || !filepath.IsLocal(name) || filepath.Base(name) != name {
		return traceImportSourceUnavailable
	}
	root, err := os.OpenRoot(sourceRoot)
	if err != nil {
		return traceImportSourceUnavailable
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return traceImportSourceUnavailable
	}
	if info.Size() < 100 || info.Size() > maxTraceSQLiteFileBytes || !vfs.SupportsFileLocking {
		return traceImportSQLiteSnapshot
	}

	ctx, cancel := context.WithTimeout(ctx, traceSQLiteTimeout)
	defer cancel()
	source := &traceSQLiteVFS{root: root, name: name, info: info, ctx: ctx, remaining: maxTraceSQLiteReadBytes}
	vfsName := fmt.Sprintf("vrn-trace-%d", traceSQLiteVFSID.Add(1))
	vfs.Register(vfsName, source)
	defer vfs.Unregister(vfsName)
	conn, err := sqlite3.OpenContext(ctx, "file:trace-source?mode=ro&vfs="+vfsName)
	if err != nil {
		return traceImportSQLiteSnapshot
	}
	defer conn.Close()
	conn.SetInterrupt(ctx)
	conn.Limit(sqlite3.LIMIT_LENGTH, maxTraceSQLiteValue)
	if !source.stable() || conn.Exec("PRAGMA query_only=ON; PRAGMA temp_store=MEMORY; PRAGMA trusted_schema=OFF") != nil {
		return traceImportSQLiteSnapshot
	}
	err = read(ctx, traceSQLiteReader(conn))
	if !source.stable() {
		return traceImportSQLiteSnapshot
	}
	return err
}

// traceSQLiteVFS permits a single read-only main file. It holds a native
// SQLite shared lock through Close, so rollback-mode writers cannot change
// the main file and WAL writers cannot remove a newly created WAL. A clean
// checkpointed WAL database can be read from its main file. Any journal,
// WAL, or shared-memory file makes the snapshot ineligible.
type traceSQLiteVFS struct {
	root      *os.Root
	name      string
	info      fs.FileInfo
	ctx       context.Context
	remaining int
	opened    bool
	failed    bool
}

func (s *traceSQLiteVFS) stable() bool {
	if s.failed || s.ctx.Err() != nil {
		return false
	}
	info, err := s.root.Lstat(s.name)
	if err != nil || !os.SameFile(info, s.info) || !info.Mode().IsRegular() ||
		info.Size() != s.info.Size() || !info.ModTime().Equal(s.info.ModTime()) {
		s.failed = true
		return false
	}
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		if _, err := s.root.Lstat(s.name + suffix); !errors.Is(err, fs.ErrNotExist) {
			s.failed = true
			return false
		}
	}
	return true
}

func (s *traceSQLiteVFS) FullPathname(name string) (string, error) {
	if name != "trace-source" {
		return "", sqlite3.CANTOPEN
	}
	return filepath.Join(s.root.Name(), s.name), nil
}

func (*traceSQLiteVFS) Open(_ string, flags vfs.OpenFlag) (vfs.File, vfs.OpenFlag, error) {
	return nil, flags, sqlite3.CANTOPEN
}

func (s *traceSQLiteVFS) OpenFilename(name *vfs.Filename, flags vfs.OpenFlag) (vfs.File, vfs.OpenFlag, error) {
	if s.opened || name.String() != filepath.Join(s.root.Name(), s.name) ||
		flags&(vfs.OPEN_MAIN_DB|vfs.OPEN_READONLY) != vfs.OPEN_MAIN_DB|vfs.OPEN_READONLY ||
		flags&(vfs.OPEN_CREATE|vfs.OPEN_READWRITE|vfs.OPEN_DELETEONCLOSE) != 0 || !s.stable() {
		return nil, flags, sqlite3.CANTOPEN
	}
	base := vfs.Find("os").(vfs.VFSFilename)
	file, actualFlags, err := base.OpenFilename(name, flags)
	if err != nil {
		return nil, actualFlags, err
	}
	// Match the descriptor against the entry in the pinned source root before
	// trusting either its contents or its sidecar names.
	stat, ok := file.(interface{ Stat() (fs.FileInfo, error) })
	if !ok {
		file.Close()
		return nil, actualFlags, sqlite3.CANTOPEN
	}
	opened, err := stat.Stat()
	if err != nil || !os.SameFile(s.info, opened) || file.Lock(vfs.LOCK_SHARED) != nil || !s.stable() {
		file.Close()
		return nil, actualFlags, sqlite3.CANTOPEN
	}
	s.opened = true
	return traceSQLiteFile{File: file, source: s}, actualFlags, nil
}

func (*traceSQLiteVFS) Access(string, vfs.AccessFlag) (bool, error) { return false, sqlite3.CANTOPEN }
func (*traceSQLiteVFS) Delete(string, bool) error                   { return sqlite3.READONLY }

type traceSQLiteFile struct {
	vfs.File
	source *traceSQLiteVFS
}

func (f traceSQLiteFile) ReadAt(buf []byte, off int64) (int, error) {
	if len(buf) > f.source.remaining || !f.source.stable() {
		f.source.failed = true
		return 0, sqlite3.IOERR_READ
	}
	f.source.remaining -= len(buf)
	n, err := f.File.ReadAt(buf, off)
	// If a writer creates a WAL and checkpoints while we read, SQLite
	// receives an I/O error before it can consume the affected pages.
	if !f.source.stable() {
		return 0, sqlite3.IOERR_READ
	}
	return n, err
}

// SQLite can bypass its own journal handling because the VFS holds the lock
// and validates reads. The underlying descriptor is still opened read-only.
func (traceSQLiteFile) DeviceCharacteristics() vfs.DeviceCharacteristic { return vfs.IOCAP_IMMUTABLE }
func (traceSQLiteFile) Lock(vfs.LockLevel) error                        { return sqlite3.READONLY }
func (traceSQLiteFile) Unlock(vfs.LockLevel) error                      { return nil }
func (traceSQLiteFile) WriteAt([]byte, int64) (int, error)              { return 0, sqlite3.READONLY }
func (traceSQLiteFile) Truncate(int64) error                            { return sqlite3.READONLY }
func (traceSQLiteFile) Sync(vfs.SyncFlag) error                         { return sqlite3.READONLY }

func traceSQLiteReader(conn *sqlite3.Conn) traceSQLiteQuery {
	return func(query string, args []any, visit func(*sqlite3.Stmt) error) error {
		stmt, tail, err := conn.PrepareFlags(query, sqlite3.PREPARE_NO_VTAB)
		if err != nil || stmt == nil {
			return traceImportSQLiteUnsupported
		}
		defer stmt.Close()
		if tail != "" || !stmt.ReadOnly() {
			return traceImportSQLiteUnsupported
		}
		if err := bindTraceSQLiteArgs(stmt, args); err != nil {
			return err
		}
		for stmt.Step() {
			if err := visit(stmt); err != nil {
				return err
			}
		}
		if stmt.Err() != nil {
			return traceImportSQLiteSnapshot
		}
		return nil
	}
}

func bindTraceSQLiteArgs(stmt *sqlite3.Stmt, args []any) error {
	if stmt.BindCount() != len(args) {
		return traceImportSQLiteUnsupported
	}
	for i, arg := range args {
		var err error
		switch val := arg.(type) {
		case string:
			err = stmt.BindText(i+1, val)
		case int:
			err = stmt.BindInt(i+1, val)
		case int64:
			err = stmt.BindInt64(i+1, val)
		default:
			return traceImportSQLiteUnsupported
		}
		if err != nil {
			return traceImportSQLiteSnapshot
		}
	}
	return nil
}

type traceSQLiteTable struct {
	name       string
	primaryKey string
	columns    map[string]string
}

// requireTraceSQLiteSchema verifies ordinary tables and stored columns. A
// view, virtual table, or generated column must never serve as ownership.
func requireTraceSQLiteSchema(query traceSQLiteQuery, tables []traceSQLiteTable) error {
	for _, table := range tables {
		found := false
		err := query("PRAGMA main.table_list("+traceSQLiteName(table.name)+")",
			nil, func(row *sqlite3.Stmt) error {
				found = row.ColumnText(1) == table.name && row.ColumnText(2) == "table"
				return nil
			})
		if err != nil {
			return err
		}
		if !found {
			return traceImportSQLiteUnsupported
		}
		if err := requireTraceSQLiteColumns(query, table); err != nil {
			return err
		}
	}
	return nil
}

func requireTraceSQLiteColumns(query traceSQLiteQuery, table traceSQLiteTable) error {
	matched := 0
	err := query("PRAGMA main.table_xinfo("+traceSQLiteName(table.name)+")",
		nil, func(row *sqlite3.Stmt) error {
			name, pk := row.ColumnText(1), row.ColumnInt(5)
			if table.primaryKey != "" && (pk > 1 || (pk == 1) != (name == table.primaryKey)) {
				return traceImportSQLiteUnsupported
			}
			if kind, required := table.columns[name]; required && strings.EqualFold(row.ColumnText(2), kind) && row.ColumnInt(6) == 0 {
				matched++
			}
			return nil
		})
	if err != nil {
		return err
	}
	if matched != len(table.columns) {
		return traceImportSQLiteUnsupported
	}
	return nil
}

func traceSQLiteName(name string) string {
	return "'" + strings.ReplaceAll(name, "'", "''") + "'"
}
