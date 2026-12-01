// Package share serves one host directory or file over a private 9P connection.
package share

import (
	"fmt"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hugelgupf/p9/fsimpl/templatefs"
	"github.com/hugelgupf/p9/linux"
	"github.com/hugelgupf/p9/p9"
)

// Share confines directory operations to an os.Root. A file export holds only
// that file's handle and presents it inside a synthetic one-entry directory.
type Share struct {
	root     *os.Root
	single   *os.File
	readonly bool
	mu       sync.Mutex
	ids      map[string]uint64
	nextID   uint64
	owners   *owners
}

// An owner is the user and group that the guest gave a file.
type owner struct{ uid, gid uint32 }

// owners holds the owners of the files of one source that are not root's.
//
// On the host every file belongs to the user who runs the guest, and stays
// so. What the guest sets is kept here for as long as the process runs, for
// all shares of the source: a container that takes ownership of a directory
// before it drops its privileges can then write to it, and so can the next
// container of the same project. A later process finds the files to be
// root's again.
type owners struct {
	mu    sync.Mutex
	files map[string]owner
}

var sources sync.Map // The source of a share to its *owners.

func (o *owners) get(name string) owner {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.files[name]
}

func (o *owners) set(name string, to owner) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if to == (owner{}) {
		delete(o.files, name)
	} else {
		o.files[name] = to
	}
}

// moved gives the entries of a map for old, and for what is below it, to
// renamed. It serves both the owners and the identities of a share.
func moved[T any](entries map[string]T, old, renamed string) {
	delete(entries, renamed)
	for name, entry := range entries {
		suffix, under := strings.CutPrefix(name, old+string(filepath.Separator))
		if name == old || under {
			updated := renamed
			if under {
				updated = filepath.Join(renamed, suffix)
			}
			delete(entries, name)
			entries[updated] = entry
		}
	}
}

func Open(source string, readonly bool) (*Share, error) {
	info, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	s := &Share{readonly: readonly, ids: make(map[string]uint64)}
	// Two names for one directory share its owners.
	key := source
	if resolved, err := filepath.EvalSymlinks(source); err == nil {
		key, _ = filepath.Abs(resolved)
	}
	known, _ := sources.LoadOrStore(key, &owners{files: map[string]owner{}})
	s.owners = known.(*owners)
	switch {
	case info.IsDir():
		s.root, err = os.OpenRoot(source)
	case info.Mode().IsRegular():
		flag := os.O_RDONLY
		if !readonly {
			flag = os.O_RDWR
		}
		s.single, err = os.OpenFile(source, flag, 0)
	default:
		return nil, fmt.Errorf("volume source %q must be a directory or regular file", source)
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}
func (s *Share) FileMount() bool { return s.single != nil }

// Own records the owner of a file of a directory share, as the guest's chown
// does. name is relative to the directory, with slashes.
func (s *Share) Own(name string, uid, gid int) {
	s.owners.set(filepath.FromSlash(path.Clean(name)), owner{uint32(uid), uint32(gid)})
}
func (s *Share) Close() error {
	if s.single != nil {
		return s.single.Close()
	}
	return s.root.Close()
}
func (s *Share) Serve(c net.Conn) error   { return p9.NewServer(s).Handle(c, c) }
func (s *Share) Attach() (p9.File, error) { return &node{s: s, name: "."}, nil }

type node struct {
	templatefs.NoopFile
	s    *Share
	name string
	f    *os.File
}

func (n *node) child(name string) (*node, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." || strings.ContainsAny(name, "/\\") {
		return nil, linux.EINVAL
	}
	if n.s.single != nil && (n.name != "." || name != "file") {
		return nil, linux.ENOENT
	}
	return &node{s: n.s, name: filepath.Join(n.name, name)}, nil
}

func (n *node) attr() (p9.QID, p9.Attr, error) {
	var info os.FileInfo
	var err error
	switch {
	case n.s.single != nil:
		info, err = n.s.single.Stat()
	case n.f != nil:
		info, err = n.f.Stat()
	default:
		info, err = n.s.root.Lstat(n.name)
	}
	if err != nil {
		return p9.QID{}, p9.Attr{}, err
	}
	mode := p9.ModeFromOS(info.Mode())
	if n.s.single != nil && n.name == "." {
		mode = p9.ModeDirectory | 0555
	}
	t := info.ModTime()
	n.s.mu.Lock()
	id := n.s.ids[n.name]
	if id == 0 {
		n.s.nextID++
		id = n.s.nextID
		n.s.ids[n.name] = id
	}
	n.s.mu.Unlock()
	q := p9.QID{Path: id, Type: mode.QIDType()}
	own := n.s.owners.get(n.name)
	return q, p9.Attr{Mode: mode, UID: p9.UID(own.uid), GID: p9.GID(own.gid), Size: uint64(info.Size()), NLink: 1, BlockSize: 4096, Blocks: uint64((info.Size() + 511) / 512), MTimeSeconds: uint64(t.Unix()), MTimeNanoSeconds: uint64(t.Nanosecond()), CTimeSeconds: uint64(t.Unix()), CTimeNanoSeconds: uint64(t.Nanosecond())}, nil
}

// created records the owner of a new file. Linux names the group in its
// request, but the user only when it attaches, which the server does not
// pass on. The file gets the user of its directory: that is right for the
// container that owns the directory it writes to, and gives a file that root
// puts into another user's directory to that user.
func (n *node) created(c *node, gid p9.GID) {
	own := n.s.owners.get(n.name)
	if gid.Ok() {
		own.gid = uint32(gid)
	}
	n.s.owners.set(c.name, own)
}
func (n *node) GetAttr(req p9.AttrMask) (p9.QID, p9.AttrMask, p9.Attr, error) {
	q, a, err := n.attr()
	mask := p9.AttrMask{Mode: true, UID: true, GID: true, NLink: true, Size: true, INo: true, MTime: true, CTime: true, Blocks: true}
	return q, mask, a, err
}
func (n *node) Walk(names []string) ([]p9.QID, p9.File, error) {
	cur := &node{s: n.s, name: n.name}
	var ids []p9.QID
	for _, name := range names {
		next, err := cur.child(name)
		if err != nil {
			return nil, nil, err
		}
		q, _, err := next.attr()
		if err != nil {
			return nil, nil, err
		}
		ids = append(ids, q)
		cur = next
	}
	return ids, cur, nil
}
func (n *node) Open(flags p9.OpenFlags) (p9.QID, uint32, error) {
	q, a, err := n.attr()
	if err != nil {
		return q, 0, err
	}
	// Only translate Linux wire flags with portable host equivalents.
	mode := flags.OSFlags()
	const trunc = p9.OpenFlags(01000)
	if n.s.readonly && (mode != os.O_RDONLY || flags&trunc != 0) {
		return q, 0, linux.EROFS
	}
	if !(a.Mode.IsRegular() || a.Mode.IsDir()) {
		return q, 0, linux.EACCES
	}
	if flags&trunc != 0 {
		mode |= os.O_TRUNC
	}
	if n.s.single != nil {
		if n.name == "file" {
			n.f = n.s.single
			if mode&os.O_TRUNC != 0 {
				err = n.f.Truncate(0)
			}
		}
	} else {
		n.f, err = n.s.root.OpenFile(n.name, mode, 0)
	}
	return q, 0, err
}
func (n *node) Close() error {
	if n.f != nil && n.f != n.s.single {
		return n.f.Close()
	}
	return nil
}
func (n *node) FSync() error {
	if n.f != nil {
		return n.f.Sync()
	}
	return nil
}
func (n *node) ReadAt(b []byte, off int64) (int, error) {
	if n.f == nil {
		return 0, linux.EBADF
	}
	return n.f.ReadAt(b, off)
}
func (n *node) WriteAt(b []byte, off int64) (int, error) {
	if n.s.readonly {
		return 0, linux.EROFS
	}
	if n.f == nil {
		return 0, linux.EBADF
	}
	return n.f.WriteAt(b, off)
}
func (n *node) Readdir(off uint64, count uint32) (p9.Dirents, error) {
	names := []string{"file"}
	if n.s.root != nil {
		entries, err := fs.ReadDir(n.s.root.FS(), n.name)
		if err != nil {
			return nil, err
		}
		names = make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
	}
	var out p9.Dirents
	for ; off < uint64(len(names)); off++ {
		name := names[off]
		size := uint32(24 + len(name))
		if size > count {
			break
		}
		count -= size
		child, err := n.child(name)
		if err != nil {
			continue
		}
		q, attr, err := child.attr()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, p9.Dirent{QID: q, Type: p9.QIDType(attr.Mode.FileType() >> 12), Offset: off + 1, Name: name})
	}
	return out, nil
}
func (n *node) mutableChild(name string) (*node, error) {
	if n.s.readonly || n.s.single != nil {
		return nil, linux.EROFS
	}
	return n.child(name)
}
func (n *node) Create(name string, flags p9.OpenFlags, mode p9.FileMode, _ p9.UID, gid p9.GID) (p9.File, p9.QID, uint32, error) {
	c, err := n.mutableChild(name)
	if err != nil {
		return nil, p9.QID{}, 0, err
	}
	c.f, err = n.s.root.OpenFile(c.name, os.O_CREATE|os.O_EXCL|flags.OSFlags(), mode.OSMode().Perm())
	if err != nil {
		return nil, p9.QID{}, 0, err
	}
	n.created(c, gid)
	q, _, err := c.attr()
	if err != nil {
		c.Close()
		return nil, q, 0, err
	}
	return c, q, 0, nil
}
func (n *node) Mkdir(name string, mode p9.FileMode, _ p9.UID, gid p9.GID) (p9.QID, error) {
	c, err := n.mutableChild(name)
	if err == nil {
		err = n.s.root.Mkdir(c.name, mode.OSMode().Perm())
	}
	if err != nil {
		return p9.QID{}, err
	}
	n.created(c, gid)
	q, _, err := c.attr()
	return q, err
}
func (n *node) UnlinkAt(name string, flags uint32) error {
	c, err := n.mutableChild(name)
	if err != nil {
		return err
	}
	info, err := n.s.root.Lstat(c.name)
	if err != nil {
		return err
	}
	const atRemovedir = 0x200
	if info.IsDir() && flags&atRemovedir == 0 {
		return linux.EISDIR
	}
	if !info.IsDir() && flags&atRemovedir != 0 {
		return linux.ENOTDIR
	}
	if err = n.s.root.Remove(c.name); err != nil {
		return err
	}
	n.s.mu.Lock()
	delete(n.s.ids, c.name)
	n.s.mu.Unlock()
	n.s.owners.set(c.name, owner{})
	return nil
}
func (n *node) RenameAt(old string, parent p9.File, name string) error {
	src, err := n.mutableChild(old)
	if err != nil {
		return err
	}
	dst, err := parent.(*node).mutableChild(name)
	if err != nil {
		return err
	}
	if src.name == dst.name {
		return nil
	}
	if err = n.s.root.Rename(src.name, dst.name); err != nil {
		return err
	}
	n.s.mu.Lock()
	moved(n.s.ids, src.name, dst.name)
	n.s.mu.Unlock()
	n.s.owners.mu.Lock()
	moved(n.s.owners.files, src.name, dst.name)
	n.s.owners.mu.Unlock()
	return nil
}
func (n *node) Renamed(parent p9.File, name string) {
	n.name = filepath.Join(parent.(*node).name, name)
}
func (n *node) Readlink() (string, error) {
	if n.s.root == nil {
		return "", linux.EINVAL
	}
	return n.s.root.Readlink(n.name)
}
func (n *node) Symlink(target, name string, _ p9.UID, gid p9.GID) (p9.QID, error) {
	c, err := n.mutableChild(name)
	if err != nil {
		return p9.QID{}, err
	}
	if err = n.s.root.Symlink(target, c.name); err != nil {
		return p9.QID{}, err
	}
	n.created(c, gid)
	q, _, err := c.attr()
	return q, err
}
func (n *node) SetAttr(m p9.SetAttrMask, a p9.SetAttr) error {
	if n.s.readonly {
		return linux.EROFS
	}
	if n.s.single != nil && n.name == "." {
		return linux.EROFS
	}
	if m.UID || m.GID {
		// The guest has checked that its process may do this.
		own := n.s.owners.get(n.name)
		if m.UID {
			own.uid = uint32(a.UID)
		}
		if m.GID {
			own.gid = uint32(a.GID)
		}
		n.s.owners.set(n.name, own)
	}
	if m.Size {
		f := n.f
		if f == nil {
			f = n.s.single
		}
		if f == nil {
			var err error
			f, err = n.s.root.OpenFile(n.name, os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			defer f.Close()
		}
		if err := f.Truncate(int64(a.Size)); err != nil {
			return err
		}
	}
	if m.Permissions {
		var err error
		if n.s.single != nil {
			err = n.s.single.Chmod(a.Permissions.OSMode().Perm())
		} else {
			err = n.s.root.Chmod(n.name, a.Permissions.OSMode().Perm())
		}
		if err != nil {
			return err
		}
	}
	if (m.ATime || m.MTime) && n.s.root != nil {
		var at, mt time.Time
		if m.ATime {
			at = time.Now()
			if m.ATimeNotSystemTime {
				at = time.Unix(int64(a.ATimeSeconds), int64(a.ATimeNanoSeconds))
			}
		}
		if m.MTime {
			mt = time.Now()
			if m.MTimeNotSystemTime {
				mt = time.Unix(int64(a.MTimeSeconds), int64(a.MTimeNanoSeconds))
			}
		}
		return n.s.root.Chtimes(n.name, at, mt)
	}
	return nil
}
