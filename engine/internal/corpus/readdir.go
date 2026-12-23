package corpus

import (
	"io/fs"
	"os"
)

// entry is one directory entry with the stat fields change detection needs.
type entry struct {
	name    string
	size    int64
	modNS   int64
	chgNS   int64 // inode change time; 0 where the platform does not report it
	isDir   bool
	regular bool
}

// readDirPortable lists an open directory with ReadDir + Lstat per entry.
func readDirPortable(f *os.File) ([]entry, error) {
	des, err := f.ReadDir(-1)
	if err != nil {
		return nil, err //nolint:wrapcheck // wrapped by the walker
	}
	out := make([]entry, 0, len(des))
	for _, d := range des {
		e := entry{name: d.Name(), isDir: d.IsDir(), regular: d.Type().IsRegular()}
		if d.Type()&fs.ModeSymlink != 0 {
			e.isDir, e.regular = false, false
		}
		if e.regular {
			info, err := d.Info()
			if err != nil {
				continue // vanished
			}
			e.size, e.modNS, e.chgNS = info.Size(), info.ModTime().UnixNano(), changeNS(info)
		}
		out = append(out, e)
	}
	return out, nil
}

// DirStat is one entry of ReadDirStat.
type DirStat struct {
	Name     string
	Size     int64
	ModNS    int64
	ChangeNS int64 // inode change time; 0 where the platform does not report it
	IsDir    bool
	Regular  bool
}

// ReadDirStat lists a directory with each regular file's size, mtime and ctime,
// using the fastest reader for the platform (getattrlistbulk on darwin,
// where a per-file lstat serializes). Symlinks are neither dirs nor regular.
func ReadDirStat(dir string) ([]DirStat, error) {
	f, err := os.Open(dir) //nolint:gosec // G304: callers walk their own instance
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller treats any error as unreadable
	}
	defer func() { _ = f.Close() }()
	es, err := readDirFile(f)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller treats any error as unreadable
	}
	out := make([]DirStat, len(es))
	for i, e := range es {
		out[i] = DirStat{e.name, e.size, e.modNS, e.chgNS, e.isDir, e.regular}
	}
	return out, nil
}
