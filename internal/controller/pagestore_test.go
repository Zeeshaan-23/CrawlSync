package controller

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"crawlsync/internal/urlmanager"
)

func TestLocalPageStore(t *testing.T) {
	t.Run("ShardedAtomicSaveAndRead", func(t *testing.T) {
		storageDir := filepath.Join(t.TempDir(), "pages")
		store := NewLocalPageStore(storageDir)

		pageURL := "https://example.com/articles/hello-world"
		body := []byte("<html><body><h1>Hello</h1></body></html>")

		savedPath, err := store.Save(pageURL, body)
		if err != nil {
			t.Fatalf("Save failed: %v", err)
		}

		rel, err := filepath.Rel(storageDir, savedPath)
		if err != nil {
			t.Fatalf("filepath.Rel failed: %v", err)
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) != 2 {
			t.Fatalf("expected 1-level sharded path <ab>/<file>, got %q", rel)
		}
		if !urlmanager.IsValidShardDir(parts[0]) {
			t.Errorf("shard dir %q is not a valid [0-9a-f]{2} directory", parts[0])
		}
		if filepath.Ext(parts[1]) != ".html" {
			t.Errorf("expected .html extension, got %q", parts[1])
		}

		// Verify round-trip Read returns exact body.
		got, err := store.Read(savedPath)
		if err != nil {
			t.Fatalf("Read failed: %v", err)
		}
		if string(got) != string(body) {
			t.Errorf("Read body = %q, want %q", string(got), string(body))
		}

		// Overwrite existing file atomically and confirm no .tmp leftovers.
		updated := []byte("<html><body><h1>Updated</h1></body></html>")
		savedPath2, err := store.Save(pageURL, updated)
		if err != nil {
			t.Fatalf("overwrite Save failed: %v", err)
		}
		if savedPath2 != savedPath {
			t.Errorf("expected deterministic path %q on overwrite, got %q", savedPath, savedPath2)
		}
		got2, err := store.Read(savedPath2)
		if err != nil {
			t.Fatalf("Read after overwrite failed: %v", err)
		}
		if string(got2) != string(updated) {
			t.Errorf("Read updated body = %q, want %q", string(got2), string(updated))
		}

		shardDir := filepath.Dir(savedPath)
		entries, err := os.ReadDir(shardDir)
		if err != nil {
			t.Fatalf("ReadDir(%q) failed: %v", shardDir, err)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".tmp") {
				t.Errorf("unexpected leftover temp file %q in shard dir %q", e.Name(), shardDir)
			}
		}
		if len(entries) != 1 {
			t.Errorf("expected exactly 1 file in shard dir %q, found %d", shardDir, len(entries))
		}
	})

	t.Run("DefaultEmptyStorageDir", func(t *testing.T) {
		store := NewLocalPageStore("")
		wantDir := filepath.Join("data", "pages")
		if store.storageDir != wantDir {
			t.Errorf("NewLocalPageStore(\"\").storageDir = %q, want %q", store.storageDir, wantDir)
		}
		validPath := filepath.Join(wantDir, "ab", "example_com_abcdef012345.html")
		absValid, err := store.Validate(validPath)
		if err != nil {
			t.Fatalf("Validate(%q) failed: %v", validPath, err)
		}
		wantAbs, _ := filepath.Abs(validPath)
		if absValid != wantAbs {
			t.Errorf("Validate returned %q, want %q", absValid, wantAbs)
		}
	})

	t.Run("ReadRejectsTraversalAndInvalidLayouts", func(t *testing.T) {
		storageDir := filepath.Join(t.TempDir(), "pages")
		store := NewLocalPageStore(storageDir)

		cases := []struct {
			name string
			path string
		}{
			{
				name: "ParentTraversal",
				path: filepath.Join(storageDir, "..", "secret.html"),
			},
			{
				name: "InvalidShardName",
				path: filepath.Join(storageDir, "zz", "page_0123456789ab.html"),
			},
			{
				name: "DepthTwoNested",
				path: filepath.Join(storageDir, "ab", "cd", "page_0123456789ab.html"),
			},
			{
				name: "EmptyPath",
				path: "",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := store.Read(tc.path)
				if err == nil {
					t.Fatalf("expected Read(%q) to fail, got nil error", tc.path)
				}
				if !strings.Contains(err.Error(), "security violation:") {
					t.Errorf("expected error containing %q, got %q", "security violation:", err.Error())
				}
			})
		}
	})

	t.Run("RejectsSymlinkedShardDirOnSaveAndTargetFileOnRead", func(t *testing.T) {
		base := t.TempDir()
		storageDir := filepath.Join(base, "pages")
		outsideDir := filepath.Join(base, "outside")
		if err := os.MkdirAll(storageDir, 0755); err != nil {
			t.Fatalf("MkdirAll storageDir failed: %v", err)
		}
		if err := os.MkdirAll(outsideDir, 0755); err != nil {
			t.Fatalf("MkdirAll outsideDir failed: %v", err)
		}

		store := NewLocalPageStore(storageDir)
		pageURL := "https://example.com/symlink-target"

		// Compute shard dir for pageURL by saving into a sibling probe store first.
		probeStore := NewLocalPageStore(filepath.Join(base, "probe"))
		probePath, err := probeStore.Save(pageURL, []byte("probe"))
		if err != nil {
			t.Fatalf("probe Save failed: %v", err)
		}
		shard := filepath.Base(filepath.Dir(probePath))
		filename := filepath.Base(probePath)

		symlinkShard := filepath.Join(storageDir, shard)
		if err := os.Symlink(outsideDir, symlinkShard); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks unavailable on Windows without privilege: %v", err)
			}
			t.Fatalf("os.Symlink(outsideDir, symlinkShard) failed: %v", err)
		}

		if _, err := store.Save(pageURL, []byte("<html>evil</html>")); err == nil || !strings.Contains(err.Error(), "security violation:") {
			t.Errorf("expected Save through symlinked shard dir to fail with security violation, got %v", err)
		}

		// Ensure nothing was written into outsideDir.
		outsideEntries, err := os.ReadDir(outsideDir)
		if err != nil {
			t.Fatalf("ReadDir(outsideDir) failed: %v", err)
		}
		if len(outsideEntries) != 0 {
			t.Errorf("expected 0 files written to outsideDir, found %d", len(outsideEntries))
		}

		// Also verify Read rejects a symlinked target file inside a real shard dir.
		realStorage := filepath.Join(base, "real_pages")
		realShard := filepath.Join(realStorage, shard)
		if err := os.MkdirAll(realShard, 0755); err != nil {
			t.Fatalf("MkdirAll realShard failed: %v", err)
		}
		outsideFile := filepath.Join(outsideDir, "secret.html")
		if err := os.WriteFile(outsideFile, []byte("secret"), 0644); err != nil {
			t.Fatalf("WriteFile outsideFile failed: %v", err)
		}
		symlinkFile := filepath.Join(realShard, filename)
		if err := os.Symlink(outsideFile, symlinkFile); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks unavailable on Windows without privilege: %v", err)
			}
			t.Fatalf("os.Symlink(outsideFile, symlinkFile) failed: %v", err)
		}

		realStore := NewLocalPageStore(realStorage)
		if _, err := realStore.Read(symlinkFile); err == nil || !strings.Contains(err.Error(), "security violation:") {
			t.Errorf("expected Read of symlinked target file to fail with security violation, got %v", err)
		}
	})
}
