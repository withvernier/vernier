package desk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
)

const (
	backupOperationReadTimeout  = 5 * time.Minute
	backupOperationWriteTimeout = 5 * time.Minute
)

type backupVerifyResponse struct {
	Valid            bool                 `json:"valid"`
	Manifest         pgops.BackupManifest `json:"manifest"`
	CurrentProject   string               `json:"current_project"`
	ProjectMatches   bool                 `json:"project_matches"`
	ActiveRuns       int                  `json:"active_runs"`
	CanRestore       bool                 `json:"can_restore"`
	ArchiveSizeBytes int64                `json:"archive_size_bytes"`
}

type backupRestoreResponse struct {
	Restored         bool                 `json:"restored"`
	Verified         bool                 `json:"verified"`
	SchemaVersion    int                  `json:"schema_version"`
	Manifest         pgops.BackupManifest `json:"manifest"`
	SafetyBackupPath string               `json:"safety_backup_path,omitempty"`
	Project          string               `json:"project"`
}

func isRemoteBackupMode(a *App) bool {
	return a != nil && credentials(a).IsRemote()
}

func registerBackupMux(mux *http.ServeMux, a *App) {
	mux.HandleFunc("GET /api/backup/export", func(w http.ResponseWriter, r *http.Request) {
		handleBackupExport(a, w, r)
	})
	mux.HandleFunc("POST /api/backup/verify", func(w http.ResponseWriter, r *http.Request) {
		handleBackupVerify(a, w, r)
	})
	mux.HandleFunc("POST /api/backup/restore", func(w http.ResponseWriter, r *http.Request) {
		handleBackupRestore(a, w, r)
	})
}

func writeBackupAPIError(w http.ResponseWriter, status int, msg string) {
	deskkit.WriteJSON(w, status, map[string]string{
		"error": pgops.SanitizeDSN(msg),
	})
}

func extendBackupReadDeadline(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(backupOperationReadTimeout))
}

func extendBackupWriteDeadline(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(backupOperationWriteTimeout))
}

func resolveAppPGBinDir(ctx context.Context, a *App) (string, error) {
	if bin := strings.TrimSpace(a.pg.BinDir); bin != "" {
		return bin, nil
	}
	return pgops.BinDir(ctx, filepath.Join(a.authRoot, "postgres"))
}

func resolveAppDumpClient(ctx context.Context, a *App) (string, error) {
	if strings.TrimSpace(a.pg.BinDir) != "" {
		return a.pg.DumpClient(ctx)
	}
	bin, err := pgops.BinDir(ctx, filepath.Join(a.authRoot, "postgres"))
	if err != nil {
		return "", err
	}
	return (pgops.Server{PGResolution: pgops.PGResolution{BinDir: bin}, Root: a.authRoot}).DumpClient(ctx)
}

func handleBackupExport(a *App, w http.ResponseWriter, r *http.Request) {
	if a == nil || a.db == nil || strings.TrimSpace(a.authRoot) == "" {
		writeBackupAPIError(w, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	extendBackupWriteDeadline(w)

	pgDumpBin, err := resolveAppDumpClient(r.Context(), a)
	if err != nil {
		writeBackupAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	tmpDir, err := os.MkdirTemp("", "vrn-backup-export-*")
	if err != nil {
		writeBackupAPIError(w, http.StatusInternalServerError, "Не удалось подготовить временный каталог для экспорта.")
		return
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	archivePath := filepath.Join(tmpDir, "export"+pgops.BackupArchiveExt)
	exportOpts := pgops.BackupCreateOptions{ArchiveFile: archivePath}
	if isRemoteBackupMode(a) {
		exportOpts.DSN = pgops.LocalDSN
	}
	res, err := pgops.CreateRunningBackupArchive(r.Context(), a.authRoot, pgDumpBin, exportOpts)
	if err != nil {
		writeBackupAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	file, err := os.Open(res.File)
	if err != nil {
		writeBackupAPIError(w, http.StatusInternalServerError, "Не удалось открыть сформированный архив резервной копии.")
		return
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		writeBackupAPIError(w, http.StatusInternalServerError, "Не удалось определить размер архива резервной копии.")
		return
	}

	filename := fmt.Sprintf("vernier-backup-%s%s", time.Now().UTC().Format("20060102-150405"), pgops.BackupArchiveExt)
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("X-Vernier-Backup-SHA256", res.Manifest.SHA256)
	w.Header().Set("X-Vernier-Backup-Project", res.Manifest.Project)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, file)
}

func handleBackupVerify(a *App, w http.ResponseWriter, r *http.Request) {
	if a == nil || a.db == nil || strings.TrimSpace(a.authRoot) == "" {
		writeBackupAPIError(w, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	extendBackupReadDeadline(w)
	extendBackupWriteDeadline(w)

	upload, status, errMsg := saveUploadedBackupArchive(r)
	if errMsg != "" {
		writeBackupAPIError(w, status, errMsg)
		return
	}
	defer upload.cleanup()

	pgBin, err := resolveAppPGBinDir(r.Context(), a)
	if err != nil {
		writeBackupAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	manifest, err := pgops.VerifyArchiveForRestore(r.Context(), pgBin, upload.path)
	if err != nil {
		writeBackupAPIError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	activeRuns, err := countActiveBackupBlockers(r.Context(), a)
	if err != nil {
		writeBackupAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	currentProject := currentBackupProject(r.Context(), a)
	projectMatches := manifest.Project == "" || currentProject == "" || manifest.Project == currentProject
	if isRemoteBackupMode(a) {
		manifest.SanitizedDSN = ""
	}

	deskkit.WriteJSON(w, http.StatusOK, backupVerifyResponse{
		Valid:            true,
		Manifest:         manifest,
		CurrentProject:   currentProject,
		ProjectMatches:   projectMatches,
		ActiveRuns:       activeRuns,
		CanRestore:       activeRuns == 0,
		ArchiveSizeBytes: upload.size,
	})
}

func handleBackupRestore(a *App, w http.ResponseWriter, r *http.Request) {
	if a == nil || a.db == nil || strings.TrimSpace(a.authRoot) == "" {
		writeBackupAPIError(w, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	extendBackupReadDeadline(w)
	extendBackupWriteDeadline(w)

	upload, status, errMsg := saveUploadedBackupArchive(r)
	if errMsg != "" {
		writeBackupAPIError(w, status, errMsg)
		return
	}
	defer upload.cleanup()

	allowProjectMismatch := upload.allowProjectMismatch || parseTruthyFlag(r.URL.Query().Get("allow_project_mismatch"))

	a.backupRestoreMu.Lock()
	defer a.backupRestoreMu.Unlock()

	pgBin, err := resolveAppPGBinDir(r.Context(), a)
	if err != nil {
		writeBackupAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	manifest, err := pgops.VerifyArchiveForRestore(r.Context(), pgBin, upload.path)
	if err != nil {
		writeBackupAPIError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	if status, conflictMsg := checkRestorePreconditions(r.Context(), a, manifest, allowProjectMismatch); conflictMsg != "" {
		writeBackupAPIError(w, status, conflictMsg)
		return
	}

	safetyPath, err := createPreRestoreSafetyBackup(r.Context(), a)
	if err != nil {
		writeBackupAPIError(w, http.StatusInternalServerError, "Не удалось создать страховочную резервную копию перед восстановлением: "+err.Error())
		return
	}

	pgData := filepath.Join(a.authRoot, "postgres")
	restoreRes, err := pgops.RestoreRunningBackup(r.Context(), a.authRoot, pgData, pgBin, upload.path, createTrgmExtensionSQL)
	if err != nil {
		writeBackupAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	a.db.Reset()
	if rev, revErr := dbgen.New(a.db).GetDeskRev(r.Context()); revErr == nil {
		a.stream.Publish(StreamEvent{Rev: rev, Kind: "revision"})
	}

	restoredProject := strings.TrimSpace(restoreRes.Manifest.Project)
	if restoredProject == "" {
		restoredProject = currentBackupProject(r.Context(), a)
	}
	if isRemoteBackupMode(a) {
		restoreRes.Manifest.SanitizedDSN = ""
		safetyPath = ""
	}

	deskkit.WriteJSON(w, http.StatusOK, backupRestoreResponse{
		Restored:         restoreRes.Restored,
		Verified:         restoreRes.Verified,
		SchemaVersion:    restoreRes.SchemaVersion,
		Manifest:         restoreRes.Manifest,
		SafetyBackupPath: safetyPath,
		Project:          restoredProject,
	})
}

func checkRestorePreconditions(ctx context.Context, a *App, manifest pgops.BackupManifest, allowProjectMismatch bool) (int, string) {
	activeRuns, err := countActiveBackupBlockers(ctx, a)
	if err != nil {
		return http.StatusInternalServerError, err.Error()
	}
	if activeRuns > 0 {
		return http.StatusConflict, fmt.Sprintf("Восстановление заблокировано: есть активные запуски (%d).", activeRuns)
	}
	currentProject := currentBackupProject(ctx, a)
	projectMatches := manifest.Project == "" || currentProject == "" || manifest.Project == currentProject
	if !projectMatches && !allowProjectMismatch {
		return http.StatusConflict, fmt.Sprintf("Проект архива (%s) не совпадает с текущим проектом (%s); передайте allow_project_mismatch=true для принудительного восстановления.", manifest.Project, currentProject)
	}
	return 0, ""
}

func createPreRestoreSafetyBackup(ctx context.Context, a *App) (string, error) {
	pgDumpBin, err := resolveAppDumpClient(ctx, a)
	if err != nil {
		return "", err
	}
	safetyPath := filepath.Join(
		a.authRoot,
		"backups",
		fmt.Sprintf("pre-restore-%s%s", time.Now().UTC().Format("20060102T150405.000000000Z"), pgops.BackupArchiveExt),
	)
	res, err := pgops.CreateRunningBackupArchive(ctx, a.authRoot, pgDumpBin, pgops.BackupCreateOptions{
		ArchiveFile: safetyPath,
	})
	if err != nil {
		return "", err
	}
	return res.File, nil
}

func currentBackupProject(ctx context.Context, a *App) string {
	if a == nil {
		return ""
	}
	if p := strings.TrimSpace(a.project); p != "" {
		return p
	}
	if a.db == nil {
		return ""
	}
	q := dbgen.New(a.db)
	if hasProject, err := q.OpsHasDeskProjectTable(ctx); err == nil && hasProject {
		if repo, err := q.GetBoundProjectRepo(ctx); err == nil {
			return strings.TrimSpace(repo)
		}
	}
	return ""
}

func countActiveBackupBlockers(ctx context.Context, a *App) (int, error) {
	if a == nil || a.db == nil {
		return 0, errors.New("база данных недоступна")
	}
	q := dbgen.New(a.db)
	runs, err := q.DayListActiveRuns(ctx)
	if err != nil {
		return 0, err
	}
	seenRuns := make(map[int64]struct{}, len(runs))
	for _, run := range runs {
		seenRuns[run.ID] = struct{}{}
	}
	count := len(seenRuns)

	dispatches, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return 0, err
	}
	for _, d := range dispatches {
		if d.WorkRunID > 0 {
			if _, dup := seenRuns[d.WorkRunID]; dup {
				continue
			}
		}
		count++
	}
	return count, nil
}

type uploadedBackupArchive struct {
	path                 string
	size                 int64
	allowProjectMismatch bool
}

func (u uploadedBackupArchive) cleanup() {
	if u.path != "" {
		_ = os.Remove(u.path)
	}
}

func saveUploadedBackupArchive(r *http.Request) (uploadedBackupArchive, int, string) {
	mediaType := ""
	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" {
		if parsed, _, err := mime.ParseMediaType(ct); err == nil {
			mediaType = parsed
		}
	}
	if mediaType == "multipart/form-data" {
		return saveMultipartBackupArchive(r)
	}
	path, size, status, errMsg := copyStreamToTempBackupFile(r.Body)
	if errMsg != "" {
		return uploadedBackupArchive{}, status, errMsg
	}
	return uploadedBackupArchive{path: path, size: size}, 0, ""
}

func saveMultipartBackupArchive(r *http.Request) (uploadedBackupArchive, int, string) {
	mr, err := r.MultipartReader()
	if err != nil {
		return uploadedBackupArchive{}, http.StatusBadRequest, "Некорректный multipart/form-data запрос."
	}
	var out uploadedBackupArchive
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			out.cleanup()
			status, msg := classifyUploadReadError(err)
			return uploadedBackupArchive{}, status, msg
		}
		switch part.FormName() {
		case "file":
			if out.path != "" {
				_ = part.Close()
				out.cleanup()
				return uploadedBackupArchive{}, http.StatusBadRequest, "Допускается передача только одного файла резервной копии."
			}
			path, size, status, errMsg := copyStreamToTempBackupFile(part)
			_ = part.Close()
			if errMsg != "" {
				out.cleanup()
				return uploadedBackupArchive{}, status, errMsg
			}
			out.path = path
			out.size = size
		case "allow_project_mismatch":
			raw, readErr := io.ReadAll(io.LimitReader(part, 64))
			_ = part.Close()
			if readErr != nil {
				out.cleanup()
				status, msg := classifyUploadReadError(readErr)
				return uploadedBackupArchive{}, status, msg
			}
			out.allowProjectMismatch = parseTruthyFlag(string(raw))
		default:
			_ = part.Close()
		}
	}
	if out.path == "" {
		return uploadedBackupArchive{}, http.StatusBadRequest, "Отсутствует файл резервной копии в поле file."
	}
	return out, 0, ""
}

func copyStreamToTempBackupFile(src io.Reader) (string, int64, int, string) {
	tmpFile, err := os.CreateTemp("", "vrn-backup-upload-*"+pgops.BackupArchiveExt)
	if err != nil {
		return "", 0, http.StatusInternalServerError, "Не удалось создать временный файл для загрузки архива."
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	n, copyErr := io.Copy(tmpFile, io.LimitReader(src, maxBackupUploadBytes+1))
	closeErr := tmpFile.Close()
	if copyErr != nil {
		status, msg := classifyUploadReadError(copyErr)
		return "", 0, status, msg
	}
	if closeErr != nil {
		return "", 0, http.StatusInternalServerError, "Не удалось сохранить загруженный архив."
	}
	if n > maxBackupUploadBytes {
		return "", 0, http.StatusRequestEntityTooLarge, "Размер архива превышает допустимый лимит 128 МиБ."
	}
	if n == 0 {
		return "", 0, http.StatusBadRequest, "Передан пустой файл резервной копии."
	}
	cleanup = false
	return tmpPath, n, 0, ""
}

func classifyUploadReadError(err error) (int, string) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return http.StatusRequestEntityTooLarge, "Размер запроса превышает допустимый лимит 128 МиБ."
	}
	return http.StatusBadRequest, "Не удалось прочитать тело запроса с архивом резервной копии."
}

func parseTruthyFlag(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}
