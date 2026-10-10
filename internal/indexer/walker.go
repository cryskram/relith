package indexer

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/git-pkgs/gitignore"
)

var skipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"target":       true,
	"build":        true,
	"dist":         true,
	"out":          true,
	"bin":          true,
	"obj":          true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	".env":         true,
	".mypy_cache":  true,
	".cache":       true,
	"__MACOSX":     true,
	".hg":          true,
	".svn":         true,
	".idea":        true,
	".vscode":      true,
	".DS_Store":    true,
	".sass-cache":  true,
	"coverage":     true,
	".next":        true,
	".nuxt":        true,
}

var binaryExts = map[string]bool{
	".o": true, ".so": true, ".dylib": true, ".dll": true,
	".exe": true, ".bin": true, ".out": true, ".a": true, ".lib": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".bmp": true,
	".ico": true, ".webp": true, ".avif": true, ".tiff": true, ".tif": true,
	".mp3": true, ".wav": true, ".ogg": true, ".flac": true, ".aac": true, ".wma": true,
	".mp4": true, ".avi": true, ".mkv": true, ".mov": true, ".wmv": true, ".webm": true,
	".zip": true, ".tar": true, ".gz": true, ".bz2": true, ".xz": true, ".7z": true, ".rar": true,
	".pdf": true, ".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true,
	".ttf": true, ".otf": true, ".woff": true, ".woff2": true, ".eot": true,
	".pyc": true, ".pyo": true, ".class": true, ".jar": true, ".war": true,
	".deb": true, ".rpm": true, ".dmg": true, ".iso": true, ".img": true,
	".log": true, ".dump": true, ".core": true,
	".min.js": true, ".min.css": true,
}

type FileInfo struct {
	RelPath  string
	FullPath string
	Size     int64
	ModTime  int64
}

var highValueFiles = map[string]bool{
	"main.go":        true,
	"app.go":         true,
	"main.rs":        true,
	"lib.rs":         true,
	"index.js":       true,
	"index.ts":       true,
	"index.tsx":      true,
	"index.jsx":      true,
	"main.js":        true,
	"main.ts":        true,
	"main.py":        true,
	"__init__.py":    true,
	"package.json":   true,
	"tsconfig.json":  true,
	"go.mod":         true,
	"Cargo.toml":     true,
	"pyproject.toml": true,
}

type RepoIgnoreMatcher struct {
	mu         sync.Mutex
	root       string
	matcher    *gitignore.Matcher
	loadedDirs map[string]struct{}
}

func NewRepoIgnoreMatcher(rootPath string) (*RepoIgnoreMatcher, error) {
	rootPath, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, err
	}
	return &RepoIgnoreMatcher{
		root:       rootPath,
		matcher:    gitignore.New(rootPath),
		loadedDirs: map[string]struct{}{".": {}},
	}, nil
}

// IsIgnored applies root and nested .gitignore rules plus Relith's default
// dependency/build-directory skips. Paths are relative to the repository root.
func (m *RepoIgnoreMatcher) IsIgnored(relPath string, isDir bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	relPath = filepath.ToSlash(filepath.Clean(relPath))
	if relPath == "." {
		return false, nil
	}
	if isDir && skipDirs[filepath.Base(relPath)] {
		return true, nil
	}

	parts := strings.Split(relPath, "/")
	for i := 1; i < len(parts); i++ {
		dir := strings.Join(parts[:i], "/")
		if skipDirs[filepath.Base(dir)] || m.matcher.MatchPath(dir, true) {
			return true, nil
		}
		if _, loaded := m.loadedDirs[dir]; loaded {
			continue
		}
		if err := addNestedIgnoreFile(m.matcher, filepath.Join(m.root, filepath.FromSlash(dir)), dir); err != nil {
			return false, err
		}
		m.loadedDirs[dir] = struct{}{}
	}
	return m.matcher.MatchPath(relPath, isDir), nil
}

// EnterDirectory loads ignore rules for a directory after its parent rules
// have established that the directory itself is included.
func (m *RepoIgnoreMatcher) EnterDirectory(relPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	relPath = filepath.ToSlash(filepath.Clean(relPath))
	if relPath == "." {
		return nil
	}
	if _, loaded := m.loadedDirs[relPath]; loaded {
		return nil
	}
	if err := addNestedIgnoreFile(m.matcher, filepath.Join(m.root, filepath.FromSlash(relPath)), relPath); err != nil {
		return err
	}
	m.loadedDirs[relPath] = struct{}{}
	return nil
}

func WalkRepo(rootPath string, maxFileSize int64) ([]FileInfo, error) {
	rootPath, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, err
	}

	matcher, err := NewRepoIgnoreMatcher(rootPath)
	if err != nil {
		return nil, err
	}
	var high, normal []FileInfo
	err = filepath.WalkDir(rootPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}

		rel, err := filepath.Rel(rootPath, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)

		if d.IsDir() {
			ignored, err := matcher.IsIgnored(relSlash, true)
			if err != nil {
				return err
			}
			if ignored {
				return fs.SkipDir
			}
			if err := matcher.EnterDirectory(relSlash); err != nil {
				return err
			}
			return nil
		}

		ignored, err := matcher.IsIgnored(relSlash, false)
		if err != nil {
			return err
		}
		if ignored {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}

		if info.Size() == 0 {
			return nil
		}
		if maxFileSize > 0 && info.Size() > maxFileSize {
			return nil
		}

		ext := strings.ToLower(filepath.Ext(rel))
		if binaryExts[ext] {
			return nil
		}
		name := strings.ToLower(filepath.Base(rel))
		if strings.HasPrefix(name, ".") {
			return nil
		}

		files := &normal
		if highValueFiles[name] {
			files = &high
		}
		*files = append(*files, FileInfo{
			RelPath:  rel,
			FullPath: path,
			Size:     info.Size(),
			ModTime:  info.ModTime().UnixNano(),
		})
		return nil
	})

	return append(high, normal...), err
}

func addNestedIgnoreFile(matcher *gitignore.Matcher, dir, relDir string) error {
	ignorePath := filepath.Join(dir, ".gitignore")
	info, err := os.Stat(ignorePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat ignore file %s: %w", ignorePath, err)
	}
	const maxIgnoreFileSize = 1 << 20
	if info.Size() > maxIgnoreFileSize {
		return fmt.Errorf("ignore file %s exceeds %d bytes", ignorePath, maxIgnoreFileSize)
	}
	patterns, err := os.ReadFile(ignorePath)
	if err != nil {
		return fmt.Errorf("read ignore file %s: %w", ignorePath, err)
	}
	matcher.AddPatterns(patterns, relDir)
	return nil
}

func ReadFileContent(path string, maxSize int64) (string, error) {
	if maxSize > 0 {
		info, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		if info.Size() > maxSize {
			return "", nil
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
