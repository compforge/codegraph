package evaluation_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

const projectsDir = "../../corpus/projects"

type repository struct {
	Name          string `json:"name" toml:"-"`
	Repository    string `json:"repository"`
	Commit        string `json:"commit"`
	ArchiveSHA256 string `json:"archiveSHA256"`
	Language      string `json:"language" toml:"-"`
	SourceRoot    string `json:"sourceRoot,omitempty"`
}

func (r repository) file(name string) string {
	return filepath.Join(projectsDir, r.Language, r.Name, name)
}

// +spec=Project names also select the output directory. A selector must
// identify one pinned input across all languages.
// +link=component://docs/verifier/corpus.md#仓库输入与评测范围
func repositories(projects fs.FS) ([]repository, error) {
	dirs, err := fs.Glob(projects, "*/*")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var repos []repository
	for _, dir := range dirs {
		language, name, _ := strings.Cut(dir, "/")
		if language != "go" && language != "python" && language != "typescript" {
			return nil, fmt.Errorf("unsupported corpus language %q", language)
		}
		if name == "all" || strings.Contains(name, ",") || seen[name] {
			return nil, fmt.Errorf("ambiguous corpus name %q in %s", name, dir)
		}
		seen[name] = true
		file := dir + "/project.toml"
		data, err := fs.ReadFile(projects, file)
		if err != nil {
			return nil, err
		}
		var repo repository
		if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&repo); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if !strings.HasPrefix(repo.Repository, "https://github.com/") || !hexDigest(repo.Commit, 20) || !hexDigest(repo.ArchiveSHA256, sha256.Size) {
			return nil, fmt.Errorf("%s requires a GitHub repository, full commit and archive SHA-256", file)
		}
		if language == "python" && !fs.ValidPath(repo.SourceRoot) {
			return nil, fmt.Errorf("%s requires a relative sourceRoot", file)
		}
		repo.Language, repo.Name = language, name
		repos = append(repos, repo)
	}
	if len(repos) == 0 {
		return nil, fmt.Errorf("no corpus projects found")
	}
	return repos, nil
}

func hexDigest(value string, size int) bool {
	data, err := hex.DecodeString(value)
	return err == nil && len(data) == size
}

// Cache only checksum-verified archives; each run gets a fresh source copy.
func prepare(ctx context.Context, repo repository, dest string) error {
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	archive := filepath.Join(cache, "codegraph-corpus", repo.ArchiveSHA256+".tar.gz")
	data, err := os.ReadFile(archive)
	if os.IsNotExist(err) {
		url := "https://codeload.github.com/" + strings.TrimPrefix(repo.Repository, "https://github.com/") + "/tar.gz/" + repo.Commit
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		client := &http.Client{Timeout: 60 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("archive %s: %s", repo.Name, resp.Status)
		}
		data, err = io.ReadAll(io.LimitReader(resp.Body, (32<<20)+1))
		if err != nil {
			return err
		}
		if len(data) > 32<<20 {
			return fmt.Errorf("archive exceeds 32 MiB: %s", repo.Name)
		}
	} else if err != nil {
		return err
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != repo.ArchiveSHA256 {
		return fmt.Errorf("archive checksum mismatch: %s got %s", repo.Name, got)
	}
	if err := os.MkdirAll(filepath.Dir(archive), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(archive, data, 0644); err != nil {
		return err
	}
	return unpack(data, dest)
}

func unpack(data []byte, dest string) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var total int64
	type fileLink struct{ name, relative, target string }
	var links []fileLink
	for {
		h, err := tr.Next()
		if err == io.EOF {
			// Create links only after extraction. Every target must be a regular file,
			// so an archive link can never redirect a later extraction write.
			for _, link := range links {
				target := filepath.Join(dest, filepath.Dir(link.relative), link.target)
				info, err := os.Lstat(target)
				if err != nil {
					return err
				}
				if !info.Mode().IsRegular() {
					return fmt.Errorf("archive link target is not a regular file: %s", link.relative)
				}
				if err := os.MkdirAll(filepath.Dir(link.name), 0755); err != nil {
					return err
				}
				if err := os.Symlink(link.target, link.name); err != nil {
					return err
				}
			}
			return nil
		}
		if err != nil {
			return err
		}
		_, relative, _ := strings.Cut(h.Name, "/")
		if relative == "" {
			continue
		}
		if !filepath.IsLocal(relative) {
			return fmt.Errorf("non-local archive path %q", h.Name)
		}
		name := filepath.Join(dest, relative)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(name, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += h.Size
			if total > 128<<20 {
				return fmt.Errorf("expanded archive exceeds 128 MiB")
			}
			if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
				return err
			}
			f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0644)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, tr)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(h.Linkname) || !filepath.IsLocal(filepath.Join(filepath.Dir(relative), h.Linkname)) {
				return fmt.Errorf("non-local archive link %q", h.Name)
			}
			links = append(links, fileLink{name, relative, h.Linkname})
		default:
			return fmt.Errorf("unsupported archive entry %q type %d", h.Name, h.Typeflag)
		}
	}
}
