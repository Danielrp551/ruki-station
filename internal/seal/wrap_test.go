package seal

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"filippo.io/age"
)

func identity(t *testing.T) *age.HybridIdentity {
	t.Helper()
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAWrapOpensForItsMachineOnly(t *testing.T) {
	t.Parallel()
	laptop, pc := identity(t), identity(t)
	key := NewEpochKey()
	wrapped, err := Wrap(key, laptop.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Unwrap(wrapped, laptop); err != nil || got != key {
		t.Errorf("Unwrap for its machine = %x, %v", got, err)
	}
	if _, err := Unwrap(wrapped, pc); !errors.Is(err, ErrUnwrap) {
		t.Errorf("Unwrap for another machine = %v, want ErrUnwrap", err)
	}
	again, err := Wrap(key, laptop.Recipient())
	if err != nil || bytes.Equal(again, wrapped) {
		t.Errorf("two wraps of one key are equal (%v): they leak that the key is the same", err)
	}
}

func TestAnAlteredWrapDoesNotOpen(t *testing.T) {
	t.Parallel()
	id := identity(t)
	wrapped, err := Wrap(NewEpochKey(), id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	// Every byte of the payload, and a sample of the header, which holds
	// the post-quantum encapsulation and is long.
	for i := range wrapped {
		if i < len(wrapped)-200 && i%37 != 0 {
			continue
		}
		altered := slices.Clone(wrapped)
		altered[i] ^= 0x01
		if _, err := Unwrap(altered, id); err == nil {
			t.Fatalf("flipping a bit of byte %d of %d still unwraps", i, len(wrapped))
		}
	}
	for _, n := range []int{0, 10, len(wrapped) / 2, len(wrapped) - 1} {
		if _, err := Unwrap(wrapped[:n], id); err == nil {
			t.Errorf("the first %d bytes unwrap", n)
		}
	}
}

// A wrap is only ever an epoch key: anything longer or shorter that age
// opens is refused.
func TestAWrapHoldingSomethingElseIsRefused(t *testing.T) {
	t.Parallel()
	id := identity(t)
	for _, payload := range [][]byte{nil, make([]byte, 31), make([]byte, 33), make([]byte, 64<<10)} {
		var out bytes.Buffer
		w, err := age.Encrypt(&out, id.Recipient())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(payload)
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := Unwrap(out.Bytes(), id); !errors.Is(err, ErrUnwrap) {
			t.Errorf("a %d-byte payload = %v, want ErrUnwrap", len(payload), err)
		}
	}
}
