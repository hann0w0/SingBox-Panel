package panel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hann0w0/singbox-panel/internal/config"
)

// jwtSecretFile holds the auto-generated JWT secret, stored next to the SQLite
// database so it survives service restarts (an ephemeral secret would log
// every user out on each restart).
const jwtSecretFile = ".jwt_secret"

// ResolveJWTSecret returns the secret used to sign session tokens.
//
// An explicit JWT_SECRET (config or env) always wins. Otherwise, for the
// default SQLite deployment, a secret is generated once and persisted beside
// the database so operators never have to supply one and sessions survive
// restarts. Non-file databases must provide an explicit secret: an ephemeral
// key would also make encrypted OneDrive authorization undecryptable after a
// restart and could otherwise degrade to a public constant in derived keys.
func ResolveJWTSecret(cfg config.PanelConfig) (string, error) {
	if strings.TrimSpace(cfg.JWTSecret) != "" {
		return cfg.JWTSecret, nil
	}
	if driver := strings.TrimSpace(cfg.Database.Driver); driver != "" && !strings.EqualFold(driver, "sqlite") {
		return "", fmt.Errorf("jwt_secret is required for %s databases", cfg.Database.Driver)
	}

	dbPath := sqliteFilePath(cfg.Database.DSN)
	if dbPath == "" {
		return randHex(32), nil
	}
	dir := filepath.Dir(dbPath)
	if dir == "" {
		dir = "."
	}
	path := filepath.Join(dir, jwtSecretFile)

	info, statErr := os.Lstat(path)
	if statErr == nil {
		return readExistingJWTSecret(path, info)
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return "", fmt.Errorf("stat jwt secret %q: %w", path, statErr)
	}

	secret := randHex(32)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create data dir for jwt secret: %w", err)
	}
	if err := createJWTSecretFileExclusive(path, []byte(secret+"\n")); err != nil {
		if errors.Is(err, os.ErrExist) {
			info, lerr := os.Lstat(path)
			if lerr != nil {
				return "", fmt.Errorf("stat jwt secret %q after concurrent create: %w", path, lerr)
			}
			return readExistingJWTSecret(path, info)
		}
		return "", fmt.Errorf("persist jwt secret: %w", err)
	}
	return secret, nil
}

func readExistingJWTSecret(path string, info os.FileInfo) (string, error) {
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("jwt secret path %q must not be a symlink", path)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("jwt secret path %q must be a regular file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return "", fmt.Errorf("tighten jwt secret permissions %q: %w", path, err)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read jwt secret %q: %w", path, err)
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", fmt.Errorf("jwt secret file %q is empty; refusing to silently overwrite it", path)
	}
	return s, nil
}

func createJWTSecretFileExclusive(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Link(tmp, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return err
		}
		// Some filesystems (e.g. certain FUSE/FAT mounts) disallow hard links;
		// fall back to atomic rename after verifying the destination is still absent.
		if _, statErr := os.Lstat(path); statErr == nil {
			return os.ErrExist
		}
		if err := os.Rename(tmp, path); err != nil {
			return err
		}
	}
	_ = syncParentDirectory(path)
	return nil
}
