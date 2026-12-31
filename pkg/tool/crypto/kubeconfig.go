package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"

	fsutil "github.com/koderover/zadig/v2/pkg/util/fs"
)

const kubeConfigKeyFile = "etc/zadig/kubeconfig/key"
const kubeConfigPrefix = "ENC(kubeconfig:v1:"

// Pin one key per process. Rotation requires an explicit migration and restart.
var kubeConfigCipher = sync.OnceValues(loadKubeConfigCipher)

// CheckKubeConfigKey loads the process key even when there are no records yet.
func CheckKubeConfigKey() error {
	_, err := kubeConfigCipher()
	return err
}

func loadKubeConfigCipher() (cipher.AEAD, error) {
	data, err := fs.ReadFile(fsutil.Root(), kubeConfigKeyFile)
	if err != nil {
		return nil, fmt.Errorf("read kubeconfig encryption key: %w", err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("decode base64 key %q: %w", kubeConfigKeyFile, err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("kubeconfig key %q: expected 32 bytes, got %d", kubeConfigKeyFile, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// SealKubeConfig authenticates existing ciphertext before accepting a round trip
// from a cluster update. Bind each value to its MongoDB document ID.
func SealKubeConfig(id, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if strings.HasPrefix(value, "ENC(") {
		if _, err := OpenKubeConfig(id, value); err != nil {
			return "", err
		}
		return value, nil
	}
	a, err := kubeConfigCipher()
	if err != nil {
		return "", err
	}
	sealed := a.Seal(nil, nil, []byte(value), []byte(kubeConfigPrefix+id))
	return kubeConfigPrefix + base64.RawStdEncoding.EncodeToString(sealed) + ")", nil
}

// OpenKubeConfig tolerates pre-migration records and newly submitted YAML.
func OpenKubeConfig(id, value string) (string, error) {
	if !strings.HasPrefix(value, "ENC(") {
		return value, nil
	}
	if !strings.HasPrefix(value, kubeConfigPrefix) || !strings.HasSuffix(value, ")") {
		return "", errors.New("invalid kubeconfig encryption format")
	}
	sealed, err := base64.RawStdEncoding.Strict().DecodeString(value[len(kubeConfigPrefix) : len(value)-1])
	if err != nil {
		return "", errors.New("invalid kubeconfig ciphertext")
	}
	a, err := kubeConfigCipher()
	if err != nil {
		return "", err
	}
	plain, err := a.Open(nil, nil, sealed, []byte(kubeConfigPrefix+id))
	if err != nil {
		return "", errors.New("kubeconfig authentication failed")
	}
	return string(plain), nil
}
