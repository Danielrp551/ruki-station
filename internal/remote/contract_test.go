package remote_test

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/remote/remotetest"
	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

// A folder keeps every promise a remote makes, with two machines' handles
// on one root.
func TestFolderKeepsEveryPromise(t *testing.T) {
	t.Parallel()
	remotetest.Run(t, func(t *testing.T) remotetest.Handles {
		root := t.TempDir()
		open := func() remote.Remote {
			f, err := remote.OpenFolder(root)
			if err != nil {
				t.Fatal(err)
			}
			return f
		}
		return remotetest.Handles{
			A: open(),
			B: open(),
			Plant: func(key string, data []byte) {
				path := filepath.Join(root, filepath.FromSlash(key))
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
			},
		}
	})
}

// fakeBucket makes, for each test, a fake bucket and two machines' remotes
// on it.
func fakeBucket(locked bool, pageSize int, prefix string) remotetest.Backend {
	return func(t *testing.T) remotetest.Handles {
		f := s3fake.New(t)
		f.Locked, f.PageSize = locked, pageSize
		open := func() remote.Remote {
			s, err := remote.OpenS3(remote.S3Config{Endpoint: f.URL, Bucket: s3fake.Bucket, Prefix: prefix, KeyID: s3fake.KeyID, Secret: s3fake.Secret}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		return remotetest.Handles{A: open(), B: open(), Plant: func(key string, data []byte) { f.Plant(prefix+key, data) }}
	}
}

// A bucket keeps every promise a remote makes; a locked bucket too, which
// answers a taken name 409 before it looks at the condition; one that pages
// listings by sevens; and a remote under a prefix.
func TestS3KeepsEveryPromise(t *testing.T) {
	t.Parallel()
	for name, backend := range map[string]remotetest.Backend{
		"bucket":      fakeBucket(false, 1000, ""),
		"locked":      fakeBucket(true, 1000, ""),
		"small pages": fakeBucket(false, 7, ""),
		"prefix":      fakeBucket(false, 1000, "team/a/"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			remotetest.Run(t, backend)
		})
	}
}

// The real thing, when asked for: every promise against a real bucket,
// each test under a prefix of its own. Set RUKI_S3_TEST_ENDPOINT,
// RUKI_S3_TEST_BUCKET, RUKI_S3_TEST_KEY_ID and RUKI_S3_TEST_SECRET to run
// it. What it stores is left in the bucket.
func TestS3KeepsEveryPromiseOnARealBucket(t *testing.T) {
	c := remote.S3Config{
		Endpoint: os.Getenv("RUKI_S3_TEST_ENDPOINT"),
		Bucket:   os.Getenv("RUKI_S3_TEST_BUCKET"),
		KeyID:    os.Getenv("RUKI_S3_TEST_KEY_ID"),
		Secret:   os.Getenv("RUKI_S3_TEST_SECRET"),
	}
	if c.Endpoint == "" || c.Bucket == "" || c.KeyID == "" || c.Secret == "" {
		t.Skip("RUKI_S3_TEST_ENDPOINT, _BUCKET, _KEY_ID and _SECRET are not all set")
	}
	run := make([]byte, 6)
	_, _ = rand.Read(run)
	base := "ruki-test-" + hex.EncodeToString(run) + "/"
	var n atomic.Int64
	remotetest.Run(t, func(t *testing.T) remotetest.Handles {
		c := c
		c.Prefix = fmt.Sprintf("%s%d/", base, n.Add(1))
		open := func() *remote.S3 {
			s, err := remote.OpenS3(c, nil)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		a, b := open(), open()
		return remotetest.Handles{A: a, B: b, Plant: func(key string, data []byte) {
			if err := remote.PlantS3(t.Context(), a, key, data); err != nil {
				t.Fatal(err)
			}
		}}
	})
	t.Logf("what the run stored is under %s in %s", base, c.Bucket)
}
