package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/metadata/ffprobe"
)

func main() {
	src := flag.String("src", "", "Source audio file or directory (never modified)")
	dest := flag.String("dest", "", "Destination local directory or remote SSH path (user@host:/path)")
	dryRun := flag.Bool("dry-run", false, "Print planned layout without copying or scanning")
	overwrite := flag.Bool("overwrite", false, "Overwrite existing destination files")
	serverURL := flag.String("server", "", "Optional enfilade-server base URL to trigger rescan after import")
	storageID := flag.String("storage-id", "", "Optional storage location ID to rescan")
	token := flag.String("token", os.Getenv("ENFILADE_TOKEN"), "Bearer access token for rescan (or ENFILADE_TOKEN env)")
	flag.Parse()

	if strings.TrimSpace(*src) == "" || strings.TrimSpace(*dest) == "" {
		fmt.Fprintln(os.Stderr, "usage: enfilade-import --src <file|dir> --dest <dir|user@host:/path> [--dry-run] [--overwrite] [--server URL --storage-id ID --token TOKEN]")
		os.Exit(2)
	}

	files, err := collectAudioFiles(*src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error scanning source: %v\n", err)
		os.Exit(1)
	}
	if len(files) == 0 {
		fmt.Println("No supported audio files found.")
		return
	}

	ctx := context.Background()
	probe := ffprobe.New()
	remote, isRemote := ParseRemoteDest(*dest)
	var copied, skipped, failed int

	for _, f := range files {
		meta, err := probe.Extract(ctx, f)
		if err != nil {
			// Fall back to filename layout if ffprobe is missing or fails on a file.
			meta = domain.ExtractedMetadata{}
		}
		rel := FormatDestRelPath(meta, f)

		if isRemote {
			remoteFile := path.Join(remote.Path, filepath.ToSlash(rel))
			if *dryRun {
				fmt.Printf("[dry-run] %s -> %s:%s\n", f, remote.Host, remoteFile)
				continue
			}
			if err := uploadRemote(ctx, f, remote.Host, remoteFile, *overwrite); err != nil {
				fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", f, err)
				failed++
				continue
			}
			fmt.Printf("OK   %s -> %s:%s\n", f, remote.Host, remoteFile)
			copied++
			continue
		}

		dstPath := filepath.Join(*dest, rel)
		if *dryRun {
			fmt.Printf("[dry-run] %s -> %s\n", f, dstPath)
			continue
		}
		didCopy, err := copyLocalAtomic(f, dstPath, *overwrite)
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", f, err)
			failed++
			continue
		}
		if didCopy {
			fmt.Printf("OK   %s -> %s\n", f, dstPath)
			copied++
		} else {
			fmt.Printf("SKIP %s (exists)\n", dstPath)
			skipped++
		}
	}

	if *dryRun {
		return
	}
	fmt.Printf("Done: %d imported, %d skipped, %d failed.\n", copied, skipped, failed)

	if copied > 0 && strings.TrimSpace(*serverURL) != "" && strings.TrimSpace(*storageID) != "" {
		if strings.TrimSpace(*token) == "" {
			fmt.Fprintln(os.Stderr, "WARN: --server and --storage-id set, but no --token / ENFILADE_TOKEN provided; skipping rescan.")
		} else if err := triggerRescan(ctx, *serverURL, *storageID, *token); err != nil {
			fmt.Fprintf(os.Stderr, "WARN: rescan trigger failed: %v\n", err)
		} else {
			fmt.Println("Rescan triggered (202 Accepted).")
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}

func collectAudioFiles(root string) ([]string, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if IsAudioFile(root) {
			return []string{root}, nil
		}
		return nil, fmt.Errorf("not a supported audio file: %s", root)
	}
	var out []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if IsAudioFile(p) {
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

func copyLocalAtomic(src, dst string, overwrite bool) (bool, error) {
	if !overwrite {
		if _, err := os.Stat(dst); err == nil {
			return false, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer func() { _ = in.Close() }()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return false, err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	return true, nil
}

func uploadRemote(ctx context.Context, src, host, remoteFile string, overwrite bool) error {
	remoteDir := path.Dir(remoteFile)
	mkdirCmd := exec.CommandContext(ctx, "ssh", host, "mkdir", "-p", "--", shellQuote(remoteDir))
	if out, err := mkdirCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ssh mkdir failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	args := []string{"-a", "--protect-args"}
	if !overwrite {
		args = append(args, "--ignore-existing")
	}
	args = append(args, "--", src, fmt.Sprintf("%s:%s", host, remoteFile))
	rsyncCmd := exec.CommandContext(ctx, "rsync", args...)
	if out, err := rsyncCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("rsync failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func triggerRescan(ctx context.Context, baseURL, storageID, token string) error {
	endpoint := strings.TrimRight(baseURL, "/") + "/api/v1/storage-locations/" + storageID + "/scan"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	httpClient := &http.Client{Timeout: 15 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("server returned HTTP %d", resp.StatusCode)
	}
	return nil
}
