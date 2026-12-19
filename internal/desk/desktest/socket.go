package desktest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const SocketEnv = "VRN_TEST_PG_SOCKET"

// The socket is selected once at process startup. A random directory per
// suite must not invalidate Go's test cache for every database consumer.
var inheritedSocket = os.Getenv(SocketEnv)

func InheritedSocket() string { return inheritedSocket }

type manifest struct {
	PID            int
	BinDir, Source string
	HasTrgm        bool
}

func (c *Cluster) writeManifest() error {
	data, err := json.Marshal(manifest{c.pid, c.realBin, c.pgSource, c.hasTrgm})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.dir, "desktest.json"), data, 0600)
}

// Attach only accepts sockets created by this harness. Reject a misconfigured
// socket before any DDL. Attaching never transfers ownership of the server.
func Attach(ctx context.Context, dir string) (*Cluster, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", SocketEnv, err)
	}
	if !filepath.IsAbs(dir) || !fi.IsDir() || fi.Mode().Perm() != 0700 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) ||
		!strings.HasPrefix(filepath.Base(dir), ClusterPrefix) {
		return nil, fmt.Errorf("%s: expected a private test socket directory", SocketEnv)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "desktest.json"))
	if err != nil {
		return nil, err
	}
	var m manifest
	if err = json.Unmarshal(raw, &m); err != nil || m.PID <= 0 || !filepath.IsAbs(m.BinDir) {
		return nil, fmt.Errorf("%s: invalid test cluster manifest", SocketEnv)
	}
	c := newCluster(dir)
	c.pid, c.realBin, c.pgSource, c.hasTrgm = m.PID, m.BinDir, m.Source, m.HasTrgm
	c.shimBin = filepath.Join(dir, "shim", "bin")
	if err := c.verify(ctx); err != nil {
		c.Close()
		return nil, fmt.Errorf("%s: %w", SocketEnv, err)
	}
	return c, nil
}

func (c *Cluster) verify(ctx context.Context) error {
	conn, err := c.ConnectAdmin(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	var data, name string
	var templates, version int
	err = conn.QueryRow(ctx, `SELECT current_setting('data_directory'),current_setting('cluster_name'),
 current_setting('server_version_num')::int/10000,
 count(*) FROM pg_database WHERE datname IN ($1,$2) AND datistemplate AND NOT datallowconn`, Project, Demo).Scan(&data, &name, &version, &templates)
	if err != nil {
		return err
	}
	actual, err := os.Stat(data)
	if err != nil {
		return err
	}
	expected, err := os.Stat(c.pgData)
	if err != nil || !os.SameFile(actual, expected) || name != filepath.Base(c.dir) || templates != 2 || version != 17 {
		return fmt.Errorf("socket does not belong to a prepared test cluster")
	}
	return nil
}
