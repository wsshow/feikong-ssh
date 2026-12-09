//go:build !windows

package credential

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"

	"feikong-ssh/internal/config"
	"github.com/gofrs/flock"
)

func localCipher(dir string, create bool) (cipher.AEAD, error) {
	path := filepath.Join(dir, "key")
	key, err := readPrivate(path)
	if create && errors.Is(err, os.ErrNotExist) {
		lock := flock.New(path+".lock", flock.SetPermissions(0600))
		if err := lock.Lock(); err != nil {
			return nil, err
		}
		defer lock.Close()
		key, err = readPrivate(path)
		if errors.Is(err, os.ErrNotExist) {
			key = make([]byte, 32)
			rand.Read(key)
			err = config.AtomicWrite(path, key)
		}
	}
	defer clear(key)
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("invalid local credential key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func seal(dir, id string, password []byte) ([]byte, error) {
	aead, err := localCipher(dir, true)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nil, password, []byte(id)), nil
}

func unseal(dir, id string, data []byte) ([]byte, error) {
	aead, err := localCipher(dir, false)
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, nil, data, []byte(id))
}
