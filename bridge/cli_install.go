package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	cliMaxDownloadBytes = 1024 << 20 // 1 GiB safety cap
	cliMaxExtractBytes  = 2048 << 20 // 2 GiB extracted cap
	cliMaxExtractFiles  = 2000
)

type cliDownloadProgress struct {
	Stage      string
	Downloaded int64
	TotalBytes int64
	SpeedBPS   int64
	LogLine    string
}

type cliProgressFunc func(cliDownloadProgress)

func cliPackageCacheRoot() (string, error) {
	cacheHome := os.Getenv("XDG_CACHE_HOME")
	if cacheHome == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", errors.New("HOME is required to resolve package cache directory")
		}
		cacheHome = filepath.Join(home, ".cache")
	}
	return filepath.Join(cacheHome, "agent-harbor", "cli-packages"), nil
}

type progressTrackingReader struct {
	r          io.Reader
	total      int64
	downloaded int64
	startedAt  time.Time
	lastEmit   time.Time
	onProgress cliProgressFunc
}

func (p *progressTrackingReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 {
		p.downloaded += int64(n)
		now := time.Now()
		if p.onProgress != nil && (p.lastEmit.IsZero() || now.Sub(p.lastEmit) >= 250*time.Millisecond || errors.Is(err, io.EOF)) {
			elapsed := now.Sub(p.startedAt).Seconds()
			var bps int64
			if elapsed > 0.05 {
				bps = int64(float64(p.downloaded) / elapsed)
			}
			p.onProgress(cliDownloadProgress{
				Stage:      "download",
				Downloaded: p.downloaded,
				TotalBytes: p.total,
				SpeedBPS:   bps,
			})
			p.lastEmit = now
		}
	}
	return n, err
}

func downloadFileWithSHA256(ctx context.Context, rawURL, destPath, expectedSHA string, onProgress cliProgressFunc) (string, error) {
	if err := os.MkdirAll(filepath.Dir(destPath), 0700); err != nil {
		return "", err
	}
	if expectedSHA != "" {
		if info, err := os.Stat(destPath); err == nil && info.Mode().IsRegular() {
			if actual := fileSHA256(destPath); strings.EqualFold(actual, expectedSHA) {
				if onProgress != nil {
					onProgress(cliDownloadProgress{
						Stage:      "download",
						Downloaded: info.Size(),
						TotalBytes: info.Size(),
						LogLine:    "Reusing verified cached package: " + filepath.Base(destPath),
					})
				}
				return actual, nil
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "agent-harbor/"+version)
	client := &http.Client{Timeout: cliDownloadTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download failed: HTTP %d from %s", resp.StatusCode, rawURL)
	}
	tmp, err := os.CreateTemp(filepath.Dir(destPath), ".download-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	h := sha256.New()
	limited := io.LimitReader(resp.Body, cliMaxDownloadBytes+1)
	tracker := &progressTrackingReader{
		r:          limited,
		total:      resp.ContentLength,
		startedAt:  time.Now(),
		onProgress: onProgress,
	}
	n, err := io.Copy(io.MultiWriter(tmp, h), tracker)
	if err != nil {
		return "", err
	}
	if n > cliMaxDownloadBytes {
		return "", fmt.Errorf("download exceeded %d byte safety limit", cliMaxDownloadBytes)
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if expectedSHA != "" && !strings.EqualFold(actual, expectedSHA) {
		return "", fmt.Errorf("SHA-256 mismatch for %s: expected %s, got %s", filepath.Base(destPath), expectedSHA, actual)
	}
	if err := os.Chmod(tmpPath, 0600); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return "", err
	}
	cleanup = false
	return actual, nil
}

func codexTargetTriple(targetOS, targetArch string) (string, error) {
	switch targetOS + "/" + targetArch {
	case "darwin/arm64":
		return "aarch64-apple-darwin", nil
	case "darwin/amd64":
		return "x86_64-apple-darwin", nil
	case "linux/amd64":
		return "x86_64-unknown-linux-musl", nil
	case "linux/arm64":
		return "aarch64-unknown-linux-musl", nil
	default:
		return "", fmt.Errorf("unsupported Codex target platform %s/%s", targetOS, targetArch)
	}
}

func parseSHA256Sums(data []byte, filename string) (string, bool) {
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		if len(sum) == 64 && (name == filename || filepath.Base(name) == filename) {
			return sum, true
		}
	}
	return "", false
}

func downloadCodexPackage(ctx context.Context, targetOS, targetArch string, onProgress cliProgressFunc) (cliPackageArtifact, error) {
	return downloadCodexPackageVersion(ctx, "", targetOS, targetArch, onProgress)
}

func downloadCodexPackageVersion(ctx context.Context, requestedVersion, targetOS, targetArch string, onProgress cliProgressFunc) (cliPackageArtifact, error) {
	triple, err := codexTargetTriple(targetOS, targetArch)
	if err != nil {
		return cliPackageArtifact{}, err
	}
	if onProgress != nil {
		onProgress(cliDownloadProgress{Stage: cliStageDownloading, LogLine: fmt.Sprintf("Fetching Codex release manifest (%s/%s)…", targetOS, targetArch)})
	}
	adapter := codexCLIAdapter{}
	version := strings.TrimSpace(requestedVersion)
	if version == "" || strings.EqualFold(version, "latest") {
		latest, err := adapter.fetchLatest(ctx, "")
		if err != nil {
			return cliPackageArtifact{}, fmt.Errorf("failed to resolve latest Codex version: %w", err)
		}
		version = latest
	} else if sv := parseSemver(version); !sv.valid {
		return cliPackageArtifact{}, fmt.Errorf("invalid target Codex version %q", version)
	} else {
		version = sv.String()
	}
	base := strings.TrimRight(os.Getenv("AGENT_HARBOR_CODEX_RELEASE_BASE"), "/")
	if base == "" {
		base = "https://releases.openai.com/codex"
	}
	archiveName := fmt.Sprintf("codex-package-%s.tar.gz", triple)
	sumsURL := fmt.Sprintf("%s/releases/%s/codex-package_SHA256SUMS", base, version)
	archiveURL := fmt.Sprintf("%s/releases/%s/%s", base, version, archiveName)

	sumsData, err := cliHTTPGet(ctx, sumsURL, cliMaxMetadataSize)
	if err != nil {
		return cliPackageArtifact{}, fmt.Errorf("failed to fetch Codex SHA256SUMS: %w", err)
	}
	expectedSHA, ok := parseSHA256Sums(sumsData, archiveName)
	if !ok {
		return cliPackageArtifact{}, fmt.Errorf("checksum for %s not found in codex-package_SHA256SUMS", archiveName)
	}

	cacheRoot, err := cliPackageCacheRoot()
	if err != nil {
		return cliPackageArtifact{}, err
	}
	destPath := filepath.Join(cacheRoot, "codex", version, targetOS+"-"+targetArch, archiveName)
	wasCached := false
	if info, statErr := os.Stat(destPath); statErr == nil && info.Mode().IsRegular() {
		if strings.EqualFold(fileSHA256(destPath), expectedSHA) {
			wasCached = true
		}
	}
	if onProgress != nil {
		onProgress(cliDownloadProgress{Stage: cliStageDownloading, LogLine: fmt.Sprintf("Downloading %s (%s)…", archiveName, version)})
	}
	actualSHA, err := downloadFileWithSHA256(ctx, archiveURL, destPath, expectedSHA, onProgress)
	if err != nil {
		return cliPackageArtifact{}, err
	}
	return cliPackageArtifact{
		ClientID:    "codex",
		Version:     version,
		OS:          targetOS,
		Arch:        targetArch,
		ArchivePath: destPath,
		SHA256:      actualSHA,
		Format:      "tar.gz",
		Cached:      wasCached,
	}, nil
}

// Download a verified package for any supported OS/arch (used locally and by SSH upload).
func cliDownloadPackage(ctx context.Context, clientID, targetOS, targetArch string) (cliPackageArtifact, error) {
	adapter, ok := findCLIAdapter(clientID)
	if !ok {
		return cliPackageArtifact{}, fmt.Errorf("unknown CLI client %q", clientID)
	}
	if targetOS == "" {
		targetOS = runtime.GOOS
	}
	if targetArch == "" {
		targetArch = runtime.GOARCH
	}
	return adapter.downloadPackage(ctx, targetOS, targetArch, nil)
}

func copyAndVerifyPrivateSnapshot(srcPath, dstDir, expectedSHA string) (string, string, error) {
	if expectedSHA == "" || len(expectedSHA) != 64 {
		return "", "", errors.New("valid 64-character SHA-256 digest is required")
	}
	info, err := os.Stat(srcPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", fmt.Errorf("source package %q is not a readable regular file", srcPath)
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return "", "", err
	}
	defer src.Close()

	if err := os.MkdirAll(dstDir, 0700); err != nil {
		return "", "", err
	}
	tmp, err := os.CreateTemp(dstDir, ".verified-pkg-*")
	if err != nil {
		return "", "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := os.Chmod(tmpPath, 0600); err != nil {
		return "", "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(src, cliMaxDownloadBytes+1))
	if err != nil {
		return "", "", err
	}
	if n > cliMaxDownloadBytes {
		return "", "", fmt.Errorf("package exceeds %d byte safety limit", cliMaxDownloadBytes)
	}
	if err := tmp.Close(); err != nil {
		return "", "", err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(actual, expectedSHA) {
		return "", "", fmt.Errorf("SHA-256 mismatch for %s: expected %s, got %s", filepath.Base(srcPath), expectedSHA, actual)
	}
	cleanup = false
	return tmpPath, actual, nil
}

func ensureNoSymlinkParentsInRoot(root *os.Root, relPath string) error {
	parent := filepath.Dir(relPath)
	if parent == "." || parent == "" {
		return nil
	}
	parts := strings.Split(filepath.ToSlash(parent), "/")
	cur := ""
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		info, err := root.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("unsafe symlink parent component %q in archive path %q", cur, relPath)
		}
		if !info.IsDir() {
			return fmt.Errorf("non-directory parent component %q in archive path %q", cur, relPath)
		}
	}
	return nil
}

func safeExtractTarGz(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("invalid gzip archive: %w", err)
	}
	defer gz.Close()

	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDest, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(absDest)
	if err != nil {
		return err
	}
	defer root.Close()

	// Cap total decompressed bytes BELOW tar.Reader so skipped/padding entries cannot bypass limits.
	limitedStream := io.LimitReader(gz, cliMaxExtractBytes+1)
	tr := tar.NewReader(limitedStream)
	var totalBytes int64
	files := 0
	var createdSymlinks []string

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("corrupt tar archive: %w", err)
		}
		files++
		if files > cliMaxExtractFiles {
			return errors.New("archive contains too many entries")
		}
		cleanName := filepath.Clean(hdr.Name)
		if cleanName == "." && hdr.Typeflag == tar.TypeDir && hdr.Size == 0 {
			continue
		}
		if cleanName == "." || cleanName == "" || filepath.IsAbs(cleanName) || strings.HasPrefix(cleanName, ".."+string(filepath.Separator)) || cleanName == ".." {
			return fmt.Errorf("unsafe archive path: %q", hdr.Name)
		}
		if err := ensureNoSymlinkParentsInRoot(root, cleanName); err != nil {
			return err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(cleanName, 0700); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 || totalBytes+hdr.Size > cliMaxExtractBytes {
				return errors.New("archive exceeds maximum extracted size")
			}
			if parent := filepath.Dir(cleanName); parent != "." {
				if err := root.MkdirAll(parent, 0700); err != nil {
					return err
				}
			}
			mode := os.FileMode(hdr.Mode) & 0755
			if mode == 0 {
				mode = 0644
			}
			out, err := root.OpenFile(cleanName, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			written, copyErr := io.Copy(out, io.LimitReader(tr, cliMaxExtractBytes-totalBytes+1))
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			totalBytes += written
			if totalBytes > cliMaxExtractBytes {
				return errors.New("archive exceeds maximum extracted size")
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(hdr.Linkname) {
				return fmt.Errorf("unsafe absolute symlink in archive: %q", hdr.Linkname)
			}
			linkDest := filepath.Clean(filepath.Join(filepath.Dir(filepath.Join(absDest, cleanName)), hdr.Linkname))
			relLink, err := filepath.Rel(absDest, linkDest)
			if err != nil || strings.HasPrefix(relLink, "..") {
				return fmt.Errorf("symlink escapes extraction directory: %q -> %q", hdr.Name, hdr.Linkname)
			}
			if parent := filepath.Dir(cleanName); parent != "." {
				if err := root.MkdirAll(parent, 0700); err != nil {
					return err
				}
			}
			if err := root.Symlink(hdr.Linkname, cleanName); err != nil {
				return err
			}
			createdSymlinks = append(createdSymlinks, cleanName)
		default:
			return fmt.Errorf("unsupported archive entry type %d for %q", hdr.Typeflag, hdr.Name)
		}
	}

	evalRoot, err := filepath.EvalSymlinks(absDest)
	if err != nil {
		return fmt.Errorf("cannot verify extraction root: %w", err)
	}
	for _, sym := range createdSymlinks {
		full := filepath.Join(absDest, sym)
		resolved, err := filepath.EvalSymlinks(full)
		if err != nil {
			// Reject dangling or unverifiable symlink targets fail-closed so chained
			// symlinks can never resolve outside the release once created.
			return fmt.Errorf("unverifiable symlink target in archive: %q", sym)
		}
		rel, relErr := filepath.Rel(evalRoot, resolved)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("symlink %q resolves outside extraction directory", sym)
		}
	}
	return nil
}

func locateStagedBinary(stagingDir, binaryName string) (string, error) {
	direct := filepath.Join(stagingDir, binaryName)
	if nativeExecutable(direct) {
		return direct, nil
	}
	var found string
	_ = filepath.WalkDir(stagingDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || found != "" {
			return nil
		}
		base := filepath.Base(path)
		if base == binaryName || strings.HasPrefix(base, binaryName+"-") {
			if nativeExecutable(path) {
				found = path
				return filepath.SkipAll
			}
		}
		return nil
	})
	if found == "" {
		return "", fmt.Errorf("no native %q executable found in downloaded package", binaryName)
	}
	if found != direct {
		rel, err := filepath.Rel(stagingDir, found)
		if err != nil {
			return "", err
		}
		if err := os.Symlink(rel, direct); err != nil {
			return "", err
		}
	}
	return direct, nil
}

func randomHexToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func withCLIFileLock(lockPath string, fn func() error) error {
	return withCLIFileLockCtx(context.Background(), lockPath, fn)
}

func withCLIFileLockCtx(ctx context.Context, lockPath string, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

func cliPruneLockPath(root, clientID string) string {
	return filepath.Join(cliManagedDir(root, clientID), "prune.lock")
}

func withCLISharedPruneLock(root, clientID string, fn func() error) error {
	if root == "" {
		return fn()
	}
	lockPath := cliPruneLockPath(root, clientID)
	if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
		return fn()
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return fn()
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		return fn()
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

// Atomically resolve a Codex binary and hold its release .inuse.lock serialized against pruning.
func resolveAndLockCodexBinary(env []string) (string, func(), error) {
	root, _ := bridgeHome()
	var resolved string
	var release func()
	err := withCLISharedPruneLock(root, "codex", func() error {
		p, rErr := resolveCodexBinary(env)
		if rErr != nil {
			return rErr
		}
		resolved = p
		release = acquireManagedReleaseUseLock(p)
		return nil
	})
	if err != nil {
		return "", func() {}, err
	}
	return resolved, release, nil
}

// Atomically resolve a neutral CLI binary and hold its release .inuse.lock serialized against pruning.
func resolveAndLockNeutralCLIBinary(cliID, program string, env []string) (string, func(), error) {
	root, _ := bridgeHome()
	id := normalizeCLIID(cliID)
	if id == "" {
		id = normalizeCLIID(filepath.Base(program))
	}
	var resolved string
	var release func()
	err := withCLISharedPruneLock(root, id, func() error {
		p, rErr := resolveNeutralCLIBinary(cliID, program, env)
		if rErr != nil {
			return rErr
		}
		resolved = p
		release = acquireManagedReleaseUseLock(p)
		return nil
	})
	if err != nil {
		return "", func() {}, err
	}
	return resolved, release, nil
}

// Hold exclusive .inuse.lock through the entire directory removal so a concurrent launch
// can never acquire a shared lock on a release being deleted.
func tryPruneManagedRelease(releaseDir string) {
	lockPath := filepath.Join(releaseDir, ".inuse.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return // Release is actively locked by a live session.
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = os.RemoveAll(releaseDir)
}

func updateCLIClientsStateLocked(root string, mutate func(*cliClientsState) error) error {
	if err := ensureHome(root); err != nil {
		return err
	}
	return withCLIFileLock(filepath.Join(root, "cli-clients.lock"), func() error {
		state, err := readCLIClientsState(root)
		if err != nil {
			return fmt.Errorf("refusing to overwrite unreadable cli-clients.json: %w", err)
		}
		if err := mutate(&state); err != nil {
			return err
		}
		return writeCLIClientsState(root, state)
	})
}

func acquireManagedReleaseUseLock(binaryPath string) func() {
	if binaryPath == "" {
		return func() {}
	}
	dir := filepath.Dir(binaryPath)
	releaseDir := ""
	for range 4 {
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		if filepath.Base(parent) == "releases" {
			releaseDir = dir
			break
		}
		dir = parent
	}
	if releaseDir == "" {
		return func() {}
	}
	lockPath := filepath.Join(releaseDir, ".inuse.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return func() {}
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		_ = f.Close()
		return func() {}
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
}

func managedReleaseInUse(releaseDir string) bool {
	lockPath := filepath.Join(releaseDir, ".inuse.lock")
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0600)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return true
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

func restoreSymlinkTarget(linkPath, prevTarget string, hadPrev bool) {
	if !hadPrev {
		_ = os.Remove(linkPath)
		return
	}
	tmp := linkPath + ".rollback-" + randomHexToken(4)
	_ = os.Remove(tmp)
	if os.Symlink(prevTarget, tmp) == nil {
		if os.Rename(tmp, linkPath) != nil {
			_ = os.Remove(tmp)
		}
	}
}

func installManagedCLI(ctx context.Context, clientID string) (cliStatus, error) {
	return installManagedCLIWithProgress(ctx, clientID, nil)
}

func installManagedCLIWithProgress(ctx context.Context, clientID string, onProgress cliProgressFunc) (cliStatus, error) {
	return installManagedCLIForJob(ctx, clientID, "", "", "", onProgress)
}

func installManagedCLIForJob(ctx context.Context, clientID, targetVersion, expectedCustomPath, activeJobID string, onProgress cliProgressFunc) (cliStatus, error) {
	adapter, ok := findCLIAdapter(clientID)
	if !ok {
		return cliStatus{}, fmt.Errorf("unknown CLI client %q", clientID)
	}
	if !adapter.canManageInstall() {
		return cliStatus{}, fmt.Errorf("Harbor-managed install is not supported for %s", adapter.name())
	}
	var artifact cliPackageArtifact
	var err error
	if adapter.id() == "codex" {
		artifact, err = downloadCodexPackageVersion(ctx, targetVersion, runtime.GOOS, runtime.GOARCH, onProgress)
	} else {
		artifact, err = adapter.downloadPackage(ctx, runtime.GOOS, runtime.GOARCH, onProgress)
	}
	if err != nil {
		return cliStatus{}, err
	}
	return installManagedCLIFromArtifact(ctx, adapter, artifact, expectedCustomPath, activeJobID, onProgress)
}

func installManagedCLIFromArchive(ctx context.Context, clientID, archivePath, expectedSHA string) (cliStatus, error) {
	adapter, ok := findCLIAdapter(clientID)
	if !ok {
		return cliStatus{}, fmt.Errorf("unknown CLI client %q", clientID)
	}
	if !adapter.canManageInstall() {
		return cliStatus{}, fmt.Errorf("Harbor-managed install is not supported for %s", adapter.name())
	}
	format := "binary"
	if strings.HasSuffix(strings.ToLower(archivePath), ".tar.gz") || strings.HasSuffix(strings.ToLower(archivePath), ".tgz") {
		format = "tar.gz"
	}
	artifact := cliPackageArtifact{
		ClientID:    adapter.id(),
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		ArchivePath: archivePath,
		SHA256:      strings.ToLower(strings.TrimSpace(expectedSHA)),
		Format:      format,
	}
	return installManagedCLIFromArtifact(ctx, adapter, artifact, "", "", nil)
}

func installManagedCLIFromArtifact(ctx context.Context, adapter cliClientAdapter, artifact cliPackageArtifact, expectedCustomPath, activeJobID string, onProgress cliProgressFunc) (cliStatus, error) {
	root, err := bridgeHome()
	if err != nil {
		return cliStatus{}, err
	}
	if err := ensureHome(root); err != nil {
		return cliStatus{}, err
	}

	managedBase := cliManagedDir(root, adapter.id())
	lockPath := filepath.Join(root, "cli-bin", adapter.id()+".lock")
	err = withCLIFileLockCtx(ctx, lockPath, func() error {
		releasesDir := filepath.Join(managedBase, "releases")
		if err := os.MkdirAll(releasesDir, 0700); err != nil {
			return err
		}
		if onProgress != nil {
			onProgress(cliDownloadProgress{Stage: cliStageVerifying, LogLine: "Verifying SHA-256 checksum…"})
		}
		snapshotPath, _, err := copyAndVerifyPrivateSnapshot(artifact.ArchivePath, managedBase, artifact.SHA256)
		if err != nil {
			return err
		}
		defer os.Remove(snapshotPath)

		if err := ctx.Err(); err != nil {
			return err
		}
		if onProgress != nil {
			onProgress(cliDownloadProgress{Stage: cliStageExtracting, LogLine: "Extracting and probing executable…"})
		}
		releaseToken := randomHexToken(8)
		releaseDir := filepath.Join(releasesDir, releaseToken)
		if err := os.MkdirAll(releaseDir, 0700); err != nil {
			return err
		}
		cleanupRelease := true
		defer func() {
			if cleanupRelease {
				_ = os.RemoveAll(releaseDir)
			}
		}()

		var stagedBin string
		switch artifact.Format {
		case "tar.gz":
			if err := safeExtractTarGz(snapshotPath, releaseDir); err != nil {
				return err
			}
			stagedBin, err = locateStagedBinary(releaseDir, adapter.binaryName())
			if err != nil {
				return err
			}
		case "binary":
			stagedBin = filepath.Join(releaseDir, adapter.binaryName())
			src, err := os.Open(snapshotPath)
			if err != nil {
				return err
			}
			dst, err := os.OpenFile(stagedBin, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0700)
			if err != nil {
				src.Close()
				return err
			}
			_, copyErr := io.Copy(dst, src)
			src.Close()
			closeErr := dst.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return fmt.Errorf("unsupported package format %q", artifact.Format)
		}

		resolvedBin, _, err := adapter.validateBinary(stagedBin)
		if err != nil {
			return fmt.Errorf("staged %s executable failed validation: %w", adapter.name(), err)
		}
		_, detectedVer, err := adapter.detectVersion(ctx, resolvedBin, os.Environ())
		if err != nil {
			return fmt.Errorf("staged %s executable failed version check: %w", adapter.name(), err)
		}

		if onProgress != nil {
			onProgress(cliDownloadProgress{Stage: cliStageActivating, LogLine: fmt.Sprintf("Activating %s %s…", adapter.name(), detectedVer)})
		}
		return withCLIFileLockCtx(ctx, filepath.Join(root, "cli-clients.lock"), func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			currentLink := filepath.Join(managedBase, "current")
			previousLink := filepath.Join(managedBase, "previous")
			activateLocked := func() error {
				state, err := readCLIClientsState(root)
				if err != nil {
					return fmt.Errorf("refusing to activate install with unreadable cli-clients.json: %w", err)
				}
				if expectedCustomPath != "" || state.Clients[adapter.id()].CustomPath != "" {
					if state.Clients[adapter.id()].CustomPath != expectedCustomPath {
						return fmt.Errorf("%s custom path changed during update; refusing to overwrite new override", adapter.name())
					}
				}

				oldCurrentTarget := ""
				hadOldCurrent := false
				oldPrevTarget := ""
				hadOldPrev := false
				legacyDirBackup := ""

				if info, lstatErr := os.Lstat(previousLink); lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
					if t, rErr := os.Readlink(previousLink); rErr == nil {
						oldPrevTarget = t
						hadOldPrev = true
					}
				}
				if info, lstatErr := os.Lstat(currentLink); lstatErr == nil {
					if info.Mode()&os.ModeSymlink != 0 {
						if t, rErr := os.Readlink(currentLink); rErr == nil {
							oldCurrentTarget = t
							hadOldCurrent = true
						}
					} else if info.IsDir() {
						legacyDirBackup = filepath.Join(releasesDir, "legacy-"+randomHexToken(4))
						if err := os.Rename(currentLink, legacyDirBackup); err != nil {
							return fmt.Errorf("failed to migrate existing managed directory: %w", err)
						}
						oldCurrentTarget = filepath.Join("releases", filepath.Base(legacyDirBackup))
						hadOldCurrent = true
					}
				}

				relTarget := filepath.Join("releases", releaseToken)
				tmpLink := filepath.Join(managedBase, ".current-next-"+releaseToken)
				_ = os.Remove(tmpLink)
				if err := os.Symlink(relTarget, tmpLink); err != nil {
					if legacyDirBackup != "" {
						_ = os.Rename(legacyDirBackup, currentLink)
					}
					return fmt.Errorf("failed to stage activation symlink: %w", err)
				}
				if err := os.Rename(tmpLink, currentLink); err != nil {
					_ = os.Remove(tmpLink)
					if legacyDirBackup != "" {
						_ = os.Rename(legacyDirBackup, currentLink)
					}
					return fmt.Errorf("failed to activate new managed %s copy: %w", adapter.name(), err)
				}

				if hadOldCurrent && oldCurrentTarget != relTarget {
					tmpPrev := filepath.Join(managedBase, ".previous-next-"+releaseToken)
					_ = os.Remove(tmpPrev)
					if os.Symlink(oldCurrentTarget, tmpPrev) == nil {
						if os.Rename(tmpPrev, previousLink) != nil {
							_ = os.Remove(tmpPrev)
						}
					}
				}

				now := time.Now().UTC()
				ver := detectedVer
				if ver == "" {
					ver = artifact.Version
				}
				sha := fileSHA256(filepath.Join(releaseDir, adapter.binaryName()))
				state.Clients[adapter.id()] = cliClientRecord{
					Name:             adapter.name(),
					Binary:           adapter.binaryName(),
					Managed:          true,
					CustomPath:       "",
					InstalledVersion: ver,
					SHA256:           sha,
					UpdatedAt:        &now,
				}
				if err := writeCLIClientsState(root, state); err != nil {
					if legacyDirBackup != "" {
						_ = os.Remove(currentLink)
						_ = os.Rename(legacyDirBackup, currentLink)
					} else {
						restoreSymlinkTarget(currentLink, oldCurrentTarget, hadOldCurrent)
					}
					restoreSymlinkTarget(previousLink, oldPrevTarget, hadOldPrev)
					return fmt.Errorf("failed to commit CLI state (rolled back activation): %w", err)
				}
				cleanupRelease = false
				return nil
			}

			// Serialize activation and terminal job status with cancelCLIUpdateJob
			// under cliJobLock (always nested inside cli-clients.lock) so cancel and
			// activation can never split-brain.
			if activeJobID != "" {
				if err := withCLIJobLock(root, adapter.id(), func() error {
					cur, ok := readCLIUpdateJobRaw(root, adapter.id())
					if !ok || cur.JobID != activeJobID || cur.Status != cliJobStatusRunning {
						return context.Canceled
					}
					if err := activateLocked(); err != nil {
						return err
					}
					now := time.Now().UTC()
					ver := firstNonEmpty(detectedVer, artifact.Version)
					msg := fmt.Sprintf("Installed Harbor-managed %s %s", adapter.name(), ver)
					cur.Status = cliJobStatusSucceeded
					cur.Stage = cliStageDone
					cur.Percent = 100
					cur.FinishedAt = &now
					cur.UpdatedAt = now
					cur.Message = msg
					cur.LogTail = appendJobLog(cur.LogTail, msg)
					return writeCLIUpdateJobLocked(root, cur)
				}); err != nil {
					return err
				}
			} else if err := activateLocked(); err != nil {
				return err
			}

			keep := map[string]bool{releaseToken: true}
			if prevTarget, err := os.Readlink(previousLink); err == nil {
				keep[filepath.Base(prevTarget)] = true
			}
			// Serialize pruning with launch release resolution via prune.lock, and hold
			// each candidate's exclusive .inuse.lock through deletion.
			_ = withCLIFileLock(cliPruneLockPath(root, adapter.id()), func() error {
				if entries, err := os.ReadDir(releasesDir); err == nil {
					for _, e := range entries {
						if keep[e.Name()] {
							continue
						}
						tryPruneManagedRelease(filepath.Join(releasesDir, e.Name()))
					}
				}
				return nil
			})
			return nil
		})
	})
	if err != nil {
		return cliStatus{}, err
	}
	return probeCLIClient(ctx, adapter.id(), os.Environ())
}

// Clear Harbor-managed / custom overrides so a newly installed global/system CLI
// (e.g. via npmmirror) takes effect immediately instead of being shadowed by an
// older Harbor-managed copy.
func clearCLIManagedAndCustomPreference(clientID string) {
	root, err := bridgeHome()
	if err != nil || root == "" {
		return
	}
	norm := normalizeCLIID(clientID)
	_ = updateCLIClientsStateLocked(root, func(state *cliClientsState) error {
		rec, ok := state.Clients[norm]
		if !ok {
			return nil
		}
		if !rec.Managed && rec.CustomPath == "" {
			return nil
		}
		rec.Managed = false
		rec.CustomPath = ""
		now := time.Now().UTC()
		rec.UpdatedAt = &now
		state.Clients[norm] = rec
		return nil
	})
}

// Install a CLI client using either the official source (Harbor-managed archive
// for Codex, or official npm for npm-backed CLIs) or the China npm mirror
// (npm_config_registry=registry.npmmirror.com).
func installCLIWithSource(ctx context.Context, clientID, rawInstallSource string, onProgress cliProgressFunc) (cliStatus, error) {
	installSource, err := normalizeCLIInstallSource(rawInstallSource)
	if err != nil {
		return cliStatus{}, err
	}
	st, err := probeCLIClient(ctx, clientID, os.Environ())
	if err != nil {
		return cliStatus{}, err
	}
	adapter, ok := findStaticOrGenericCLIAdapter(st)
	if !ok {
		return cliStatus{}, fmt.Errorf("invalid CLI client %q", clientID)
	}
	if installSource == cliInstallSourceOfficial && adapter.canManageInstall() {
		return installManagedCLIWithProgress(ctx, clientID, onProgress)
	}
	mirrorPkg := cliMirrorNPMPackage(st, adapter)
	if mirrorPkg == "" {
		if installSource == cliInstallSourceCNMirror {
			return cliStatus{}, fmt.Errorf("China mirror install is unavailable for %s", st.Name)
		}
		return cliStatus{}, fmt.Errorf("automatic install is unavailable for %s", st.Name)
	}
	cmdArgs := []string{"npm", "install", "--global", "--", mirrorPkg + "@latest"}
	var extraEnv []string
	displayCmd := "npm install --global -- " + mirrorPkg + "@latest"
	if installSource == cliInstallSourceCNMirror {
		reg := cnNPMRegistry()
		extraEnv = []string{"npm_config_registry=" + reg}
		displayCmd = fmt.Sprintf("npm_config_registry=%s npm install --global -- %s@latest", reg, mirrorPkg)
	}
	if _, lookErr := exec.LookPath(cmdArgs[0]); lookErr != nil {
		if installSource == cliInstallSourceCNMirror {
			return cliStatus{}, fmt.Errorf("%s is required on PATH for China mirror install (%s)", cmdArgs[0], displayCmd)
		}
		return cliStatus{}, fmt.Errorf("%s is required on PATH to install %s (%s)", cmdArgs[0], st.Name, displayCmd)
	}
	if onProgress != nil {
		onProgress(cliDownloadProgress{Stage: cliStageRunning, LogLine: "Running: " + displayCmd})
	}
	runCtx, cancel := context.WithTimeout(ctx, cliDownloadTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, cmdArgs[0], cmdArgs[1:]...)
	cmd.Env = append(os.Environ(), extraEnv...)
	cmd.WaitDelay = 3 * time.Second
	outBuf := &limitedBuffer{limit: 256 << 10}
	cmd.Stdout = outBuf
	cmd.Stderr = outBuf
	if runErr := cmd.Run(); runErr != nil {
		snippet := strings.TrimSpace(cleanUI(outBuf.String()))
		if len(snippet) > 300 {
			snippet = snippet[len(snippet)-300:]
		}
		if snippet != "" {
			return st, fmt.Errorf("%s failed: %w (%s)", displayCmd, runErr, snippet)
		}
		return st, fmt.Errorf("%s failed: %w", displayCmd, runErr)
	}
	clearCLIManagedAndCustomPreference(st.ID)
	if onProgress != nil {
		onProgress(cliDownloadProgress{Stage: cliStageActivating, LogLine: "Probing installed " + st.Name + "…"})
	}
	updated, probeErr := probeCLIClient(ctx, st.ID, os.Environ())
	if probeErr != nil {
		return st, probeErr
	}
	if !updated.Installed {
		return updated, fmt.Errorf("%s finished, but %s was not found on PATH", displayCmd, st.BinaryName)
	}
	return updated, nil
}

// Verify that the reviewed update plan still matches the host's current state.
func verifyReviewedCLIUpdatePlan(ctx context.Context, expectedPlan cliUpdatePlan) (cliStatus, cliUpdatePlan, error) {
	st, err := probeCLIClient(ctx, expectedPlan.ClientID, os.Environ())
	if err != nil {
		return cliStatus{}, cliUpdatePlan{}, err
	}
	plan, err := rebuildReviewedCLIUpdatePlan(st, expectedPlan)
	return st, plan, err
}

func rebuildReviewedCLIUpdatePlan(st cliStatus, expectedPlan cliUpdatePlan) (cliUpdatePlan, error) {
	installSource := expectedPlan.InstallSource
	if installSource == "" {
		installSource = cliInstallSourceOfficial
	}
	currentPlan, err := buildCLIUpdatePlanWithSource(st, expectedPlan.Method == "managed", installSource)
	if err != nil {
		return cliUpdatePlan{}, err
	}
	if currentPlan.Method != expectedPlan.Method || currentPlan.Source != expectedPlan.Source || currentPlan.InstallSource != installSource || currentPlan.ExpectedCustomPath != expectedPlan.ExpectedCustomPath || !slices.Equal(currentPlan.Command, expectedPlan.Command) || !slices.Equal(currentPlan.Env, expectedPlan.Env) {
		return cliUpdatePlan{}, fmt.Errorf("%s installation changed since confirmation; review update again", st.Name)
	}
	// Preserve the reviewed target version when confirmed.
	if expectedPlan.TargetVersion != "" && expectedPlan.TargetVersion != "latest" {
		currentPlan.TargetVersion = expectedPlan.TargetVersion
	}
	return currentPlan, nil
}

func executeReviewedCLIUpdate(ctx context.Context, expectedPlan cliUpdatePlan) (cliStatus, string, error) {
	st, currentPlan, err := verifyReviewedCLIUpdatePlan(ctx, expectedPlan)
	if err != nil {
		return st, "", err
	}
	if currentPlan.Method == "managed" {
		updated, err := installManagedCLIForJob(ctx, currentPlan.ClientID, currentPlan.TargetVersion, currentPlan.ExpectedCustomPath, "", nil)
		if err != nil {
			return st, "", err
		}
		return updated, fmt.Sprintf("Installed Harbor-managed %s %s", updated.Name, updated.Version), nil
	}
	if len(currentPlan.Command) == 0 {
		return st, "", errors.New("no update command available")
	}
	runCtx, cancel := context.WithTimeout(ctx, cliDownloadTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, currentPlan.Command[0], currentPlan.Command[1:]...)
	cmd.Env = append(os.Environ(), currentPlan.Env...)
	cmd.WaitDelay = 2 * time.Second
	outBuf := &limitedBuffer{limit: 256 << 10}
	cmd.Stdout = outBuf
	cmd.Stderr = outBuf
	runErr := cmd.Run()
	if runErr != nil {
		snippet := strings.TrimSpace(cleanUI(outBuf.String()))
		if len(snippet) > 300 {
			snippet = snippet[len(snippet)-300:]
		}
		if snippet != "" {
			return st, "", fmt.Errorf("%s failed: %w (%s)", currentPlan.DisplayCommand, runErr, snippet)
		}
		return st, "", fmt.Errorf("%s failed: %w", currentPlan.DisplayCommand, runErr)
	}
	clearCLIManagedAndCustomPreference(currentPlan.ClientID)
	updated, probeErr := probeCLIClient(ctx, currentPlan.ClientID, os.Environ())
	if probeErr != nil {
		return st, "", probeErr
	}
	if updated.Version != "" && updated.LatestVersion != "" && !isNewerVersion(updated.Version, updated.LatestVersion) {
		updated.UpdateAvailable = false
	}
	return updated, fmt.Sprintf("Updated %s to %s via %s", updated.Name, orUnknown(updated.Version), currentPlan.DisplayCommand), nil
}

func setCLICustomPath(ctx context.Context, clientID, rawPath string) (cliStatus, error) {
	return setCLICustomPathWithLookup(ctx, clientID, rawPath, findOrCreateCLIAdapter)
}

func setCLICustomPathWithLookup(ctx context.Context, clientID, rawPath string, lookup func(string) (cliClientAdapter, bool)) (cliStatus, error) {
	adapter, ok := lookup(clientID)
	if !ok {
		return cliStatus{}, fmt.Errorf("invalid CLI client name %q", clientID)
	}
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return clearCLICustomPath(ctx, clientID)
	}
	trimmed, err := resolveCLIAbsoluteCustomPath(trimmed)
	if err != nil {
		return cliStatus{}, err
	}
	resolved, _, err := adapter.validateBinary(trimmed)
	if err != nil {
		return cliStatus{}, fmt.Errorf("invalid %s executable: %w", adapter.name(), err)
	}
	if _, _, err := adapter.detectVersion(ctx, resolved, os.Environ()); err != nil {
		return cliStatus{}, fmt.Errorf("%s executable failed version check: %w", adapter.name(), err)
	}
	root, err := bridgeHome()
	if err != nil {
		return cliStatus{}, err
	}
	if err := updateCLIClientsStateLocked(root, func(state *cliClientsState) error {
		rec := state.Clients[adapter.id()]
		rec.Name = adapter.name()
		rec.Binary = adapter.binaryName()
		rec.CustomPath = trimmed
		rec.Managed = false
		now := time.Now().UTC()
		rec.UpdatedAt = &now
		state.Clients[adapter.id()] = rec
		return nil
	}); err != nil {
		return cliStatus{}, err
	}
	return probeCLIClient(ctx, adapter.id(), os.Environ())
}

func resolveCLIAbsoluteCustomPath(path string) (string, error) {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			path = filepath.Join(home, path[2:])
		}
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("custom executable path must be an absolute path")
	}
	return filepath.Clean(path), nil
}

func clearCLICustomPath(ctx context.Context, clientID string) (cliStatus, error) {
	adapter, ok := findCLIAdapter(clientID)
	if !ok {
		return cliStatus{}, fmt.Errorf("unknown CLI client %q", clientID)
	}
	root, err := bridgeHome()
	if err != nil {
		return cliStatus{}, err
	}
	if err := updateCLIClientsStateLocked(root, func(state *cliClientsState) error {
		rec := state.Clients[adapter.id()]
		if rec.CustomPath != "" {
			rec.CustomPath = ""
		} else if rec.Managed {
			// When no custom path is set, clearing falls back to system PATH instead of Harbor-managed.
			rec.Managed = false
		}
		state.Clients[adapter.id()] = rec
		return nil
	}); err != nil {
		return cliStatus{}, err
	}
	return probeCLIClient(ctx, adapter.id(), os.Environ())
}
