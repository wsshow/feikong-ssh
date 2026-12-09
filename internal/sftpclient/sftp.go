package sftpclient

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"feikong-ssh/internal/config"
	"feikong-ssh/internal/credential"
	"feikong-ssh/internal/policy"
	"feikong-ssh/internal/pool"
	"github.com/pkg/sftp"
)

type Service struct {
	Config *config.Config
	Pool   *pool.Pool
}

type FileInfo struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	Mode      string    `json:"mode"`
	Directory bool      `json:"is_dir"`
	Modified  time.Time `json:"modified"`
}

func info(st fs.FileInfo) FileInfo {
	return FileInfo{st.Name(), st.Size(), st.Mode().String(), st.IsDir(), st.ModTime().UTC()}
}

type remote struct {
	client  *sftp.Client
	host    config.Host
	dataDir string
}

func (s Service) use(ctx context.Context, p pool.Prompts, host string, write bool, fn func(remote) error) error {
	h, err := s.Config.Host(host)
	if err != nil {
		return err
	}
	if write && h.Readonly {
		return policy.Fail("readonly", "host %q is read-only", host)
	}
	if write && len(h.RemotePathPrefixes) == 0 {
		return policy.Fail("path_denied", "host %q has no writable remote path prefixes", host)
	}
	session, lease, err := s.Pool.Session(ctx, host, p)
	if err != nil {
		return err
	}
	defer lease.Release()
	defer session.Close()
	stop := lease.Watch(ctx, session)
	defer stop()
	in, err := session.StdinPipe()
	if err != nil {
		return err
	}
	out, err := session.StdoutPipe()
	if err != nil {
		return err
	}
	errOut, err := session.StderrPipe()
	if err != nil {
		return err
	}
	go func() { _, _ = io.Copy(io.Discard, errOut) }()
	if err := session.RequestSubsystem("sftp"); err != nil {
		return err
	}
	client, err := sftp.NewClientPipe(out, in)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	defer func() {
		_ = session.Close()
		_ = client.Close()
	}()
	err = fn(remote{client, h, s.Config.Dir})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// resolve follows symlinks component by component. SFTP RealPath alone varies
// across servers, especially for symlinks and destinations that do not exist.
func (r remote) resolve(name string, create bool) (string, error) {
	absolute, err := r.absolute(name)
	if err != nil {
		return "", err
	}
	canonical, err := r.canonical(absolute, create)
	if err == nil {
		err = r.checkPath(canonical)
	}
	return canonical, err
}

func (r remote) absolute(name string) (string, error) {
	if name == "" || strings.ContainsRune(name, 0) {
		return "", policy.Fail("path_denied", "invalid remote path")
	}
	if !path.IsAbs(name) {
		wd, err := r.client.Getwd()
		if err != nil {
			return "", policy.Fail("path_denied", "cannot resolve remote working directory: %v", err)
		}
		name = path.Join(wd, name)
	}
	return path.Clean(name), nil
}

func (r remote) canonical(name string, create bool) (string, error) {
	links := 0
	for {
		parts := strings.Split(strings.TrimPrefix(name, "/"), "/")
		current, followed := "/", false
		for i, part := range parts {
			current = path.Join(current, part)
			st, err := r.client.Lstat(current)
			if create && i == len(parts)-1 && errors.Is(err, fs.ErrNotExist) {
				break
			}
			if err != nil {
				return "", policy.Fail("path_denied", "cannot resolve remote path %q: %v", current, err)
			}
			if st.Mode()&fs.ModeSymlink == 0 {
				continue
			}
			links++
			if links > 40 {
				return "", policy.Fail("path_denied", "too many symlinks in remote path")
			}
			dst, err := r.client.ReadLink(current)
			if err != nil {
				return "", policy.Fail("path_denied", "cannot resolve remote symlink %q: %v", current, err)
			}
			if !path.IsAbs(dst) {
				dst = path.Join(path.Dir(current), dst)
			}
			name = path.Join(dst, strings.Join(parts[i+1:], "/"))
			followed = true
			break
		}
		if !followed {
			break
		}
	}
	return name, nil
}

func (r remote) checkPath(name string) error {
	if len(r.host.RemotePathPrefixes) == 0 {
		return nil
	}
	for _, prefix := range r.host.RemotePathPrefixes {
		if policy.RemoteContains(prefix, name) {
			return nil
		}
	}
	return policy.Fail("path_denied", "remote path outside allowed prefixes: %s", name)
}

// Removing or renaming a symlink acts on the link itself. Check both the
// entry and its resolved target while returning the actual entry name.
func (r remote) entry(name string, create bool) (string, error) {
	absolute, err := r.absolute(name)
	if err != nil {
		return "", err
	}
	if _, err := r.resolve(absolute, create); err != nil {
		return "", err
	}
	parent, err := r.canonical(path.Dir(absolute), false)
	if err != nil {
		return "", err
	}
	entry := path.Join(parent, path.Base(absolute))
	return entry, r.checkPath(entry)
}

func (s Service) List(ctx context.Context, p pool.Prompts, host, name string) ([]FileInfo, error) {
	list := []FileInfo{}
	err := s.use(ctx, p, host, false, func(r remote) error {
		resolved, err := r.resolve(name, false)
		if err != nil {
			return err
		}
		items, err := r.client.ReadDirContext(ctx, resolved)
		for _, item := range items {
			list = append(list, info(item))
		}
		slices.SortFunc(list, func(a, b FileInfo) int { return strings.Compare(a.Name, b.Name) })
		return err
	})
	return list, err
}

func (s Service) Stat(ctx context.Context, p pool.Prompts, host, name string) (FileInfo, error) {
	var result FileInfo
	err := s.use(ctx, p, host, false, func(r remote) error {
		resolved, err := r.resolve(name, false)
		if err != nil {
			return err
		}
		st, err := r.client.Stat(resolved)
		if err == nil {
			result = info(st)
		}
		return err
	})
	return result, err
}

func (s Service) Read(ctx context.Context, p pool.Prompts, host, name string) ([]byte, error) {
	var content []byte
	err := s.use(ctx, p, host, false, func(r remote) error {
		resolved, err := r.resolve(name, false)
		if err != nil {
			return err
		}
		limit := min(s.Config.Defaults.MaxOutputBytes, s.Config.Defaults.MaxFileBytes)
		tooLarge := func() error {
			if s.Config.Defaults.MaxFileBytes < s.Config.Defaults.MaxOutputBytes {
				return policy.Fail("file_too_large", "file exceeds %d bytes", limit)
			}
			return policy.Fail("output_too_large", "file exceeds %d bytes; use ssh_download", limit)
		}
		f, err := r.openFile(resolved, limit, tooLarge)
		if err != nil {
			return err
		}
		defer f.Close()
		content, err = io.ReadAll(io.LimitReader(f, limit+1))
		if int64(len(content)) > limit {
			content = nil
			return tooLarge()
		}
		return err
	})
	return content, err
}

func (s Service) Write(ctx context.Context, p pool.Prompts, host, name string, content io.Reader) error {
	return s.use(ctx, p, host, true, func(r remote) error {
		resolved, err := r.resolve(name, true)
		if err != nil {
			return err
		}
		return r.put(resolved, content, s.Config.Defaults.MaxFileBytes)
	})
}

func (s Service) Mkdir(ctx context.Context, p pool.Prompts, host, name string) error {
	return s.use(ctx, p, host, true, func(r remote) error {
		resolved, err := r.resolve(name, true)
		if err != nil {
			return err
		}
		return r.client.Mkdir(resolved)
	})
}

func (s Service) Rename(ctx context.Context, p pool.Prompts, host, from, to string) error {
	return s.use(ctx, p, host, true, func(r remote) error {
		src, err := r.entry(from, false)
		if err != nil {
			return err
		}
		dst, err := r.entry(to, true)
		if err != nil {
			return err
		}
		return r.rename(src, dst)
	})
}

func (s Service) Remove(ctx context.Context, p pool.Prompts, host, name string) error {
	if !s.Config.Policy.AllowRemove {
		h, err := s.Config.Host(host)
		if err != nil {
			return err
		}
		if h.Readonly {
			return policy.Fail("readonly", "host %q is read-only", host)
		}
		return policy.Fail("policy_denied", "remote removal is disabled")
	}
	return s.use(ctx, p, host, true, func(r remote) error {
		resolved, err := r.entry(name, false)
		if err != nil {
			return err
		}
		st, err := r.client.Lstat(resolved)
		if err != nil {
			return err
		}
		if st.IsDir() {
			return r.client.RemoveDirectory(resolved)
		}
		return r.client.Remove(resolved)
	})
}

func (r remote) rename(from, to string) error {
	if _, ok := r.client.HasExtension("posix-rename@openssh.com"); ok {
		return r.client.PosixRename(from, to)
	}
	return r.client.Rename(from, to)
}

func (r remote) openFile(name string, limit int64, tooLarge func() error) (*sftp.File, error) {
	st, err := r.client.Stat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, policy.Fail("not_supported", "%s is not a regular file", name)
	}
	if st.Size() > limit {
		return nil, tooLarge()
	}
	return r.client.Open(name)
}

func fileSizeError(limit int64) error {
	return policy.Fail("file_too_large", "file exceeds %d bytes", limit)
}

func copyBounded(dst io.Writer, src io.Reader, limit int64) error {
	n, err := io.Copy(dst, io.LimitReader(src, limit+1))
	if n > limit {
		return fileSizeError(limit)
	}
	return err
}

func (r remote) put(name string, src io.Reader, limit int64) error {
	tmp := path.Join(path.Dir(name), ".fkssh-"+rand.Text())
	if err := r.checkPath(tmp); err != nil {
		// A prefix can authorize a single file without authorizing siblings.
		// In that case stage the bounded contents in the local data directory.
		return r.putFromLocalStage(name, src, limit)
	}
	f, err := r.client.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	defer r.client.Remove(tmp)
	err = f.Chmod(0600)
	if err == nil {
		err = copyBounded(f, src, limit)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if _, ok := r.client.HasExtension("posix-rename@openssh.com"); ok {
		return r.client.PosixRename(tmp, name)
	}
	if err := r.client.Rename(tmp, name); err != nil {
		// SFTP v3 Rename can reject an existing destination.
		st, statErr := r.client.Lstat(name)
		if statErr != nil || !st.Mode().IsRegular() {
			return err
		}
		input, openErr := r.client.Open(tmp)
		if openErr != nil {
			return openErr
		}
		defer input.Close()
		return r.replaceFile(name, input, limit)
	}
	return nil
}

func (r remote) putFromLocalStage(name string, src io.Reader, limit int64) error {
	if err := config.PrivateDir(r.dataDir); err != nil {
		return err
	}
	stage, err := os.CreateTemp(r.dataDir, ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(stage.Name())
	defer stage.Close()
	if err := copyBounded(stage, src, limit); err != nil {
		return err
	}
	if _, err := stage.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return r.replaceFile(name, stage, limit)
}

func (r remote) replaceFile(name string, src io.Reader, limit int64) error {
	st, err := r.client.Lstat(name)
	if err == nil && !st.Mode().IsRegular() {
		return policy.Fail("not_supported", "%s is not a regular file", name)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := r.client.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	if st == nil {
		err = f.Chmod(0600)
	}
	if err == nil {
		err = copyBounded(f, src, limit)
	}
	return errors.Join(err, f.Close())
}

// SplitEndpoint treats a drive-rooted Windows name as local on every platform.
func SplitEndpoint(arg string) (host, name string, remote bool) {
	host, name, remote = strings.Cut(arg, ":")
	drive := len(host) == 1 && strings.ContainsAny(host, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if !remote || strings.ContainsAny(host, "/\\") || drive && (strings.HasPrefix(name, "/") || strings.HasPrefix(name, "\\")) {
		return "", arg, false
	}
	return host, name, true
}

type local struct {
	root          *os.Root
	base          string
	protected     []localProtection
	credentialDir string
}

type localProtection struct {
	name string
	tree bool
}

func (s Service) protectedPaths() []localProtection {
	dir := s.Config.Dir
	items := []localProtection{
		{filepath.Join(s.Config.Home, ".ssh"), true},
		{filepath.Join(dir, "logs"), true}, {filepath.Join(dir, "jobs"), true},
		{filepath.Join(dir, "config.toml"), false}, {filepath.Join(dir, "config.lock"), false},
		{filepath.Join(dir, "known_hosts"), false}, {filepath.Join(dir, "known_hosts.lock"), false},
		{s.Config.File, false}, {s.Config.Expand(s.Config.OpenSSH.ConfigPath), false},
	}
	for _, h := range s.Config.Hosts() {
		if h.IdentityFile != "" {
			items = append(items, localProtection{h.IdentityFile, false})
		}
	}
	protected := make([]localProtection, 0, len(items))
	for _, item := range items {
		name, err := policy.CanonicalLocal(item.name)
		if err == nil {
			protected = append(protected, localProtection{name, item.tree})
		}
	}
	return protected
}

// Compare directory identities as well as paths on case-insensitive volumes.
func (l local) checkCredentials(name string) error {
	denied := policy.Fail("path_denied", "cannot transfer SSH credential files")
	if policy.LocalContains(l.credentialDir, name) {
		return denied
	}
	dir, err := os.Stat(l.credentialDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for current := name; ; current = filepath.Dir(current) {
		st, err := os.Stat(current)
		if err == nil && os.SameFile(dir, st) {
			return denied
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if current == filepath.Dir(current) {
			return nil
		}
	}
}

func (l local) checkDestination(name string) error {
	for _, item := range l.protected {
		if policy.LocalContains(item.name, name) && (item.tree || policy.LocalContains(name, item.name)) {
			return policy.Fail("path_denied", "cannot write to protected local path %q", name)
		}
	}
	return l.checkCredentials(name)
}

func (s Service) local(location string, restricted, write bool) (local, string, error) {
	location = s.Config.Expand(location)
	var base, rel, canonical string
	var err error
	if restricted {
		var prefixes []string
		for _, prefix := range s.Config.Policy.LocalPathPrefixes {
			prefixes = append(prefixes, s.Config.Expand(prefix))
		}
		base, rel, err = policy.LocalPath(location, prefixes)
		canonical = filepath.Join(base, rel)
	} else {
		canonical, err = policy.CanonicalLocal(location)
		base, rel = filepath.Dir(canonical), filepath.Base(canonical)
	}
	if err != nil {
		return local{}, "", err
	}
	l := local{base: base, credentialDir: filepath.Join(s.Config.Dir, credential.Directory)}
	if write {
		l.protected = s.protectedPaths()
		if err := l.checkDestination(canonical); err != nil {
			return local{}, "", err
		}
	}
	l.root, err = os.OpenRoot(base)
	return l, rel, err
}

func (s Service) Upload(ctx context.Context, p pool.Prompts, host, localName, remoteName string, recursive, restricted bool) error {
	return s.use(ctx, p, host, true, func(r remote) error {
		l, src, err := s.local(localName, restricted, false)
		if err != nil {
			return err
		}
		defer l.root.Close()
		dst, err := r.resolve(remoteName, true)
		if err != nil {
			return err
		}
		if st, err := r.client.Stat(dst); err == nil && st.IsDir() {
			dst = path.Join(dst, filepath.Base(filepath.Clean(localName)))
		}
		return s.upload(ctx, r, l, src, dst, recursive)
	})
}

func (s Service) upload(ctx context.Context, r remote, l local, src, dst string, recursive bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dst, err := r.resolve(dst, true)
	if err != nil {
		return err
	}
	if err := l.checkCredentials(filepath.Join(l.base, src)); err != nil {
		return err
	}
	st, err := l.root.Lstat(src)
	if err != nil {
		return err
	}
	if st.IsDir() {
		if !recursive {
			return policy.Fail("not_supported", "directory transfer requires cp -r")
		}
		if err := r.client.Mkdir(dst); err != nil {
			existing, statErr := r.client.Stat(dst)
			if statErr != nil || !existing.IsDir() {
				return err
			}
		}
		dir, err := l.root.Open(src)
		if err != nil {
			return err
		}
		entries, err := dir.ReadDir(-1)
		_ = dir.Close()
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := s.upload(ctx, r, l, filepath.Join(src, entry.Name()), path.Join(dst, entry.Name()), true); err != nil {
				return err
			}
		}
		return nil
	}
	if !st.Mode().IsRegular() {
		return policy.Fail("not_supported", "%s is not a regular file", src)
	}
	if st.Size() > s.Config.Defaults.MaxFileBytes {
		return fileSizeError(s.Config.Defaults.MaxFileBytes)
	}
	f, err := l.root.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return r.put(dst, f, s.Config.Defaults.MaxFileBytes)
}

func (s Service) Download(ctx context.Context, p pool.Prompts, host, remoteName, localName string, recursive, restricted bool) error {
	return s.use(ctx, p, host, false, func(r remote) error {
		src, err := r.resolve(remoteName, false)
		if err != nil {
			return err
		}
		l, dst, err := s.local(localName, restricted, true)
		if err != nil {
			return err
		}
		defer l.root.Close()
		if st, err := l.root.Stat(dst); err == nil && st.IsDir() {
			name := path.Base(path.Clean(remoteName))
			if name == "." || name == ".." {
				name = path.Base(src)
			}
			if !localNameComponent(name) {
				return policy.Fail("path_denied", "invalid local filename %q", name)
			}
			dst = filepath.Join(dst, name)
		}
		return s.download(ctx, r, l, src, dst, recursive, map[string]bool{})
	})
}

func localNameComponent(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\:\x00")
}

func (s Service) download(ctx context.Context, r remote, l local, src, dst string, recursive bool, parents map[string]bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	src, err := r.resolve(src, false)
	if err != nil {
		return err
	}
	dest, err := policy.CanonicalLocal(filepath.Join(l.base, dst))
	if err != nil {
		return policy.Fail("path_denied", "unsafe download destination %q", dst)
	}
	if err := l.checkDestination(dest); err != nil {
		return err
	}
	// Never traverse existing destination symlinks while writing a directory.
	if dest != filepath.Join(l.base, dst) {
		return policy.Fail("path_denied", "download destination contains a symlink: %s", dst)
	}
	st, err := r.client.Stat(src)
	if err != nil {
		return err
	}
	if st.IsDir() {
		if !recursive {
			return policy.Fail("not_supported", "directory transfer requires cp -r")
		}
		if parents[src] {
			return policy.Fail("path_denied", "remote directory cycle at %s", src)
		}
		parents[src] = true
		defer delete(parents, src)
		if err := l.root.MkdirAll(dst, 0700); err != nil {
			return err
		}
		items, err := r.client.ReadDirContext(ctx, src)
		if err != nil {
			return err
		}
		for _, item := range items {
			if !localNameComponent(item.Name()) {
				return policy.Fail("path_denied", "invalid local filename %q", item.Name())
			}
			if err := s.download(ctx, r, l, path.Join(src, item.Name()), filepath.Join(dst, item.Name()), true, parents); err != nil {
				return err
			}
		}
		return nil
	}
	limit := s.Config.Defaults.MaxFileBytes
	f, err := r.openFile(src, limit, func() error { return fileSizeError(limit) })
	if err != nil {
		return err
	}
	defer f.Close()
	tmp := filepath.Join(filepath.Dir(dst), ".fkssh-"+rand.Text())
	out, err := l.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer l.root.Remove(tmp)
	err = copyBounded(out, f, limit)
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	if err := l.root.Rename(tmp, dst); err != nil {
		return fmt.Errorf("save download: %w", err)
	}
	return nil
}
