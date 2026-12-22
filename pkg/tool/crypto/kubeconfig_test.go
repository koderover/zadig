package crypto

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	fsutil "github.com/koderover/zadig/v2/pkg/util/fs"
	"github.com/stretchr/testify/require"
)

func TestKubeConfigEncryption(t *testing.T) {
	old := kubeConfigCipher
	t.Cleanup(func() { kubeConfigCipher = old })
	kubeConfigCipher = sync.OnceValues(loadKubeConfigCipher)
	root := t.TempDir()
	fsutil.Chroot(root)
	t.Cleanup(func() { fsutil.Chroot("/") })
	file := filepath.Join(root, kubeConfigKeyFile)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
	const plain = "apiVersion: v1\nusers: []\n"
	v, err := SealKubeConfig("a", "")
	require.NoError(t, err)
	require.Empty(t, v)
	_, err = SealKubeConfig("a", plain)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, os.WriteFile(file, []byte("!!!"), 0600))
	_, err = loadKubeConfigCipher()
	var invalid base64.CorruptInputError
	require.ErrorAs(t, err, &invalid)
	require.NoError(t, os.WriteFile(file, []byte("YWJj"), 0600))
	_, err = loadKubeConfigCipher()
	require.ErrorContains(t, err, "got 3")
	write := func(b string) {
		require.NoError(t, os.WriteFile(file, []byte(base64.StdEncoding.EncodeToString([]byte(strings.Repeat(b, 32)))+"\n"), 0600))
	}
	write("a")
	kubeConfigCipher = sync.OnceValues(loadKubeConfigCipher)
	sealed, err := SealKubeConfig("a", plain)
	require.NoError(t, err)
	require.NotContains(t, sealed, plain)
	again, err := SealKubeConfig("a", plain)
	require.NoError(t, err)
	require.NotEqual(t, sealed, again)
	unchanged, err := SealKubeConfig("a", sealed)
	require.NoError(t, err)
	require.Equal(t, sealed, unchanged)
	for _, v := range []string{plain, sealed} {
		got, err := OpenKubeConfig("a", v)
		require.NoError(t, err)
		require.Equal(t, plain, got)
	}
	_, err = SealKubeConfig("b", sealed)
	require.Error(t, err)
	for _, bad := range []string{"ENC(", "ENC(v2:abc)", sealed[:25] + "AA" + sealed[25:]} {
		_, err = OpenKubeConfig("a", bad)
		require.Error(t, err)
	}
	write("b")
	got, err := OpenKubeConfig("a", sealed)
	require.NoError(t, err)
	require.Equal(t, plain, got)
	kubeConfigCipher = sync.OnceValues(loadKubeConfigCipher)
	_, err = OpenKubeConfig("a", sealed)
	require.Error(t, err)
}
