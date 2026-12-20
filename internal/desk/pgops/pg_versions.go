package pgops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPGMajor = 17
	localPGUser    = "ctx_local"
	localPGDB      = "postgres"
	localPGPort    = "5432"
	LocalDSN       = "user=" + localPGUser + " dbname=" + localPGDB + " sslmode=disable port=" + localPGPort
)

type pgVersion struct {
	major int
	minor int
}

// Minor releases from August 2025 added the psql \restrict command.
func (v pgVersion) supportsRestrict() bool {
	switch v.major {
	case 13:
		return v.minor >= 22
	case 14:
		return v.minor >= 19
	case 15:
		return v.minor >= 14
	case 16:
		return v.minor >= 10
	case 17:
		return v.minor >= 6
	default:
		return v.major >= 18
	}
}

func localPGClusterMajor(dataDir string) (int, error) {
	if dataDir == "" {
		return defaultPGMajor, nil
	}
	filename := filepath.Join(dataDir, "PG_VERSION")
	data, err := os.ReadFile(filename)
	if errors.Is(err, os.ErrNotExist) {
		return defaultPGMajor, nil
	}
	if err != nil {
		return 0, fmt.Errorf("чтение %s: %w", filename, err)
	}
	major, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || major < 10 {
		return 0, fmt.Errorf("некорректная версия PostgreSQL в %s: %q", filename, strings.TrimSpace(string(data)))
	}
	return major, nil
}

func probePGVersion(ctx context.Context, bin, tool string) (pgVersion, error) {
	if !isExecutableFile(filepath.Join(bin, tool)) {
		return pgVersion{}, fmt.Errorf("не найден %s в %s", tool, bin)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := runPGTool(ctx, bin, tool, nil, "--version")
	if err != nil {
		return pgVersion{}, err
	}
	fields := strings.Fields(string(out))
	if len(fields) >= 3 && fields[0] == tool && fields[1] == "(PostgreSQL)" {
		if major, minor, ok := strings.Cut(fields[2], "."); ok {
			majorNumber, majorErr := strconv.Atoi(major)
			minorNumber, minorErr := strconv.Atoi(minor)
			if majorErr == nil && minorErr == nil && majorNumber >= 10 && minorNumber >= 0 {
				return pgVersion{majorNumber, minorNumber}, nil
			}
		}
	}
	return pgVersion{}, fmt.Errorf("не удалось определить версию %s в %s: %q", tool, bin, strings.TrimSpace(string(out)))
}

func checkPGServer(ctx context.Context, bin string, major int) error {
	var server pgVersion
	for _, tool := range []string{"postgres", "initdb", "pg_ctl"} {
		version, err := probePGVersion(ctx, bin, tool)
		if err != nil {
			return err
		}
		if version.major != major {
			return fmt.Errorf("%s в %s имеет версию %d.%d, требуется PostgreSQL %d", tool, bin, version.major, version.minor, major)
		}
		if tool == "postgres" {
			server = version
		} else if version != server {
			// initdb and pg_ctl require the same build version as postgres.
			return fmt.Errorf("%s в %s имеет версию %d.%d, postgres имеет версию %d.%d", tool, bin, version.major, version.minor, server.major, server.minor)
		}
	}
	return nil
}
